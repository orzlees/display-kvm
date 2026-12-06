import {
  AlertCircle,
  Check,
  Layers,
  Monitor,
  Play,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Trash2,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import type { SelectOption } from '../components/ui';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ConfirmModal,
  EmptyState,
  Select,
  SkeletonCard,
} from '../components/ui';
import { useApp } from '../context/AppContext';
import { api } from '../lib/api';
import type {
  DisplayID,
  Group,
  InputScheme,
  Target,
  TargetID,
  TargetInput,
  TargetsStateResponse,
} from '../types/api';
import {
  BUILT_IN_PORT_PRESETS,
  extractErrorMessage,
  formatInputPortValue,
  formatSchemeLabel,
} from './core/format';
import { TargetsPreviewCard } from './core/TargetsPreviewCard';

type PendingConfirmAction =
  | { kind: 'delete-group'; groupIndex: number; group: Group }
  | { kind: 'delete-target'; targetIndex: number; target: Target }
  | null;

interface DraftTarget extends Target {
  _localKey: string;
}

interface DraftGroup extends Group {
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

function schemeDisplayOptionLabel(scheme: InputScheme): string {
  if (scheme.protocol === 'vcp' && (!scheme.vcp_code || scheme.vcp_code === 0x60)) {
    return `${formatInputPortValue(scheme.value)} · ${scheme.id}`;
  }
  return formatSchemeLabel(scheme);
}

export function TargetsPage() {
  const { daemon, navigate, t, toast, reconnect, startDaemon, startingDaemon, setWorkbench } =
    useApp();

  const [state, setState] = useState<TargetsStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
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
      try {
        const next = await api.getTargets(signal);
        if (signal?.aborted || !mountedRef.current) return;
        applyServerState(next);
      } catch (err) {
        if (!signal?.aborted && mountedRef.current) {
          toast({ title: extractErrorMessage(err), tone: 'danger' });
        }
      } finally {
        if (!signal?.aborted && mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [applyServerState, toast],
  );

  useEffect(() => {
    void daemon.connected;
    const controller = new AbortController();
    void loadTargets(controller.signal);
    return () => controller.abort();
  }, [loadTargets, daemon.connected]);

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
        label: schemeDisplayOptionLabel(scheme),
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

  const handleSaveOneClick = useCallback(async () => {
    if (!state) return;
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
      if (!mountedRef.current) return;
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
    } catch (err) {
      const msg = extractErrorMessage(err);
      setSaveError(msg);
      toast({ title: msg, tone: 'danger' });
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

  return (
    <section data-page="targets" className="space-y-5">
      <PageHeader
        title={t('targets.ui.title', 'Targets & Groups')}
        description={t(
          'targets.ui.subtitle',
          '为每台电脑创建切换目标并指定各显示器对应的输入口；支持直接选用常用接口，一键保存立即生效。',
        )}
        actions={
          connected ? (
            <div className="flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                loading={reloading}
                disabled={saving}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
                onClick={() => void handleReload()}
              >
                {t('common.reload', 'Reload')}
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={saving}
                disabled={!dirty && !saveError}
                icon={<Save className="h-3.5 w-3.5" />}
                onClick={() => void handleSaveOneClick()}
              >
                {t('targets.ui.save_apply', '保存生效')}
              </Button>
            </div>
          ) : undefined
        }
      />

      {loading ? (
        <div className="space-y-4">
          <SkeletonCard lines={4} />
          <SkeletonCard lines={3} />
        </div>
      ) : !connected ? (
        <EmptyState
          icon={<Power className="h-5 w-5" />}
          title={t('targets.wait_connection', 'Waiting for Daemon Connection')}
          description={t(
            'targets.connection_hint',
            '启动后台服务后，即可配置电脑目标和每块显示器对应的输入口。',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', '一键启动后台服务')}
            </Button>
          }
          secondaryAction={
            <Button variant="secondary" onClick={() => void reconnect().catch(() => {})}>
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          }
        />
      ) : !state?.ready ? (
        <EmptyState
          icon={<Layers className="h-5 w-5" />}
          title={t('targets.error_unready', 'Configuration Not Loaded')}
          description={t('targets.connection_hint', '重新读取后台配置后即可开始编辑。')}
          action={
            <Button variant="primary" onClick={() => void handleReload()}>
              {t('common.reload', 'Reload')}
            </Button>
          }
        />
      ) : (
        <>
          {/* 未保存草稿浮条：一键保存生效（0 提交弹窗，0 勾选框） */}
          {(dirty || saveError) && (
            <div
              data-testid="draft-save-bar"
              className="sticky top-0 z-20 flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-lg)] border border-[var(--warning-border)] bg-[var(--bg-surface)]/95 backdrop-blur-md px-4 py-2.5 shadow-[var(--shadow-md)]"
            >
              <div className="flex items-center gap-2.5 min-w-0">
                <span
                  aria-hidden="true"
                  className="h-2 w-2 rounded-full bg-[var(--warning-dot)] shrink-0 animate-pulse"
                />
                <div className="min-w-0">
                  <div className="text-[13px] font-medium text-[var(--text-primary)]">
                    {t(
                      'targets.ui.unsaved_bar',
                      '有未保存的更改，点击「保存生效」即可立即更新工作台。',
                    )}
                  </div>
                  {saveError && (
                    <div className="text-[12px] text-[var(--danger)] flex items-center gap-1 mt-0.5">
                      <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>{saveError}</span>
                    </div>
                  )}
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={saving}
                  icon={<RotateCcw className="h-3.5 w-3.5" />}
                  onClick={handleDiscardDraft}
                >
                  {t('targets.ui.discard', '放弃更改')}
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  loading={saving}
                  icon={<Save className="h-3.5 w-3.5" />}
                  onClick={() => void handleSaveOneClick()}
                >
                  {t('targets.ui.save_apply', '保存生效')}
                </Button>
              </div>
            </div>
          )}

          {/* 5 秒安全预览实时倒计时与恢复状态反馈卡片 */}
          <TargetsPreviewCard
            preview={state.preview}
            displayNames={displayNames}
            targetNames={targetNames}
            querying={queryingPreview}
            onQuery={() => void handleQueryPreview()}
          />

          {/* 1. 目标主机 × 显示器输入映射矩阵（核心功能置顶） */}
          <Card padding="md" className="space-y-4">
            <CardHeader
              className="mb-0"
              title={
                <span className="inline-flex items-center gap-2">
                  <Monitor className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
                  <span>{t('targets.ui.matrix_title', '电脑目标与输入口映射')}</span>
                  <Badge tone="neutral" size="sm">
                    {draftTargets.length}
                  </Badge>
                </span>
              }
              description={t(
                'targets.matrix_guide',
                '每一行代表一台电脑，选择切换到该电脑时每块显示器要切换到的输入口；留空表示不改动该屏',
              )}
            />

            {/* 内联快捷添加电脑目标 */}
            <div className="flex flex-wrap items-center gap-2" data-testid="quick-add-target">
              <input
                type="text"
                aria-label={t('targets.new_target_input', '新电脑名称')}
                className="dk-input max-w-[280px]"
                placeholder={t(
                  'targets.new_target_placeholder',
                  '输入电脑名称，如：MacBook / Windows PC',
                )}
                value={newTargetName}
                onChange={(ev) => setNewTargetName(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === 'Enter') {
                    ev.preventDefault();
                    handleAddTarget();
                  }
                }}
              />
              <Button
                variant="secondary"
                size="sm"
                disabled={saving}
                icon={<Plus className="h-3.5 w-3.5" />}
                onClick={handleAddTarget}
              >
                {t('targets.ui.add_target', '添加电脑目标')}
              </Button>
            </div>

            {state.displays.length === 0 ? (
              <EmptyState
                compact
                icon={<Monitor className="h-5 w-5" />}
                title={t('targets.displays_empty', '尚未绑定任何显示器')}
                description={t(
                  'targets.displays_empty_hint',
                  '请先前往「显示器」页一键纳管物理显示器，再回到这里设置每台电脑对应的输入口。',
                )}
                action={
                  <Button variant="primary" size="sm" onClick={() => navigate('displays')}>
                    {t('workbench.go_displays', '前往绑定显示器')}
                  </Button>
                }
              />
            ) : draftTargets.length === 0 ? (
              <EmptyState
                compact
                icon={<Layers className="h-5 w-5" />}
                title={t('targets.targets_empty', '尚未添加电脑目标')}
                description={t(
                  'targets.target_description',
                  '在上方输入电脑名称（如 MacBook 或台式机）并点击「添加电脑目标」，然后为每块显示器选择输入口。',
                )}
              />
            ) : (
              <div className="space-y-3" data-testid="targets-matrix">
                {draftTargets.map((target, targetIdx) => {
                  const mappedCount = target.inputs.length;
                  const canPreview =
                    !dirty &&
                    Boolean(target.id) &&
                    mappedCount > 0 &&
                    !state.preview.active &&
                    !state.preview.pending;

                  return (
                    <div
                      key={target._localKey}
                      data-target-row={target.id || target._localKey}
                      className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2.5">
                        <div className="flex items-center gap-2 flex-1 min-w-[200px]">
                          <input
                            type="text"
                            aria-label={`${t('targets.target_name', 'Target Name')} ${target.id || target._localKey}`}
                            className="dk-input max-w-[280px]"
                            value={target.name}
                            onChange={(ev) => handleUpdateTargetName(targetIdx, ev.target.value)}
                          />
                          <Badge tone={mappedCount > 0 ? 'accent' : 'neutral'} size="sm">
                            {t(
                              'targets.mapped_count',
                              { count: mappedCount },
                              `${mappedCount} 台已映射`,
                            )}
                          </Badge>
                        </div>

                        <div className="flex items-center gap-2 shrink-0">
                          {target.id && (
                            <Button
                              variant="secondary"
                              size="sm"
                              loading={startingPreviewId === target.id}
                              disabled={!canPreview}
                              title={
                                dirty
                                  ? t('targets.ui.preview_save_first', '请先保存生效后再发起预览')
                                  : undefined
                              }
                              icon={<Play className="h-3.5 w-3.5" />}
                              onClick={() => void handleStartPreview(target.id)}
                            >
                              {t('targets.ui.preview_start', 'Preview 5s')}
                            </Button>
                          )}
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={saving}
                            aria-label={`${t('targets.remove_target', 'Remove Target')} ${target.name}`}
                            icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                            onClick={() =>
                              setConfirmAction({
                                kind: 'delete-target',
                                targetIndex: targetIdx,
                                target,
                              })
                            }
                          />
                        </div>
                      </div>

                      {/* 逐屏输入口下拉选择矩阵（始终包含内置常用接口快速预设） */}
                      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                        {state.displays.map((disp) => {
                          const mapping = target.inputs.find((i) => i.display_id === disp.id);
                          const currentSchemeId = mapping?.scheme_id ?? '';
                          const pres = state.presence[disp.id];
                          const isOnline = pres?.available ?? false;

                          const selectId = `target-${target._localKey}-display-${disp.id}`;
                          return (
                            <div
                              key={disp.id}
                              className="rounded-[var(--radius-sm)] bg-[var(--bg-surface)] border border-[var(--border-subtle)] p-2.5 space-y-1.5"
                            >
                              <div className="flex items-center justify-between gap-2 text-[12px]">
                                <label
                                  htmlFor={selectId}
                                  className="font-medium text-[var(--text-primary)] truncate"
                                >
                                  {disp.name}
                                </label>
                                <span
                                  role="img"
                                  aria-label={isOnline ? 'online' : 'offline'}
                                  className={[
                                    'h-2 w-2 rounded-full shrink-0',
                                    isOnline
                                      ? 'bg-[var(--success-dot)]'
                                      : pres?.stale
                                        ? 'bg-[var(--warning-dot)]'
                                        : 'bg-[var(--text-tertiary)]',
                                  ].join(' ')}
                                />
                              </div>
                              <Select
                                id={selectId}
                                value={currentSchemeId}
                                disabled={saving}
                                placeholder={t('targets.ui.unmapped_full', '未映射（不切换）')}
                                options={schemeOptions}
                                onChange={(val) => handleTargetInputChange(targetIdx, disp.id, val)}
                              />
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </Card>

          {/* 2. 可选屏组管理 */}
          <Card padding="md" className="space-y-4">
            <CardHeader
              className="mb-0"
              title={
                <span className="inline-flex items-center gap-2">
                  <Layers className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
                  <span>{t('targets.ui.groups', '屏组（可选）')}</span>
                  <Badge tone="neutral" size="sm">
                    {draftGroups.length}
                  </Badge>
                </span>
              }
              description={t(
                'targets.group_optional_guide',
                '有多块显示器需要一键同步切换时使用；单屏可忽略',
              )}
              action={
                <div className="flex items-center gap-2">
                  <input
                    type="text"
                    aria-label={t('targets.new_group_input', '新屏组名称')}
                    className="dk-input w-[180px]"
                    placeholder={t('targets.new_group_placeholder', '屏组名，如：双屏桌面')}
                    value={newGroupName}
                    onChange={(ev) => setNewGroupName(ev.target.value)}
                    onKeyDown={(ev) => {
                      if (ev.key === 'Enter') {
                        ev.preventDefault();
                        handleAddGroup();
                      }
                    }}
                  />
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={saving}
                    icon={<Plus className="h-3.5 w-3.5" />}
                    onClick={handleAddGroup}
                  >
                    {t('targets.ui.add_group', '新建屏组')}
                  </Button>
                </div>
              }
            />

            {draftGroups.length > 0 && (
              <div className="space-y-3">
                {draftGroups.map((group, groupIdx) => (
                  <div
                    key={group._localKey}
                    data-group-card={group.id || group._localKey}
                    className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2.5">
                      <div className="flex items-center gap-2 flex-1 min-w-[200px]">
                        <input
                          type="text"
                          aria-label={`${t('targets.group_name', 'Group Name')} ${group.id || group._localKey}`}
                          className="dk-input max-w-[280px]"
                          value={group.name}
                          onChange={(ev) => handleUpdateGroupName(groupIdx, ev.target.value)}
                        />
                        <Badge tone="neutral" size="sm">
                          {t(
                            'targets.group_count',
                            { count: group.display_ids.length },
                            `${group.display_ids.length} 台显示器`,
                          )}
                        </Badge>
                      </div>

                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={saving}
                        aria-label={`${t('targets.remove_group', 'Remove Group')} ${group.name}`}
                        icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                        onClick={() =>
                          setConfirmAction({
                            kind: 'delete-group',
                            groupIndex: groupIdx,
                            group,
                          })
                        }
                      />
                    </div>

                    {/* 多选显示器成员胶囊 */}
                    <div className="flex flex-wrap items-center gap-2">
                      {state.displays.length === 0 ? (
                        <span className="text-[12px] text-[var(--text-tertiary)]">
                          {t('targets.displays_empty', '尚未配置显示器')}
                        </span>
                      ) : (
                        state.displays.map((disp) => {
                          const included = group.display_ids.includes(disp.id);
                          const pres = state.presence[disp.id];
                          const isOnline = pres?.available ?? false;
                          return (
                            <button
                              key={disp.id}
                              type="button"
                              aria-pressed={included}
                              disabled={saving}
                              onClick={() => handleToggleGroupMember(groupIdx, disp.id)}
                              className={[
                                'inline-flex items-center gap-1.5 px-3 py-1.5 rounded-[var(--radius-pill)] border text-[12px] font-medium transition-colors cursor-pointer',
                                'disabled:opacity-50 disabled:cursor-not-allowed',
                                included
                                  ? 'bg-[var(--accent-soft)] border-[var(--accent)] text-[var(--accent)]'
                                  : 'bg-[var(--bg-surface)] border-[var(--border-default)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]',
                              ].join(' ')}
                            >
                              {included ? (
                                <Check className="h-3 w-3 shrink-0" aria-hidden="true" />
                              ) : (
                                <span
                                  aria-hidden="true"
                                  className={[
                                    'h-1.5 w-1.5 rounded-full shrink-0',
                                    isOnline
                                      ? 'bg-[var(--success-dot)]'
                                      : 'bg-[var(--text-tertiary)]',
                                  ].join(' ')}
                                />
                              )}
                              <span>{disp.name}</span>
                            </button>
                          );
                        })
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Card>

          {/* 删除目标 / 屏组保留二次确认弹窗 */}
          <ConfirmModal
            open={confirmAction !== null}
            onClose={() => setConfirmAction(null)}
            onConfirm={handleConfirmDelete}
            title={
              confirmAction?.kind === 'delete-group'
                ? t('targets.remove_group', '移除屏组？')
                : t('targets.remove_target', '移除电脑目标？')
            }
            description={
              confirmAction
                ? `${confirmAction.kind === 'delete-group' ? confirmAction.group.name : confirmAction.target.name} — ${t(
                    'targets.confirm_remove',
                    '从草稿中移除此项目？点击「保存生效」后更新后台配置。',
                  )}`
                : undefined
            }
            confirmLabel={t('common.remove', 'Remove')}
            cancelLabel={t('common.cancel', 'Cancel')}
            danger
          />
        </>
      )}
    </section>
  );
}
