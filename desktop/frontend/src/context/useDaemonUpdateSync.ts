import { type MutableRefObject, useEffect, useRef } from 'react';
import { useDaemonReconnect } from '../hooks/useDaemonReconnect';
import type { UpdateViewResponse } from '../types/api';
import { isUpdateActiveStatus } from '../types/update';

export const DAEMON_UPDATE_ACTIVE_POLL_MS = 1500;
export const DAEMON_UPDATE_FOCUS_THROTTLE_MS = 5000;

export interface DaemonUpdateSyncRefs {
  applyingUpdateRestartRef: MutableRefObject<boolean>;
  updateAbortRef: MutableRefObject<AbortController | null>;
}

export interface SyncUpdateViewCallbacks {
  onStart?: (controller: AbortController | null) => void;
  onSettled?: (controller: AbortController | null) => void;
}

export interface UseDaemonUpdateSyncOptions {
  loading: boolean;
  daemonConnected: boolean;
  updateView: UpdateViewResponse | null;
  applyingUpdateRestart: boolean;
  refs: DaemonUpdateSyncRefs;
  syncUpdateView: (callbacks?: SyncUpdateViewCallbacks) => boolean;
}

function useActiveUpdatePolling(
  activeStatus: boolean,
  applyingUpdateRestart: boolean,
  refs: DaemonUpdateSyncRefs,
  syncUpdateView: (callbacks?: SyncUpdateViewCallbacks) => boolean,
): void {
  useEffect(() => {
    if (!activeStatus || applyingUpdateRestart || typeof window === 'undefined') return;
    let inFlight = false;
    let disposed = false;
    let pollController: AbortController | null = null;

    const timer = window.setInterval(() => {
      if (inFlight || disposed || refs.applyingUpdateRestartRef.current) return;
      inFlight = true;
      const started = syncUpdateView({
        onStart: (controller) => {
          pollController = controller;
        },
        onSettled: (controller) => {
          if (pollController === controller) {
            pollController = null;
          }
          inFlight = false;
        },
      });
      if (!started) {
        inFlight = false;
      }
    }, DAEMON_UPDATE_ACTIVE_POLL_MS);

    return () => {
      disposed = true;
      window.clearInterval(timer);
      if (pollController) {
        pollController.abort();
        if (refs.updateAbortRef.current === pollController) {
          refs.updateAbortRef.current = null;
        }
        pollController = null;
      }
    };
  }, [activeStatus, applyingUpdateRestart, refs, syncUpdateView]);
}

function useFocusUpdateSync(
  loading: boolean,
  refs: DaemonUpdateSyncRefs,
  syncUpdateView: (callbacks?: SyncUpdateViewCallbacks) => boolean,
): void {
  const lastFocusSyncAtRef = useRef(0);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const triggerFocusSync = () => {
      if (loading || refs.applyingUpdateRestartRef.current) return;
      const now = Date.now();
      if (now - lastFocusSyncAtRef.current < DAEMON_UPDATE_FOCUS_THROTTLE_MS) {
        return;
      }
      lastFocusSyncAtRef.current = now;
      syncUpdateView();
    };
    const onFocus = () => {
      triggerFocusSync();
    };
    const onVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        triggerFocusSync();
      }
    };
    window.addEventListener('focus', onFocus);
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibilityChange);
    }
    return () => {
      window.removeEventListener('focus', onFocus);
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibilityChange);
      }
    };
  }, [loading, refs, syncUpdateView]);
}

/**
 * 全局托管软件更新的后台同步机制，使侧边栏更新徽标与状态跨页面保持一致：
 * 1. 活跃态（checking/downloading/staging/applying）1500ms 受控轮询，脱离活跃态、进入重启态或卸载立即清理并中止在途请求；
 * 2. 守护进程连接由断开恢复在线时静默补拉权威更新视图；
 * 3. 窗口 focus / document visibilitychange（visible）节流补拉，共享 DaemonProvider 统一写屏障。
 */
export function useDaemonUpdateSync({
  loading,
  daemonConnected,
  updateView,
  applyingUpdateRestart,
  refs,
  syncUpdateView,
}: UseDaemonUpdateSyncOptions): void {
  const activeStatus = isUpdateActiveStatus(updateView?.state?.status);
  useActiveUpdatePolling(activeStatus, applyingUpdateRestart, refs, syncUpdateView);
  useDaemonReconnect(daemonConnected, {
    enabled: !loading && !applyingUpdateRestart,
    onReconnect: () => {
      syncUpdateView();
    },
  });
  useFocusUpdateSync(loading, refs, syncUpdateView);
}
