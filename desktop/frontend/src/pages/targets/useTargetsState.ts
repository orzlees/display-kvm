import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { useDaemon, useI18n, useNavigation, useToastActions } from '../../context/AppContext';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { api } from '../../lib/api';
import type {
  DisplayID,
  InputScheme,
  TargetID,
  TargetInput,
  TargetPreviewView,
  TargetsStateResponse,
} from '../../types/api';
import {
  BUILT_IN_PORT_PRESETS,
  buildErrorCopyText,
  extractErrorMessage,
  isGenerationConflict,
} from '../core/format';
import {
  type BuiltInPortPreset,
  buildSchemeOptions,
  computePreviewBlockedReasons,
  EMPTY_CONFIG,
  EMPTY_DRAFT,
  extractConfig,
  isDraftEqualToBase,
  isTargetsConfigEqual,
  MAX_TARGET_NAME_LENGTH,
  type PendingConfirmAction,
  sanitizeTargetsDraft,
  type TargetsConfigSnapshot,
  type TargetsDraftSnapshot,
  toDraftSnapshot,
  validateTargetsDraft,
} from './targetsDraftHelpers';
import { useTargetPreviewSession } from './useTargetPreviewSession';
import { type TargetsSharedRefs, useTargetsSync } from './useTargetsSync';

export {
  type DraftGroup,
  type DraftTarget,
  MAX_TARGET_NAME_LENGTH,
  type PendingConfirmAction,
  type PresenceDisplayInfo,
  resolvePresenceDisplay,
} from './targetsDraftHelpers';

export function useTargetsState() {
  const {
    daemon,
    loading: appLoading,
    reconnect,
    startDaemon,
    startingDaemon,
    workbench,
    setWorkbench,
    subscribeResync,
  } = useDaemon();
  const { navigate } = useNavigation();
  const { t } = useI18n();
  const { toast } = useToastActions();

  const [state, setState] = useState<TargetsStateResponse | null>(null);
  const [editBase, setEditBase] = useState<TargetsConfigSnapshot>(EMPTY_CONFIG);
  const [localDraft, setLocalDraft] = useState<TargetsDraftSnapshot>(EMPTY_DRAFT);

  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [confirmAction, setConfirmAction] = useState<PendingConfirmAction>(null);

  // 单一真源 ref 集合：仅在主 Hook 创建一次并按引用透传给子 Hook，杜绝双份 ref 与闭包陈旧
  const mountedRef = useRef(true);
  const localSeqRef = useRef(1);
  const reqSeqRef = useRef(0);
  const mutationEpochRef = useRef(0);
  const offlineEpochRef = useRef(0);
  const daemonConnectedRef = useRef(daemon.connected);
  daemonConnectedRef.current = daemon.connected;
  const lastWbKeyRef = useRef<string | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const remoteCfg = useMemo<TargetsConfigSnapshot>(
    () => (state ? extractConfig(state) : EMPTY_CONFIG),
    [state],
  );

  // isPageDirty 仅比对 localDraft vs editBase，避免远端 baseline 推进后用户撤销修改被锁死为脏态
  const isPageDirty = useMemo(
    () => state !== null && !isDraftEqualToBase(localDraft, editBase),
    [state, localDraft, editBase],
  );
  const isPageDirtyRef = useRef(isPageDirty);
  isPageDirtyRef.current = isPageDirty;

  const refs = useMemo<TargetsSharedRefs>(
    () => ({
      mountedRef,
      reqSeqRef,
      mutationEpochRef,
      offlineEpochRef,
      daemonConnectedRef,
      lastWbKeyRef,
      isPageDirtyRef,
    }),
    [],
  );

  const synced = useSyncedBaseline<TargetsConfigSnapshot>({
    remote: remoteCfg,
    dirty: isPageDirty,
    isEqual: isTargetsConfigEqual,
  });

  // 统一 Effect：用户撤销本地修改使 isPageDirty 归零时，自动将 editBase/localDraft 追平至最新远端 baseline。
  // 必须确认 synced.baseline 已收敛至 remoteCfg，避免首屏加载或保存/重载原子更新同帧内被旧 baseline 覆写。
  useEffect(() => {
    if (!state) return;
    if (
      !isPageDirty &&
      isTargetsConfigEqual(synced.baseline, remoteCfg) &&
      (!isTargetsConfigEqual(editBase, synced.baseline) ||
        !isTargetsConfigEqual(synced.draft, synced.baseline) ||
        editBase.generation !== remoteCfg.generation)
    ) {
      synced.acceptRemote();
      setEditBase({ ...synced.baseline, generation: remoteCfg.generation });
      setLocalDraft(toDraftSnapshot(synced.baseline.targets, synced.baseline.groups));
    }
  }, [state, isPageDirty, remoteCfg, editBase, synced.baseline, synced.draft, synced.acceptRemote]);

  const {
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
  } = useTargetsSync({
    refs,
    daemonConnected: daemon.connected,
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
  });

  const handlePreviewUpdate = useCallback((pv: TargetPreviewView) => {
    setState((prev) => (prev ? { ...prev, preview: pv } : prev));
  }, []);

  const handlePreviewStartResponse = useCallback((next: TargetsStateResponse) => {
    // 发起预览仅应更新服务端运行态视图；保留独立 editBase/localDraft 不被意外覆盖
    setState(next);
  }, []);

  const {
    startingPreviewId,
    queryingPreview,
    pollHalted,
    pollError,
    pollErrorCopyText,
    handleStartPreview: startPreviewSession,
    handleQueryPreview,
  } = useTargetPreviewSession({
    daemonConnected: daemon.connected,
    preview: state?.preview,
    mountedRef,
    onPreviewUpdate: handlePreviewUpdate,
    onPreviewStartResponse: handlePreviewStartResponse,
    t,
    toast,
  });

  const displayNames = useMemo(() => {
    const map = new Map<DisplayID, string>();
    for (const d of state?.displays ?? []) {
      map.set(d.id, d.name || d.id);
    }
    return map;
  }, [state?.displays]);

  const targetNames = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  const presetBySchemeId = useMemo(() => {
    const map = new Map<string, BuiltInPortPreset>();
    for (const p of BUILT_IN_PORT_PRESETS) {
      map.set(p.schemeId, p);
    }
    return map;
  }, []);

  const schemeById = useMemo(() => {
    const map = new Map<string, InputScheme>();
    for (const sc of state?.input_schemes ?? []) {
      map.set(sc.id, sc);
    }
    return map;
  }, [state?.input_schemes]);

  const previewBlockedReasons = useMemo(
    () =>
      computePreviewBlockedReasons({
        targets: localDraft.targets,
        isPageDirty,
        preview: state?.preview,
        startingPreviewId,
        schemeById,
        presetBySchemeId,
        t,
      }),
    [
      localDraft.targets,
      isPageDirty,
      state?.preview,
      startingPreviewId,
      schemeById,
      presetBySchemeId,
      t,
    ],
  );

  const handleStartPreview = useCallback(
    async (targetId: TargetID) => {
      const target = localDraft.targets.find((item) => item.id === targetId);
      if (!target || previewBlockedReasons.has(target._localKey)) {
        return;
      }
      await startPreviewSession(targetId);
    },
    [localDraft.targets, previewBlockedReasons, startPreviewSession],
  );

  const schemeOptions = useMemo<SelectOption[]>(
    () => buildSchemeOptions(state?.input_schemes, t),
    [state?.input_schemes, t],
  );

  const handleAddTarget = useCallback(
    (rawName: string) => {
      setLocalDraft((prev) => {
        const name =
          rawName.trim() ||
          `${t('targets.new_target_prefix', 'Computer')} ${prev.targets.length + 1}`;
        const localKey = `local-target-${localSeqRef.current++}`;
        return {
          ...prev,
          targets: [
            ...prev.targets,
            {
              id: '',
              name: name.slice(0, MAX_TARGET_NAME_LENGTH),
              inputs: [],
              _localKey: localKey,
            },
          ],
        };
      });
      setSaveError('');
    },
    [t],
  );

  const handleUpdateTargetName = useCallback((index: number, nextName: string) => {
    setLocalDraft((prev) => ({
      ...prev,
      targets: prev.targets.map((item, idx) =>
        idx === index ? { ...item, name: nextName } : item,
      ),
    }));
    setSaveError('');
  }, []);

  const handleTargetInputChange = useCallback(
    (targetIndex: number, displayId: DisplayID, schemeId: string) => {
      setLocalDraft((prev) => ({
        ...prev,
        targets: prev.targets.map((item, idx) => {
          if (idx !== targetIndex) return item;
          const filtered: TargetInput[] = item.inputs.filter(
            (inItem) => inItem.display_id !== displayId,
          );
          const nextInputs: TargetInput[] = schemeId
            ? [...filtered, { display_id: displayId, scheme_id: schemeId }]
            : filtered;
          return { ...item, inputs: nextInputs };
        }),
      }));
      setSaveError('');
    },
    [],
  );

  const handleAddGroup = useCallback(
    (rawName: string) => {
      setLocalDraft((prev) => {
        const name =
          rawName.trim() ||
          `${t('targets.new_group', 'New display group')} ${prev.groups.length + 1}`;
        const localKey = `local-group-${localSeqRef.current++}`;
        return {
          ...prev,
          groups: [
            ...prev.groups,
            {
              id: '',
              name: name.slice(0, MAX_TARGET_NAME_LENGTH),
              display_ids: [],
              _localKey: localKey,
            },
          ],
        };
      });
      setSaveError('');
    },
    [t],
  );

  const handleUpdateGroupName = useCallback((index: number, nextName: string) => {
    setLocalDraft((prev) => ({
      ...prev,
      groups: prev.groups.map((item, idx) => (idx === index ? { ...item, name: nextName } : item)),
    }));
    setSaveError('');
  }, []);

  const handleToggleGroupMember = useCallback((groupIndex: number, displayId: DisplayID) => {
    setLocalDraft((prev) => ({
      ...prev,
      groups: prev.groups.map((group, idx) => {
        if (idx !== groupIndex) return group;
        const exists = group.display_ids.includes(displayId);
        const nextIds = exists
          ? group.display_ids.filter((id) => id !== displayId)
          : [...group.display_ids, displayId];
        return { ...group, display_ids: nextIds };
      }),
    }));
    setSaveError('');
  }, []);

  const handleDiscardDraft = useCallback(() => {
    const latest = synced.baseline;
    setEditBase({ ...latest, generation: state?.generation ?? latest.generation });
    setLocalDraft(toDraftSnapshot(latest.targets, latest.groups));
    synced.acceptRemote();
    setSaveError('');
  }, [synced, state?.generation]);

  // 显式点击「保留草稿」后才将 editBase.generation 推进至最新 state.generation，并同步推进 synced.draft
  const handleKeepDraft = useCallback(() => {
    if (state) {
      setEditBase((prev) => ({ ...prev, generation: state.generation }));
    }
    synced.acceptRemote();
  }, [state, synced.acceptRemote]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!state) return false;
    setSaveError('');

    const validDisplayIds = new Set(state.displays.map((d) => d.id));
    const existingSchemeIds = new Set((state.input_schemes ?? []).map((sc) => sc.id));
    const { cleanTargets, cleanGroups, autoSchemes } = sanitizeTargetsDraft(
      localDraft,
      validDisplayIds,
      existingSchemeIds,
      presetBySchemeId,
    );

    const validationError = validateTargetsDraft(cleanTargets, cleanGroups, t);
    if (validationError) {
      setSaveError(validationError);
      toast({ title: validationError, tone: 'danger' });
      return false;
    }

    const epoch = ++mutationEpochRef.current;
    setSaving(true);
    try {
      const next = await api.saveTargets({
        generation: editBase.generation || undefined,
        targets: cleanTargets,
        groups: cleanGroups,
        auto_schemes: autoSchemes.length > 0 ? autoSchemes : undefined,
      });
      if (mountedRef.current && epoch === mutationEpochRef.current) {
        syncAllFromServer(next);
        toast({
          title: t('targets.notice.saved_applied', 'Targets and port mappings saved and applied'),
          tone: 'success',
          duration: 2800,
        });
      }
      syncWorkbenchAfterSave();
      return true;
    } catch (err) {
      const isConflict = isGenerationConflict(err);
      const msg = isConflict
        ? t(
            'targets.notice.generation_conflict',
            'Configuration was updated elsewhere. Review the latest changes and save again.',
          )
        : extractErrorMessage(err);
      const copyText = buildErrorCopyText(err, 'targets.save');
      if (mountedRef.current) {
        setSaveError(msg);
      }
      toast({
        title: msg,
        tone: 'danger',
        copyText,
        copyLabel: t('common.copy_details', 'Copy details'),
        copiedLabel: t('common.copied', 'Copied'),
        copyFailedLabel: t('common.copy_failed', 'Copy failed'),
      });
      // 409 代际冲突保留本地草稿并静默拉取最新基线唤起 RemoteUpdateBanner
      if (isConflict && mountedRef.current) {
        void loadTargets({ silent: true });
      }
      return false;
    } finally {
      if (mountedRef.current) setSaving(false);
    }
  }, [
    state,
    editBase.generation,
    localDraft,
    presetBySchemeId,
    syncAllFromServer,
    syncWorkbenchAfterSave,
    loadTargets,
    t,
    toast,
  ]);

  const handleConfirmDelete = useCallback(() => {
    if (!confirmAction) return;
    if (confirmAction.kind === 'delete-target') {
      setLocalDraft((prev) => ({
        ...prev,
        targets: prev.targets.filter((_, idx) => idx !== confirmAction.targetIndex),
      }));
    } else if (confirmAction.kind === 'delete-group') {
      setLocalDraft((prev) => ({
        ...prev,
        groups: prev.groups.filter((_, idx) => idx !== confirmAction.groupIndex),
      }));
    }
    setSaveError('');
    setConfirmAction(null);
  }, [confirmAction]);

  const connected = daemon.connected && (state ? state.connected : true);

  return {
    daemon,
    navigate,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    loadErrorCopyText,
    staleError,
    staleErrorCopyText,
    retryLoad,
    saving,
    reloading,
    saveError,
    startingPreviewId,
    queryingPreview,
    pollHalted,
    pollError,
    pollErrorCopyText,
    confirmAction,
    setConfirmAction,
    draftTargets: localDraft.targets,
    draftGroups: localDraft.groups,
    dirty: isPageDirty,
    remoteUpdated: synced.remoteUpdated,
    handleKeepDraft,
    dismissRemoteUpdate: synced.dismissRemoteUpdate,
    displayNames,
    targetNames,
    schemeOptions,
    previewBlockedReasons,
    connected,
    handleReload,
    handleAddTarget,
    handleUpdateTargetName,
    handleTargetInputChange,
    handleAddGroup,
    handleUpdateGroupName,
    handleToggleGroupMember,
    handleDiscardDraft,
    handleSaveOneClick,
    handleStartPreview,
    handleQueryPreview,
    handleConfirmDelete,
  };
}
