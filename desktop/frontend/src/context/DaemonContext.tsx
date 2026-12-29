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
  BootstrapResponse,
  DaemonStatus,
  ErrorCode,
  HotkeyStatus,
  HotkeysPausedEventPayload,
  WorkbenchResponse,
} from '../types/api';
import {
  deriveDaemonStatus,
  extractThemeUpdate,
  FALLBACK_MESSAGES,
  inferInitialPlatform,
  isViewStale,
  isWorkbenchResponse,
  normalizeServerPlatform,
} from './daemonLifecycleHelpers';
import { useI18nSync } from './I18nContext';
import { useThemeSync } from './ThemeContext';
import { useToastActions } from './ToastContext';
import { type DaemonLifecycleRefs, useDaemonLifecycle } from './useDaemonLifecycle';

export type ResyncListener = (reason: ResyncReason, revision?: number) => void;
export type HotkeysPausedListener = (payload: HotkeysPausedEventPayload) => void;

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
  const [error, setError] = useState<ApiError | null>(null);
  const [platform, setPlatform] = useState<string>(() => inferInitialPlatform());
  const [bootstrapData, setBootstrapData] = useState<BootstrapResponse | null>(null);
  const [workbench, setWorkbenchState] = useState<WorkbenchResponse | null>(null);
  const [hotkeys, setHotkeys] = useState<HotkeyStatus[]>([]);

  // 单一真源 ref 集合：主 Provider 唯一持有并透传生命周期子 Hook，杜绝双份 ref 造成屏障失效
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

  const lifecycleRefs = useMemo<DaemonLifecycleRefs>(
    () => ({
      workbenchRef,
      daemonTransitionRef,
      workbenchEpochRef,
      syncAbortRef,
    }),
    [],
  );

  const applyServerPlatform = useCallback(
    (nextPlatform: string | undefined) => {
      const normalized = normalizeServerPlatform(nextPlatform);
      if (!normalized) return;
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
        const update = extractThemeUpdate(payload);
        if (update.systemDark !== undefined) {
          syncSystemDark(update.systemDark);
        }
        if (update.preference) {
          syncThemePreference(update.preference);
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

  const { startingDaemon, stoppingDaemon, refresh, reconnect, startDaemon, stopDaemon } =
    useDaemonLifecycle({
      refs: lifecycleRefs,
      applyWorkbenchSnapshot,
      setWorkbenchState,
      setBootstrapData,
      setHotkeys,
      setError,
      notifyErrorWithRetry,
      getCatalog,
      toast,
    });

  const daemon = useMemo<DaemonStatus>(
    () => deriveDaemonStatus(workbench, bootstrapData),
    [workbench, bootstrapData],
  );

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
