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
import { ApiError, api } from '../lib/api';
import { subscribeDesktopEvents } from '../lib/events';
import type {
  AppView,
  BootstrapResponse,
  DaemonStatus,
  HotkeyStatus,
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

function isWorkbenchResponse(payload: WorkbenchResponse | AppView): payload is WorkbenchResponse {
  return typeof payload === 'object' && payload !== null && 'view' in payload;
}

export interface DaemonContextValue {
  loading: boolean;
  error: ApiError | null;
  platform: string;
  bootstrap: BootstrapResponse | null;
  workbench: WorkbenchResponse | null;
  daemon: DaemonStatus;
  hotkeys: HotkeyStatus[];
  refresh: () => Promise<void>;
  reconnect: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startDaemon: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startingDaemon: boolean;
  stopDaemon: (opts?: { silent?: boolean }) => Promise<boolean>;
  stoppingDaemon: boolean;
  reloadBootstrap: () => Promise<void>;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  setHotkeys: React.Dispatch<React.SetStateAction<HotkeyStatus[]>>;
}

const DaemonContext = createContext<DaemonContextValue | null>(null);

export interface DaemonProviderProps {
  children: React.ReactNode;
}

export function DaemonProvider({ children }: DaemonProviderProps) {
  const { toast } = useToastActions();
  const { syncThemePreference, syncSystemDark } = useThemeSync();
  const { applyCatalog, syncFallbackPreference, getCatalog, registerBootstrapListener } =
    useI18nSync();

  const [loading, setLoading] = useState(true);
  const [startingDaemon, setStartingDaemon] = useState(false);
  const [stoppingDaemon, setStoppingDaemon] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);
  const [bootstrapData, setBootstrapData] = useState<BootstrapResponse | null>(null);
  const [workbench, setWorkbench] = useState<WorkbenchResponse | null>(null);
  const [hotkeys, setHotkeys] = useState<HotkeyStatus[]>([]);

  const workbenchRef = useRef<WorkbenchResponse | null>(workbench);
  workbenchRef.current = workbench;
  // 互斥锁：确保 startDaemon 与 stopDaemon 不可重入，避免快速连点导致状态错乱
  const daemonTransitionRef = useRef<'start' | 'stop' | null>(null);

  useEffect(() => {
    registerBootstrapListener((refreshed) => {
      setBootstrapData(refreshed);
    });
    return () => registerBootstrapListener(null);
  }, [registerBootstrapListener]);

  const reloadBootstrap = useCallback(async () => {
    try {
      const data = await api.bootstrap();
      setBootstrapData(data);
      setWorkbench(data.workbench);
      setHotkeys(data.hotkeys || []);
      syncFallbackPreference(data.language?.preference);
      applyCatalog(data.i18n);
      syncThemePreference(data.theme);
      setError(null);
    } catch (err) {
      const apiErr =
        err instanceof ApiError ? err : new ApiError(0, { code: 'transport', error: String(err) });
      setError(apiErr);
    } finally {
      setLoading(false);
    }
  }, [applyCatalog, syncFallbackPreference, syncThemePreference]);

  // 首次挂载拉取 bootstrap，并建立事件订阅
  useEffect(() => {
    void reloadBootstrap();

    const unsubscribe = subscribeDesktopEvents({
      onState: (payload) => {
        if (isWorkbenchResponse(payload)) {
          setWorkbench(payload);
        } else {
          // 宿主原生回调可能仅发送 app.View，合并至现有 WorkbenchResponse 或回拉完整快照
          setWorkbench((prev) => (prev ? { ...prev, view: payload } : prev));
          void api
            .getWorkbench()
            .then((full) => setWorkbench(full))
            .catch(() => {});
        }
      },
      onLanguage: (nextCatalog) => {
        applyCatalog(nextCatalog);
      },
      onTheme: (payload) => {
        if (typeof payload.systemDark === 'boolean') {
          syncSystemDark(payload.systemDark);
        }
        const pref = payload.preference ?? payload.theme;
        if (pref) {
          syncThemePreference(pref);
        }
      },
      onHotkeys: (statuses) => {
        setHotkeys(statuses);
      },
      onFocusSync: () => {
        void api
          .getWorkbench()
          .then((full) => setWorkbench(full))
          .catch(() => {});
      },
    });

    return unsubscribe;
  }, [reloadBootstrap, applyCatalog, syncSystemDark, syncThemePreference]);

  const refresh = useCallback(async () => {
    try {
      const next = await api.refresh();
      setWorkbench(next);
      setError(null);
    } catch (err) {
      const apiErr =
        err instanceof ApiError ? err : new ApiError(0, { code: 'transport', error: String(err) });
      toast({ title: apiErr.message, tone: 'danger' });
      throw apiErr;
    }
  }, [toast]);

  const reconnect = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
      try {
        const next = await api.reconnect();
        if (next && typeof next === 'object' && 'view' in next && next.view) {
          setWorkbench(next);
        }
        setError(null);
        return next;
      } catch (err) {
        const apiErr =
          err instanceof ApiError
            ? err
            : new ApiError(0, { code: 'transport', error: String(err) });
        if (!opts?.silent) {
          toast({ title: apiErr.message, tone: 'danger' });
        }
        throw apiErr;
      }
    },
    [toast],
  );

  const startDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
      if (daemonTransitionRef.current !== null) {
        return workbenchRef.current as WorkbenchResponse;
      }
      daemonTransitionRef.current = 'start';
      setStartingDaemon(true);
      try {
        const next = await api.startDaemon();
        if (next && typeof next === 'object' && 'view' in next && next.view) {
          setWorkbench(next);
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
        if (!opts?.silent) {
          const msg = getCatalog().messages['workbench.daemon_started'] || '后台服务已启动';
          toast({ title: msg, tone: 'success', duration: 2600 });
        }
        return next;
      } catch (err) {
        const apiErr =
          err instanceof ApiError
            ? err
            : new ApiError(0, { code: 'transport', error: String(err) });
        if (!opts?.silent) {
          toast({ title: apiErr.message, tone: 'danger' });
        }
        throw apiErr;
      } finally {
        daemonTransitionRef.current = null;
        setStartingDaemon(false);
      }
    },
    [getCatalog, toast],
  );

  const stopDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<boolean> => {
      if (daemonTransitionRef.current !== null) {
        return false;
      }
      daemonTransitionRef.current = 'stop';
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
              resp?.message || getCatalog().messages['error.internal'] || '未能停止后台服务';
            toast({ title: msg, tone: 'warning' });
          }
          return false;
        }

        const offlineMessage =
          resp?.daemon?.message ||
          resp?.message ||
          returnedWorkbench?.view?.connectionMessage ||
          getCatalog().messages['nav.daemon_disconnected'] ||
          '后台离线';

        const nextDaemon: DaemonStatus = resp?.daemon ?? {
          connected: false,
          connecting: false,
          busy: false,
          message: offlineMessage,
          diagnostic: returnedWorkbench?.view?.connectionDiagnostic,
        };

        if (returnedWorkbench) {
          setWorkbench({
            ...returnedWorkbench,
            view: {
              ...returnedWorkbench.view,
              connected: false,
              connecting: false,
              busy: false,
            },
          });
        } else {
          setWorkbench((prev) =>
            prev
              ? {
                  ...prev,
                  view: {
                    ...prev.view,
                    connected: false,
                    connecting: false,
                    busy: false,
                    connectionMessage: nextDaemon.message,
                    connectionDiagnostic: nextDaemon.diagnostic,
                  },
                }
              : prev,
          );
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

        // 若后端未在 stop 响应中内联完整工作台快照，则后台刷新一次 bootstrap 以同步 start_commands 等离线信息；
        // 仅当刷新结果同样为离线态且未发起新启动时应用，避免竞态或静态测试桩将离线态覆盖回在线。
        if (!returnedWorkbench) {
          void api
            .bootstrap()
            .then((fresh) => {
              if (
                daemonTransitionRef.current === null &&
                !fresh.daemon?.connected &&
                !fresh.workbench?.view?.connected
              ) {
                setBootstrapData(fresh);
                setWorkbench(fresh.workbench);
                setHotkeys(fresh.hotkeys || []);
              }
            })
            .catch(() => {});
        }

        if (!opts?.silent) {
          const msg = resp?.already_stopped
            ? getCatalog().messages['workbench.daemon_already_stopped'] || '后台服务未在运行'
            : getCatalog().messages['workbench.daemon_stopped'] || '后台服务已停止';
          toast({ title: msg, tone: resp?.already_stopped ? 'info' : 'success', duration: 2600 });
        }
        return true;
      } catch (err) {
        const apiErr =
          err instanceof ApiError
            ? err
            : new ApiError(0, { code: 'transport', error: String(err) });
        if (!opts?.silent) {
          toast({ title: apiErr.message, tone: 'danger' });
        }
        return false;
      } finally {
        daemonTransitionRef.current = null;
        setStoppingDaemon(false);
      }
    },
    [getCatalog, toast],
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

  const value = useMemo<DaemonContextValue>(
    () => ({
      loading,
      error,
      platform: bootstrapData?.platform || 'unknown',
      bootstrap: bootstrapData,
      workbench,
      daemon,
      hotkeys,
      refresh,
      reconnect,
      startDaemon,
      startingDaemon,
      stopDaemon,
      stoppingDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
    }),
    [
      loading,
      error,
      bootstrapData,
      workbench,
      daemon,
      hotkeys,
      refresh,
      reconnect,
      startDaemon,
      startingDaemon,
      stopDaemon,
      stoppingDaemon,
      reloadBootstrap,
    ],
  );

  return <DaemonContext.Provider value={value}>{children}</DaemonContext.Provider>;
}

export function useDaemon(): DaemonContextValue {
  const ctx = useContext(DaemonContext);
  if (!ctx) {
    throw new Error('useDaemon must be used within DaemonProvider');
  }
  return ctx;
}
