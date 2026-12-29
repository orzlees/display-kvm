import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import type { TranslateFn } from '../../context/I18nContext';
import type { ToastInput } from '../../context/ToastContext';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { api } from '../../lib/api';
import type { TargetsStateResponse, WorkbenchResponse } from '../../types/api';
import { buildErrorCopyText, extractErrorMessage, isWorkbenchViewStale } from '../core/format';
import {
  extractConfig,
  type TargetsConfigSnapshot,
  type TargetsDraftSnapshot,
  toDraftSnapshot,
} from './targetsDraftHelpers';

export interface TargetsSharedRefs {
  mountedRef: React.MutableRefObject<boolean>;
  reqSeqRef: React.MutableRefObject<number>;
  mutationEpochRef: React.MutableRefObject<number>;
  offlineEpochRef: React.MutableRefObject<number>;
  daemonConnectedRef: React.MutableRefObject<boolean>;
  lastWbKeyRef: React.MutableRefObject<string | null>;
  isPageDirtyRef: React.MutableRefObject<boolean>;
}

export interface UseTargetsSyncParams {
  refs: TargetsSharedRefs;
  daemonConnected: boolean;
  appLoading: boolean;
  workbench: WorkbenchResponse | null;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  subscribeResync: (listener: () => void) => () => void;
  state: TargetsStateResponse | null;
  setState: React.Dispatch<React.SetStateAction<TargetsStateResponse | null>>;
  setEditBase: React.Dispatch<React.SetStateAction<TargetsConfigSnapshot>>;
  setLocalDraft: React.Dispatch<React.SetStateAction<TargetsDraftSnapshot>>;
  setSaveError: React.Dispatch<React.SetStateAction<string>>;
  t: TranslateFn;
  toast: (options: ToastInput) => string;
}

export function useTargetsSync({
  refs,
  daemonConnected,
  appLoading,
  workbench,
  setWorkbench,
  subscribeResync,
  state,
  setState,
  setEditBase,
  setLocalDraft,
  setSaveError,
  t,
  toast,
}: UseTargetsSyncParams) {
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [loadErrorCopyText, setLoadErrorCopyText] = useState('');
  const [staleError, setStaleError] = useState('');
  const [staleErrorCopyText, setStaleErrorCopyText] = useState('');
  const [reloading, setReloading] = useState(false);

  // 监听守护进程由在线转离线，递增世代号用于丢弃保存后仍未落地的旧在线工作台快照
  useDaemonReconnect(daemonConnected, {
    onDisconnect: () => {
      refs.offlineEpochRef.current += 1;
    },
  });

  // 原子同步服务端快照至 state、editBase、localDraft（以及可选清 loading），消除跨帧空态闪烁
  const syncAllFromServer = useCallback(
    (next: TargetsStateResponse, options?: { clearLoading?: boolean }) => {
      const cfg = extractConfig(next);
      setState(next);
      setEditBase(cfg);
      setLocalDraft(toDraftSnapshot(next.targets, next.groups));
      setSaveError('');
      setLoadError('');
      setLoadErrorCopyText('');
      setStaleError('');
      setStaleErrorCopyText('');
      if (options?.clearLoading) {
        setLoading(false);
      }
    },
    [setState, setEditBase, setLocalDraft, setSaveError],
  );

  const loadTargets = useCallback(
    async (options?: { silent?: boolean; signal?: AbortSignal }) => {
      const silent = Boolean(options?.silent);
      const signal = options?.signal;
      const seq = ++refs.reqSeqRef.current;
      const epoch = refs.mutationEpochRef.current;

      if (!silent) {
        setLoadError('');
        setLoadErrorCopyText('');
      }
      try {
        const next = await api.getTargets(signal);
        if (signal?.aborted || !refs.mountedRef.current) return;
        if (seq !== refs.reqSeqRef.current || epoch !== refs.mutationEpochRef.current) return;

        if (!refs.isPageDirtyRef.current) {
          syncAllFromServer(next, { clearLoading: true });
        } else {
          // 脏态被动/静默回拉仅更新 state（实时状态与 remoteCfg），绝不覆盖 editBase/localDraft
          setState(next);
          setStaleError('');
          setStaleErrorCopyText('');
          setLoading(false);
        }
      } catch (err) {
        if (signal?.aborted || !refs.mountedRef.current) return;
        if (seq !== refs.reqSeqRef.current || epoch !== refs.mutationEpochRef.current) return;
        const msg = extractErrorMessage(err);
        const copyText = buildErrorCopyText(err, 'targets.load');
        if (silent) {
          setStaleError(msg);
          setStaleErrorCopyText(copyText);
        } else {
          setLoadError(msg);
          setLoadErrorCopyText(copyText);
          setLoading(false);
          toast({
            title: msg,
            tone: 'danger',
            copyText,
            copyLabel: t('common.copy_details', 'Copy details'),
            copiedLabel: t('common.copied', 'Copied'),
            copyFailedLabel: t('common.copy_failed', 'Copy failed'),
          });
        }
      }
    },
    [refs, syncAllFromServer, setState, t, toast],
  );

  const retryLoad = useCallback(async () => {
    if (state) {
      await loadTargets({ silent: true });
      return;
    }
    setLoading(true);
    await loadTargets();
  }, [state, loadTargets]);

  // 等待应用 bootstrap 完成且后台在线后再拉取目标配置，避免初始化阶段
  // daemon.connected 从 false 变为 true 触发双次 GET /api/v1/targets 竞态。
  useEffect(() => {
    if (appLoading) return;
    if (!daemonConnected) {
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadTargets({ signal: controller.signal });
    return () => controller.abort();
  }, [appLoading, daemonConnected, loadTargets]);

  // 订阅工作台 generation/revision 变化，静默回拉目标配置（不置骨架 loading=true）
  const wbGeneration = workbench?.view?.generation;
  const wbRevision = workbench?.view?.revision;

  useEffect(() => {
    if (appLoading || !daemonConnected) {
      refs.lastWbKeyRef.current = null;
      return;
    }
    if (wbGeneration === undefined || wbRevision === undefined) return;
    const wbKey = `${wbGeneration}:${wbRevision}`;
    if (refs.lastWbKeyRef.current === null) {
      refs.lastWbKeyRef.current = wbKey;
      return;
    }
    if (refs.lastWbKeyRef.current === wbKey) return;
    refs.lastWbKeyRef.current = wbKey;
    const controller = new AbortController();
    void loadTargets({ silent: true, signal: controller.signal });
    return () => controller.abort();
  }, [appLoading, daemonConnected, wbGeneration, wbRevision, refs, loadTargets]);

  // 订阅桌面事件重同步信号，静默回拉最新状态
  useEffect(() => {
    return subscribeResync(() => {
      if (!refs.daemonConnectedRef.current) return;
      void loadTargets({ silent: true });
    });
  }, [subscribeResync, refs, loadTargets]);

  const handleReload = useCallback(async () => {
    setReloading(true);
    const epoch = ++refs.mutationEpochRef.current;
    try {
      const next = await api.reloadTargets();
      if (!refs.mountedRef.current || epoch !== refs.mutationEpochRef.current) return;
      syncAllFromServer(next, { clearLoading: true });
      toast({
        title: t(
          'targets.notice.reloaded',
          'Backend configuration reloaded. Unsaved draft changes were discarded.',
        ),
        tone: 'info',
        duration: 2400,
      });
    } catch (err) {
      if (!refs.mountedRef.current) return;
      toast({
        title: extractErrorMessage(err),
        tone: 'danger',
        copyText: buildErrorCopyText(err, 'targets.reload'),
        copyLabel: t('common.copy_details', 'Copy details'),
        copiedLabel: t('common.copied', 'Copied'),
        copyFailedLabel: t('common.copy_failed', 'Copy failed'),
      });
    } finally {
      if (refs.mountedRef.current) setReloading(false);
    }
  }, [refs, syncAllFromServer, t, toast]);

  // 免 mountedRef 刷新工作台快照（覆盖 Save & Leave 卸载后跨页同步），带掉线世代与同代际离线保护
  const syncWorkbenchAfterSave = useCallback(() => {
    const capturedOfflineEpoch = refs.offlineEpochRef.current;
    void api
      .getWorkbench()
      .then((wb) => {
        if (!wb?.view) return;
        if (refs.offlineEpochRef.current !== capturedOfflineEpoch) return;
        setWorkbench((prev) => {
          if (
            prev?.view &&
            (isWorkbenchViewStale(wb.view, prev.view) ||
              (!prev.view.connected &&
                wb.view.connected &&
                !isWorkbenchViewStale(prev.view, wb.view)))
          ) {
            return prev;
          }
          return wb;
        });
      })
      .catch(() => {});
  }, [refs, setWorkbench]);

  return {
    loading,
    loadError,
    loadErrorCopyText,
    staleError,
    staleErrorCopyText,
    reloading,
    syncAllFromServer,
    loadTargets,
    retryLoad,
    handleReload,
    syncWorkbenchAfterSave,
  };
}
