import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertCircle,
  Check,
  CheckCircle2,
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
import { PageHeader } from '../components/layout/AppShell';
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
import type { SelectOption } from '../components/ui';
import { useApp } from '../context/AppContext';
import { api } from '../lib/api';
import { reconcileAfterCommitApply } from '../lib/commitSync';
import type {
  DisplayID,
  Group,
  GroupID,
  Target,
  TargetID,
  TargetInput,
  TargetsStateResponse,
} from '../types/api';
import { TargetsCommitModal } from './core/TargetsCommitModal';
import { TargetsPreviewCard } from './core/TargetsPreviewCard';
import { extractErrorMessage, formatSchemeLabel } from './core/format';

type PendingConfirmAction =
  | { kind: 'discard' }
  | { kind: 'reload' }
  | { kind: 'delete-group'; group: Group }
  | { kind: 'delete-target'; target: Target }
  | null;

const PREVIEW_POLL_MS = 500;

export function TargetsPage() {
  const { daemon, navigate, t, toast, reconnect } = useApp();

  const [state, setState] = useState<TargetsStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [mutating, setMutating] = useState(false);
  const [validating, setValidating] = useState(false);
  const [validationError, setValidationError] = useState<string>('');
  const [preparing, setPreparing] = useState(false);
  const [applyingCommit, setApplyingCommit] = useState(false);
  const [cancellingCommit, setCancellingCommit] = useState(false);
  const [queryingCommit, setQueryingCommit] = useState(false);
  const [startingPreviewId, setStartingPreviewId] = useState<TargetID | null>(null);
  const [queryingPreview, setQueryingPreview] = useState(false);
  const [confirmAction, setConfirmAction] = useState<PendingConfirmAction>(null);
  const [confirmBusy, setConfirmBusy] = useState(false);
  const [commitModalOpen, setCommitModalOpen] = useState(false);

  // 本地名称输入缓冲，避免每次按键都发 PUT，失焦或回车时即时同步草稿
  const [groupNameDrafts, setGroupNameDrafts] = useState<Record<GroupID, string>>({});
  const [targetNameDrafts, setTargetNameDrafts] = useState<Record<TargetID, string>>({});

  const mountedRef = useRef(true);
  const unmountAbortRef = useRef<AbortController | null>(null);
  useEffect(() => {
    mountedRef.current = true;
    const controller = new AbortController();
    unmountAbortRef.current = controller;
    return () => {
      mountedRef.current = false;
      controller.abort();
    };
  }, []);

  const syncNameDrafts = useCallback((next: TargetsStateResponse) => {
    setGroupNameDrafts(() => {
      const map: Record<GroupID, string> = {};
      for (const g of next.groups) map[g.id] = g.name;
      return map;
    });
    setTargetNameDrafts(() => {
      const map: Record<TargetID, string> = {};
      for (const item of next.targets) map[item.id] = item.name;
      return map;
    });
  }, []);

  const applyState = useCallback(
    (next: TargetsStateResponse) => {
      setState(next);
      syncNameDrafts(next);
    },
    [syncNameDrafts],
  );

  const loadTargets = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const next = await api.getTargets(signal);
        if (signal?.aborted) return;
        applyState(next);
        setValidationError('');
      } catch (err) {
        if (!signal?.aborted) {
          toast({ title: extractErrorMessage(err), tone: 'danger' });
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [applyState, toast],
  );

  useEffect(() => {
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

  const schemeOptions = useMemo<SelectOption[]>(() => {
    const opts: SelectOption[] = [
      {
        value: '',
        label: t('targets.ui.unmapped', 'Unmapped'),
      },
    ];
    for (const scheme of state?.input_schemes ?? []) {
      opts.push({
        value: scheme.id,
        label: formatSchemeLabel(scheme),
      });
    }
    return opts;
  }, [state?.input_schemes, t]);

  const lockedByCommit = Boolean(state?.commit);

  const handleReload = useCallback(async () => {
    setMutating(true);
    try {
      const next = await api.reloadTargets();
      applyState(next);
      setValidationError('');
      toast({
        title: t('targets.notice.reloaded', 'Reloaded configuration from daemon.'),
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setMutating(false);
    }
  }, [applyState, t, toast]);

  const handleAddGroup = useCallback(async () => {
    if (!state) return;
    setMutating(true);
    setValidationError('');
    try {
      const resp = await api.createGroup({
        revision: state.revision,
        name: t('targets.new_group', 'New Group'),
        display_ids: [],
      });
      applyState(resp.state);
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setMutating(false);
    }
  }, [state, applyState, t, toast]);

  const handleToggleGroupMember = useCallback(
    async (group: Group, displayId: DisplayID) => {
      if (!state || lockedByCommit) return;
      const exists = group.display_ids.includes(displayId);
      const nextIds = exists
        ? group.display_ids.filter((id) => id !== displayId)
        : [...group.display_ids, displayId];
      const currentName = groupNameDrafts[group.id] ?? group.name;
      setMutating(true);
      setValidationError('');
      try {
        const next = await api.updateGroup(group.id, {
          revision: state.revision,
          name: currentName,
          display_ids: nextIds,
        });
        applyState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setMutating(false);
      }
    },
    [state, lockedByCommit, groupNameDrafts, applyState, toast],
  );

  const handleCommitGroupName = useCallback(
    async (group: Group) => {
      if (!state || lockedByCommit) return;
      const nextName = (groupNameDrafts[group.id] ?? group.name).trim();
      if (!nextName || nextName === group.name) {
        setGroupNameDrafts((prev) => ({ ...prev, [group.id]: group.name }));
        return;
      }
      setMutating(true);
      setValidationError('');
      try {
        const next = await api.updateGroup(group.id, {
          revision: state.revision,
          name: nextName,
          display_ids: group.display_ids,
        });
        applyState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setMutating(false);
      }
    },
    [state, lockedByCommit, groupNameDrafts, applyState, toast],
  );

  const handleAddTarget = useCallback(async () => {
    if (!state) return;
    setMutating(true);
    setValidationError('');
    try {
      const resp = await api.createTarget({
        revision: state.revision,
        name: t('targets.new_target', 'New Target'),
        inputs: [],
      });
      applyState(resp.state);
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setMutating(false);
    }
  }, [state, applyState, t, toast]);

  const handleCommitTargetName = useCallback(
    async (target: Target) => {
      if (!state || lockedByCommit) return;
      const nextName = (targetNameDrafts[target.id] ?? target.name).trim();
      if (!nextName || nextName === target.name) {
        setTargetNameDrafts((prev) => ({ ...prev, [target.id]: target.name }));
        return;
      }
      setMutating(true);
      setValidationError('');
      try {
        const next = await api.updateTarget(target.id, {
          revision: state.revision,
          name: nextName,
          inputs: target.inputs,
        });
        applyState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setMutating(false);
      }
    },
    [state, lockedByCommit, targetNameDrafts, applyState, toast],
  );

  const handleTargetInputChange = useCallback(
    async (target: Target, displayId: DisplayID, schemeId: string) => {
      if (!state || lockedByCommit) return;
      const filtered: TargetInput[] = target.inputs.filter((inItem) => inItem.display_id !== displayId);
      const nextInputs: TargetInput[] = schemeId
        ? [...filtered, { display_id: displayId, scheme_id: schemeId }]
        : filtered;
      const currentName = targetNameDrafts[target.id] ?? target.name;
      setMutating(true);
      setValidationError('');
      try {
        const next = await api.updateTarget(target.id, {
          revision: state.revision,
          name: currentName,
          inputs: nextInputs,
        });
        applyState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setMutating(false);
      }
    },
    [state, lockedByCommit, targetNameDrafts, applyState, toast],
  );

  const handleValidate = useCallback(async () => {
    setValidating(true);
    setValidationError('');
    try {
      const resp = await api.validateTargets();
      applyState(resp.state);
      toast({
        title: t('targets.notice.valid', 'Draft validation passed.'),
        tone: 'success',
        duration: 2600,
      });
    } catch (err) {
      const msg = extractErrorMessage(err);
      setValidationError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setValidating(false);
    }
  }, [applyState, t, toast]);

  const handlePrepareSave = useCallback(async () => {
    if (!state) return;
    if (state.commit) {
      setCommitModalOpen(true);
      return;
    }
    setPreparing(true);
    setValidationError('');
    try {
      const next = await api.prepareTargets({
        generation: state.generation,
        revision: state.revision,
      });
      applyState(next);
      if (next.commit) {
        setCommitModalOpen(true);
      }
    } catch (err) {
      const msg = extractErrorMessage(err);
      setValidationError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setPreparing(false);
    }
  }, [state, applyState, toast]);

  const handleApplyCommit = useCallback(async () => {
    if (!state?.commit) return;
    setApplyingCommit(true);
    try {
      const next = await api.applyTargets({
        generation: state.generation,
        commit_id: state.commit.id,
        confirmed: true,
      });
      applyState(next);
      // 常驻热重载模式下 Apply 即返回 applied 且连接保持在线（0 次重连瞬时完成）；
      // 仅当旧版后台或真实断连时才走有界只读重连与状态查询兜底（绝不重放 Apply）。
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: next.commit,
        alreadyConnected:
          next.connected &&
          (next.commit?.phase === 'applied' || next.commit?.phase === 'failed'),
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.queryTargetsCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestState) {
        applyState(synced.latestState);
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({
          title: t('targets.commit.applied', 'Configuration saved and applied.'),
          tone: 'success',
        });
        setCommitModalOpen(false);
        await loadTargets();
      } else if (synced.reconnected && synced.commitPhase === 'failed') {
        toast({
          title: synced.latestCommit?.error?.message || t('devices.commit_failed', 'Commit failed'),
          tone: 'danger',
        });
      } else if (!synced.reconnected) {
        toast({
          title: t(
            'devices.notice.reconnecting_pending',
            'Commit submitted; daemon is still restarting. Query status or reconnect shortly.',
          ),
          tone: 'warning',
        });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setApplyingCommit(false);
    }
  }, [state, applyState, reconnect, loadTargets, t, toast]);

  const handleCancelCommit = useCallback(async () => {
    if (!state?.commit) {
      setCommitModalOpen(false);
      return;
    }
    // 取消尚未应用的预备提交，100% 保留当前草稿编辑内容不丢失
    if (state.commit.can_cancel) {
      setCancellingCommit(true);
      try {
        const next = await api.cancelTargetsCommit();
        applyState(next);
        setCommitModalOpen(false);
        toast({
          title: t('targets.notice.draft', 'Save cancelled; draft changes are preserved.'),
          tone: 'info',
          duration: 2600,
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setCancellingCommit(false);
      }
      return;
    }
    setCommitModalOpen(false);
  }, [state?.commit, applyState, t, toast]);

  const handleQueryCommit = useCallback(async () => {
    if (!state?.commit) return;
    setQueryingCommit(true);
    try {
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: state.commit,
        alreadyConnected: daemon.connected && state.connected,
        forceQuery: true,
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.queryTargetsCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestState) {
        applyState(synced.latestState);
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({
          title: t('targets.commit.applied', 'Configuration saved and applied.'),
          tone: 'success',
        });
        setCommitModalOpen(false);
        await loadTargets();
      } else if (synced.reconnected && synced.commitPhase === 'failed') {
        toast({
          title: synced.latestCommit?.error?.message || t('devices.commit_failed', 'Commit failed'),
          tone: 'danger',
        });
      } else if (synced.latestState) {
        toast({ title: t('devices.notice.queried', 'Commit status refreshed.'), tone: 'info' });
      } else if (synced.error) {
        toast({ title: extractErrorMessage(synced.error), tone: 'danger' });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setQueryingCommit(false);
    }
  }, [state?.commit, state?.connected, daemon.connected, applyState, reconnect, loadTargets, t, toast]);

  const handleStartPreview = useCallback(
    async (targetId: TargetID) => {
      setStartingPreviewId(targetId);
      try {
        const next = await api.startTargetPreview(targetId);
        applyState(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setStartingPreviewId(null);
      }
    },
    [applyState, toast],
  );

  const handleQueryPreview = useCallback(async () => {
    setQueryingPreview(true);
    try {
      const pv = await api.getTargetPreviewStatus(state?.preview.session_id);
      setState((prev) => (prev ? { ...prev, preview: pv } : prev));
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setQueryingPreview(false);
    }
  }, [state?.preview.session_id, toast]);

  const handleExecuteConfirmModal = useCallback(async () => {
    if (!confirmAction || !state) return;
    setConfirmBusy(true);
    try {
      if (confirmAction.kind === 'discard') {
        const next = await api.discardTargets();
        applyState(next);
        setValidationError('');
        toast({
          title: t('targets.notice.cancelled', 'All unsaved draft changes discarded.'),
          tone: 'info',
        });
      } else if (confirmAction.kind === 'reload') {
        await handleReload();
      } else if (confirmAction.kind === 'delete-group') {
        const next = await api.deleteGroup(confirmAction.group.id, state.revision);
        applyState(next);
      } else if (confirmAction.kind === 'delete-target') {
        const next = await api.deleteTarget(confirmAction.target.id, state.revision);
        applyState(next);
      }
      setConfirmAction(null);
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setConfirmBusy(false);
    }
  }, [confirmAction, state, applyState, handleReload, t, toast]);

  const connected = (daemon.connected && (state ? state.connected : true)) || applyingCommit;
  const showDraftBar = Boolean(state && (state.dirty || state.commit));

  const confirmModalCopy = useMemo(() => {
    if (!confirmAction) return null;
    switch (confirmAction.kind) {
      case 'discard':
        return {
          title: t('targets.ui.discard', 'Discard Draft Changes?'),
          description: t(
            'targets.confirm_cancel',
            'Discard all unsaved changes and restore the last loaded configuration?',
          ),
          confirmLabel: t('targets.ui.discard', 'Discard Draft'),
          danger: true,
        };
      case 'reload':
        return {
          title: t('common.reload', 'Reload Configuration?'),
          description: t(
            'targets.confirm_reload',
            'Reloading will discard all unsaved draft changes. Continue?',
          ),
          confirmLabel: t('common.reload', 'Reload'),
          danger: true,
        };
      case 'delete-group':
        return {
          title: t('targets.ui.delete_confirm_title', 'Remove Screen Group?'),
          description: `${confirmAction.group.name} — ${t(
            'targets.confirm_remove',
            'Remove this item from your draft? Daemon config updates only after saving.',
          )}`,
          confirmLabel: t('common.remove', 'Remove'),
          danger: true,
        };
      case 'delete-target':
        return {
          title: t('targets.ui.delete_confirm_title', 'Remove Target Host?'),
          description: `${confirmAction.target.name} — ${t(
            'targets.confirm_remove',
            'Remove this item from your draft? Daemon config updates only after saving.',
          )}`,
          confirmLabel: t('common.remove', 'Remove'),
          danger: true,
        };
    }
  }, [confirmAction, t]);

  return (
    <section data-page="targets" className="space-y-5">
      <PageHeader
        title={t('targets.ui.title', 'Groups & Target Hosts')}
        description={t(
          'targets.ui.subtitle',
          'Organize displays into groups, map input schemes per target host, and run 5-second safe previews.',
        )}
        actions={
          <Button
            variant="secondary"
            size="sm"
            loading={mutating}
            disabled={!connected || (state !== null && !state.can_reload)}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
            onClick={() => {
              if (state?.dirty) {
                setConfirmAction({ kind: 'reload' });
              } else {
                void handleReload();
              }
            }}
          >
            {t('common.reload', 'Reload')}
          </Button>
        }
      />

      {loading ? (
        <div className="space-y-4">
          <SkeletonCard lines={3} />
          <SkeletonCard lines={5} />
        </div>
      ) : !connected ? (
        <EmptyState
          icon={<Power className="h-5 w-5" />}
          title={t('targets.wait_connection', 'Waiting for Daemon Connection')}
          description={t(
            'targets.connection_hint',
            'Connect to displaykvmd before editing screen groups and target input mappings.',
          )}
          action={
            <Button variant="primary" onClick={() => void reconnect().catch(() => {})}>
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          }
        />
      ) : !state?.ready ? (
        <EmptyState
          icon={<Layers className="h-5 w-5" />}
          title={t('targets.error_unready', 'Configuration Not Loaded')}
          description={t(
            'targets.connection_hint',
            'Reload configuration from the daemon to start editing.',
          )}
          action={
            <Button variant="primary" onClick={() => void handleReload()}>
              {t('common.reload', 'Reload')}
            </Button>
          }
        />
      ) : (
        <>
          {/* 顶部轻量浮动未保存草稿保存条 */}
          {showDraftBar && (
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
                    {state.commit
                      ? t('targets.view_submission', 'Prepared commit pending confirmation')
                      : t('targets.ui.unsaved_bar', 'You have unsaved draft changes.')}
                  </div>
                  {validationError && (
                    <div className="text-[12px] text-[var(--danger)] flex items-center gap-1 mt-0.5">
                      <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>{validationError}</span>
                    </div>
                  )}
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <Button
                  variant="ghost"
                  size="sm"
                  loading={validating}
                  disabled={lockedByCommit || preparing}
                  icon={<CheckCircle2 className="h-3.5 w-3.5" />}
                  onClick={() => void handleValidate()}
                >
                  {t('common.validate', 'Validate')}
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={preparing || (Boolean(state.commit) && !state.commit?.can_cancel)}
                  icon={<RotateCcw className="h-3.5 w-3.5" />}
                  onClick={() => setConfirmAction({ kind: 'discard' })}
                >
                  {t('targets.ui.discard', 'Discard')}
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  loading={preparing}
                  icon={<Save className="h-3.5 w-3.5" />}
                  onClick={() => void handlePrepareSave()}
                >
                  {state.commit
                    ? t('targets.query', 'Review Commit')
                    : t('targets.ui.save_apply', 'Save & Apply')}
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

          {/* 1. 屏组管理（多选显示器成员胶囊） */}
          <Card padding="md" className="space-y-4">
            <CardHeader
              className="mb-0"
              title={
                <span className="inline-flex items-center gap-2">
                  <Layers className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
                  <span>{t('targets.ui.groups', 'Screen Groups')}</span>
                  <Badge tone="neutral" size="sm">
                    {state.groups.length}
                  </Badge>
                </span>
              }
              description={t(
                'targets.group_description',
                'Select which displays belong to each group; a display can belong to multiple groups.',
              )}
              action={
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={mutating || lockedByCommit}
                  icon={<Plus className="h-3.5 w-3.5" />}
                  onClick={() => void handleAddGroup()}
                >
                  {t('targets.ui.add_group', 'Add Group')}
                </Button>
              }
            />

            {state.groups.length === 0 ? (
              <EmptyState
                compact
                icon={<Layers className="h-4 w-4" />}
                title={t('targets.groups_empty', 'No screen groups yet')}
                description={t(
                  'targets.group_description',
                  'Group multiple monitors together to switch them simultaneously.',
                )}
              />
            ) : (
              <div className="space-y-3">
                {state.groups.map((group) => (
                  <div
                    key={group.id}
                    data-group-card={group.id}
                    className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2.5">
                      <div className="flex items-center gap-2 flex-1 min-w-[200px]">
                        <input
                          type="text"
                          aria-label={`${t('targets.group_name', 'Group Name')} ${group.id}`}
                          className="dk-input max-w-[280px]"
                          value={groupNameDrafts[group.id] ?? group.name}
                          disabled={lockedByCommit}
                          onChange={(ev) =>
                            setGroupNameDrafts((prev) => ({ ...prev, [group.id]: ev.target.value }))
                          }
                          onBlur={() => void handleCommitGroupName(group)}
                          onKeyDown={(ev) => {
                            if (ev.key === 'Enter') {
                              ev.currentTarget.blur();
                            }
                          }}
                        />
                        <Badge tone="neutral" size="sm">
                          {t(
                            'targets.group_count',
                            { count: group.display_ids.length },
                            `${group.display_ids.length} display(s)`,
                          )}
                        </Badge>
                      </div>

                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={mutating || lockedByCommit}
                        aria-label={`${t('targets.remove_group', 'Remove Group')} ${group.name}`}
                        icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                        onClick={() => setConfirmAction({ kind: 'delete-group', group })}
                      />
                    </div>

                    {/* 多选显示器成员胶囊 */}
                    <div className="flex flex-wrap items-center gap-2">
                      {state.displays.length === 0 ? (
                        <span className="text-[12px] text-[var(--text-tertiary)]">
                          {t('targets.displays_empty', 'No displays configured yet.')}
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
                              disabled={mutating || lockedByCommit}
                              onClick={() => void handleToggleGroupMember(group, disp.id)}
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
                                    isOnline ? 'bg-[var(--success-dot)]' : 'bg-[var(--text-tertiary)]',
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

          {/* 2. 目标主机 × 显示器输入映射矩阵 */}
          <Card padding="md" className="space-y-4">
            <CardHeader
              className="mb-0"
              title={
                <span className="inline-flex items-center gap-2">
                  <Monitor className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
                  <span>{t('targets.ui.matrix_title', 'Display Input Mapping Matrix')}</span>
                  <Badge tone="neutral" size="sm">
                    {state.targets.length}
                  </Badge>
                </span>
              }
              description={t(
                'targets.target_description',
                'Select a confirmed input scheme per display for each target host; unmapped displays are never guessed.',
              )}
              action={
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={mutating || lockedByCommit}
                  icon={<Plus className="h-3.5 w-3.5" />}
                  onClick={() => void handleAddTarget()}
                >
                  {t('targets.ui.add_target', 'Add Target')}
                </Button>
              }
            />

            {state.displays.length === 0 ? (
              <EmptyState
                compact
                icon={<Monitor className="h-5 w-5" />}
                title={t('targets.displays_empty', 'No displays configured yet')}
                description={t(
                  'targets.displays_empty_hint',
                  'Bind displays on the Displays page before mapping target inputs.',
                )}
                action={
                  <Button variant="primary" size="sm" onClick={() => navigate('displays')}>
                    {t('workbench.go_displays', 'Configure Displays')}
                  </Button>
                }
              />
            ) : state.targets.length === 0 ? (
              <EmptyState
                compact
                icon={<Layers className="h-5 w-5" />}
                title={t('targets.targets_empty', 'No target hosts yet')}
                description={t(
                  'targets.target_description',
                  'Add a target host (e.g. Work Laptop or Gaming PC) and map its monitor inputs.',
                )}
              />
            ) : (
              <div className="space-y-3" data-testid="targets-matrix">
                {state.targets.map((target) => {
                  const mappedCount = target.inputs.length;
                  const canPreview =
                    !state.dirty &&
                    !lockedByCommit &&
                    mappedCount > 0 &&
                    !state.preview.active &&
                    !state.preview.pending;

                  return (
                    <div
                      key={target.id}
                      data-target-row={target.id}
                      className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2.5">
                        <div className="flex items-center gap-2 flex-1 min-w-[200px]">
                          <input
                            type="text"
                            aria-label={`${t('targets.target_name', 'Target Name')} ${target.id}`}
                            className="dk-input max-w-[280px]"
                            value={targetNameDrafts[target.id] ?? target.name}
                            disabled={lockedByCommit}
                            onChange={(ev) =>
                              setTargetNameDrafts((prev) => ({
                                ...prev,
                                [target.id]: ev.target.value,
                              }))
                            }
                            onBlur={() => void handleCommitTargetName(target)}
                            onKeyDown={(ev) => {
                              if (ev.key === 'Enter') {
                                ev.currentTarget.blur();
                              }
                            }}
                          />
                          <Badge tone={mappedCount > 0 ? 'accent' : 'neutral'} size="sm">
                            {t(
                              'targets.mapped_count',
                              { count: mappedCount },
                              `${mappedCount} mapped`,
                            )}
                          </Badge>
                        </div>

                        <div className="flex items-center gap-2 shrink-0">
                          <Button
                            variant="secondary"
                            size="sm"
                            loading={startingPreviewId === target.id}
                            disabled={!canPreview}
                            title={
                              state.dirty
                                ? t('targets.ui.preview_save_first', 'Save draft changes before previewing.')
                                : undefined
                            }
                            icon={<Play className="h-3.5 w-3.5" />}
                            onClick={() => void handleStartPreview(target.id)}
                          >
                            {t('targets.ui.preview_start', 'Preview 5s')}
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={mutating || lockedByCommit}
                            aria-label={`${t('targets.remove_target', 'Remove Target')} ${target.name}`}
                            icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                            onClick={() => setConfirmAction({ kind: 'delete-target', target })}
                          />
                        </div>
                      </div>

                      {/* 逐屏输入方案 Select 矩阵 */}
                      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                        {state.displays.map((disp) => {
                          const mapping = target.inputs.find((i) => i.display_id === disp.id);
                          const currentSchemeId = mapping?.scheme_id ?? '';
                          const pres = state.presence[disp.id];
                          const isOnline = pres?.available ?? false;

                          const selectId = `target-${target.id}-display-${disp.id}`;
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
                                disabled={mutating || lockedByCommit}
                                placeholder={t('targets.ui.unmapped', 'Unmapped')}
                                options={schemeOptions}
                                onChange={(val) =>
                                  void handleTargetInputChange(target, disp.id, val)
                                }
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

          {/* 确认删除 / 放弃草稿 / 重新读取弹窗（绝不使用 window.confirm） */}
          <ConfirmModal
            open={Boolean(confirmAction && confirmModalCopy)}
            onClose={() => setConfirmAction(null)}
            onConfirm={() => void handleExecuteConfirmModal()}
            title={confirmModalCopy?.title ?? ''}
            description={confirmModalCopy?.description}
            confirmLabel={confirmModalCopy?.confirmLabel}
            cancelLabel={t('common.cancel', 'Cancel')}
            danger={confirmModalCopy?.danger}
            loading={confirmBusy}
          />
        </>
      )}

      {/* 两阶段提交确认弹窗（保持挂载于离线分支外，取消时 100% 保留未保存草稿） */}
      <TargetsCommitModal
        open={commitModalOpen}
        commit={state?.commit}
        groupCount={state?.groups.length ?? 0}
        targetCount={state?.targets.length ?? 0}
        applying={applyingCommit}
        cancelling={cancellingCommit}
        querying={queryingCommit}
        onCancel={() => void handleCancelCommit()}
        onApply={() => void handleApplyCommit()}
        onQuery={() => void handleQueryCommit()}
      />
    </section>
  );
}
