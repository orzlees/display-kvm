import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  useDaemon,
  useI18n,
  useToastActions,
  useUnsavedDraftGuard,
} from '../../context/AppContext';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { api } from '../../lib/api';
import type {
  DisplayCandidateView,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
  InputScheme,
  TargetID,
} from '../../types/api';
import { clearDisplayVcpCache } from '../core/DisplayVcpStrip';
import {
  buildErrorCopyText,
  extractDiagnostic,
  extractErrorMessage,
  isGenerationConflict,
  isWorkbenchViewStale,
} from '../core/format';
import {
  buildRebindOrSwapBindings,
  type DetailTab,
  defaultCandidateName,
  isDisplaysConfigEqual,
  normalizeTestInputFeedback,
  type OnboardDraftItem,
  overlayDisplaysRuntimeState,
  type SelectionKind,
  type TestInputFeedback,
  validateOnboardBatch,
} from './helpers';
import { useDisplayPortForm } from './useDisplayPortForm';

export interface SchemeTargetRef {
  targetId: TargetID;
  targetName: string;
  displayId: DisplayID;
  displayName: string;
}

function omitStaleDraftKeys<T>(
  record: Record<string, T>,
  validKeys: Set<string>,
): Record<string, T> {
  let changed = false;
  const next: Record<string, T> = {};
  for (const [key, val] of Object.entries(record)) {
    if (validKeys.has(key)) {
      next[key] = val;
    } else {
      changed = true;
    }
  }
  return changed ? next : record;
}

export function useDisplaysState() {
  const {
    daemon,
    loading: appLoading,
    platform,
    reconnect,
    startDaemon,
    startingDaemon,
    workbench,
    setWorkbench,
    subscribeResync,
  } = useDaemon();
  const { t } = useI18n();
  const { toast } = useToastActions();

  // liveState 始终保存最新服务端快照，作为 useSyncedBaseline 的 remote 输入与实时运行态叠加源；
  // activeConfigBase 同步跟踪当前生效配置骨架，用于在不触发 TDZ 的前提下按未纳管候选集合判脏。
  const [liveState, setLiveState] = useState<DisplaysStateResponse | null>(null);
  const [activeConfigBase, setActiveConfigBase] = useState<DisplaysStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [loadErrorCopyText, setLoadErrorCopyText] = useState<string>('');
  const [probing, setProbing] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [bindingBackendId, setBindingBackendId] = useState<string | null>(null);
  const [batchBinding, setBatchBinding] = useState(false);
  const [rebindingDisplayId, setRebindingDisplayId] = useState<DisplayID | null>(null);
  const [savingScheme, setSavingScheme] = useState(false);
  const [testingKey, setTestingKey] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<TestInputFeedback | null>(null);
  const [deletingScheme, setDeletingScheme] = useState<InputScheme | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);

  const [selection, setSelection] = useState<SelectionKind>(null);
  const [detailTab, setDetailTab] = useState<DetailTab>('ports');

  // 候选设备自定义名称、可选 display_id 与批量纳管草稿
  const [candidateNameDrafts, setCandidateNameDrafts] = useState<Record<string, string>>({});
  const [candidateIdDrafts, setCandidateIdDrafts] = useState<Record<string, string>>({});
  const [candidateBindError, setCandidateBindError] = useState('');
  const [batchPanelOpen, setBatchPanelOpen] = useState(false);
  const [batchDrafts, setBatchDrafts] = useState<
    Record<string, { displayId?: string; name?: string }>
  >({});
  const [batchError, setBatchError] = useState('');
  const [sidebarSwapDisplayId, setSidebarSwapDisplayId] = useState<DisplayID | null>(null);

  const autoProbedRef = useRef(false);
  const mountedRef = useRef(true);
  const reqSeqRef = useRef(0);
  const mutationEpochRef = useRef(0);
  const offlineEpochRef = useRef(0);
  const prevWbVersionRef = useRef<string | null>(null);
  const initialLoadDoneRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 监听连接态切换：掉线递增 offlineEpochRef 拦截在途在线快照回写；重连时失效 VCP 缓存
  useDaemonReconnect(daemon.connected, {
    onDisconnect: () => {
      offlineEpochRef.current += 1;
    },
    onReconnect: () => {
      clearDisplayVcpCache();
    },
  });

  const clearBindDrafts = useCallback(() => {
    setCandidateNameDrafts({});
    setCandidateIdDrafts({});
    setCandidateBindError('');
    setBatchDrafts({});
    setBatchError('');
    setBatchPanelOpen(false);
    setSidebarSwapDisplayId(null);
  }, []);

  const pruneStaleBindDrafts = useCallback((next: DisplaysStateResponse) => {
    const validBackends = new Set(
      next.candidates.filter((c) => !c.claimed).map((c) => c.backend_id),
    );
    setCandidateNameDrafts((prev) => omitStaleDraftKeys(prev, validBackends));
    setCandidateIdDrafts((prev) => omitStaleDraftKeys(prev, validBackends));
    setBatchDrafts((prev) => omitStaleDraftKeys(prev, validBackends));
  }, []);

  const syncSelection = useCallback((next: DisplaysStateResponse) => {
    setSelection((prev) => {
      if (prev?.type === 'display' && next.displays.some((d) => d.id === prev.id)) {
        return prev;
      }
      if (
        prev?.type === 'candidate' &&
        next.candidates.some((c) => !c.claimed && c.backend_id === prev.backendId)
      ) {
        return prev;
      }
      if (next.displays.length > 0) {
        return { type: 'display', id: next.displays[0].id };
      }
      const firstUnclaimed = next.candidates.find((c) => !c.claimed);
      if (firstUnclaimed) {
        return { type: 'candidate', backendId: firstUnclaimed.backend_id };
      }
      return null;
    });
  }, []);

  // 仅针对当前生效配置骨架中的未纳管候选判脏：既防止远端确认前误判干净吞掉横幅，也避免确认后残留幽灵脏态
  const isBindDraftDirty = useMemo(() => {
    const candidates = (activeConfigBase ?? liveState)?.candidates ?? [];
    const unclaimedByBackend = new Map(
      candidates.filter((c) => !c.claimed).map((c) => [c.backend_id, c]),
    );
    for (const [backendId, draftName] of Object.entries(candidateNameDrafts)) {
      const cand = unclaimedByBackend.get(backendId);
      if (!cand) continue;
      if (draftName !== defaultCandidateName(cand)) return true;
    }
    for (const [backendId, draftId] of Object.entries(candidateIdDrafts)) {
      if (!unclaimedByBackend.has(backendId)) continue;
      if (draftId.trim() !== '') return true;
    }
    for (const [backendId, entry] of Object.entries(batchDrafts)) {
      const cand = unclaimedByBackend.get(backendId);
      if (!cand) continue;
      if ((entry.displayId ?? '').trim() !== '') return true;
      if (entry.name !== undefined && entry.name !== defaultCandidateName(cand)) return true;
    }
    return false;
  }, [candidateNameDrafts, candidateIdDrafts, batchDrafts, activeConfigBase, liveState]);

  const selectedDisplayIdFromSelection = selection?.type === 'display' ? selection.id : undefined;
  const selectedDisplayIdRef = useRef<DisplayID | undefined>(selectedDisplayIdFromSelection);
  selectedDisplayIdRef.current = selectedDisplayIdFromSelection;

  const portForm = useDisplayPortForm(selectedDisplayIdFromSelection, t);
  const {
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    setPortFormError,
    isFormDirty: isPortFormDirty,
    resetPortForm,
    markFormSaved,
    applyPresetChip,
    handleProtocolChange,
    parseFormPortInputs,
  } = portForm;

  const isPageDirty = isPortFormDirty || isBindDraftDirty;
  const isPageDirtyRef = useRef(isPageDirty);
  isPageDirtyRef.current = isPageDirty;

  // 双层基线：仅比对纯配置骨架，运行态字段变更不弹 RemoteUpdateBanner
  const synced = useSyncedBaseline<DisplaysStateResponse | null>({
    remote: liveState,
    dirty: isPageDirty,
    isEqual: isDisplaysConfigEqual,
  });

  // 撤销全部本地修改使 dirty 归零后，立即将 draft、activeConfigBase 追平至最新远端 baseline 并校正 selection。
  // 先确认 synced.baseline 已收敛至 liveState，避免干净态刷新同帧内被旧 baseline 回滚。
  useEffect(() => {
    if (isPageDirty) return;
    const baseline = synced.baseline;
    if (!isDisplaysConfigEqual(baseline, liveState)) return;
    const draftStale = !isDisplaysConfigEqual(synced.draft, baseline);
    const baseStale = !isDisplaysConfigEqual(activeConfigBase, baseline);
    if (draftStale) {
      synced.acceptRemote();
    }
    if (baseline && (draftStale || baseStale)) {
      setActiveConfigBase(baseline);
      pruneStaleBindDrafts(baseline);
      syncSelection(baseline);
    }
  }, [
    isPageDirty,
    liveState,
    synced.draft,
    synced.baseline,
    activeConfigBase,
    synced.acceptRemote,
    pruneStaleBindDrafts,
    syncSelection,
  ]);

  // 派生视图：以 synced.draft 为配置骨架，按 display.id 叠加 liveState 的实时运行态字段
  const state = useMemo(
    () => overlayDisplaysRuntimeState(synced.draft ?? (!isPageDirty ? liveState : null), liveState),
    [synced.draft, isPageDirty, liveState],
  );

  // 本页主动变更成功时同步推进 synced.draft、liveState 与 activeConfigBase，避免脏草稿期间被旧配置骨架拦截或误弹冲突横幅
  const applyLocalMutationState = useCallback(
    (next: DisplaysStateResponse) => {
      synced.setDraft(next);
      setLiveState(next);
      setActiveConfigBase(next);
    },
    [synced.setDraft],
  );

  // 保留草稿仅追平远端配置骨架与 generation、裁剪已失效候选草稿并校正 selection，不清空存活草稿
  const handleKeepDraft = useCallback(() => {
    const target = synced.baseline;
    synced.acceptRemote();
    if (target) {
      setActiveConfigBase(target);
      pruneStaleBindDrafts(target);
      syncSelection(target);
    }
  }, [synced.acceptRemote, synced.baseline, pruneStaleBindDrafts, syncSelection]);

  /**
   * 写操作成功后免 mountedRef 刷新全局工作台，并同时执行：
   * ① offlineEpochRef 掉线世代丢弃（防掉线瞬间新 revision 在途快照把 UI 覆写回在线）
   * ② isWorkbenchViewStale 旧视图防倒灌 + 同代际离线态保护
   */
  const syncWorkbenchSilently = useCallback(() => {
    const capturedEpoch = offlineEpochRef.current;
    void api
      .getWorkbench()
      .then((wb) => {
        if (offlineEpochRef.current !== capturedEpoch) return;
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
  }, [setWorkbench]);

  const refreshDisplaysSilently = useCallback(
    async (signal?: AbortSignal) => {
      const capturedSeq = ++reqSeqRef.current;
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !mountedRef.current || capturedSeq !== reqSeqRef.current) return;
        setLiveState(next);
        setLoadError('');
        setLoadErrorCopyText('');
        if (!isPageDirtyRef.current) {
          setActiveConfigBase(next);
          syncSelection(next);
        }
      } catch {
        // 静默回拉失败保留当前视图，不打断用户编辑
      }
    },
    [syncSelection],
  );

  const loadDisplaysAndAutoProbe = useCallback(
    async (signal?: AbortSignal) => {
      const capturedSeq = ++reqSeqRef.current;
      setLoadError('');
      setLoadErrorCopyText('');
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !mountedRef.current || capturedSeq !== reqSeqRef.current) return;
        setLiveState(next);
        // 与 refreshDisplaysSilently / 自动探测分支一致：脏态重试（含断线重连后 stale 横幅重试，此时 initialLoadDoneRef 已被重置为 false）绝不覆写 activeConfigBase/选区，确保远端变更经 RemoteUpdateBanner 暴露
        if (!isPageDirtyRef.current) {
          setActiveConfigBase(next);
          syncSelection(next);
        }
        setLoadError('');
        setLoadErrorCopyText('');
        setLoading(false);
        initialLoadDoneRef.current = true;

        // 连接正常时打开页面自动触发一次非强制探测（受 mutationEpochRef 隔离，防覆盖后续用户操作）
        if (next.connected && !autoProbedRef.current) {
          autoProbedRef.current = true;
          const capturedMutationEpoch = mutationEpochRef.current;
          const probeSeq = ++reqSeqRef.current;
          setProbing(true);
          try {
            const probed = await api.probeAllDisplays(false);
            if (
              !signal?.aborted &&
              mountedRef.current &&
              capturedMutationEpoch === mutationEpochRef.current &&
              probeSeq === reqSeqRef.current
            ) {
              setLiveState(probed);
              if (!isPageDirtyRef.current) {
                setActiveConfigBase(probed);
                syncSelection(probed);
              }
            }
          } catch {
            // 探测失败不阻塞页面主流程，状态仍保持可编辑
          } finally {
            if (mountedRef.current) {
              setProbing(false);
            }
          }
        }
      } catch (err) {
        if (!signal?.aborted && mountedRef.current && capturedSeq === reqSeqRef.current) {
          const msg = extractErrorMessage(err);
          const copyText = buildErrorCopyText(err, 'displays.load');
          setLoadError(msg);
          setLoadErrorCopyText(copyText);
          toast({ title: msg, tone: 'danger', copyText });
          setLoading(false);
        }
      }
    },
    [syncSelection, toast],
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
    if (!daemon.connected) {
      autoProbedRef.current = false;
      initialLoadDoneRef.current = false;
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadDisplaysAndAutoProbe(controller.signal);
    return () => controller.abort();
  }, [appLoading, daemon.connected, loadDisplaysAndAutoProbe]);

  // 订阅 workbench generation/revision 变化执行静默回拉（不置骨架 loading=true）
  const wbVersionKey = workbench?.view
    ? `${workbench.view.generation}:${workbench.view.revision}`
    : null;
  useEffect(() => {
    if (wbVersionKey === null) return;
    if (prevWbVersionRef.current === null) {
      prevWbVersionRef.current = wbVersionKey;
      return;
    }
    if (prevWbVersionRef.current === wbVersionKey) return;
    prevWbVersionRef.current = wbVersionKey;
    if (!appLoading && daemon.connected && initialLoadDoneRef.current) {
      void refreshDisplaysSilently();
    }
  }, [wbVersionKey, appLoading, daemon.connected, refreshDisplaysSilently]);

  // 订阅 SSE resync 事件执行静默回拉
  useEffect(() => {
    if (!subscribeResync) return;
    return subscribeResync(() => {
      if (!appLoading && daemon.connected && initialLoadDoneRef.current) {
        void refreshDisplaysSilently();
      }
    });
  }, [subscribeResync, appLoading, daemon.connected, refreshDisplaysSilently]);

  const handleReloadRemote = useCallback(() => {
    const target = synced.baseline;
    synced.acceptRemote();
    if (target) {
      setActiveConfigBase(target);
      pruneStaleBindDrafts(target);
      syncSelection(target);
    }
    resetPortForm();
    clearBindDrafts();
    setDeletingScheme(null);
    setTestResult(null);
  }, [synced, pruneStaleBindDrafts, syncSelection, resetPortForm, clearBindDrafts]);

  const selectedDisplay: DisplayItemView | null = useMemo(() => {
    if (!state || selection?.type !== 'display') return null;
    return state.displays.find((d) => d.id === selection.id) ?? null;
  }, [state, selection]);

  const unclaimedCandidates = useMemo(
    () => (state?.candidates ?? []).filter((c) => !c.claimed),
    [state?.candidates],
  );

  const selectedCandidate: DisplayCandidateView | null = useMemo(() => {
    if (!state || selection?.type !== 'candidate') return null;
    return state.candidates.find((c) => c.backend_id === selection.backendId) ?? null;
  }, [state, selection]);

  // 切换选中显示器时清空上一次测试结果提示
  const selectedDisplayId = selectedDisplay?.id;
  useEffect(() => {
    if (selectedDisplayId === undefined) return;
    setTestResult(null);
  }, [selectedDisplayId]);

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

  const connected = daemon.connected && (state ? state.connected : true);

  const handleReprobeAll = useCallback(async () => {
    mutationEpochRef.current += 1;
    const probeSeq = ++reqSeqRef.current;
    setProbing(true);
    try {
      const next = await api.probeAllDisplays(true);
      clearDisplayVcpCache();
      syncWorkbenchSilently();
      if (!mountedRef.current || probeSeq !== reqSeqRef.current) return;
      setLiveState(next);
      if (!isPageDirtyRef.current) {
        setActiveConfigBase(next);
        syncSelection(next);
      }
      toast({
        title: t('displays.notice.probed', 'Finished probing DDC status for all displays'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      notifyActionError(err, 'displays.probeAll');
    } finally {
      if (mountedRef.current) setProbing(false);
    }
  }, [syncSelection, syncWorkbenchSilently, notifyActionError, t, toast]);

  const handleScan = useCallback(async () => {
    if (!connected || (state !== null && !state.can_scan)) return;
    mutationEpochRef.current += 1;
    const scanSeq = ++reqSeqRef.current;
    setScanning(true);
    try {
      const next = await api.scanDisplays(state?.generation || undefined);
      if (!mountedRef.current || scanSeq !== reqSeqRef.current) return;
      applyLocalMutationState(next);
      pruneStaleBindDrafts(next);
      const unclaimed = next.candidates.filter((c) => !c.claimed);
      toast({
        title: t(
          'devices.notice.scanned',
          { count: next.candidates.length },
          `This scan read ${next.candidates.length} candidates. No switch was sent and no device was bound automatically.`,
        ),
        tone: 'info',
        duration: 2400,
      });
      if (!selection && unclaimed.length > 0) {
        setSelection({ type: 'candidate', backendId: unclaimed[0].backend_id });
      } else {
        syncSelection(next);
      }
    } catch (err) {
      notifyActionError(err, 'displays.scan');
    } finally {
      if (mountedRef.current) setScanning(false);
    }
  }, [
    connected,
    state,
    selection,
    applyLocalMutationState,
    pruneStaleBindDrafts,
    syncSelection,
    notifyActionError,
    t,
    toast,
  ]);

  const handleQuickBind = useCallback(
    async (candidate: DisplayCandidateView, existingDisplayId?: DisplayID) => {
      if (!connected || !state?.can_bind) return;
      setCandidateBindError('');
      const customId = (candidateIdDrafts[candidate.backend_id] ?? '').trim();
      const customName = (
        candidateNameDrafts[candidate.backend_id] ?? defaultCandidateName(candidate)
      ).trim();

      // 若用户填写了自定义新逻辑 ID，走 bindDisplaysBatch + onboard 强校验防碰撞静默覆写
      if (customId && !existingDisplayId) {
        const validation = validateOnboardBatch(
          [{ backend_id: candidate.backend_id, display_id: customId, name: customName }],
          state.displays,
        );
        if (!validation.ok) {
          const msg = t(
            validation.errorKey ?? 'displays.error.invalid_display_id',
            validation.errorValues,
            validation.errorFallback ?? 'Invalid bind parameters.',
          );
          setCandidateBindError(msg);
          toast({ title: msg, tone: 'danger' });
          return;
        }
        mutationEpochRef.current += 1;
        const reqSeq = ++reqSeqRef.current;
        setBindingBackendId(candidate.backend_id);
        try {
          const next = await api.bindDisplaysBatch({
            confirmed: true,
            bindings: validation.bindings,
            generation: state.generation || undefined,
          });
          clearDisplayVcpCache();
          syncWorkbenchSilently();
          if (!mountedRef.current || reqSeq !== reqSeqRef.current) return;
          applyLocalMutationState(next);
          clearBindDrafts();
          setSelection({ type: 'display', id: customId });
          setDetailTab('ports');
          toast({
            title: t(
              'displays.notice.quick_bound',
              { name: customName },
              `Display "${customName}" bound`,
            ),
            tone: 'success',
            duration: 2600,
          });
        } catch (err) {
          const msg = notifyActionError(err, 'displays.bindBatch');
          if (mountedRef.current) setCandidateBindError(msg);
        } finally {
          if (mountedRef.current) setBindingBackendId(null);
        }
        return;
      }

      if (!customName) {
        const msg = t(
          'displays.error.display_name_required',
          { id: candidate.backend_id },
          `Display name is required for ${candidate.backend_id}.`,
        );
        setCandidateBindError(msg);
        toast({ title: msg, tone: 'danger' });
        return;
      }

      const finalName = customName;
      mutationEpochRef.current += 1;
      const reqSeq = ++reqSeqRef.current;
      setBindingBackendId(candidate.backend_id);
      try {
        const prevIds = new Set(state.displays.map((d) => d.id));
        const next = await api.quickBindDisplay({
          display_id: existingDisplayId,
          backend_id: candidate.backend_id,
          name: finalName,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!mountedRef.current || reqSeq !== reqSeqRef.current) return;
        applyLocalMutationState(next);
        clearBindDrafts();
        const newlyAdded = existingDisplayId
          ? next.displays.find((d) => d.id === existingDisplayId)
          : (next.displays.find((d) => !prevIds.has(d.id)) ??
            next.displays[next.displays.length - 1]);
        if (newlyAdded) {
          setSelection({ type: 'display', id: newlyAdded.id });
          setDetailTab('ports');
        }
        toast({
          title: t(
            'displays.notice.quick_bound',
            { name: finalName },
            `Display "${finalName}" bound`,
          ),
          tone: 'success',
          duration: 2600,
        });
      } catch (err) {
        const msg = notifyActionError(err, 'displays.quickBind');
        if (mountedRef.current) setCandidateBindError(msg);
      } finally {
        if (mountedRef.current) setBindingBackendId(null);
      }
    },
    [
      connected,
      state,
      candidateIdDrafts,
      candidateNameDrafts,
      clearBindDrafts,
      applyLocalMutationState,
      syncWorkbenchSilently,
      notifyActionError,
      t,
      toast,
    ],
  );

  const handleBatchOnboard = useCallback(
    async (items: OnboardDraftItem[]) => {
      if (!connected || !state?.can_bind) return;
      setBatchError('');
      const validation = validateOnboardBatch(items, state.displays);
      if (!validation.ok) {
        const msg = t(
          validation.errorKey ?? 'displays.error.batch_empty',
          validation.errorValues,
          validation.errorFallback ?? 'Invalid batch bind request.',
        );
        setBatchError(msg);
        toast({ title: msg, tone: 'danger' });
        return;
      }

      mutationEpochRef.current += 1;
      const reqSeq = ++reqSeqRef.current;
      setBatchBinding(true);
      try {
        const next = await api.bindDisplaysBatch({
          confirmed: true,
          bindings: validation.bindings,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!mountedRef.current || reqSeq !== reqSeqRef.current) return;
        applyLocalMutationState(next);
        clearBindDrafts();
        const firstId = validation.bindings[0]?.display_id;
        if (firstId && next.displays.some((d) => d.id === firstId)) {
          setSelection({ type: 'display', id: firstId });
          setDetailTab('ports');
        }
        toast({
          title: t(
            'displays.notice.batch_bound',
            { count: validation.bindings.length },
            `Bound ${validation.bindings.length} display(s)`,
          ),
          tone: 'success',
          duration: 2600,
        });
      } catch (err) {
        const msg = notifyActionError(err, 'displays.bindBatch');
        if (mountedRef.current) setBatchError(msg);
      } finally {
        if (mountedRef.current) setBatchBinding(false);
      }
    },
    [
      connected,
      state,
      clearBindDrafts,
      applyLocalMutationState,
      syncWorkbenchSilently,
      notifyActionError,
      t,
      toast,
    ],
  );

  const handleRebindExisting = useCallback(
    async (display: DisplayItemView, candidate: DisplayCandidateView) => {
      if (!connected || !state?.can_bind) return;
      const plan = buildRebindOrSwapBindings(display, candidate, state);
      if (!plan) {
        toast({
          title: t(
            'displays.error.rebind_unavailable',
            'Cannot bind this device because the current path is offline or ownership is unknown.',
          ),
          tone: 'danger',
        });
        return;
      }

      mutationEpochRef.current += 1;
      const reqSeq = ++reqSeqRef.current;
      setRebindingDisplayId(display.id);
      try {
        const next = await api.bindDisplaysBatch({
          confirmed: true,
          bindings: plan.bindings,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!mountedRef.current || reqSeq !== reqSeqRef.current) return;
        applyLocalMutationState(next);
        setSidebarSwapDisplayId(null);
        setSelection({ type: 'display', id: display.id });
        toast({
          title:
            plan.kind === 'swap'
              ? t(
                  'displays.notice.swapped',
                  { a: display.name, b: plan.swapWithDisplayId ?? '' },
                  `Swapped display bindings for ${display.name} and ${plan.swapWithDisplayId ?? ''}`,
                )
              : t(
                  'displays.notice.rebound',
                  { name: display.name },
                  `Updated binding for ${display.name}`,
                ),
          tone: 'success',
          duration: 2600,
        });
      } catch (err) {
        notifyActionError(err, 'displays.rebindBatch');
      } finally {
        if (mountedRef.current) setRebindingDisplayId(null);
      }
    },
    [connected, state, applyLocalMutationState, syncWorkbenchSilently, notifyActionError, t, toast],
  );

  const handleSaveScheme = useCallback(async (): Promise<boolean> => {
    if (!selectedDisplay) return false;
    const parsed = parseFormPortInputs();
    if (!parsed) return false;
    mutationEpochRef.current += 1;
    const reqSeq = ++reqSeqRef.current;
    setSavingScheme(true);
    try {
      const next = await api.upsertDisplayScheme(selectedDisplay.id, {
        name: parsed.name || undefined,
        protocol: parsed.protocol,
        vcp_code: parsed.vcpCode,
        value: parsed.value,
      });
      syncWorkbenchSilently();
      if (!mountedRef.current || reqSeq !== reqSeqRef.current) return true;
      applyLocalMutationState(next);
      markFormSaved();
      toast({
        title: t('displays.notice.scheme_saved', 'Input port saved and active'),
        tone: 'success',
        duration: 2400,
      });
      return true;
    } catch (err) {
      const msg = notifyActionError(err, 'displays.saveScheme');
      if (mountedRef.current) setPortFormError(msg);
      return false;
    } finally {
      if (mountedRef.current) setSavingScheme(false);
    }
  }, [
    selectedDisplay,
    parseFormPortInputs,
    markFormSaved,
    setPortFormError,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  ]);

  const presentTestInputError = useCallback(
    (displayId: DisplayID, err: unknown) => {
      const msg = extractErrorMessage(err);
      const copyText = buildErrorCopyText(err, 'displays.testInput');
      const diag = extractDiagnostic(err);
      const rawDetail = diag?.detail?.trim();
      const detail = rawDetail && rawDetail !== msg.trim() ? rawDetail : undefined;
      if (selectedDisplayIdRef.current === displayId) {
        setTestResult({
          display_id: displayId,
          state: 'failed',
          message: msg,
          detail,
        });
      }
      toast({
        title: msg,
        description: detail,
        tone: 'danger',
        copyText,
        duration: 5000,
      });
    },
    [toast],
  );

  // 合并表单输入测试与已保存方案测试的公共请求流程
  const runTestInput = useCallback(
    async (
      displayId: DisplayID,
      key: string,
      payload: Parameters<typeof api.testDisplayInput>[1],
    ) => {
      setTestingKey(key);
      setTestResult(null);
      try {
        const resp = await api.testDisplayInput(displayId, payload);
        const feedback = normalizeTestInputFeedback(
          { ...resp, display_id: resp.display_id || displayId },
          t('displays.test_done', 'Input test completed'),
        );
        if (feedback.state === 'confirmed') {
          syncWorkbenchSilently();
        }
        if (!mountedRef.current || selectedDisplayIdRef.current !== displayId) return;
        setTestResult(feedback);
        toast({
          title: feedback.message,
          description: feedback.detail,
          tone:
            feedback.state === 'failed'
              ? 'danger'
              : feedback.state === 'confirmed'
                ? 'success'
                : 'info',
          duration: feedback.state === 'failed' ? 5000 : 4000,
        });
      } catch (err) {
        if (mountedRef.current) {
          presentTestInputError(displayId, err);
        }
      } finally {
        if (mountedRef.current) setTestingKey(null);
      }
    },
    [presentTestInputError, syncWorkbenchSilently, t, toast],
  );

  const handleTestFormInput = useCallback(async () => {
    if (!selectedDisplay) return;
    const parsed = parseFormPortInputs();
    if (!parsed) return;
    await runTestInput(selectedDisplay.id, 'form', {
      protocol: parsed.protocol,
      vcp_code: parsed.vcpCode,
      value: parsed.value,
    });
  }, [selectedDisplay, parseFormPortInputs, runTestInput]);

  const handleTestSavedScheme = useCallback(
    async (scheme: InputScheme) => {
      if (!selectedDisplay) return;
      await runTestInput(selectedDisplay.id, scheme.id, { scheme_id: scheme.id });
    },
    [selectedDisplay, runTestInput],
  );

  const handleConfirmDeleteScheme = useCallback(async () => {
    if (!selectedDisplay || !deletingScheme) return;
    mutationEpochRef.current += 1;
    const reqSeq = ++reqSeqRef.current;
    setDeleteBusy(true);
    try {
      const next = await api.deleteDisplayScheme(selectedDisplay.id, deletingScheme.id);
      syncWorkbenchSilently();
      if (!mountedRef.current || reqSeq !== reqSeqRef.current) return;
      applyLocalMutationState(next);
      setDeletingScheme(null);
      toast({
        title: t('displays.notice.scheme_deleted', 'Input port scheme deleted'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      notifyActionError(err, 'displays.deleteScheme');
    } finally {
      if (mountedRef.current) setDeleteBusy(false);
    }
  }, [
    selectedDisplay,
    deletingScheme,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  ]);

  // 跨屏汇总方案引用目标（不再过滤他屏），防止删除方案时遗漏跨屏影响
  const schemeTargetsMap = useMemo(() => {
    const map = new Map<string, string[]>();
    if (!state) return map;
    const seenByScheme = new Map<string, Set<string>>();
    for (const target of state.targets) {
      const targetName = target.name || target.id;
      for (const inp of target.inputs) {
        let seen = seenByScheme.get(inp.scheme_id);
        if (!seen) {
          seen = new Set<string>();
          seenByScheme.set(inp.scheme_id, seen);
        }
        if (seen.has(target.id)) continue;
        seen.add(target.id);
        const list = map.get(inp.scheme_id) ?? [];
        list.push(targetName);
        map.set(inp.scheme_id, list);
      }
    }
    return map;
  }, [state]);

  const schemeTargetRefsMap = useMemo(() => {
    const map = new Map<string, SchemeTargetRef[]>();
    if (!state) return map;
    const displayNameMap = new Map(state.displays.map((d) => [d.id, d.name || d.id]));
    for (const target of state.targets) {
      const targetName = target.name || target.id;
      for (const inp of target.inputs) {
        const list = map.get(inp.scheme_id) ?? [];
        list.push({
          targetId: target.id,
          targetName,
          displayId: inp.display_id,
          displayName: displayNameMap.get(inp.display_id) ?? inp.display_id,
        });
        map.set(inp.scheme_id, list);
      }
    }
    return map;
  }, [state]);

  const targetNameMap = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  // 接入未保存草稿守卫（覆盖端口表单脏态与候选/重绑草稿）
  useUnsavedDraftGuard({
    id: 'displays-draft',
    dirty: isPageDirty,
    label: t('displays.title', 'Displays & Calibration'),
    canSave: isPortFormDirty && !isBindDraftDirty && Boolean(selectedDisplay) && connected,
    onSave: async () => {
      if (isBindDraftDirty || !isPortFormDirty || !selectedDisplay) return false;
      return handleSaveScheme();
    },
    onDiscard: () => {
      const target = synced.baseline;
      resetPortForm();
      clearBindDrafts();
      synced.acceptRemote();
      if (target) {
        setActiveConfigBase(target);
        syncSelection(target);
      }
    },
  });

  return {
    daemon,
    platform,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    loadErrorCopyText,
    retryLoad,
    probing,
    scanning,
    bindingBackendId,
    batchBinding,
    rebindingDisplayId,
    savingScheme,
    testingKey,
    testResult,
    deletingScheme,
    setDeletingScheme,
    deleteBusy,
    selection,
    setSelection,
    detailTab,
    setDetailTab,
    candidateNameDrafts,
    setCandidateNameDrafts,
    candidateIdDrafts,
    setCandidateIdDrafts,
    candidateBindError,
    setCandidateBindError,
    batchPanelOpen,
    setBatchPanelOpen,
    batchDrafts,
    setBatchDrafts,
    batchError,
    setBatchError,
    sidebarSwapDisplayId,
    setSidebarSwapDisplayId,
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    isPortFormDirty,
    isPageDirty,
    remoteUpdated: synced.remoteUpdated,
    onReloadRemote: handleReloadRemote,
    onKeepDraft: handleKeepDraft,
    selectedDisplay,
    unclaimedCandidates,
    selectedCandidate,
    schemeTargetsMap,
    schemeTargetRefsMap,
    targetNameMap,
    connected,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    handleBatchOnboard,
    handleRebindExisting,
    applyPresetChip,
    handleProtocolChange,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
  };
}
