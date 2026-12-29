import type React from 'react';
import { useCallback, useState } from 'react';
import { type ApiError, api, toApiError } from '../lib/api';
import type {
  BootstrapResponse,
  ErrorCode,
  HotkeyStatus,
  I18nCatalog,
  WorkbenchResponse,
} from '../types/api';
import {
  applyDaemonStatusToBootstrap,
  applyOfflineDaemonToWorkbench,
  extractDaemonFromWorkbench,
  extractStopDaemonOutcome,
  FALLBACK_MESSAGES,
  forceOfflineWorkbench,
  isWorkbenchResponse,
} from './daemonLifecycleHelpers';
import type { ToastInput } from './ToastContext';

export interface DaemonLifecycleRefs {
  workbenchRef: React.MutableRefObject<WorkbenchResponse | null>;
  daemonTransitionRef: React.MutableRefObject<'start' | 'stop' | null>;
  workbenchEpochRef: React.MutableRefObject<number>;
  syncAbortRef: React.MutableRefObject<AbortController | null>;
}

export interface UseDaemonLifecycleParams {
  refs: DaemonLifecycleRefs;
  applyWorkbenchSnapshot: (next: WorkbenchResponse | null, opts?: { force?: boolean }) => boolean;
  setWorkbenchState: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  setBootstrapData: React.Dispatch<React.SetStateAction<BootstrapResponse | null>>;
  setHotkeys: React.Dispatch<React.SetStateAction<HotkeyStatus[]>>;
  setError: React.Dispatch<React.SetStateAction<ApiError | null>>;
  notifyErrorWithRetry: (err: unknown, retry: () => void, fallbackCode?: ErrorCode) => ApiError;
  getCatalog: () => I18nCatalog;
  toast: (options: ToastInput) => string;
}

export function useDaemonLifecycle({
  refs,
  applyWorkbenchSnapshot,
  setWorkbenchState,
  setBootstrapData,
  setHotkeys,
  setError,
  notifyErrorWithRetry,
  getCatalog,
  toast,
}: UseDaemonLifecycleParams) {
  const [startingDaemon, setStartingDaemon] = useState(false);
  const [stoppingDaemon, setStoppingDaemon] = useState(false);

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
  }, [applyWorkbenchSnapshot, setError, notifyErrorWithRetry]);

  const reconnect = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
      try {
        const next = await api.reconnect();
        if (isWorkbenchResponse(next)) {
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
    [applyWorkbenchSnapshot, setError, notifyErrorWithRetry],
  );

  const startDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse | null> => {
      if (refs.daemonTransitionRef.current !== null) {
        return null;
      }
      refs.daemonTransitionRef.current = 'start';
      refs.workbenchEpochRef.current += 1;
      refs.syncAbortRef.current?.abort();
      refs.syncAbortRef.current = null;
      setStartingDaemon(true);
      try {
        const next = await api.startDaemon();
        const hasValidView = isWorkbenchResponse(next);
        if (hasValidView) {
          refs.workbenchEpochRef.current += 1;
          applyWorkbenchSnapshot(next, { force: true });
          const nextDaemon = extractDaemonFromWorkbench(next);
          setBootstrapData((prev) => applyDaemonStatusToBootstrap(prev, nextDaemon));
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
        refs.daemonTransitionRef.current = null;
        setStartingDaemon(false);
      }
    },
    [
      refs,
      applyWorkbenchSnapshot,
      setBootstrapData,
      setError,
      getCatalog,
      notifyErrorWithRetry,
      toast,
    ],
  );

  const refreshOfflineBootstrap = useCallback(
    (stoppedEpoch: number) => {
      // 若后端未在 stop 响应中内联完整工作台快照，后台刷新一次 bootstrap 同步 start_commands 等离线信息；
      // 仅在世代号未变化且返回同样为离线态时应用，防止竞态覆盖在线态。
      void api
        .bootstrap({ force: true })
        .then((fresh) => {
          if (
            stoppedEpoch === refs.workbenchEpochRef.current &&
            refs.daemonTransitionRef.current === null &&
            !fresh.daemon?.connected &&
            !fresh.workbench?.view?.connected
          ) {
            setBootstrapData(fresh);
            applyWorkbenchSnapshot(fresh.workbench, { force: true });
            setHotkeys(fresh.hotkeys || []);
          }
        })
        .catch(() => {});
    },
    [refs, setBootstrapData, applyWorkbenchSnapshot, setHotkeys],
  );

  const stopDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<boolean> => {
      if (refs.daemonTransitionRef.current !== null) {
        return false;
      }
      refs.daemonTransitionRef.current = 'stop';
      refs.workbenchEpochRef.current += 1;
      refs.syncAbortRef.current?.abort();
      refs.syncAbortRef.current = null;
      setStoppingDaemon(true);
      try {
        const resp = await api.stopDaemon();
        const outcome = extractStopDaemonOutcome(resp, getCatalog().messages);
        if (!outcome.stopped) {
          if (!opts?.silent) {
            toast({ title: outcome.warningMessage, tone: 'warning' });
          }
          return false;
        }

        // 停止成功落地时再次推进世代号，彻底作废早先发出的慢 focus/补拉响应。
        const stoppedEpoch = ++refs.workbenchEpochRef.current;

        if (outcome.returnedWorkbench) {
          applyWorkbenchSnapshot(forceOfflineWorkbench(outcome.returnedWorkbench), { force: true });
        } else {
          setWorkbenchState((prev) => {
            const next = applyOfflineDaemonToWorkbench(prev, outcome.nextDaemon);
            refs.workbenchRef.current = next;
            return next;
          });
        }

        setBootstrapData((prev) => applyDaemonStatusToBootstrap(prev, outcome.nextDaemon));
        setError(null);

        if (!outcome.returnedWorkbench) {
          refreshOfflineBootstrap(stoppedEpoch);
        }

        if (!opts?.silent) {
          toast({ title: outcome.toastMessage, tone: outcome.toastTone, duration: 2600 });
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
        refs.daemonTransitionRef.current = null;
        setStoppingDaemon(false);
      }
    },
    [
      refs,
      getCatalog,
      toast,
      applyWorkbenchSnapshot,
      setWorkbenchState,
      setBootstrapData,
      setError,
      refreshOfflineBootstrap,
      notifyErrorWithRetry,
    ],
  );

  return {
    startingDaemon,
    stoppingDaemon,
    refresh,
    reconnect,
    startDaemon,
    stopDaemon,
  };
}
