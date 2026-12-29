import { AlertTriangle, Layers, Monitor, Play, RefreshCw } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import { Badge, Button, Card, ErrorState, PageSkeleton } from '../components/ui';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { buildErrorCopyText } from './core/format';
import { DaemonOfflineCard } from './workbench/DaemonOfflineCard';
import { FallbackResultsCard } from './workbench/FallbackResultsCard';
import { OnboardingCard } from './workbench/OnboardingCard';
import { SwitchTargetCard } from './workbench/SwitchTargetCard';
import { useWorkbenchState } from './workbench/useWorkbenchState';

export function WorkbenchPage() {
  const {
    loading,
    error,
    daemon,
    workbench,
    view,
    displays,
    startCommands,
    navigate,
    t,
    reloadBootstrap,
    startingDaemon,
    reconnecting,
    refreshing,
    copiedCmd,
    copiedDiagnostic,
    diagnosticCopyText,
    submittingKey,
    confirmingDisplayId,
    displayNameMap,
    groupsWithTargets,
    hasAnyTargets,
    activeSelectionMatchesCard,
    resultsForGroup,
    resultsForDisplay,
    handleStartDaemon,
    handleReconnect,
    handleRefresh,
    handleCopyCommand,
    handleCopyDiagnostic,
    handleSwitch,
    handleConfirmPicture,
  } = useWorkbenchState();

  usePageShortcuts({
    onRefresh: daemon.connected ? () => void handleRefresh() : () => void reloadBootstrap(),
  });

  return (
    <section data-page="workbench" className="space-y-6">
      <PageHeader
        title={t('workbench.title', 'Workbench')}
        description={t('workbench.short_subtitle', 'Switch display or group inputs in one click')}
        tooltip={t(
          'workbench.subtitle',
          'Switch monitors or groups to a computer in one click; adjust brightness, contrast, and volume in Displays.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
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
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void handleStartDaemon()}
            >
              {t('workbench.start_daemon', 'Start Background Service')}
            </Button>
          )
        }
      />

      {loading ? (
        <PageSkeleton
          variant="workbench"
          label={t('common.loading_page', 'Loading page content…')}
        />
      ) : error && !workbench ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={error.message}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void reloadBootstrap()}
          copyText={buildErrorCopyText(error, 'workbench.load')}
          copyLabel={t('common.copy_details', 'Copy details')}
          copiedLabel={t('common.copied', 'Copied')}
          copyFailedLabel={t('common.copy_failed', 'Copy failed')}
        />
      ) : !daemon.connected ? (
        /* 守护进程离线一键启动与恢复卡片（终端命令折叠至高级区） */
        <DaemonOfflineCard
          daemon={daemon}
          startingDaemon={startingDaemon}
          reconnecting={reconnecting}
          copiedCmd={copiedCmd}
          copiedDiagnostic={copiedDiagnostic}
          startCommands={startCommands}
          diagnosticCopyText={diagnosticCopyText}
          onStartDaemon={() => void handleStartDaemon()}
          onReconnect={() => void handleReconnect()}
          onOpenSettings={() => navigate('settings')}
          onCopyCommand={(cmd) => void handleCopyCommand(cmd)}
          onCopyDiagnostic={(text) => void handleCopyDiagnostic(text)}
          t={t}
        />
      ) : (
        <>
          {/* 未配置显示器提醒条 */}
          {workbench && workbench.unconfigured_count > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-4 py-2.5">
              <div className="flex items-center gap-2 text-[12.5px] font-medium text-[var(--warning)]">
                <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span>
                  {t(
                    'workbench.unconfigured_banner',
                    { count: workbench.unconfigured_count },
                    `${workbench.unconfigured_count} unconfigured display(s) detected.`,
                  )}
                </span>
              </div>
              <Button variant="secondary" size="sm" onClick={() => navigate('displays')}>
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

          {/* 未配置任何切换目标时：两步新手引导卡片 */}
          {!hasAnyTargets ? (
            <OnboardingCard
              displayCount={displays.length}
              onGoDisplays={() => navigate('displays')}
              onGoTargets={() => navigate('targets')}
              t={t}
            />
          ) : (
            <div className="space-y-6">
              {/* 屏组一键切屏矩阵 */}
              {groupsWithTargets.length > 0 && (
                <section
                  aria-label={t('workbench.groups_section', 'Screen Groups')}
                  className="space-y-3"
                >
                  <div className="flex items-center gap-2">
                    <Layers
                      className="h-3.5 w-3.5 text-[var(--text-tertiary)]"
                      aria-hidden="true"
                    />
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
                                {t(
                                  'targets.group_count',
                                  { count: group.display_ids.length },
                                  `${group.display_ids.length} displays`,
                                )}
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
                                    {disp?.current_input_label
                                      ? ` · ${disp.current_input_label}`
                                      : ''}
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
                <section
                  aria-label={t('workbench.displays_section', 'Individual Displays')}
                  className="space-y-3"
                >
                  <div className="flex items-center gap-2">
                    <Monitor
                      className="h-3.5 w-3.5 text-[var(--text-tertiary)]"
                      aria-hidden="true"
                    />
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
                            <div className="flex items-center gap-2 min-w-0 flex-wrap">
                              <h3 className="text-[14px] font-semibold text-[var(--text-primary)] truncate">
                                {display.name}
                              </h3>
                              <Badge tone={display.available ? 'success' : 'danger'} dot size="sm">
                                {display.available
                                  ? t('overview.available', 'Available')
                                  : t('overview.unavailable', 'Unavailable')}
                              </Badge>
                              {display.current_input_label && (
                                <Badge
                                  tone="accent"
                                  size="sm"
                                  data-testid={`current-port-${display.id}`}
                                >
                                  {display.current_input_label}
                                </Badge>
                              )}
                            </div>
                            {!display.available && display.reason && (
                              <span className="text-[12px] text-[var(--text-tertiary)]">
                                {display.reason}
                              </span>
                            )}
                          </div>

                          {display.targets.length === 0 ? (
                            <div className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-dashed border-[var(--border-default)] bg-[var(--bg-surface)] px-3.5 py-2.5 text-[12.5px] text-[var(--text-secondary)]">
                              <span className="min-w-0 break-words">
                                {t(
                                  'app.display.mapping',
                                  { name: display.name },
                                  `${display.name} has no confirmed input mapping yet.`,
                                )}
                              </span>
                              <Button
                                variant="ghost"
                                size="sm"
                                className="shrink-0"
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
                <FallbackResultsCard
                  attemptTarget={view.attemptTarget}
                  summary={view.summary}
                  requestId={view.requestID}
                  results={view.results}
                  confirmingDisplayId={confirmingDisplayId}
                  onConfirmPicture={(displayId) => void handleConfirmPicture(displayId)}
                  t={t}
                />
              )}
            </div>
          )}
        </>
      )}
    </section>
  );
}
