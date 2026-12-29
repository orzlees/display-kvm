import { useCallback, useEffect, useRef, useState } from 'react';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { api } from '../../lib/api';
import type { TargetID, TargetPreviewView, TargetsStateResponse } from '../../types/api';
import { extractErrorPresentation } from '../core/format';

export const PREVIEW_POLL_MS = 500;
export const MAX_CONSECUTIVE_PREVIEW_POLL_FAILURES = 3;

type TranslateFn = (
  key: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
) => string;

type ToastFn = (input: {
  title: string;
  tone?: 'info' | 'success' | 'warning' | 'danger';
  duration?: number;
  copyText?: string;
  copyLabel?: string;
  copiedLabel?: string;
  copyFailedLabel?: string;
}) => void;

export interface UseTargetPreviewSessionOptions {
  daemonConnected: boolean;
  preview: TargetPreviewView | undefined;
  mountedRef: React.MutableRefObject<boolean>;
  onPreviewUpdate: (preview: TargetPreviewView) => void;
  onPreviewStartResponse: (next: TargetsStateResponse) => void;
  t: TranslateFn;
  toast: ToastFn;
}

/**
 * 5 秒安全预览会话管理 Hook：
 * - 单飞递归 setTimeout 轮询（绝不并发堆叠）
 * - 自动轮询与手动查询共享单调递增序号 previewSeqRef 防慢响应回跳
 * - 受 daemonConnected 门禁控制；连续失败达阈值自动止损停表
 * - 手动查询、新开预览及 daemonConnected 恢复 true 时重置失败计数与止损态
 */
export function useTargetPreviewSession({
  daemonConnected,
  preview,
  mountedRef,
  onPreviewUpdate,
  onPreviewStartResponse,
  t,
  toast,
}: UseTargetPreviewSessionOptions) {
  const [startingPreviewId, setStartingPreviewId] = useState<TargetID | null>(null);
  const [queryingPreview, setQueryingPreview] = useState(false);
  const [pollHalted, setPollHalted] = useState(false);
  const [pollError, setPollError] = useState('');
  const [pollErrorCopyText, setPollErrorCopyText] = useState('');

  const previewSeqRef = useRef(0);
  const manualQuerySeqRef = useRef(0);
  const consecutiveFailuresRef = useRef(0);
  const pollTimerRef = useRef<number | null>(null);
  const pollAbortRef = useRef<AbortController | null>(null);
  const pollInFlightRef = useRef(false);
  const manualInFlightRef = useRef(false);
  const startingRef = useRef(false);
  const pollEpochRef = useRef(0);

  const daemonConnectedRef = useRef(daemonConnected);
  daemonConnectedRef.current = daemonConnected;
  const pollHaltedRef = useRef(pollHalted);
  pollHaltedRef.current = pollHalted;
  const onPreviewUpdateRef = useRef(onPreviewUpdate);
  onPreviewUpdateRef.current = onPreviewUpdate;
  const onPreviewStartResponseRef = useRef(onPreviewStartResponse);
  onPreviewStartResponseRef.current = onPreviewStartResponse;
  const tRef = useRef(t);
  tRef.current = t;
  const toastRef = useRef(toast);
  toastRef.current = toast;

  const previewActive = Boolean(preview?.active || preview?.pending);
  const previewActiveRef = useRef(previewActive);
  previewActiveRef.current = previewActive;
  const previewSessionId = preview?.session_id;
  const previewSessionIdRef = useRef(previewSessionId);
  previewSessionIdRef.current = previewSessionId;

  const clearScheduledPoll = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  const abortActivePoll = useCallback(() => {
    if (pollAbortRef.current) {
      pollAbortRef.current.abort();
      pollAbortRef.current = null;
    }
  }, []);

  const resetPollBackoff = useCallback(() => {
    consecutiveFailuresRef.current = 0;
    pollHaltedRef.current = false;
    setPollHalted(false);
    setPollError('');
    setPollErrorCopyText('');
  }, []);

  // 守护进程断连后重新恢复在线时，复位失败计数与停表状态以便继续跟踪活跃预览
  useDaemonReconnect(daemonConnected, {
    onReconnect: resetPollBackoff,
  });

  const armPoll = useCallback(() => {
    if (!mountedRef.current || !daemonConnectedRef.current || pollHaltedRef.current) {
      return;
    }
    const epoch = ++pollEpochRef.current;

    const scheduleNext = () => {
      if (
        epoch !== pollEpochRef.current ||
        !mountedRef.current ||
        !daemonConnectedRef.current ||
        pollHaltedRef.current
      ) {
        return;
      }
      clearScheduledPoll();
      pollTimerRef.current = window.setTimeout(() => {
        pollTimerRef.current = null;
        void runPoll();
      }, PREVIEW_POLL_MS);
    };

    const runPoll = async () => {
      if (
        epoch !== pollEpochRef.current ||
        !mountedRef.current ||
        !daemonConnectedRef.current ||
        pollHaltedRef.current
      ) {
        return;
      }
      // 单飞保护：若上一次轮询或手动查询仍在途，跳过本次发包并重排下一次检测
      if (pollInFlightRef.current || manualInFlightRef.current) {
        scheduleNext();
        return;
      }

      const controller = new AbortController();
      pollAbortRef.current = controller;
      pollInFlightRef.current = true;
      const seq = ++previewSeqRef.current;

      try {
        const pv = await api.getTargetPreviewStatus(previewSessionIdRef.current, controller.signal);
        if (epoch !== pollEpochRef.current || controller.signal.aborted || !mountedRef.current) {
          return;
        }
        if (seq !== previewSeqRef.current) return;
        consecutiveFailuresRef.current = 0;
        setPollError('');
        setPollErrorCopyText('');
        onPreviewUpdateRef.current(pv);
        if (pv.active || pv.pending) {
          scheduleNext();
        }
      } catch (err) {
        if (epoch !== pollEpochRef.current || controller.signal.aborted || !mountedRef.current) {
          return;
        }
        if (seq !== previewSeqRef.current) return;
        consecutiveFailuresRef.current += 1;
        const pres = extractErrorPresentation(err, undefined, 'targets.preview.poll');
        if (consecutiveFailuresRef.current >= MAX_CONSECUTIVE_PREVIEW_POLL_FAILURES) {
          pollHaltedRef.current = true;
          setPollHalted(true);
          setPollError(pres.message);
          setPollErrorCopyText(pres.copyText);
          toastRef.current({
            title: tRef.current(
              'targets.preview_poll_halted',
              'Preview status polling paused after repeated failures',
            ),
            tone: 'warning',
            copyText: pres.copyText,
            copyLabel: tRef.current('common.copy_details', 'Copy details'),
            copiedLabel: tRef.current('common.copied', 'Copied'),
            copyFailedLabel: tRef.current('common.copy_failed', 'Copy failed'),
          });
          return;
        }
        scheduleNext();
      } finally {
        if (pollAbortRef.current === controller) {
          pollAbortRef.current = null;
        }
        pollInFlightRef.current = false;
      }
    };

    scheduleNext();
  }, [mountedRef, clearScheduledPoll]);

  useEffect(() => {
    if (!daemonConnected || !previewActive || pollHalted) {
      pollEpochRef.current += 1;
      clearScheduledPoll();
      abortActivePoll();
      return;
    }

    // 预览会话 ID 变化或从停止态恢复时，通过统一 armPoll 武装单飞递归轮询
    previewSessionIdRef.current = previewSessionId;
    armPoll();

    return () => {
      pollEpochRef.current += 1;
      clearScheduledPoll();
      abortActivePoll();
    };
  }, [
    daemonConnected,
    previewActive,
    previewSessionId,
    pollHalted,
    armPoll,
    clearScheduledPoll,
    abortActivePoll,
  ]);

  const handleStartPreview = useCallback(
    async (targetId: TargetID) => {
      if (startingRef.current) return;
      startingRef.current = true;
      resetPollBackoff();
      clearScheduledPoll();
      abortActivePoll();
      const seq = ++previewSeqRef.current;
      setStartingPreviewId(targetId);
      try {
        const next = await api.startTargetPreview(targetId);
        if (!mountedRef.current || seq !== previewSeqRef.current) return;
        onPreviewStartResponseRef.current(next);
      } catch (err) {
        if (!mountedRef.current) return;
        const pres = extractErrorPresentation(err, undefined, 'targets.preview.start');
        toastRef.current({
          title: pres.message,
          tone: 'danger',
          copyText: pres.copyText,
          copyLabel: tRef.current('common.copy_details', 'Copy details'),
          copiedLabel: tRef.current('common.copied', 'Copied'),
          copyFailedLabel: tRef.current('common.copy_failed', 'Copy failed'),
        });
      } finally {
        startingRef.current = false;
        if (mountedRef.current) setStartingPreviewId(null);
      }
    },
    [resetPollBackoff, clearScheduledPoll, abortActivePoll, mountedRef],
  );

  const handleQueryPreview = useCallback(async () => {
    clearScheduledPoll();
    abortActivePoll();
    const seq = ++previewSeqRef.current;
    const manualSeq = ++manualQuerySeqRef.current;
    const wasHalted = pollHaltedRef.current;
    manualInFlightRef.current = true;
    setQueryingPreview(true);
    try {
      const pv = await api.getTargetPreviewStatus(previewSessionIdRef.current);
      if (!mountedRef.current || seq !== previewSeqRef.current) return;
      resetPollBackoff();
      onPreviewUpdateRef.current(pv);
      // 仅在手动查询成功且预览仍处于活跃/待定态时重武装递归轮询
      if (pv.active || pv.pending) {
        armPoll();
      }
    } catch (err) {
      if (!mountedRef.current || seq !== previewSeqRef.current) return;
      const pres = extractErrorPresentation(err, undefined, 'targets.preview.query');
      toastRef.current({
        title: pres.message,
        tone: 'danger',
        copyText: pres.copyText,
        copyLabel: tRef.current('common.copy_details', 'Copy details'),
        copiedLabel: tRef.current('common.copied', 'Copied'),
        copyFailedLabel: tRef.current('common.copy_failed', 'Copy failed'),
      });
      if (wasHalted) {
        // 止损态手动重试仍失败时保持 pollHalted = true，避免后台重新连发失败轮询
        setPollError(pres.message);
        setPollErrorCopyText(pres.copyText);
      } else {
        consecutiveFailuresRef.current += 1;
        if (consecutiveFailuresRef.current >= MAX_CONSECUTIVE_PREVIEW_POLL_FAILURES) {
          pollHaltedRef.current = true;
          setPollHalted(true);
          setPollError(pres.message);
          setPollErrorCopyText(pres.copyText);
        } else if (previewActiveRef.current) {
          armPoll();
        }
      }
    } finally {
      if (manualSeq === manualQuerySeqRef.current) {
        manualInFlightRef.current = false;
        if (mountedRef.current) setQueryingPreview(false);
      }
    }
  }, [resetPollBackoff, clearScheduledPoll, abortActivePoll, armPoll, mountedRef]);

  return {
    startingPreviewId,
    queryingPreview,
    pollHalted,
    pollError,
    pollErrorCopyText,
    handleStartPreview,
    handleQueryPreview,
  };
}
