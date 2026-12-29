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
  UpdateViewResponse,
  WorkbenchResponse,
} from '../types/api';
import { isUpdateViewResponse } from '../types/update';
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
import {
  type DaemonUpdateSyncRefs,
  type SyncUpdateViewCallbacks,
  useDaemonUpdateSync,
} from './useDaemonUpdateSync';

export type ResyncListener = (reason: ResyncReason, revision?: number) => void;
export type HotkeysPausedListener = (payload: HotkeysPausedEventPayload) => void;
export type UpdateListener = (payload: UpdateViewResponse) => void;

export interface DaemonActionsContextValue {
  refresh: () => Promise<void>;
  reconnect: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startDaemon: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse | null>;
  stopDaemon: (opts?: { silent?: boolean }) => Promise<boolean>;
  reloadBootstrap: (opts?: { notifyOnError?: boolean }) => Promise<void>;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  setHotkeys: React.Dispatch<React.SetStateAction<HotkeyStatus[]>>;
  setUpdateView: (next: UpdateViewResponse | null) => void;
  setApplyingUpdateRestart: (restarting: boolean) => void;
  subscribeResync: (listener: ResyncListener) => () => void;
  subscribeHotkeysPaused: (listener: HotkeysPausedListener) => () => void;
  subscribeUpdate: (listener: UpdateListener) => () => void;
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
  updateView: UpdateViewResponse | null;
  applyingUpdateRestart: boolean;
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
  const [updateView, setUpdateViewState] = useState<UpdateViewResponse | null>(null);
  const [applyingUpdateRestart, setApplyingUpdateRestartState] = useState(false);

  // 单一真源 ref 集合：主 Provider 唯一持有并透传生命周期子 Hook，杜绝双份 ref 造成屏障失效
  const workbenchRef = useRef<WorkbenchResponse | null>(workbench);
  workbenchRef.current = workbench;
  const updateViewRef = useRef<UpdateViewResponse | null>(updateView);
  updateViewRef.current = updateView;
  const applyingUpdateRestartRef = useRef(false);
  // 互斥锁：确保 startDaemon 与 stopDaemon 不可重入，并作为异步快照回填写屏障。
  const daemonTransitionRef = useRef<'start' | 'stop' | null>(null);
  // 写屏障世代号：本地发起启停或停止落地时递增，使更早发出的 focus/补拉响应全部失效。
  const workbenchEpochRef = useRef(0);
  const syncSeqRef = useRef(0);
  const bootstrapSeqRef = useRef(0);
  const updateSeqRef = useRef(0);
  const syncAbortRef = useRef<AbortController | null>(null);
  const bootstrapAbortRef = useRef<AbortController | null>(null);
  const updateAbortRef = useRef<AbortController | null>(null);
  const initialLoadDoneRef = useRef(false);
  const resyncListenersRef = useRef<Set<ResyncListener>>(new Set());
  const hotkeysPausedListenersRef = useRef<Set<HotkeysPausedListener>>(new Set());
  const updateListenersRef = useRef<Set<UpdateListener>>(new Set());

  const lifecycleRefs = useMemo<DaemonLifecycleRefs>(
    () => ({
      workbenchRef,
      daemonTransitionRef,
      workbenchEpochRef,
      syncAbortRef,
    }),
    [],
  );

  const updateSyncRefs = useMemo<DaemonUpdateSyncRefs>(
    () => ({
      applyingUpdateRestartRef,
      updateAbortRef,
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
    if (daemonTransitionRef.current !== null || applyingUpdateRestartRef.current) return;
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

  const setUpdateView = useCallback((next: UpdateViewResponse | null) => {
    if (next !== null && !isUpdateViewResponse(next)) return;
    if (
      applyingUpdateRestartRef.current &&
      next !== null &&
      next.state.status !== 'applied_relaunching'
    ) {
      return;
    }
    updateSeqRef.current += 1;
    updateAbortRef.current?.abort();
    updateAbortRef.current = null;
    updateViewRef.current = next;
    setUpdateViewState(next);
  }, []);

  const setApplyingUpdateRestart = useCallback((restarting: boolean) => {
    applyingUpdateRestartRef.current = restarting;
    if (restarting) {
      updateSeqRef.current += 1;
      updateAbortRef.current?.abort();
      updateAbortRef.current = null;
      syncSeqRef.current += 1;
      syncAbortRef.current?.abort();
      syncAbortRef.current = null;
    }
    setApplyingUpdateRestartState(restarting);
  }, []);

  const syncUpdateView = useCallback((callbacks?: SyncUpdateViewCallbacks): boolean => {
    if (applyingUpdateRestartRef.current) return false;
    updateAbortRef.current?.abort();
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
    updateAbortRef.current = controller;
    callbacks?.onStart?.(controller);
    const seq = ++updateSeqRef.current;

    void api
      .getUpdate(controller?.signal)
      .then((view) => {
        if (
          controller?.signal.aborted ||
          seq !== updateSeqRef.current ||
          applyingUpdateRestartRef.current ||
          !isUpdateViewResponse(view)
        ) {
          return;
        }
        updateViewRef.current = view;
        setUpdateViewState(view);
        for (const listener of updateListenersRef.current) {
          listener(view);
        }
      })
      .catch(() => {
        // 静默拉取更新视图失败时优雅降级，严禁弹 Toast。
      })
      .finally(() => {
        if (updateAbortRef.current === controller) {
          updateAbortRef.current = null;
        }
        callbacks?.onSettled?.(controller);
      });
    return true;
  }, []);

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

  const subscribeUpdate = useCallback((listener: UpdateListener) => {
    updateListenersRef.current.add(listener);
    return () => {
      updateListenersRef.current.delete(listener);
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

  // 首次挂载拉取 bootstrap 与权威更新视图，并建立全局唯一桌面事件订阅。
  useEffect(() => {
    void reloadBootstrap();
    syncUpdateView();

    const unsubscribe = subscribeDesktopEvents({
      onState: (payload) => {
        if (daemonTransitionRef.current !== null || applyingUpdateRestartRef.current) return;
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
      onUpdate: (payload) => {
        if (!isUpdateViewResponse(payload)) return;
        if (applyingUpdateRestartRef.current && payload.state.status !== 'applied_relaunching') {
          return;
        }
        updateSeqRef.current += 1;
        updateAbortRef.current?.abort();
        updateAbortRef.current = null;
        updateViewRef.current = payload;
        setUpdateViewState(payload);
        for (const listener of updateListenersRef.current) {
          listener(payload);
        }
      },
      onResync: (reason, revision) => {
        if (applyingUpdateRestartRef.current) return;
        for (const listener of resyncListenersRef.current) {
          listener(reason, revision);
        }
        if (reason === 'overflow' || reason === 'reconnect') {
          syncWorkbench();
          syncUpdateView();
        } else if (reason === 'history') {
          syncUpdateView();
        } else if (
          reason === 'ready' &&
          (!updateViewRef.current ||
            (updateViewRef.current.manager_source === 'desktop_offline' &&
              updateViewRef.current.state.status === 'idle'))
        ) {
          syncUpdateView();
        }
      },
      onFocusSync: () => {
        if (applyingUpdateRestartRef.current) return;
        syncWorkbench();
      },
    });

    return () => {
      unsubscribe();
      syncAbortRef.current?.abort();
      syncAbortRef.current = null;
      bootstrapAbortRef.current?.abort();
      bootstrapAbortRef.current = null;
      updateAbortRef.current?.abort();
      updateAbortRef.current = null;
    };
  }, [
    reloadBootstrap,
    applyCatalog,
    applyWorkbenchSnapshot,
    syncSystemDark,
    syncThemePreference,
    syncWorkbench,
    syncUpdateView,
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

  useDaemonUpdateSync({
    loading,
    daemonConnected: daemon.connected,
    updateView,
    applyingUpdateRestart,
    refs: updateSyncRefs,
    syncUpdateView,
  });

  const actionsValue = useMemo<DaemonActionsContextValue>(
    () => ({
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
      setUpdateView,
      setApplyingUpdateRestart,
      subscribeResync,
      subscribeHotkeysPaused,
      subscribeUpdate,
    }),
    [
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setUpdateView,
      setApplyingUpdateRestart,
      subscribeResync,
      subscribeHotkeysPaused,
      subscribeUpdate,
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
      updateView,
      applyingUpdateRestart,
      startingDaemon,
      stoppingDaemon,
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
      setUpdateView,
      setApplyingUpdateRestart,
      subscribeResync,
      subscribeHotkeysPaused,
      subscribeUpdate,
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
      updateView,
      applyingUpdateRestart,
      startingDaemon,
      stoppingDaemon,
      refresh,
      reconnect,
      startDaemon,
      stopDaemon,
      reloadBootstrap,
      setWorkbench,
      setUpdateView,
      setApplyingUpdateRestart,
      subscribeResync,
      subscribeHotkeysPaused,
      subscribeUpdate,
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
