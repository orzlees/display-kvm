import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  useDaemon,
  useI18n,
  useToastActions,
  useUnsavedDraftGuard,
} from '../../context/AppContext';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import type {
  DisplayCandidateView,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
} from '../../types/api';
import {
  type DetailTab,
  defaultCandidateName,
  isDisplaysConfigEqual,
  overlayDisplaysRuntimeState,
  type SelectionKind,
} from './helpers';
import { useDisplayPortForm } from './useDisplayPortForm';
import { useDisplaysBinding } from './useDisplaysBinding';
import { useDisplaysSchemeActions } from './useDisplaysSchemeActions';
import { type DisplaysSharedRefs, useDisplaysSync } from './useDisplaysSync';

export type { SchemeTargetRef } from './useDisplaysSchemeActions';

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
  const [probing, setProbing] = useState(false);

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

  // 单一真源 ref 集合：仅在主 Hook 创建一次并按引用透传给子 Hook，杜绝双份 ref 与闭包陈旧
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

  const refs = useMemo<DisplaysSharedRefs>(
    () => ({
      autoProbedRef,
      mountedRef,
      reqSeqRef,
      mutationEpochRef,
      offlineEpochRef,
      prevWbVersionRef,
      initialLoadDoneRef,
      selectedDisplayIdRef,
      isPageDirtyRef,
    }),
    [],
  );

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

  const {
    loading,
    loadError,
    loadErrorCopyText,
    syncWorkbenchSilently,
    retryLoad,
    notifyActionError,
  } = useDisplaysSync({
    refs,
    daemonConnected: daemon.connected,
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
  });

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

  const connected = daemon.connected && (state ? state.connected : true);

  const {
    scanning,
    bindingBackendId,
    batchBinding,
    rebindingDisplayId,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    handleBatchOnboard,
    handleRebindExisting,
  } = useDisplaysBinding({
    refs,
    connected,
    state,
    selection,
    setSelection,
    setDetailTab,
    setLiveState,
    setActiveConfigBase,
    setProbing,
    candidateNameDrafts,
    candidateIdDrafts,
    setCandidateBindError,
    setBatchError,
    setSidebarSwapDisplayId,
    clearBindDrafts,
    pruneStaleBindDrafts,
    syncSelection,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  });

  const {
    savingScheme,
    testingKey,
    testResult,
    setTestResult,
    deletingScheme,
    setDeletingScheme,
    deleteBusy,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
    schemeTargetsMap,
    schemeTargetRefsMap,
    targetNameMap,
  } = useDisplaysSchemeActions({
    refs,
    state,
    selectedDisplay,
    parseFormPortInputs,
    markFormSaved,
    setPortFormError,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  });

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
  }, [
    synced,
    pruneStaleBindDrafts,
    syncSelection,
    resetPortForm,
    clearBindDrafts,
    setDeletingScheme,
    setTestResult,
  ]);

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
