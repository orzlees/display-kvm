import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import type { ToastInput } from '../../context/ToastContext';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { api } from '../../lib/api';
import type { DisplayID, DisplaysStateResponse, WorkbenchResponse } from '../../types/api';
import { clearDisplayVcpCache } from '../core/DisplayVcpStrip';
import {
  buildErrorCopyText,
  extractErrorMessage,
  isGenerationConflict,
  isWorkbenchViewStale,
} from '../core/format';

export interface DisplaysSharedRefs {
  autoProbedRef: React.MutableRefObject<boolean>;
  mountedRef: React.MutableRefObject<boolean>;
  reqSeqRef: React.MutableRefObject<number>;
  mutationEpochRef: React.MutableRefObject<number>;
  offlineEpochRef: React.MutableRefObject<number>;
  prevWbVersionRef: React.MutableRefObject<string | null>;
  initialLoadDoneRef: React.MutableRefObject<boolean>;
  selectedDisplayIdRef: React.MutableRefObject<DisplayID | undefined>;
  isPageDirtyRef: React.MutableRefObject<boolean>;
}

export interface UseDisplaysSyncParams {
  refs: DisplaysSharedRefs;
  daemonConnected: boolean;
  appLoading: boolean;
  workbench: WorkbenchResponse | null;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  subscribeResync: (listener: () => void) => () => void;
  liveState: DisplaysStateResponse | null;
  setLiveState: React.Dispatch<React.SetStateAction<DisplaysStateResponse | null>>;
  setActiveConfigBase: React.Dispatch<React.SetStateAction<DisplaysStateResponse | null>>;
  setProbing: React.Dispatch<React.SetStateAction<boolean>>;
  syncSelection: (next: DisplaysStateResponse) => void;
  toast: (options: ToastInput) => string;
}

export function useDisplaysSync({
  refs,
  daemonConnected,
  appLoading,
  workbench,
  setWorkbench,
  subscribeResync,
  liveState,
  setLiveState,
  setActiveConfigBase,
  setProbing,
  syncSelection,
  toast,
}: UseDisplaysSyncParams) {
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [loadErrorCopyText, setLoadErrorCopyText] = useState<string>('');

  // 监听连接态切换：掉线递增 offlineEpochRef 拦截在途在线快照回写；重连时失效 VCP 缓存
  useDaemonReconnect(daemonConnected, {
    onDisconnect: () => {
      refs.offlineEpochRef.current += 1;
    },
    onReconnect: () => {
      clearDisplayVcpCache();
    },
  });

  /**
   * 写操作成功后免 mountedRef 刷新全局工作台，并同时执行：
   * ① offlineEpochRef 掉线世代丢弃（防掉线瞬间新 revision 在途快照把 UI 覆写回在线）
   * ② isWorkbenchViewStale 旧视图防倒灌 + 同代际离线态保护
   */
  const syncWorkbenchSilently = useCallback(() => {
    const capturedEpoch = refs.offlineEpochRef.current;
    void api
      .getWorkbench()
      .then((wb) => {
        if (refs.offlineEpochRef.current !== capturedEpoch) return;
        setWorkbench((prev) =>
          prev &&
          (isWorkbenchViewStale(wb.view, prev.view) ||
            (!prev.view.connected &&
              wb.view.connected &&
              !isWorkbenchViewStale(prev.view, wb.view)))
            ? prev
            : wb,
        );
      })
      .catch(() => {});
  }, [refs, setWorkbench]);

  const refreshDisplaysSilently = useCallback(
    async (signal?: AbortSignal) => {
      const capturedSeq = ++refs.reqSeqRef.current;
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !refs.mountedRef.current || capturedSeq !== refs.reqSeqRef.current) {
          return;
        }
        setLiveState(next);
        setLoadError('');
        setLoadErrorCopyText('');
        if (!refs.isPageDirtyRef.current) {
          setActiveConfigBase(next);
          syncSelection(next);
        }
      } catch {
        // 静默回拉失败保留当前视图，不打断用户编辑
      }
    },
    [refs, setLiveState, setActiveConfigBase, syncSelection],
  );

  const runInitialAutoProbe = useCallback(
    async (signal?: AbortSignal) => {
      refs.autoProbedRef.current = true;
      const capturedMutationEpoch = refs.mutationEpochRef.current;
      const probeSeq = ++refs.reqSeqRef.current;
      setProbing(true);
      try {
        const probed = await api.probeAllDisplays(false);
        if (
          !signal?.aborted &&
          refs.mountedRef.current &&
          capturedMutationEpoch === refs.mutationEpochRef.current &&
          probeSeq === refs.reqSeqRef.current
        ) {
          setLiveState(probed);
          if (!refs.isPageDirtyRef.current) {
            setActiveConfigBase(probed);
            syncSelection(probed);
          }
        }
      } catch {
        // 探测失败不阻塞页面主流程，状态仍保持可编辑
      } finally {
        if (refs.mountedRef.current) {
          setProbing(false);
        }
      }
    },
    [refs, setProbing, setLiveState, setActiveConfigBase, syncSelection],
  );

  const loadDisplaysAndAutoProbe = useCallback(
    async (signal?: AbortSignal) => {
      const capturedSeq = ++refs.reqSeqRef.current;
      setLoadError('');
      setLoadErrorCopyText('');
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !refs.mountedRef.current || capturedSeq !== refs.reqSeqRef.current) {
          return;
        }
        setLiveState(next);
        // 与 refreshDisplaysSilently / 自动探测分支一致：脏态重试（含断线重连后 stale 横幅重试，此时 initialLoadDoneRef 已被重置为 false）绝不覆写 activeConfigBase/选区，确保远端变更经 RemoteUpdateBanner 暴露
        if (!refs.isPageDirtyRef.current) {
          setActiveConfigBase(next);
          syncSelection(next);
        }
        setLoadError('');
        setLoadErrorCopyText('');
        setLoading(false);
        refs.initialLoadDoneRef.current = true;

        // 连接正常时打开页面自动触发一次非强制探测（受 mutationEpochRef 隔离，防覆盖后续用户操作）
        if (next.connected && !refs.autoProbedRef.current) {
          await runInitialAutoProbe(signal);
        }
      } catch (err) {
        if (!signal?.aborted && refs.mountedRef.current && capturedSeq === refs.reqSeqRef.current) {
          const msg = extractErrorMessage(err);
          const copyText = buildErrorCopyText(err, 'displays.load');
          setLoadError(msg);
          setLoadErrorCopyText(copyText);
          toast({ title: msg, tone: 'danger', copyText });
          setLoading(false);
        }
      }
    },
    [refs, setLiveState, setActiveConfigBase, syncSelection, runInitialAutoProbe, toast],
  );

  const retryLoad = useCallback(async () => {
    if (!liveState) {
      setLoading(true);
    }
    await loadDisplaysAndAutoProbe();
  }, [liveState, loadDisplaysAndAutoProbe]);

  // 等待应用 bootstrap 完成且后台在线后再拉取显示器状态，避免双次 GET /api/v1/displays 与自动探测竞态
  useEffect(() => {
    if (appLoading) return;
    if (!daemonConnected) {
      refs.autoProbedRef.current = false;
      refs.initialLoadDoneRef.current = false;
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadDisplaysAndAutoProbe(controller.signal);
    return () => controller.abort();
  }, [appLoading, daemonConnected, refs, loadDisplaysAndAutoProbe]);

  // 订阅 workbench generation/revision 变化执行静默回拉（不置骨架 loading=true）
  const wbVersionKey = workbench?.view
    ? `${workbench.view.generation}:${workbench.view.revision}`
    : null;
  useEffect(() => {
    if (wbVersionKey === null) return;
    if (refs.prevWbVersionRef.current === null) {
      refs.prevWbVersionRef.current = wbVersionKey;
      return;
    }
    if (refs.prevWbVersionRef.current === wbVersionKey) return;
    refs.prevWbVersionRef.current = wbVersionKey;
    if (!appLoading && daemonConnected && refs.initialLoadDoneRef.current) {
      void refreshDisplaysSilently();
    }
  }, [wbVersionKey, appLoading, daemonConnected, refs, refreshDisplaysSilently]);

  // 订阅 SSE resync 事件执行静默回拉
  useEffect(() => {
    if (!subscribeResync) return;
    return subscribeResync(() => {
      if (!appLoading && daemonConnected && refs.initialLoadDoneRef.current) {
        void refreshDisplaysSilently();
      }
    });
  }, [subscribeResync, appLoading, daemonConnected, refs, refreshDisplaysSilently]);

  const notifyActionError = useCallback(
    (err: unknown, context: string) => {
      const msg = extractErrorMessage(err);
      const copyText = buildErrorCopyText(err, context);
      toast({ title: msg, tone: 'danger', copyText });
      if (isGenerationConflict(err)) {
        void refreshDisplaysSilently();
      }
      return msg;
    },
    [toast, refreshDisplaysSilently],
  );

  return {
    loading,
    loadError,
    loadErrorCopyText,
    syncWorkbenchSilently,
    refreshDisplaysSilently,
    retryLoad,
    notifyActionError,
  };
}
