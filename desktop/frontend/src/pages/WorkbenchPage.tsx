import { useCallback, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Check,
  CheckCircle2,
  Copy,
  Eye,
  Layers,
  LayoutGrid,
  Loader2,
  Monitor,
  Power,
  RefreshCw,
  Settings,
  Terminal,
  WifiOff,
} from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import { Badge, Button, Card, EmptyState, SkeletonCard } from '../components/ui';
import type { BadgeTone } from '../components/ui';
import { useApp } from '../context/AppContext';
import { api } from '../lib/api';
import type {
  AppResultView,
  DisplayID,
  WorkbenchDisplay,
  WorkbenchGroup,
  WorkbenchTargetCard,
} from '../types/api';
import { DisplayVcpStrip } from './core/DisplayVcpStrip';
import {
  copyToClipboard,
  extractErrorMessage,
  fallbackStartCommand,
  formatShortTime,
} from './core/format';

function resultTone(result: AppResultView): BadgeTone {
  if (result.manualConfirmed) return 'success';
  switch (result.state) {
    case 'confirmed':
      return 'success';
    case 'sent':
      return 'accent';
    case 'waiting':
    case 'accepted':
      return 'warning';
    case 'failed':
      return 'danger';
    case 'unknown':
      return 'warning';
    default:
      return result.tone === 'error' ? 'danger' : result.tone === 'success' ? 'success' : 'neutral';
  }
}

function canConfirmResult(result: AppResultView, requestId: string): boolean {
  if (!requestId || result.manualConfirmed) return false;
  if (result.state === 'failed' || result.state === 'waiting') return false;
  return (
    result.state === 'sent' ||
    result.state === 'confirmed' ||
    result.state === 'unknown' ||
    Boolean(result.sentAt)
  );
}

interface SwitchCardItemProps {
  card: WorkbenchTargetCard;
  scopeKey: string;
  isActive: boolean;
  isSending: boolean;
  busy: boolean;
  results: AppResultView[];
  requestId: string;
  confirmingDisplayId: DisplayID | null;
  onSwitch: () => void;
  onConfirm: (displayId: DisplayID) => void;
}

function SwitchTargetCard({
  card,
  scopeKey,
  isActive,
  isSending,
  busy,
  results,
  requestId,
  confirmingDisplayId,
  onSwitch,
  onConfirm,
}: SwitchCardItemProps) {
  const { t } = useApp();
  const disabled = !card.ready || busy || isSending;
  const hasResults = isActive && results.length > 0;
  const allConfirmed = hasResults && results.every((r) => r.manualConfirmed || r.state === 'confirmed');
  const anyFailed = hasResults && results.some((r) => r.state === 'failed');
  const anySent = hasResults && results.some((r) => r.state === 'sent' || r.state === 'unknown');

  const statusBadge = isSending ? (
    <Badge tone="accent" dot pulse size="sm">
      {t('workbench.switching', 'Switching…')}
    </Badge>
  ) : !card.ready ? (
    <Badge tone="neutral" size="sm">
      {t('workbench.blocked', 'Unavailable')}
    </Badge>
  ) : anyFailed ? (
    <Badge tone="danger" dot size="sm">
      {t('app.result.failed', 'Failed')}
    </Badge>
  ) : allConfirmed ? (
    <Badge tone="success" dot size="sm">
      {t('app.result.confirmed', 'Confirmed')}
    </Badge>
  ) : anySent ? (
    <Badge tone="accent" dot size="sm">
      {t('app.result.sent', 'Sent')}
    </Badge>
  ) : isActive ? (
    <Badge tone="accent" dot size="sm">
      {t('overview.selected', 'Selected')}
    </Badge>
  ) : (
    <Badge tone="success" size="sm">
      {t('workbench.ready', 'Ready')}
    </Badge>
  );

  return (
    <div
      data-switch-card={scopeKey}
      className={[
        'group relative flex flex-col rounded-[var(--radius-lg)] border transition-all duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
        'bg-[var(--bg-surface)] shadow-[var(--shadow-sm)]',
        isSending
          ? 'border-[var(--accent)] ring-2 ring-[var(--accent-soft)]'
          : isActive
            ? 'border-[var(--accent)] ring-1 ring-[var(--accent-border)] bg-[var(--accent-soft)]/25'
            : 'border-[var(--border-default)]',
        !disabled ? 'hover:border-[var(--border-strong)] hover:shadow-[var(--shadow-md)]' : 'opacity-75',
      ].join(' ')}
    >
      <button
        type="button"
        disabled={disabled}
        onClick={onSwitch}
        aria-busy={isSending || undefined}
        className={[
          'w-full text-left p-4 flex flex-col gap-2.5 rounded-[var(--radius-lg)]',
          'transition-transform duration-[var(--duration-fast)]',
          disabled ? 'cursor-not-allowed' : 'cursor-pointer active:scale-[0.99]',
        ].join(' ')}
      >
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 flex-1">
            <div className="text-[14.5px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
              {card.target_name}
            </div>
            <div className="mt-0.5 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
              {t('targets.group_count', { count: card.display_count }, `${card.display_count} display(s)`)}
            </div>
          </div>
          <div className="shrink-0 flex items-center gap-1.5">
            {statusBadge}
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 pt-1">
          <span className="text-[12px] text-[var(--text-secondary)] truncate">
            {!card.ready && card.blocked_reason
              ? card.blocked_reason
              : isSending
                ? t('app.switch.waiting', 'Waiting for switch result…')
                : t('workbench.switch_to', { target: card.target_name }, `Switch to ${card.target_name}`)}
          </span>
          <span
            aria-hidden="true"
            className={[
              'flex h-6 w-6 items-center justify-center rounded-full shrink-0 transition-colors',
              isSending
                ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                : !disabled
                  ? 'bg-[var(--bg-control)] text-[var(--text-secondary)] group-hover:bg-[var(--accent)] group-hover:text-[var(--text-inverse)]'
                  : 'bg-[var(--bg-control)] text-[var(--text-tertiary)]',
            ].join(' ')}
          >
            {isSending ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <ArrowRight className="h-3.5 w-3.5" />
            )}
          </span>
        </div>
      </button>

      {hasResults && (
        <div className="px-4 pb-3.5 pt-2.5 border-t border-[var(--border-subtle)] space-y-2">
          {results.map((res) => {
            const showConfirm = canConfirmResult(res, requestId);
            const hasObservedVal = res.observation !== undefined && typeof res.observation.value === 'number';
            return (
              <div
                key={res.displayID}
                className="flex flex-wrap items-center justify-between gap-2 text-[12px]"
              >
                <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                  <Badge tone={resultTone(res)} size="sm" dot>
                    {res.name || res.displayID}: {res.label || res.state}
                  </Badge>
                  {hasObservedVal && (
                    <span className="text-[11px] font-mono text-[var(--text-tertiary)] tabular-nums">
                      #{res.observation!.value}
                    </span>
                  )}
                  {res.sentAt && (
                    <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums">
                      {formatShortTime(res.sentAt)}
                    </span>
                  )}
                </div>

                {res.manualConfirmed ? (
                  <span className="inline-flex items-center gap-1 text-[11.5px] font-medium text-[var(--success)]">
                    <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('workbench.picture_confirmed', 'Picture Confirmed')}
                  </span>
                ) : showConfirm ? (
                  <Button
                    variant="secondary"
                    size="sm"
                    loading={confirmingDisplayId === res.displayID}
                    icon={<Eye className="h-3 w-3" />}
                    onClick={() => onConfirm(res.displayID)}
                  >
                    {t('workbench.confirm_picture', 'I see the picture')}
                  </Button>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function WorkbenchPage() {
  const {
    loading,
    platform,
    daemon,
    workbench,
    setWorkbench,
    navigate,
    t,
    refresh,
    reconnect,
    toast,
  } = useApp();

  const [reconnecting, setReconnecting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [submittingKey, setSubmittingKey] = useState<string | null>(null);
  const [confirmingDisplayId, setConfirmingDisplayId] = useState<DisplayID | null>(null);

  const view = workbench?.view;
  const groups = workbench?.groups ?? [];
  const displays = workbench?.displays ?? [];
  const startCommands = useMemo(() => {
    if (workbench?.start_commands && workbench.start_commands.length > 0) {
      return workbench.start_commands;
    }
    return [fallbackStartCommand(platform)];
  }, [workbench?.start_commands, platform]);

  const handleReconnect = useCallback(async () => {
    setReconnecting(true);
    try {
      await reconnect();
    } catch {
      // AppContext 已通过 toast 提示失败详情
    } finally {
      setReconnecting(false);
    }
  }, [reconnect]);

  const handleRefresh = useCallback(async () => {
    setRefreshing(true);
    try {
      await refresh();
    } catch {
      // AppContext 已通过 toast 提示失败详情
    } finally {
      setRefreshing(false);
    }
  }, [refresh]);

  const handleCopyCommand = useCallback(
    async (cmd: string) => {
      const ok = await copyToClipboard(cmd);
      if (ok) {
        setCopiedCmd(true);
        toast({ title: t('common.copied', 'Copied'), tone: 'success', duration: 2200 });
        window.setTimeout(() => setCopiedCmd(false), 2000);
      } else {
        toast({ title: t('common.copy', 'Copy failed'), tone: 'warning' });
      }
    },
    [t, toast],
  );

  const handleSwitch = useCallback(
    async (
      key: string,
      payload: { kind: 'group' | 'display'; group_id?: string; display_id?: string; target_id: string },
    ) => {
      if (!view) return;
      setSubmittingKey(key);
      try {
        const next = await api.switchInput({
          ...payload,
          generation: view.generation,
        });
        setWorkbench(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setSubmittingKey(null);
      }
    },
    [view, setWorkbench, toast],
  );

  const handleConfirmPicture = useCallback(
    async (displayId: DisplayID) => {
      if (!view?.requestID) return;
      setConfirmingDisplayId(displayId);
      try {
        const next = await api.confirmSwitch({
          request_id: view.requestID,
          display_id: displayId,
        });
        setWorkbench(next);
        toast({
          title: t('workbench.picture_confirmed', 'Picture Confirmed'),
          tone: 'success',
          duration: 2400,
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setConfirmingDisplayId(null);
      }
    },
    [view?.requestID, setWorkbench, toast, t],
  );

  const displayNameMap = useMemo(() => {
    const map = new Map<DisplayID, WorkbenchDisplay>();
    for (const d of displays) {
      map.set(d.id, d);
    }
    return map;
  }, [displays]);

  const groupsWithTargets = useMemo(
    () => groups.filter((g) => g.targets.length > 0),
    [groups],
  );
  const hasAnyTargets =
    groupsWithTargets.length > 0 || displays.some((d) => d.targets.length > 0);

  // 判定最新切换结果是否已内联展示于某张激活卡片上，未命中时兜底展示独立结果条（如热键/CLI 触发的切换）
  const activeSelectionMatchesCard = useMemo(() => {
    if (!view || view.results.length === 0) return false;
    const sel = view.selection;
    if (sel.kind === 'group') {
      return groupsWithTargets.some(
        (g) => g.id === sel.groupID && g.targets.some((c) => c.target_id === sel.targetID),
      );
    }
    if (sel.kind === 'display') {
      return displays.some(
        (d) => d.id === sel.displayID && d.targets.some((c) => c.target_id === sel.targetID),
      );
    }
    return false;
  }, [view, groupsWithTargets, displays]);

  const resultsForGroup = useCallback(
    (group: WorkbenchGroup): AppResultView[] => {
      if (!view?.results?.length) return [];
      const memberSet = new Set(group.display_ids);
      return view.results.filter((r) => memberSet.has(r.displayID));
    },
    [view?.results],
  );

  const resultsForDisplay = useCallback(
    (displayId: DisplayID): AppResultView[] => {
      if (!view?.results?.length) return [];
      return view.results.filter((r) => r.displayID === displayId);
    },
    [view?.results],
  );

  return (
    <section data-page="workbench" className="space-y-6">
      <PageHeader
        title={t('workbench.title', 'Workbench')}
        description={t(
          'workbench.subtitle',
          'Switch display inputs in one click and adjust live hardware controls.',
        )}
        actions={
          daemon.connected ? (
            <Button
              variant="secondary"
              size="sm"
              loading={refreshing}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void handleRefresh()}
            >
              {t('common.refresh', 'Refresh')}
            </Button>
          ) : (
            <Button
              variant="primary"
              size="sm"
              loading={reconnecting || daemon.connecting}
              icon={<Power className="h-3.5 w-3.5" />}
              onClick={() => void handleReconnect()}
            >
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          )
        }
      />

      {loading ? (
        <div className="space-y-4">
          <SkeletonCard lines={3} />
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <SkeletonCard lines={2} />
            <SkeletonCard lines={2} />
          </div>
        </div>
      ) : !daemon.connected ? (
        /* 守护进程离线引导与一键恢复卡片 */
        <Card padding="lg" data-testid="daemon-offline-card" className="space-y-5">
          <div className="flex items-start gap-4">
            <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-[var(--radius-md)] bg-[var(--danger-soft)] border border-[var(--danger-border)] text-[var(--danger)]">
              <WifiOff className="h-5 w-5" aria-hidden="true" />
            </div>
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex items-center gap-2 flex-wrap">
                <h2 className="text-[15px] font-semibold text-[var(--text-primary)]">
                  {t('workbench.offline_title', 'Daemon Service Offline')}
                </h2>
                <Badge tone="danger" dot size="sm">
                  {t('nav.daemon_disconnected', 'Service Offline')}
                </Badge>
              </div>
              <p className="text-[13px] text-[var(--text-secondary)] leading-relaxed">
                {daemon.message ||
                  t(
                    'workbench.offline_desc',
                    'Start the displaykvmd background daemon to read display status and switch inputs.',
                  )}
              </p>
              {daemon.diagnostic?.detail && (
                <p
                  data-selectable="true"
                  className="text-[12px] font-mono text-[var(--text-tertiary)] pt-0.5 break-all"
                >
                  {daemon.diagnostic.detail}
                </p>
              )}
            </div>
          </div>

          <div className="rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] p-3.5 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
                <Terminal className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
                {t('workbench.start_command', 'Start Command')}
              </span>
              <Button
                variant="ghost"
                size="sm"
                icon={copiedCmd ? <Check className="h-3.5 w-3.5 text-[var(--success)]" /> : <Copy className="h-3.5 w-3.5" />}
                onClick={() => void handleCopyCommand(startCommands[0])}
              >
                {copiedCmd ? t('common.copied', 'Copied') : t('common.copy', 'Copy')}
              </Button>
            </div>
            {startCommands.map((cmd, index) => (
              <pre
                key={index}
                data-selectable="true"
                className="m-0 overflow-x-auto rounded-[var(--radius-sm)] bg-[var(--bg-surface)] border border-[var(--border-default)] px-3 py-2 text-[12px] font-mono text-[var(--text-primary)]"
              >
                <code>{cmd}</code>
              </pre>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-2.5 pt-1">
            <Button
              variant="primary"
              loading={reconnecting || daemon.connecting}
              icon={<Power className="h-3.5 w-3.5" />}
              onClick={() => void handleReconnect()}
            >
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
            <Button
              variant="secondary"
              icon={<Settings className="h-3.5 w-3.5" />}
              onClick={() => navigate('settings')}
            >
              {t('workbench.open_autostart', 'Configure Autostart')}
            </Button>
          </div>
        </Card>
      ) : (
        <>
          {/* 未配置显示器提醒条 */}
          {(workbench?.unconfigured_count ?? 0) > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-4 py-2.5">
              <div className="flex items-center gap-2 text-[12.5px] font-medium text-[var(--warning)]">
                <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span>
                  {t(
                    'workbench.unconfigured_banner',
                    { count: workbench!.unconfigured_count },
                    `${workbench!.unconfigured_count} unconfigured display(s) detected.`,
                  )}
                </span>
              </div>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => navigate('displays')}
              >
                {t('workbench.go_displays', 'Configure Displays')}
              </Button>
            </div>
          )}

          {/* 全局状态/摘要提示 */}
          {view?.message && (
            <div className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] px-3.5 py-2 text-[12.5px] text-[var(--text-secondary)]">
              {view.message}
            </div>
          )}

          {/* 空状态引导 */}
          {!hasAnyTargets && displays.length === 0 ? (
            <EmptyState
              icon={<LayoutGrid className="h-5 w-5" />}
              title={t('workbench.empty_title', 'No Switch Targets Configured')}
              description={t(
                'workbench.empty_desc',
                'Bind your displays and configure target input mappings to switch inputs in one click.',
              )}
              action={
                <Button variant="primary" onClick={() => navigate('displays')}>
                  {t('workbench.go_displays', 'Configure Displays')}
                </Button>
              }
              secondaryAction={
                <Button variant="secondary" onClick={() => navigate('targets')}>
                  {t('workbench.go_targets', 'Configure Targets')}
                </Button>
              }
            />
          ) : (
            <div className="space-y-6">
              {/* 屏组一键切屏矩阵 */}
              {groupsWithTargets.length > 0 && (
                <section aria-label={t('workbench.groups_section', 'Screen Groups')} className="space-y-3">
                  <div className="flex items-center gap-2">
                    <Layers className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
                    <h2 className="text-[13px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                      {t('workbench.groups_section', 'Screen Groups')}
                    </h2>
                  </div>

                  <div className="space-y-4">
                    {groupsWithTargets.map((group) => {
                      const groupResults = resultsForGroup(group);
                      return (
                        <Card key={group.id} padding="md" subtle className="space-y-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex items-center gap-2 min-w-0">
                              <h3 className="text-[14px] font-semibold text-[var(--text-primary)] truncate">
                                {group.name}
                              </h3>
                              <Badge tone="neutral" size="sm">
                                {t('targets.group_count', { count: group.display_ids.length }, `${group.display_ids.length} displays`)}
                              </Badge>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {group.display_ids.map((did) => {
                                const disp = displayNameMap.get(did);
                                return (
                                  <Badge
                                    key={did}
                                    tone={disp?.available ? 'success' : 'danger'}
                                    dot
                                    size="sm"
                                  >
                                    {disp?.name || did}
                                  </Badge>
                                );
                              })}
                            </div>
                          </div>

                          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                            {group.targets.map((card) => {
                              const scopeKey = `group:${group.id}:${card.target_id}`;
                              const isActive =
                                view?.selection.kind === 'group' &&
                                view.selection.groupID === group.id &&
                                view.selection.targetID === card.target_id;
                              const isSending =
                                submittingKey === scopeKey || (Boolean(view?.busy) && isActive);
                              return (
                                <SwitchTargetCard
                                  key={scopeKey}
                                  card={card}
                                  scopeKey={scopeKey}
                                  isActive={isActive}
                                  isSending={isSending}
                                  busy={Boolean(view?.busy) || submittingKey !== null}
                                  results={groupResults}
                                  requestId={view?.requestID || ''}
                                  confirmingDisplayId={confirmingDisplayId}
                                  onSwitch={() =>
                                    void handleSwitch(scopeKey, {
                                      kind: 'group',
                                      group_id: group.id,
                                      target_id: card.target_id,
                                    })
                                  }
                                  onConfirm={(displayId) => void handleConfirmPicture(displayId)}
                                />
                              );
                            })}
                          </div>
                        </Card>
                      );
                    })}
                  </div>
                </section>
              )}

              {/* 单屏一键切屏矩阵 */}
              {displays.length > 0 && (
                <section aria-label={t('workbench.displays_section', 'Individual Displays')} className="space-y-3">
                  <div className="flex items-center gap-2">
                    <Monitor className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
                    <h2 className="text-[13px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                      {t('workbench.displays_section', 'Individual Displays')}
                    </h2>
                  </div>

                  <div className="space-y-4">
                    {displays.map((display) => {
                      const dispResults = resultsForDisplay(display.id);
                      return (
                        <Card key={display.id} padding="md" subtle className="space-y-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex items-center gap-2 min-w-0">
                              <h3 className="text-[14px] font-semibold text-[var(--text-primary)] truncate">
                                {display.name}
                              </h3>
                              <Badge
                                tone={display.available ? 'success' : 'danger'}
                                dot
                                size="sm"
                              >
                                {display.available
                                  ? t('overview.available', 'Available')
                                  : t('overview.unavailable', 'Unavailable')}
                              </Badge>
                            </div>
                            {!display.available && display.reason && (
                              <span className="text-[12px] text-[var(--text-tertiary)]">
                                {display.reason}
                              </span>
                            )}
                          </div>

                          {display.targets.length === 0 ? (
                            <div className="flex items-center justify-between gap-3 rounded-[var(--radius-md)] border border-dashed border-[var(--border-default)] bg-[var(--bg-surface)] px-3.5 py-2.5 text-[12.5px] text-[var(--text-secondary)]">
                              <span>
                                {t(
                                  'app.display.mapping',
                                  { name: display.name },
                                  `${display.name} has no confirmed input mapping yet.`,
                                )}
                              </span>
                              <Button
                                variant="ghost"
                                size="sm"
                                onClick={() => navigate('targets')}
                              >
                                {t('workbench.go_targets', 'Configure Targets')}
                              </Button>
                            </div>
                          ) : (
                            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                              {display.targets.map((card) => {
                                const scopeKey = `display:${display.id}:${card.target_id}`;
                                const isActive =
                                  view?.selection.kind === 'display' &&
                                  view.selection.displayID === display.id &&
                                  view.selection.targetID === card.target_id;
                                const isSending =
                                  submittingKey === scopeKey || (Boolean(view?.busy) && isActive);
                                return (
                                  <SwitchTargetCard
                                    key={scopeKey}
                                    card={card}
                                    scopeKey={scopeKey}
                                    isActive={isActive}
                                    isSending={isSending}
                                    busy={Boolean(view?.busy) || submittingKey !== null}
                                    results={dispResults}
                                    requestId={view?.requestID || ''}
                                    confirmingDisplayId={confirmingDisplayId}
                                    onSwitch={() =>
                                      void handleSwitch(scopeKey, {
                                        kind: 'display',
                                        display_id: display.id,
                                        target_id: card.target_id,
                                      })
                                    }
                                    onConfirm={(displayId) => void handleConfirmPicture(displayId)}
                                  />
                                );
                              })}
                            </div>
                          )}
                        </Card>
                      );
                    })}
                  </div>
                </section>
              )}

              {/* 外部触发（热键/托盘/CLI）或未命中当前卡片的最近切换证据面板 */}
              {view && view.results.length > 0 && !activeSelectionMatchesCard && (
                <Card padding="md" data-testid="fallback-switch-results" className="space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="space-y-0.5">
                      <h3 className="text-[13.5px] font-semibold text-[var(--text-primary)]">
                        {view.attemptTarget
                          ? t('overview.last_target', { name: view.attemptTarget }, `Latest · ${view.attemptTarget}`)
                          : t('workbench.results_title', 'Recent Switch Results')}
                      </h3>
                      {view.summary && (
                        <p className="text-[12px] text-[var(--text-secondary)]">{view.summary}</p>
                      )}
                    </div>
                  </div>
                  <div className="space-y-2">
                    {view.results.map((res) => {
                      const showConfirm = canConfirmResult(res, view.requestID);
                      return (
                        <div
                          key={res.displayID}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] px-3 py-2"
                        >
                          <div className="flex flex-wrap items-center gap-2 min-w-0">
                            <span className="text-[13px] font-medium text-[var(--text-primary)]">
                              {res.name || res.displayID}
                            </span>
                            <Badge tone={resultTone(res)} dot size="sm">
                              {res.label || res.state}
                            </Badge>
                            {res.observation !== undefined && typeof res.observation.value === 'number' && (
                              <span className="text-[11.5px] font-mono text-[var(--text-tertiary)] tabular-nums">
                                #{res.observation.value}
                              </span>
                            )}
                            {res.detail && (
                              <span className="text-[12px] text-[var(--text-secondary)]">
                                {res.detail}
                              </span>
                            )}
                          </div>
                          {res.manualConfirmed ? (
                            <span className="inline-flex items-center gap-1 text-[12px] font-medium text-[var(--success)]">
                              <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                              {t('workbench.picture_confirmed', 'Picture Confirmed')}
                            </span>
                          ) : showConfirm ? (
                            <Button
                              variant="secondary"
                              size="sm"
                              loading={confirmingDisplayId === res.displayID}
                              icon={<Eye className="h-3.5 w-3.5" />}
                              onClick={() => void handleConfirmPicture(res.displayID)}
                            >
                              {t('workbench.confirm_picture', 'I see the picture')}
                            </Button>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                </Card>
              )}

              {/* 实时显示器 DDC/CI VCP 控制条 */}
              <DisplayVcpStrip displays={displays} />
            </div>
          )}
        </>
      )}
    </section>
  );
}
