import type React from 'react';
import { useCallback, useState } from 'react';
import type { TranslateFn } from '../../context/I18nContext';
import type { ToastInput } from '../../context/ToastContext';
import { api } from '../../lib/api';
import type {
  DisplayCandidateView,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
} from '../../types/api';
import { clearDisplayVcpCache } from '../core/DisplayVcpStrip';
import {
  buildRebindOrSwapBindings,
  type DetailTab,
  defaultCandidateName,
  type OnboardDraftItem,
  type SelectionKind,
  validateOnboardBatch,
} from './helpers';
import type { DisplaysSharedRefs } from './useDisplaysSync';

export interface UseDisplaysBindingParams {
  refs: DisplaysSharedRefs;
  connected: boolean;
  state: DisplaysStateResponse | null;
  selection: SelectionKind;
  setSelection: React.Dispatch<React.SetStateAction<SelectionKind>>;
  setDetailTab: React.Dispatch<React.SetStateAction<DetailTab>>;
  setLiveState: React.Dispatch<React.SetStateAction<DisplaysStateResponse | null>>;
  setActiveConfigBase: React.Dispatch<React.SetStateAction<DisplaysStateResponse | null>>;
  setProbing: React.Dispatch<React.SetStateAction<boolean>>;
  candidateNameDrafts: Record<string, string>;
  candidateIdDrafts: Record<string, string>;
  setCandidateBindError: React.Dispatch<React.SetStateAction<string>>;
  setBatchError: React.Dispatch<React.SetStateAction<string>>;
  setSidebarSwapDisplayId: React.Dispatch<React.SetStateAction<DisplayID | null>>;
  clearBindDrafts: () => void;
  pruneStaleBindDrafts: (next: DisplaysStateResponse) => void;
  syncSelection: (next: DisplaysStateResponse) => void;
  applyLocalMutationState: (next: DisplaysStateResponse) => void;
  syncWorkbenchSilently: () => void;
  notifyActionError: (err: unknown, context: string) => string;
  t: TranslateFn;
  toast: (options: ToastInput) => string;
}

export function useDisplaysBinding({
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
}: UseDisplaysBindingParams) {
  const [scanning, setScanning] = useState(false);
  const [bindingBackendId, setBindingBackendId] = useState<string | null>(null);
  const [batchBinding, setBatchBinding] = useState(false);
  const [rebindingDisplayId, setRebindingDisplayId] = useState<DisplayID | null>(null);

  const handleReprobeAll = useCallback(async () => {
    refs.mutationEpochRef.current += 1;
    const probeSeq = ++refs.reqSeqRef.current;
    setProbing(true);
    try {
      const next = await api.probeAllDisplays(true);
      clearDisplayVcpCache();
      syncWorkbenchSilently();
      if (!refs.mountedRef.current || probeSeq !== refs.reqSeqRef.current) return;
      setLiveState(next);
      if (!refs.isPageDirtyRef.current) {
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
      if (refs.mountedRef.current) setProbing(false);
    }
  }, [
    refs,
    setProbing,
    setLiveState,
    setActiveConfigBase,
    syncSelection,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  ]);

  const handleScan = useCallback(async () => {
    if (!connected || (state !== null && !state.can_scan)) return;
    refs.mutationEpochRef.current += 1;
    const scanSeq = ++refs.reqSeqRef.current;
    setScanning(true);
    try {
      const next = await api.scanDisplays(state?.generation || undefined);
      if (!refs.mountedRef.current || scanSeq !== refs.reqSeqRef.current) return;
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
      if (refs.mountedRef.current) setScanning(false);
    }
  }, [
    connected,
    state,
    refs,
    selection,
    setSelection,
    applyLocalMutationState,
    pruneStaleBindDrafts,
    syncSelection,
    notifyActionError,
    t,
    toast,
  ]);

  const bindCandidateWithCustomId = useCallback(
    async (
      currentState: DisplaysStateResponse,
      candidate: DisplayCandidateView,
      customId: string,
      customName: string,
    ) => {
      const validation = validateOnboardBatch(
        [{ backend_id: candidate.backend_id, display_id: customId, name: customName }],
        currentState.displays,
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
      refs.mutationEpochRef.current += 1;
      const reqSeq = ++refs.reqSeqRef.current;
      setBindingBackendId(candidate.backend_id);
      try {
        const next = await api.bindDisplaysBatch({
          confirmed: true,
          bindings: validation.bindings,
          generation: currentState.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return;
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
        if (refs.mountedRef.current) setCandidateBindError(msg);
      } finally {
        if (refs.mountedRef.current) setBindingBackendId(null);
      }
    },
    [
      refs,
      setCandidateBindError,
      setSelection,
      setDetailTab,
      clearBindDrafts,
      applyLocalMutationState,
      syncWorkbenchSilently,
      notifyActionError,
      t,
      toast,
    ],
  );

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
        await bindCandidateWithCustomId(state, candidate, customId, customName);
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

      refs.mutationEpochRef.current += 1;
      const reqSeq = ++refs.reqSeqRef.current;
      setBindingBackendId(candidate.backend_id);
      try {
        const prevIds = new Set(state.displays.map((d) => d.id));
        const next = await api.quickBindDisplay({
          display_id: existingDisplayId,
          backend_id: candidate.backend_id,
          name: customName,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return;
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
            { name: customName },
            `Display "${customName}" bound`,
          ),
          tone: 'success',
          duration: 2600,
        });
      } catch (err) {
        const msg = notifyActionError(err, 'displays.quickBind');
        if (refs.mountedRef.current) setCandidateBindError(msg);
      } finally {
        if (refs.mountedRef.current) setBindingBackendId(null);
      }
    },
    [
      connected,
      state,
      refs,
      candidateIdDrafts,
      candidateNameDrafts,
      setCandidateBindError,
      bindCandidateWithCustomId,
      setSelection,
      setDetailTab,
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

      refs.mutationEpochRef.current += 1;
      const reqSeq = ++refs.reqSeqRef.current;
      setBatchBinding(true);
      try {
        const next = await api.bindDisplaysBatch({
          confirmed: true,
          bindings: validation.bindings,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return;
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
        if (refs.mountedRef.current) setBatchError(msg);
      } finally {
        if (refs.mountedRef.current) setBatchBinding(false);
      }
    },
    [
      connected,
      state,
      refs,
      setBatchError,
      setSelection,
      setDetailTab,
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

      refs.mutationEpochRef.current += 1;
      const reqSeq = ++refs.reqSeqRef.current;
      setRebindingDisplayId(display.id);
      try {
        const next = await api.bindDisplaysBatch({
          confirmed: true,
          bindings: plan.bindings,
          generation: state.generation || undefined,
        });
        clearDisplayVcpCache();
        syncWorkbenchSilently();
        if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return;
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
        if (refs.mountedRef.current) setRebindingDisplayId(null);
      }
    },
    [
      connected,
      state,
      refs,
      setSidebarSwapDisplayId,
      setSelection,
      applyLocalMutationState,
      syncWorkbenchSilently,
      notifyActionError,
      t,
      toast,
    ],
  );

  return {
    scanning,
    bindingBackendId,
    batchBinding,
    rebindingDisplayId,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    handleBatchOnboard,
    handleRebindExisting,
  };
}
