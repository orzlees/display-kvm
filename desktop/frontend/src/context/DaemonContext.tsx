import type React from 'react';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { type ApiError, api, isRetryableBusyError, toApiError } from '../lib/api';
import { type ResyncReason, subscribeDesktopEvents } from '../lib/events';
import type {
  AppView,
  BootstrapResponse,
  DaemonStatus,
  ErrorCode,
  HotkeyStatus,
  HotkeysPausedEventPayload,
  WorkbenchResponse,
} from '../types/api';
import { useI18nSync } from './I18nContext';
import { useThemeSync } from './ThemeContext';
import { useToastActions } from './ToastContext';

const DEFAULT_DAEMON: DaemonStatus = {
  connected: false,
  connecting: false,
  busy: false,
  message: '',
};

const FALLBACK_MESSAGES = {
  daemonStarted: 'Background service started',
  daemonStopped: 'Background service stopped',
  daemonAlreadyStopped: 'Background service is already stopped',
  daemonDisconnected: 'Service Offline',
  internalError: 'The operation could not be completed. Check the diagnostic details.',
  retry: 'Retry',
} as const;

export type ResyncListener = (reason: ResyncReason, revision?: number) => void;
export type HotkeysPausedListener = (payload: HotkeysPausedEventPayload) => void;

function isWorkbenchResponse(payload: WorkbenchResponse | AppView): payload is WorkbenchResponse {
  return typeof payload === 'object' && payload !== null && 'view' in payload;
}

/**
 * 在 bootstrap 返回前依据 navigator 推断初始平台，避免 macOS 首帧标题栏安全区从 38px 跳变至 52px；
 * bootstrap 返回后始终以服务端下发的 platform 无条件覆盖并同步至 ThemeContext。
 */
function inferInitialPlatform(): string {
  if (typeof navigator === 'undefined') return 'unknown';
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } };
  const raw = (nav.userAgentData?.platform || nav.platform || nav.userAgent || '').toLowerCase();
  if (raw.includes('mac') || raw.includes('darwin')) return 'darwin';
  if (raw.includes('win')) return 'windows';
  if (raw.includes('linux')) return 'linux';
  return 'unknown';
}

function isViewStale(nextView: AppView | undefined, prevView: AppView | undefined): boolean {
  if (!nextView || !prevView) return false;
  if (typeof nextView.generation === 'number' && typeof prevView.generation === 'number') {
    if (nextView.generation < prevView.generation) {
      return true;
    }
    if (
      nextView.generation === prevView.generation &&
      typeof nextView.revision === 'number' &&
      typeof prevView.revision === 'number' &&
      nextView.revision < prevView.revision
    ) {
      return true;
    }
  }
  return false;
}

export interface DaemonActionsContextValue {
  refresh: () => Promise<void>;
  reconnect: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startDaemon: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse | null>;
  stopDaemon: (opts?: { silent?: boolean }) => Promise<boolean>;
  reloadBootstrap: (opts?: { notifyOnError?: boolean }) => Promise<void>;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  setHotkeys: React.Dispatch<React.SetStateAction<HotkeyStatus[]>>;
  subscribeResync: (listener: ResyncListener) => () => void;
  subscribeHotkeysPaused: (listener: HotkeysPausedListener) => () => void;
}

export interface DaemonContextValue extends DaemonActionsContextValue {
  loading: boolean;
  reloading: boolean;
  error: ApiError | null;
  platform: string;
  bootstrap: BootstrapResponse | null;
  workbench: WorkbenchResponse | null;
  daemon: DaemonStatus;
  hotkeys: HotkeyStatus[];
  startingDaemon: boolean;
  stoppingDaemon: boolean;
}

const DaemonContext = createContext<DaemonContextValue | null>(null);
const DaemonActionsContext = createContext<DaemonActionsContextValue | null>(null);

export interface DaemonProviderProps {
  children: React.ReactNode;
}

export function DaemonProvider({ children }: DaemonProviderProps) {
  const { toast } = useToastActions();
  const { syncThemePreference, syncSystemDark, syncPlatform } = useThemeSync();
  const { applyCatalog, syncFallbackPreference, getCatalog, registerBootstrapListener } =
    useI18nSync();

  const [loading, setLoading] = useState(true);
  const [reloading, setReloading] = useState(false);
  const [startingDaemon, setStartingDaemon] = useState(false);
  const [stoppingDaemon, setStoppingDaemon] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);
  const [platform, setPlatform] = useState<string>(inferInitialPlatform);
  const [bootstrapData, setBootstrapData] = useState<BootstrapResponse | null>(null);
  const [workbench, setWorkbenchState] = useState<WorkbenchResponse | null>(null);
  const [hotkeys, setHotkeys] = useState<HotkeyStatus[]>([]);

  const workbenchRef = useRef<WorkbenchResponse | null>(workbench);
  workbenchRef.current = workbench;
  // 互斥锁：确保 startDaemon 与 stopDaemon 不可重入，并作为异步快照回填写屏障。
  const daemonTransitionRef = useRef<'start' | 'stop' | null>(null);
  // 写屏障世代号：本地发起启停或停止落地时递增，使更早发出的 focus/补拉响应全部失效。
  const workbenchEpochRef = useRef(0);
  const syncSeqRef = useRef(0);
  const bootstrapSeqRef = useRef(0);
  const syncAbortRef = useRef<AbortController | null>(null);
  const bootstrapAbortRef = useRef<AbortController | null>(null);
  const initialLoadDoneRef = useRef(false);
  const resyncListenersRef = useRef<Set<ResyncListener>>(new Set());
  const hotkeysPausedListenersRef = useRef<Set<HotkeysPausedListener>>(new Set());

  const applyServerPlatform = useCallback(
    (nextPlatform: string | undefined) => {
      const normalized = (nextPlatform || '').trim().toLowerCase() || 'unknown';
      if (normalized === 'unknown') {
        // 忽略 unknown 占位值，保留既有有效推断平台避免与 dataset.platform 脱节
        return;
      }
      setPlatform(normalized);
      syncPlatform(normalized);
    },
    [syncPlatform],
  );

  const initialPlatformRef = useRef<string>(platform);

  // 首帧若已通过 navigator 推断出平台，立即同步至 ThemeContext / dataset.platform 防跳变。
  useEffect(() => {
    if (initialPlatformRef.current !== 'unknown') {
      syncPlatform(initialPlatformRef.current);
    }
  }, [syncPlatform]);

  const applyWorkbenchSnapshot = useCallback(
    (next: WorkbenchResponse | null, opts?: { force?: boolean }): boolean => {
      if (!next) return false;
      if (!opts?.force && isViewStale(next.view, workbenchRef.current?.view)) {
        return false;
      }
      workbenchRef.current = next;
      setWorkbenchState(next);
      return true;
    },
    [],
  );

  const setWorkbench = useCallback<React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>>(
    (action) => {
      setWorkbenchState((prev) => {
        const next =
          typeof action === 'function'
            ? (action as (prevState: WorkbenchResponse | null) => WorkbenchResponse | null)(prev)
            : action;
        workbenchRef.current = next;
        return next;
      });
    },
    [],
  );

  const notifyErrorWithRetry = useCallback(
    (err: unknown, retry: () => void, fallbackCode: ErrorCode = 'transport'): ApiError => {
      const apiErr = toApiError(err, fallbackCode);
      const action = isRetryableBusyError(apiErr)
        ? {
            label: getCatalog().messages['common.retry'] || FALLBACK_MESSAGES.retry,
            onClick: retry,
          }
        : undefined;
      toast({
        title: apiErr.message,
        tone: 'danger',
        action,
      });
      return apiErr;
    },
    [getCatalog, toast],
  );

  const syncWorkbench = useCallback(() => {
    if (daemonTransitionRef.current !== null) return;
    syncAbortRef.current?.abort();
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
    syncAbortRef.current = controller;
    const seq = ++syncSeqRef.current;
    const epoch = workbenchEpochRef.current;

    void api
      .getWorkbench(controller?.signal)
      .then((full) => {
        if (
          controller?.signal.aborted ||
          seq !== syncSeqRef.current ||
          epoch !== workbenchEpochRef.current ||
          daemonTransitionRef.current !== null
        ) {
          return;
        }
        applyWorkbenchSnapshot(full);
      })
      .catch(() => {
        // 后台聚焦/补拉失败静默忽略，不覆写既有视图状态。
      })
      .finally(() => {
        if (syncAbortRef.current === controller) {
          syncAbortRef.current = null;
        }
      });
  }, [applyWorkbenchSnapshot]);

  const subscribeResync = useCallback((listener: ResyncListener) => {
    resyncListenersRef.current.add(listener);
    return () => {
      resyncListenersRef.current.delete(listener);
    };
  }, []);

  const subscribeHotkeysPaused = useCallback((listener: HotkeysPausedListener) => {
    hotkeysPausedListenersRef.current.add(listener);
    return () => {
      hotkeysPausedListenersRef.current.delete(listener);
    };
  }, []);

  // 语言切换强刷 bootstrap 后，同步更新工作台、快捷键与平台信息。
  useEffect(() => {
    registerBootstrapListener((refreshed) => {
      // 作废更早发出的在途 bootstrap 请求，并同步兜底清零 loading/reloading 防 seq 失配永久卡加载。
      bootstrapSeqRef.current += 1;
      bootstrapAbortRef.current?.abort();
      bootstrapAbortRef.current = null;
      setLoading(false);
      setReloading(false);

      setBootstrapData(refreshed);
      setError(null);
      if (refreshed.workbench && daemonTransitionRef.current === null) {
        applyWorkbenchSnapshot(refreshed.workbench, { force: true });
      }
      if (Array.isArray(refreshed.hotkeys)) {
        setHotkeys(refreshed.hotkeys);
      }
      if (refreshed.platform) {
        applyServerPlatform(refreshed.platform);
      }
    });
    return () => registerBootstrapListener(null);
  }, [registerBootstrapListener, applyWorkbenchSnapshot, applyServerPlatform]);

  const reloadBootstrap = useCallback(
    async (opts?: { notifyOnError?: boolean }) => {
      bootstrapAbortRef.current?.abort();
      const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
      bootstrapAbortRef.current = controller;
      const seq = ++bootstrapSeqRef.current;
      const epoch = workbenchEpochRef.current;
      const isInitial = !initialLoadDoneRef.current;
      initialLoadDoneRef.current = true;

      if (!isInitial) {
        setReloading(true);
      }

      try {
        const data = await api.bootstrap(
          isInitial ? { signal: controller?.signal } : { signal: controller?.signal, force: true },
        );
        if (
          controller?.signal.aborted ||
          seq !== bootstrapSeqRef.current ||
          epoch !== workbenchEpochRef.current ||
          daemonTransitionRef.current !== null
        ) {
          return;
        }
        setBootstrapData(data);
        applyWorkbenchSnapshot(data.workbench, { force: true });
        setHotkeys(data.hotkeys || []);
        applyServerPlatform(data.platform);
        syncFallbackPreference(data.language?.preference);
        applyCatalog(data.i18n);
        syncThemePreference(data.theme);
        setError(null);
      } catch (err) {
        const apiErr = toApiError(err, 'transport');
        if (
          controller?.signal.aborted ||
          seq !== bootstrapSeqRef.current ||
          apiErr.code === 'canceled'
        ) {
          return;
        }
        setError(apiErr);
        if (opts?.notifyOnError) {
          notifyErrorWithRetry(
            apiErr,
            () => {
              void reloadBootstrap({ notifyOnError: true });
            },
            'transport',
          );
        }
      } finally {
        if (bootstrapAbortRef.current === controller) {
          bootstrapAbortRef.current = null;
        }
        if (seq === bootstrapSeqRef.current) {
          setLoading(false);
          setReloading(false);
        }
      }
    },
    [
      applyCatalog,
      applyServerPlatform,
      applyWorkbenchSnapshot,
      notifyErrorWithRetry,
      syncFallbackPreference,
      syncThemePreference,
    ],
  );

  // 首次挂载拉取 bootstrap，并建立全局唯一桌面事件订阅。
  useEffect(() => {
    void reloadBootstrap();

    const unsubscribe = subscribeDesktopEvents({
      onState: (payload) => {
        if (daemonTransitionRef.current !== null) return;
        if (isWorkbenchResponse(payload)) {
          applyWorkbenchSnapshot(payload);
        } else {
          if (isViewStale(payload, workbenchRef.current?.view)) {
            return;
          }
          // 宿主原生回调可能仅发送 app.View，先合并视图再回拉完整快照
          setWorkbenchState((prev) => {
            if (!prev || isViewStale(payload, prev.view)) return prev;
            const next = { ...prev, view: payload };
            workbenchRef.current = next;
            return next;
          });
          syncWorkbench();
        }
      },
      onLanguage: (nextCatalog) => {
        applyCatalog(nextCatalog);
      },
      onTheme: (payload) => {
        // 原样透传 systemDark/effective，缺字段时绝不使用 Boolean() 强转覆写既有 matchMedia 值。
        const systemDark = typeof payload.systemDark === 'boolean' ? payload.systemDark : undefined;
        const effective =
          payload.effective === 'light' || payload.effective === 'dark'
            ? payload.effective
            : undefined;
        const pref = payload.preference ?? payload.theme;
        if (systemDark !== undefined) {
          syncSystemDark(systemDark);
        } else if (pref === 'system' && effective !== undefined) {
          syncSystemDark(effective === 'dark');
        }
        if (pref) {
          syncThemePreference(pref);
        }
      },
      onHotkeys: (statuses) => {
        setHotkeys(statuses);
      },
      onHotkeysPaused: (payload) => {
        for (const listener of hotkeysPausedListenersRef.current) {
          listener(payload);
        }
      },
      onResync: (reason, revision) => {
        for (const listener of resyncListenersRef.current) {
          listener(reason, revision);
        }
        if (reason === 'overflow' || reason === 'reconnect') {
          syncWorkbench();
        }
      },
      onFocusSync: () => {
        syncWorkbench();
      },
    });

    return () => {
      unsubscribe();
      syncAbortRef.current?.abort();
      syncAbortRef.current = null;
      bootstrapAbortRef.current?.abort();
      bootstrapAbortRef.current = null;
    };
  }, [
    reloadBootstrap,
    applyCatalog,
    applyWorkbenchSnapshot,
    syncSystemDark,
    syncThemePreference,
    syncWorkbench,
  ]);

  const refresh = useCallback(async () => {
    try {
      const next = await api.refresh();
      applyWorkbenchSnapshot(next, { force: true });
      setError(null);
    } catch (err) {
      throw notifyErrorWithRetry(
        err,
        () => {
          void refresh().catch(() => {});
        },
        'transport',
      );
    }
  }, [applyWorkbenchSnapshot, notifyErrorWithRetry]);

  const reconnect = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
      try {
        const next = await api.reconnect();
        if (next && typeof next === 'object' && 'view' in next && next.view) {
          applyWorkbenchSnapshot(next, { force: true });
        }
        setError(null);
        return next;
      } catch (err) {
        if (!opts?.silent) {
          throw notifyErrorWithRetry(
            err,
            () => {
              void reconnect(opts).catch(() => {});
            },
            'transport',
          );
        }
        throw toApiError(err, 'transport');
      }
    },
    [applyWorkbenchSnapshot, notifyErrorWithRetry],
  );

  const startDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse | null> => {
      if (daemonTransitionRef.current !== null) {
        return null;
      }
      daemonTransitionRef.current = 'start';
      workbenchEpochRef.current += 1;
      syncAbortRef.current?.abort();
      syncAbortRef.current = null;
      setStartingDaemon(true);
      try {
        const next = await api.startDaemon();
        const hasValidView = Boolean(
          next && typeof next === 'object' && 'view' in next && next.view,
        );
        if (hasValidView) {
          workbenchEpochRef.current += 1;
          applyWorkbenchSnapshot(next, { force: true });
          setBootstrapData((prev) =>
            prev
              ? {
                  ...prev,
                  daemon: {
                    connected: next.view.connected,
                    connecting: next.view.connecting,
                    busy: next.view.busy,
                    message: next.view.connectionMessage,
                    diagnostic: next.view.connectionDiagnostic,
                  },
                }
              : prev,
          );
        }
        setError(null);
        if (!opts?.silent && hasValidView && next.view.connected) {
          const msg =
            getCatalog().messages['workbench.daemon_started'] || FALLBACK_MESSAGES.daemonStarted;
          toast({ title: msg, tone: 'success', duration: 2600 });
        }
        return next;
      } catch (err) {
        if (!opts?.silent) {
          throw notifyErrorWithRetry(
            err,
            () => {
              void startDaemon(opts).catch(() => {});
            },
            'transport',
          );
        }
        throw toApiError(err, 'transport');
      } finally {
        daemonTransitionRef.current = null;
        setStartingDaemon(false);
      }
    },
    [applyWorkbenchSnapshot, getCatalog, notifyErrorWithRetry, toast],
  );

  const stopDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<boolean> => {
      if (daemonTransitionRef.current !== null) {
        return false;
      }
      daemonTransitionRef.current = 'stop';
      workbenchEpochRef.current += 1;
      syncAbortRef.current?.abort();
      syncAbortRef.current = null;
      setStoppingDaemon(true);
      try {
        const resp = await api.stopDaemon();
        const returnedWorkbench: WorkbenchResponse | null =
          resp?.state && isWorkbenchResponse(resp.state)
            ? resp.state
            : resp && isWorkbenchResponse(resp as WorkbenchResponse)
              ? (resp as WorkbenchResponse)
              : null;

        const isStopped =
          typeof resp?.stopped === 'boolean'
            ? resp.stopped
            : returnedWorkbench?.view
              ? !returnedWorkbench.view.connected
              : resp?.daemon
                ? !resp.daemon.connected
                : true;

        if (!isStopped) {
          if (!opts?.silent) {
            const msg =
              resp?.message ||
              getCatalog().messages['error.internal'] ||
              FALLBACK_MESSAGES.internalError;
            toast({ title: msg, tone: 'warning' });
          }
          return false;
        }

        // 停止成功落地时再次推进世代号，彻底作废早先发出的慢 focus/补拉响应。
        const stoppedEpoch = ++workbenchEpochRef.current;

        const offlineMessage =
          resp?.daemon?.message ||
          resp?.message ||
          returnedWorkbench?.view?.connectionMessage ||
          getCatalog().messages['nav.daemon_disconnected'] ||
          FALLBACK_MESSAGES.daemonDisconnected;

        const nextDaemon: DaemonStatus = resp?.daemon ?? {
          connected: false,
          connecting: false,
          busy: false,
          message: offlineMessage,
          diagnostic: returnedWorkbench?.view?.connectionDiagnostic,
        };

        if (returnedWorkbench) {
          applyWorkbenchSnapshot(
            {
              ...returnedWorkbench,
              view: {
                ...returnedWorkbench.view,
                connected: false,
                connecting: false,
                busy: false,
              },
            },
            { force: true },
          );
        } else {
          setWorkbenchState((prev) => {
            if (!prev) return prev;
            const next: WorkbenchResponse = {
              ...prev,
              view: {
                ...prev.view,
                connected: false,
                connecting: false,
                busy: false,
                connectionMessage: nextDaemon.message,
                connectionDiagnostic: nextDaemon.diagnostic,
              },
            };
            workbenchRef.current = next;
            return next;
          });
        }

        setBootstrapData((prev) =>
          prev
            ? {
                ...prev,
                daemon: {
                  ...nextDaemon,
                  connected: false,
                  connecting: false,
                  busy: false,
                },
              }
            : prev,
        );
        setError(null);

        // 若后端未在 stop 响应中内联完整工作台快照，后台刷新一次 bootstrap 同步 start_commands 等离线信息；
        // 仅在世代号未变化且返回同样为离线态时应用，防止竞态覆盖在线态。
        if (!returnedWorkbench) {
          void api
            .bootstrap({ force: true })
            .then((fresh) => {
              if (
                stoppedEpoch === workbenchEpochRef.current &&
                daemonTransitionRef.current === null &&
                !fresh.daemon?.connected &&
                !fresh.workbench?.view?.connected
              ) {
                setBootstrapData(fresh);
                applyWorkbenchSnapshot(fresh.workbench, { force: true });
                setHotkeys(fresh.hotkeys || []);
              }
            })
            .catch(() => {});
        }

        if (!opts?.silent) {
          const msg = resp?.already_stopped
            ? getCatalog().messages['workbench.daemon_already_stopped'] ||
              FALLBACK_MESSAGES.daemonAlreadyStopped
            : getCatalog().messages['workbench.daemon_stopped'] || FALLBACK_MESSAGES.daemonStopped;
          toast({ title: msg, tone: resp?.already_stopped ? 'info' : 'success', duration: 2600 });
        }
        return true;
      } catch (err) {
        if (!opts?.silent) {
          notifyErrorWithRetry(
            err,
            () => {
              void stopDaemon(opts);
            },
            'transport',
          );
        }
        return false;
      } finally {
        daemonTransitionRef.current = null;
        setStoppingDaemon(false);
      }
    },
    [applyWorkbenchSnapshot, getCatalog, notifyErrorWithRetry, toast],
  );

  const daemon = useMemo<DaemonStatus>(() => {
    if (workbench?.view) {
      return {
        connected: workbench.view.connected,
        connecting: workbench.view.connecting,
        busy: workbench.view.busy,
        message: workbench.view.connectionMessage,
        diagnostic: workbench.view.connectionDiagnostic,
      };
    }
    return bootstrapData?.daemon || DEFAULT_DAEMON;
  }, [workbench, bootstrapData]);

  const actionsValue = useMemo<DaemonActionsContextValue>(
    () => ({
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
      subscribeResync,
      subscribeHotkeysPaused,
    }),
    [
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      subscribeResync,
      subscribeHotkeysPaused,
    ],
  );

  const value = useMemo<DaemonContextValue>(
    () => ({
      loading,
      reloading,
      error,
      platform,
      bootstrap: bootstrapData,
      workbench,
      daemon,
      hotkeys,
      startingDaemon,
      stoppingDaemon,
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
      subscribeResync,
      subscribeHotkeysPaused,
    }),
    [
      loading,
      reloading,
      error,
      platform,
      bootstrapData,
      workbench,
      daemon,
      hotkeys,
      startingDaemon,
      stoppingDaemon,
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      subscribeResync,
      subscribeHotkeysPaused,
    ],
  );

  return (
    <DaemonActionsContext.Provider value={actionsValue}>
      <DaemonContext.Provider value={value}>{children}</DaemonContext.Provider>
    </DaemonActionsContext.Provider>
  );
}

export function useDaemon(): DaemonContextValue {
  const ctx = useContext(DaemonContext);
  if (!ctx) {
    throw new Error('useDaemon must be used within DaemonProvider');
  }
  return ctx;
}

export function useDaemonActions(): DaemonActionsContextValue {
  const ctx = useContext(DaemonActionsContext);
  if (!ctx) {
    throw new Error('useDaemonActions must be used within DaemonProvider');
  }
  return ctx;
}
