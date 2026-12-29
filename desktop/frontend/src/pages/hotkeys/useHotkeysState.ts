import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { useDaemon, useI18n, useToastActions } from '../../context/AppContext';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { ApiError, api } from '../../lib/api';
import type { HotkeyBinding, HotkeyStatus, HotkeysResponse } from '../../types/api';
import { extractErrorPresentation } from '../core/format';
import {
  applyScopeToAction,
  consumeTrackedRevision,
  createInitialBinding,
  deriveScopeMap,
  EMPTY_BINDINGS,
  hasExternalPendingHistory,
  isBindingsEqual,
  isScopeEqual,
  resolveRecordedKeyEvent,
  type ScopeMode,
  sameHotkeyStatuses,
  toggleDisplayInAction,
  trackBoundedRevision,
  validateBindings,
} from './hotkeysHelpers';
import { type HotkeysPauseRefs, useHotkeysPauseConverge } from './useHotkeysPauseConverge';

export { getScopeMode, type ScopeMode, statusBadgeTone } from './hotkeysHelpers';

export function useHotkeysState() {
  const {
    loading: daemonLoading,
    platform,
    daemon,
    workbench,
    hotkeys: liveStatuses,
    setHotkeys,
    subscribeResync,
    subscribeHotkeysPaused,
  } = useDaemon();
  const { t } = useI18n();
  const { toast } = useToastActions();

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [loadErrorCopy, setLoadErrorCopy] = useState<string>('');
  const [saving, setSaving] = useState(false);
  const [data, setData] = useState<HotkeysResponse | null>(null);

  // 独立维护编辑基准 editBase 与 localDraft，消除远端 baseline 推进后撤销修改锁死脏态问题
  const [editBase, setEditBase] = useState<HotkeyBinding[]>(EMPTY_BINDINGS);
  const [localDraft, setLocalDraft] = useState<HotkeyBinding[]>(EMPTY_BINDINGS);
  // 显式维护作用域模式，避免 'displays' 模式下取消最后 1 屏时静默坍缩回 'all'
  const [scopeById, setScopeById] = useState<Record<string, ScopeMode>>({});

  const [recordingId, setRecordingId] = useState<string | null>(null);
  const [recordHint, setRecordHint] = useState<string>('');
  const [deleteTarget, setDeleteTarget] = useState<HotkeyBinding | null>(null);

  const isPageDirty = useMemo(() => {
    if (!isBindingsEqual(localDraft, editBase)) return true;
    if (!isScopeEqual(scopeById, deriveScopeMap(localDraft))) return true;
    return false;
  }, [localDraft, editBase, scopeById]);

  const remoteBindings = data?.bindings ?? EMPTY_BINDINGS;
  const synced = useSyncedBaseline({
    remote: remoteBindings,
    dirty: isPageDirty,
    isEqual: isBindingsEqual,
  });

  // 单一真源 ref 集合：主 Hook 唯一持有并透传给子 Hook，同步最新引用供异步回调、微任务排空器与卸载清理读取
  const mountedRef = useRef(true);
  const isPageDirtyRef = useRef(isPageDirty);
  isPageDirtyRef.current = isPageDirty;
  const dataRef = useRef(data);
  dataRef.current = data;
  const localDraftRef = useRef(localDraft);
  localDraftRef.current = localDraft;
  const recordingIdRef = useRef<string | null>(recordingId);
  recordingIdRef.current = recordingId;
  const daemonConnectedRef = useRef(daemon.connected);
  daemonConnectedRef.current = daemon.connected;
  const toastRef = useRef(toast);
  toastRef.current = toast;
  const tRef = useRef(t);
  tRef.current = t;
  const setHotkeysRef = useRef(setHotkeys);
  setHotkeysRef.current = setHotkeys;

  // pause/resume 微任务合并与脱离挂载排空状态机
  const desiredPausedRef = useRef(false);
  const pausedRef = useRef(false);
  const needsPauseRenewRef = useRef(false);
  const drainingRef = useRef(false);
  const convergeQueuedRef = useRef(false);
  const recordingTimeoutRef = useRef<number | null>(null);

  // 保存并发防 SSE 微秒级抢跑门禁与自保存 revision 去重集合；保存期间暂存 history 事件以免吞掉外部并发变更
  const isSavingRef = useRef(false);
  const selfSavedRevisionsRef = useRef<Set<number>>(new Set());
  const pendingHistoryRevsRef = useRef<Array<number | undefined>>([]);

  // 请求序号与中止控制，防并发回拉乱序覆盖
  const reqSeqRef = useRef(0);
  const loadAbortRef = useRef<AbortController | null>(null);
  const hasLoadedRef = useRef(false);
  // 记录本页最近写入 DaemonContext.hotkeys 的引用，避免自身操作引发冗余回拉
  const lastAppliedStatusesRef = useRef<HotkeyStatus[] | null>(null);

  const pauseRefs = useMemo<HotkeysPauseRefs>(
    () => ({
      mountedRef,
      daemonConnectedRef,
      recordingIdRef,
      desiredPausedRef,
      pausedRef,
      needsPauseRenewRef,
      drainingRef,
      convergeQueuedRef,
      recordingTimeoutRef,
      lastAppliedStatusesRef,
      toastRef,
      tRef,
      setHotkeysRef,
    }),
    [],
  );

  const { clearRecordingTimer, schedulePauseConverge, enterRecording, exitRecording } =
    useHotkeysPauseConverge({
      refs: pauseRefs,
      subscribeHotkeysPaused,
      setRecordingId,
      setRecordHint,
      setData,
    });

  const recordSelfSavedRevision = useCallback((rev: number | undefined) => {
    trackBoundedRevision(selfSavedRevisionsRef.current, rev);
  }, []);

  const isSelfSavedRevision = useCallback((rev: number | undefined): boolean => {
    return consumeTrackedRevision(selfSavedRevisionsRef.current, rev);
  }, []);

  const applyBindingsSnapshot = useCallback((bindings: HotkeyBinding[]) => {
    localDraftRef.current = bindings;
    isPageDirtyRef.current = false;
    setEditBase(bindings);
    setLocalDraft(bindings);
    setScopeById(deriveScopeMap(bindings));
  }, []);

  const loadHotkeys = useCallback(
    async (opts?: { silent?: boolean }) => {
      const silent = Boolean(opts?.silent);
      loadAbortRef.current?.abort();
      const controller = new AbortController();
      loadAbortRef.current = controller;
      const reqSeq = ++reqSeqRef.current;

      if (!silent) {
        setLoading(true);
        setLoadError('');
        setLoadErrorCopy('');
      }
      try {
        const resp = await api.getHotkeys(controller.signal);
        if (controller.signal.aborted || reqSeq !== reqSeqRef.current || !mountedRef.current) {
          return;
        }
        const nextBindings = resp.bindings ?? EMPTY_BINDINGS;
        const nextStatuses = resp.statuses ?? [];
        hasLoadedRef.current = true;
        lastAppliedStatusesRef.current = nextStatuses;
        setHotkeysRef.current(nextStatuses);
        setLoadError('');
        setLoadErrorCopy('');
        if (!isPageDirtyRef.current) {
          // 同一次批更新原子写入 data/editBase/localDraft/scopeById，消除首屏 1 帧空态闪烁
          setData(resp);
          applyBindingsSnapshot(nextBindings);
        } else {
          // 脏态仅刷新远端快照供 useSyncedBaseline 检测远端变更，不覆盖本地草稿
          setData(resp);
        }
      } catch (err) {
        if (controller.signal.aborted || reqSeq !== reqSeqRef.current || !mountedRef.current) {
          return;
        }
        if (err instanceof ApiError && err.code === 'canceled') {
          return;
        }
        const pres = extractErrorPresentation(
          err,
          tRef.current('common.error_load_failed', 'Failed to load data'),
          'hotkeys.load',
        );
        setLoadError(pres.message);
        setLoadErrorCopy(pres.copyText);
        toastRef.current({
          title: pres.message,
          tone: 'danger',
          copyText: pres.copyText,
        });
      } finally {
        if (loadAbortRef.current === controller) {
          loadAbortRef.current = null;
        }
        if (!silent && reqSeq === reqSeqRef.current && mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [applyBindingsSnapshot],
  );

  // 首屏挂载加载
  useEffect(() => {
    void loadHotkeys();
  }, [loadHotkeys]);

  // 统一被动同步效应：待 useSyncedBaseline 将 baseline 追平至 remoteBindings 后，
  // 再处理干净态静默追平与脏态撤销归零自动追平最新远端及 scopeById，避免首帧旧 baseline 误清空快照
  useEffect(() => {
    if (
      !isPageDirty &&
      isBindingsEqual(synced.baseline, remoteBindings) &&
      (!isBindingsEqual(editBase, synced.baseline) ||
        !isBindingsEqual(synced.draft, synced.baseline))
    ) {
      synced.acceptRemote();
      applyBindingsSnapshot(synced.baseline);
    }
  }, [
    isPageDirty,
    remoteBindings,
    editBase,
    synced.baseline,
    synced.draft,
    synced.acceptRemote,
    applyBindingsSnapshot,
  ]);

  // 监听 daemon.connected：断连自动退出录制并复位状态机；重连后静默回拉（跳过首屏 bootstrap 加载态）
  useDaemonReconnect(daemon.connected, {
    enabled: !daemonLoading,
    onDisconnect: () => {
      exitRecording();
    },
    onReconnect: () => {
      if (hasLoadedRef.current) {
        void loadHotkeys({ silent: dataRef.current !== null });
      }
    },
  });

  // 订阅 workbench 代际/修订号变化执行静默回拉
  const wbGen = workbench?.view?.generation;
  const wbRev = workbench?.view?.revision;
  const prevWbKeyRef = useRef<string | null>(null);
  useEffect(() => {
    if (wbGen === undefined && wbRev === undefined) return;
    const nextKey = `${wbGen ?? ''}:${wbRev ?? ''}`;
    if (prevWbKeyRef.current === null) {
      prevWbKeyRef.current = nextKey;
      return;
    }
    if (nextKey === prevWbKeyRef.current) return;
    prevWbKeyRef.current = nextKey;
    if (!hasLoadedRef.current || !daemonConnectedRef.current) return;
    void loadHotkeys({ silent: true });
  }, [wbGen, wbRev, loadHotkeys]);

  // 订阅桌面端 resync 广播执行静默回拉（保存期间暂存 history revision 并在保存结束后按需补拉，防吞外部变更）
  useEffect(() => {
    return subscribeResync((reason, revision) => {
      if (!daemonConnectedRef.current) return;
      if (reason === 'history') {
        if (isSavingRef.current) {
          pendingHistoryRevsRef.current.push(revision);
          return;
        }
        if (isSelfSavedRevision(revision)) {
          return;
        }
      }
      void loadHotkeys({ silent: true });
    });
  }, [subscribeResync, isSelfSavedRevision, loadHotkeys]);

  // 订阅外部 DaemonContext.hotkeys 变化，跳过保存期间、自身写入等价快照及录制/排空期
  const prevDaemonHotkeysRef = useRef(liveStatuses);
  const prevHotkeysBootLoadingRef = useRef(daemonLoading);
  useEffect(() => {
    const wasBootLoading = prevHotkeysBootLoadingRef.current;
    prevHotkeysBootLoadingRef.current = daemonLoading;
    if (wasBootLoading) {
      prevDaemonHotkeysRef.current = liveStatuses;
      return;
    }
    if (!hasLoadedRef.current) {
      prevDaemonHotkeysRef.current = liveStatuses;
      return;
    }
    if (isSavingRef.current || saving) return;
    const prev = prevDaemonHotkeysRef.current;
    prevDaemonHotkeysRef.current = liveStatuses;
    if (liveStatuses === prev) return;
    if (sameHotkeyStatuses(liveStatuses, lastAppliedStatusesRef.current)) return;
    if (drainingRef.current || recordingIdRef.current !== null) return;
    if (!daemonConnectedRef.current) return;
    void loadHotkeys({ silent: true });
  }, [liveStatuses, daemonLoading, saving, loadHotkeys]);

  // 页面卸载兜底：无条件置 desiredPausedRef=false 并排空（在线态不看 mountedRef，确保在途 pause 落地后跟发 1 次 resume）
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearRecordingTimer();
      loadAbortRef.current?.abort();
      loadAbortRef.current = null;
      desiredPausedRef.current = false;
      needsPauseRenewRef.current = false;
      schedulePauseConverge();
    };
  }, [clearRecordingTimer, schedulePauseConverge]);

  const statusById = useMemo(() => {
    const map = new Map<string, HotkeyStatus>();
    for (const st of data?.statuses ?? []) {
      map.set(st.id, st);
    }
    for (const st of liveStatuses) {
      map.set(st.id, st);
    }
    return map;
  }, [data?.statuses, liveStatuses]);

  const targetOptions: SelectOption[] = useMemo(
    () => (data?.targets ?? []).map((item) => ({ value: item.id, label: item.name || item.id })),
    [data?.targets],
  );

  const groupOptions: SelectOption[] = useMemo(
    () => (data?.groups ?? []).map((item) => ({ value: item.id, label: item.name || item.id })),
    [data?.groups],
  );

  const updateBinding = useCallback(
    (id: string, updater: (binding: HotkeyBinding) => HotkeyBinding) => {
      isPageDirtyRef.current = true;
      setLocalDraft((prev) => prev.map((item) => (item.id === id ? updater(item) : item)));
    },
    [],
  );

  const handleAddBinding = useCallback(() => {
    const { binding, initialScope } = createInitialBinding(data, localDraftRef.current);
    isPageDirtyRef.current = true;
    localDraftRef.current = [...localDraftRef.current, binding];
    setScopeById((prev) => ({ ...prev, [binding.id]: initialScope }));
    setLocalDraft((prev) => [...prev, binding]);
  }, [data]);

  const handleConfirmDelete = useCallback(() => {
    if (!deleteTarget) return;
    const targetId = deleteTarget.id;
    if (recordingIdRef.current === targetId) {
      exitRecording();
    }
    isPageDirtyRef.current = true;
    setLocalDraft((prev) => prev.filter((item) => item.id !== targetId));
    setScopeById((prev) => {
      if (!(targetId in prev)) return prev;
      const next = { ...prev };
      delete next[targetId];
      return next;
    });
    setDeleteTarget(null);
  }, [deleteTarget, exitRecording]);

  const handleRecorderKeyDown = useCallback(
    (ev: React.KeyboardEvent<HTMLButtonElement>, bindingId: string) => {
      if (recordingIdRef.current !== bindingId) return;
      ev.preventDefault();
      ev.stopPropagation();

      const outcome = resolveRecordedKeyEvent(ev.nativeEvent, platform, t);
      if (outcome.kind === 'cancel') {
        exitRecording();
      } else if (outcome.kind === 'hint') {
        setRecordHint(outcome.message);
      } else if (outcome.kind === 'captured') {
        updateBinding(bindingId, (b) => ({ ...b, accelerator: outcome.accelerator }));
        exitRecording();
      }
    },
    [platform, exitRecording, t, updateBinding],
  );

  const handleScopeChange = useCallback(
    (bindingId: string, scope: ScopeMode) => {
      isPageDirtyRef.current = true;
      setScopeById((prev) => ({ ...prev, [bindingId]: scope }));
      updateBinding(bindingId, (b) => ({
        ...b,
        action: applyScopeToAction(b.action.target_id, scope, data),
      }));
    },
    [updateBinding, data],
  );

  const toggleDisplayForBinding = useCallback(
    (bindingId: string, displayId: string) => {
      isPageDirtyRef.current = true;
      // 取消最后 1 屏时显式保持 'displays'，防止静默坍缩回 'all'
      setScopeById((prev) => ({ ...prev, [bindingId]: 'displays' }));
      updateBinding(bindingId, (b) => ({
        ...b,
        action: toggleDisplayInAction(b.action, displayId),
      }));
    },
    [updateBinding],
  );

  const handleSave = useCallback(async (): Promise<boolean> => {
    const validationError = validateBindings(localDraft, scopeById, t);
    if (validationError) {
      toast({ title: validationError, tone: 'danger' });
      return false;
    }

    if (recordingIdRef.current !== null) {
      exitRecording();
    }
    pendingHistoryRevsRef.current = [];
    isSavingRef.current = true;
    setSaving(true);
    let savedRevision: number | undefined;
    try {
      const resp = await api.saveHotkeys(localDraft);
      savedRevision = resp.revision;
      recordSelfSavedRevision(resp.revision);
      const nextBindings = resp.bindings ?? EMPTY_BINDINGS;
      const nextStatuses = resp.statuses ?? [];
      lastAppliedStatusesRef.current = nextStatuses;
      setHotkeysRef.current(nextStatuses);
      setData(resp);
      applyBindingsSnapshot(nextBindings);
      synced.dismissRemoteUpdate();
      toast({
        title: t('hotkeys.saved', 'Global hotkeys saved and synced.'),
        tone: 'success',
      });
      return true;
    } catch (err) {
      const pres = extractErrorPresentation(
        err,
        t('hotkeys.error.save_failed', 'Failed to save hotkeys'),
        'hotkeys.save',
      );
      toast({
        title: pres.message,
        tone: 'danger',
        copyText: pres.copyText,
      });
      return false;
    } finally {
      isSavingRef.current = false;
      setSaving(false);
      const pendingRevs = pendingHistoryRevsRef.current;
      pendingHistoryRevsRef.current = [];
      if (
        pendingRevs.length > 0 &&
        mountedRef.current &&
        daemonConnectedRef.current &&
        hasExternalPendingHistory(pendingRevs, savedRevision)
      ) {
        void loadHotkeys({ silent: true });
      }
    }
  }, [
    localDraft,
    scopeById,
    toast,
    exitRecording,
    recordSelfSavedRevision,
    applyBindingsSnapshot,
    synced,
    loadHotkeys,
    t,
  ]);

  const handleReloadRemote = useCallback(() => {
    if (recordingIdRef.current !== null || pausedRef.current || desiredPausedRef.current) {
      exitRecording();
    }
    const latest = synced.baseline;
    synced.acceptRemote();
    applyBindingsSnapshot(latest);
  }, [exitRecording, synced, applyBindingsSnapshot]);

  const handleKeepDraft = useCallback(() => {
    // HotkeysPage 实际渲染独立 localDraft：保留草稿时推进 synced 基线但不覆写 localDraft，避免远端回退 v2->v1 被吞掉
    synced.acceptRemote();
  }, [synced]);

  const handleDiscard = useCallback(() => {
    handleReloadRemote();
  }, [handleReloadRemote]);

  return {
    t,
    toast,
    loading,
    loadError,
    loadErrorCopy,
    saving,
    data,
    draft: localDraft,
    dirty: isPageDirty,
    scopeById,
    remoteUpdated: synced.remoteUpdated,
    handleReloadRemote,
    handleKeepDraft,
    handleDismissRemoteUpdate: synced.dismissRemoteUpdate,
    recordingId,
    recordHint,
    deleteTarget,
    setDeleteTarget,
    statusById,
    targetOptions,
    groupOptions,
    loadHotkeys,
    enterRecording,
    exitRecording,
    updateBinding,
    handleAddBinding,
    handleConfirmDelete,
    handleRecorderKeyDown,
    handleScopeChange,
    toggleDisplayForBinding,
    handleSave,
    handleDiscard,
  };
}
