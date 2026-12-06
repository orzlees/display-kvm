import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { api } from '../../lib/api';
import type {
  DisplayID,
  Group,
  InputScheme,
  Target,
  TargetID,
  TargetInput,
  TargetsStateResponse,
} from '../../types/api';
import {
  BUILT_IN_PORT_PRESETS,
  extractErrorMessage,
  formatInputPortValue,
  formatSchemeLabel,
} from '../core/format';

export type PendingConfirmAction =
  | { kind: 'delete-group'; groupIndex: number; group: Group }
  | { kind: 'delete-target'; targetIndex: number; target: Target }
  | null;

export interface DraftTarget extends Target {
  _localKey: string;
}

export interface DraftGroup extends Group {
  _localKey: string;
}

const PREVIEW_POLL_MS = 500;

function toDraftTargets(targets: Target[]): DraftTarget[] {
  return targets.map((item) => ({
    ...item,
    inputs: item.inputs.map((inp) => ({ ...inp })),
    _localKey: item.id,
  }));
}

function toDraftGroups(groups: Group[]): DraftGroup[] {
  return groups.map((item) => ({
    ...item,
    display_ids: [...item.display_ids],
    _localKey: item.id,
  }));
}

function schemeDisplayOptionLabel(
  scheme: InputScheme,
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string,
): string {
  if (scheme.protocol === 'vcp' && (!scheme.vcp_code || scheme.vcp_code === 0x60)) {
    return `${formatInputPortValue(scheme.value, 'vcp', t)} · ${scheme.id}`;
  }
  return formatSchemeLabel(scheme, t);
}

export function useTargetsState() {
  const {
    daemon,
    loading: appLoading,
    navigate,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    setWorkbench,
  } = useApp();

  const [state, setState] = useState<TargetsStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [saving, setSaving] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [startingPreviewId, setStartingPreviewId] = useState<TargetID | null>(null);
  const [queryingPreview, setQueryingPreview] = useState(false);
  const [confirmAction, setConfirmAction] = useState<PendingConfirmAction>(null);

  const [draftTargets, setDraftTargets] = useState<DraftTarget[]>([]);
  const [draftGroups, setDraftGroups] = useState<DraftGroup[]>([]);
  const [dirty, setDirty] = useState(false);
  const [newTargetName, setNewTargetName] = useState('');
  const [newGroupName, setNewGroupName] = useState('');

  const mountedRef = useRef(true);
  const localSeqRef = useRef(1);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const applyServerState = useCallback((next: TargetsStateResponse) => {
    setState(next);
    setDraftTargets(toDraftTargets(next.targets));
    setDraftGroups(toDraftGroups(next.groups));
    setDirty(false);
    setSaveError('');
  }, []);

  const loadTargets = useCallback(
    async (signal?: AbortSignal) => {
      setLoadError('');
      try {
        const next = await api.getTargets(signal);
        if (signal?.aborted || !mountedRef.current) return;
        setLoadError('');
        applyServerState(next);
      } catch (err) {
        if (!signal?.aborted && mountedRef.current) {
          const msg = extractErrorMessage(err);
          setLoadError(msg);
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        if (!signal?.aborted && mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [applyServerState, toast],
  );

  const retryLoad = useCallback(async () => {
    setLoading(true);
    await loadTargets();
  }, [loadTargets]);

  // 等待应用 bootstrap 完成且后台在线后再拉取目标配置，避免初始化阶段
  // daemon.connected 从 false 变为 true 触发双次 GET /api/v1/targets 竞态覆盖用户新建草稿。
  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadTargets(controller.signal);
    return () => controller.abort();
  }, [appLoading, daemon.connected, loadTargets]);

  // 5 秒安全预览进行中时自动轮询后台状态直至终态
  const previewActive = Boolean(state?.preview.active || state?.preview.pending);
  const previewSessionId = state?.preview.session_id;

  useEffect(() => {
    if (!previewActive) return;
    let cancelled = false;
    const poll = async () => {
      try {
        const pv = await api.getTargetPreviewStatus(previewSessionId);
        if (cancelled || !mountedRef.current) return;
        setState((prev) => (prev ? { ...prev, preview: pv } : prev));
      } catch {
        // 轮询出错交由用户手动查询原会话，不重复发起测试
      }
    };
    const timer = window.setInterval(() => {
      void poll();
    }, PREVIEW_POLL_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [previewActive, previewSessionId]);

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
    const map = new Map<string, (typeof BUILT_IN_PORT_PRESETS)[number]>();
    for (const p of BUILT_IN_PORT_PRESETS) {
      map.set(p.schemeId, p);
    }
    return map;
  }, []);

  // 每个单元格下拉列表都同时提供：未映射、所有已有输入方案、以及 5 个内置常用输入口快速预设
  const schemeOptions = useMemo<SelectOption[]>(() => {
    const opts: SelectOption[] = [
      {
        value: '',
        label: t('targets.ui.unmapped_full', '未映射（不切换）'),
      },
    ];
    const existingIds = new Set<string>();
    for (const scheme of state?.input_schemes ?? []) {
      existingIds.add(scheme.id);
      opts.push({
        value: scheme.id,
        label: schemeDisplayOptionLabel(scheme, t),
      });
    }
    for (const preset of BUILT_IN_PORT_PRESETS) {
      if (existingIds.has(preset.schemeId)) continue;
      opts.push({
        value: preset.schemeId,
        label: t(
          'targets.quick_preset_option',
          { label: preset.label },
          `快速选用：${preset.label}`,
        ),
      });
    }
    return opts;
  }, [state?.input_schemes, t]);

  const handleReload = useCallback(async () => {
    setReloading(true);
    try {
      const next = await api.reloadTargets();
      if (!mountedRef.current) return;
      applyServerState(next);
      toast({
        title: t('targets.notice.reloaded', '已从后台重新读取配置'),
        tone: 'info',
        duration: 2400,
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) setReloading(false);
    }
  }, [applyServerState, t, toast]);

  const handleAddTarget = useCallback(() => {
    const name =
      newTargetName.trim() ||
      `${t('targets.new_target_prefix', '电脑')} ${draftTargets.length + 1}`;
    const localKey = `local-target-${localSeqRef.current++}`;
    setDraftTargets((prev) => [
      ...prev,
      {
        id: '',
        name,
        inputs: [],
        _localKey: localKey,
      },
    ]);
    setNewTargetName('');
    setDirty(true);
    setSaveError('');
  }, [newTargetName, draftTargets.length, t]);

  const handleUpdateTargetName = useCallback((index: number, nextName: string) => {
    setDraftTargets((prev) =>
      prev.map((item, idx) => (idx === index ? { ...item, name: nextName } : item)),
    );
    setDirty(true);
    setSaveError('');
  }, []);

  const handleTargetInputChange = useCallback(
    (targetIndex: number, displayId: DisplayID, schemeId: string) => {
      setDraftTargets((prev) =>
        prev.map((item, idx) => {
          if (idx !== targetIndex) return item;
          const filtered: TargetInput[] = item.inputs.filter(
            (inItem) => inItem.display_id !== displayId,
          );
          const nextInputs: TargetInput[] = schemeId
            ? [...filtered, { display_id: displayId, scheme_id: schemeId }]
            : filtered;
          return { ...item, inputs: nextInputs };
        }),
      );
      setDirty(true);
      setSaveError('');
    },
    [],
  );

  const handleAddGroup = useCallback(() => {
    const name =
      newGroupName.trim() || `${t('targets.new_group', '新屏组')} ${draftGroups.length + 1}`;
    const localKey = `local-group-${localSeqRef.current++}`;
    setDraftGroups((prev) => [
      ...prev,
      {
        id: '',
        name,
        display_ids: [],
        _localKey: localKey,
      },
    ]);
    setNewGroupName('');
    setDirty(true);
    setSaveError('');
  }, [newGroupName, draftGroups.length, t]);

  const handleUpdateGroupName = useCallback((index: number, nextName: string) => {
    setDraftGroups((prev) =>
      prev.map((item, idx) => (idx === index ? { ...item, name: nextName } : item)),
    );
    setDirty(true);
    setSaveError('');
  }, []);

  const handleToggleGroupMember = useCallback((groupIndex: number, displayId: DisplayID) => {
    setDraftGroups((prev) =>
      prev.map((group, idx) => {
        if (idx !== groupIndex) return group;
        const exists = group.display_ids.includes(displayId);
        const nextIds = exists
          ? group.display_ids.filter((id) => id !== displayId)
          : [...group.display_ids, displayId];
        return { ...group, display_ids: nextIds };
      }),
    );
    setDirty(true);
    setSaveError('');
  }, []);

  const handleDiscardDraft = useCallback(() => {
    if (!state) return;
    setDraftTargets(toDraftTargets(state.targets));
    setDraftGroups(toDraftGroups(state.groups));
    setDirty(false);
    setSaveError('');
  }, [state]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!state) return false;
    setSaveError('');

    const existingSchemeIds = new Set((state.input_schemes ?? []).map((sc) => sc.id));
    const autoSchemesMap = new Map<string, InputScheme>();

    const cleanTargets: Target[] = draftTargets.map((item) => {
      for (const inp of item.inputs) {
        if (!existingSchemeIds.has(inp.scheme_id) && !autoSchemesMap.has(inp.scheme_id)) {
          const preset = presetBySchemeId.get(inp.scheme_id);
          if (preset) {
            autoSchemesMap.set(preset.schemeId, {
              id: preset.schemeId,
              protocol: preset.protocol,
              vcp_code: preset.vcp_code,
              value: preset.value,
            });
          }
        }
      }
      return {
        id: item.id,
        name: item.name.trim(),
        inputs: item.inputs.map((inp) => ({ ...inp })),
      };
    });

    const cleanGroups: Group[] = draftGroups.map((item) => ({
      id: item.id,
      name: item.name.trim(),
      display_ids: [...item.display_ids],
    }));

    const autoSchemes = Array.from(autoSchemesMap.values());

    setSaving(true);
    try {
      const next = await api.saveTargets({
        generation: state.generation || undefined,
        targets: cleanTargets,
        groups: cleanGroups,
        auto_schemes: autoSchemes.length > 0 ? autoSchemes : undefined,
      });
      if (!mountedRef.current) return true;
      applyServerState(next);
      toast({
        title: t('targets.notice.saved_applied', '目标主机与端口映射已保存并生效'),
        tone: 'success',
        duration: 2800,
      });
      // 同步刷新工作台快照，返回工作台即可直接一键切屏
      void api
        .getWorkbench()
        .then((wb) => {
          if (mountedRef.current) setWorkbench(wb);
        })
        .catch(() => {});
      return true;
    } catch (err) {
      const msg = extractErrorMessage(err);
      setSaveError(msg);
      toast({ title: msg, tone: 'danger' });
      return false;
    } finally {
      if (mountedRef.current) setSaving(false);
    }
  }, [
    state,
    draftTargets,
    draftGroups,
    presetBySchemeId,
    applyServerState,
    setWorkbench,
    t,
    toast,
  ]);

  const handleStartPreview = useCallback(
    async (targetId: TargetID) => {
      setStartingPreviewId(targetId);
      try {
        const next = await api.startTargetPreview(targetId);
        if (!mountedRef.current) return;
        setState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) setStartingPreviewId(null);
      }
    },
    [toast],
  );

  const handleQueryPreview = useCallback(async () => {
    setQueryingPreview(true);
    try {
      const pv = await api.getTargetPreviewStatus(state?.preview.session_id);
      if (!mountedRef.current) return;
      setState((prev) => (prev ? { ...prev, preview: pv } : prev));
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) setQueryingPreview(false);
    }
  }, [state?.preview.session_id, toast]);

  const handleConfirmDelete = useCallback(() => {
    if (!confirmAction) return;
    if (confirmAction.kind === 'delete-target') {
      setDraftTargets((prev) => prev.filter((_, idx) => idx !== confirmAction.targetIndex));
    } else if (confirmAction.kind === 'delete-group') {
      setDraftGroups((prev) => prev.filter((_, idx) => idx !== confirmAction.groupIndex));
    }
    setDirty(true);
    setSaveError('');
    setConfirmAction(null);
  }, [confirmAction]);

  const connected = daemon.connected && (state ? state.connected : true);

  return {
    daemon,
    navigate,
    t,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    retryLoad,
    saving,
    reloading,
    saveError,
    startingPreviewId,
    queryingPreview,
    confirmAction,
    setConfirmAction,
    draftTargets,
    draftGroups,
    dirty,
    newTargetName,
    setNewTargetName,
    newGroupName,
    setNewGroupName,
    displayNames,
    targetNames,
    schemeOptions,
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
