import type React from 'react';
import { useCallback, useEffect } from 'react';
import type { HotkeysPausedListener } from '../../context/DaemonContext';
import type { TranslateFn } from '../../context/I18nContext';
import type { ToastInput } from '../../context/ToastContext';
import { api } from '../../lib/api';
import type { HotkeyStatus, HotkeysResponse } from '../../types/api';
import { extractErrorPresentation } from '../core/format';
import { RECORDING_FALLBACK_TIMEOUT_MS } from './hotkeysHelpers';

export interface HotkeysPauseRefs {
  mountedRef: React.MutableRefObject<boolean>;
  daemonConnectedRef: React.MutableRefObject<boolean>;
  recordingIdRef: React.MutableRefObject<string | null>;
  desiredPausedRef: React.MutableRefObject<boolean>;
  pausedRef: React.MutableRefObject<boolean>;
  needsPauseRenewRef: React.MutableRefObject<boolean>;
  drainingRef: React.MutableRefObject<boolean>;
  convergeQueuedRef: React.MutableRefObject<boolean>;
  recordingTimeoutRef: React.MutableRefObject<number | null>;
  lastAppliedStatusesRef: React.MutableRefObject<HotkeyStatus[] | null>;
  toastRef: React.MutableRefObject<(options: ToastInput) => string>;
  tRef: React.MutableRefObject<TranslateFn>;
  setHotkeysRef: React.MutableRefObject<React.Dispatch<React.SetStateAction<HotkeyStatus[]>>>;
}

export interface UseHotkeysPauseConvergeParams {
  refs: HotkeysPauseRefs;
  subscribeHotkeysPaused: (listener: HotkeysPausedListener) => () => void;
  setRecordingId: React.Dispatch<React.SetStateAction<string | null>>;
  setRecordHint: React.Dispatch<React.SetStateAction<string>>;
  setData: React.Dispatch<React.SetStateAction<HotkeysResponse | null>>;
}

export function useHotkeysPauseConverge({
  refs,
  subscribeHotkeysPaused,
  setRecordingId,
  setRecordHint,
  setData,
}: UseHotkeysPauseConvergeParams) {
  const clearRecordingTimer = useCallback(() => {
    if (refs.recordingTimeoutRef.current !== null) {
      window.clearTimeout(refs.recordingTimeoutRef.current);
      refs.recordingTimeoutRef.current = null;
    }
  }, [refs]);

  const onConvergeError = useCallback(
    (err: unknown, want: boolean) => {
      if (!refs.mountedRef.current) return;
      const { tRef, toastRef } = refs;
      const pres = extractErrorPresentation(
        err,
        want
          ? tRef.current('hotkeys.error.pause_failed', 'Failed to pause global hotkeys')
          : tRef.current('hotkeys.error.resume_failed', 'Failed to resume global hotkeys'),
        want ? 'hotkeys.pause' : 'hotkeys.resume',
      );
      toastRef.current({
        title: pres.message,
        tone: 'warning',
        copyText: pres.copyText,
      });
    },
    [refs],
  );

  const runPauseStep = useCallback(
    async (want: boolean) => {
      if (want) {
        // 进入 pauseHotkeys 前无条件清零续期标记，防止 resume 在途期间切卡录制导致落地后连发 2 次 pause。
        refs.needsPauseRenewRef.current = false;
        const resp = await api.pauseHotkeys();
        refs.pausedRef.current = true;
        if (resp?.statuses) {
          refs.lastAppliedStatusesRef.current = resp.statuses;
        }
        return;
      }

      refs.needsPauseRenewRef.current = false;
      const resp = await api.resumeHotkeys();
      refs.pausedRef.current = false;
      if (resp?.statuses) {
        const nextStatuses = resp.statuses;
        refs.lastAppliedStatusesRef.current = nextStatuses;
        refs.setHotkeysRef.current(nextStatuses);
        if (refs.mountedRef.current) {
          setData((prev) => (prev ? { ...prev, statuses: nextStatuses, paused: false } : prev));
        }
      }
    },
    [refs, setData],
  );

  const drainPauseQueue = useCallback(async () => {
    try {
      while (
        refs.pausedRef.current !== refs.desiredPausedRef.current ||
        refs.needsPauseRenewRef.current
      ) {
        if (!refs.daemonConnectedRef.current) {
          // 守护进程离线时直接本地复位并退出循环，避免发出必败的离线 resume 请求
          refs.pausedRef.current = false;
          refs.desiredPausedRef.current = false;
          refs.needsPauseRenewRef.current = false;
          clearRecordingTimer();
          if (refs.mountedRef.current) {
            refs.recordingIdRef.current = null;
            setRecordingId(null);
            setRecordHint('');
          }
          break;
        }

        const want = refs.desiredPausedRef.current;
        try {
          await runPauseStep(want);
        } catch (err) {
          if (want) {
            refs.desiredPausedRef.current = false;
            refs.needsPauseRenewRef.current = false;
            clearRecordingTimer();
            if (refs.mountedRef.current) {
              refs.recordingIdRef.current = null;
              setRecordingId(null);
              setRecordHint('');
            }
          } else if (!refs.daemonConnectedRef.current) {
            refs.pausedRef.current = false;
          }
          onConvergeError(err, want);
          // 单轮失败即跳出，防止零延迟请求风暴
          break;
        }
      }
    } finally {
      refs.drainingRef.current = false;
    }
  }, [refs, clearRecordingTimer, setRecordingId, setRecordHint, runPauseStep, onConvergeError]);

  const schedulePauseConverge = useCallback(() => {
    if (refs.convergeQueuedRef.current || refs.drainingRef.current) return;
    refs.convergeQueuedRef.current = true;
    // 同帧 A 卡 onBlur + B 卡 onClick 经微任务合并，避免无意义的 resume/pause 往返
    queueMicrotask(() => {
      refs.convergeQueuedRef.current = false;
      if (refs.drainingRef.current) return;
      if (
        refs.pausedRef.current === refs.desiredPausedRef.current &&
        !refs.needsPauseRenewRef.current
      ) {
        return;
      }
      refs.drainingRef.current = true;
      void drainPauseQueue();
    });
  }, [refs, drainPauseQueue]);

  // 订阅宿主热键暂挂 TTL 自动恢复广播，立即收敛本地录制态与 pause 状态机
  useEffect(() => {
    return subscribeHotkeysPaused((payload) => {
      if (payload.paused) return;
      clearRecordingTimer();
      refs.pausedRef.current = false;
      refs.desiredPausedRef.current = false;
      refs.needsPauseRenewRef.current = false;
      refs.recordingIdRef.current = null;
      if (refs.mountedRef.current) {
        setRecordingId(null);
        setRecordHint('');
        setData((prev) => (prev ? { ...prev, paused: false } : prev));
      }
    });
  }, [subscribeHotkeysPaused, clearRecordingTimer, refs, setRecordingId, setRecordHint, setData]);

  const exitRecording = useCallback(() => {
    clearRecordingTimer();
    refs.recordingIdRef.current = null;
    setRecordingId(null);
    setRecordHint('');
    refs.desiredPausedRef.current = false;
    refs.needsPauseRenewRef.current = false;
    schedulePauseConverge();
  }, [clearRecordingTimer, refs, setRecordingId, setRecordHint, schedulePauseConverge]);

  const enterRecording = useCallback(
    (id: string) => {
      setRecordHint('');
      refs.recordingIdRef.current = id;
      setRecordingId(id);
      refs.desiredPausedRef.current = true;
      if (refs.pausedRef.current) {
        // 含同帧 A.onBlur -> B.onClick 微任务合并场景：保持零 resume 往返，但主动向后端续期 120s Pause TTL
        refs.needsPauseRenewRef.current = true;
      }
      clearRecordingTimer();
      refs.recordingTimeoutRef.current = window.setTimeout(() => {
        refs.recordingTimeoutRef.current = null;
        if (refs.recordingIdRef.current !== null) {
          exitRecording();
        }
      }, RECORDING_FALLBACK_TIMEOUT_MS);
      schedulePauseConverge();
    },
    [
      refs,
      setRecordHint,
      setRecordingId,
      clearRecordingTimer,
      exitRecording,
      schedulePauseConverge,
    ],
  );

  return {
    clearRecordingTimer,
    schedulePauseConverge,
    enterRecording,
    exitRecording,
  };
}
