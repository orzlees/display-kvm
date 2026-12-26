import { AlertTriangle, Copy, Layers, Play, Power, RefreshCw, Save } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  ConfirmModal,
  EmptyState,
  ErrorState,
  PageSkeleton,
  RemoteUpdateBanner,
} from '../components/ui';
import { useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { copyToClipboard } from './core/format';
import { TargetsPreviewCard } from './core/TargetsPreviewCard';
import { GroupsCard } from './targets/GroupsCard';
import { TargetsDraftBar } from './targets/TargetsDraftBar';
import { TargetsMatrixCard } from './targets/TargetsMatrixCard';
import { useTargetsState } from './targets/useTargetsState';

export function TargetsPage() {
  const {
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
    draftTargets,
    draftGroups,
    dirty,
    remoteUpdated,
    handleKeepDraft,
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
  } = useTargetsState();

  useUnsavedDraftGuard({
    id: 'targets-draft',
    dirty: connected && dirty,
    label: t('nav.targets', 'Targets & Groups'),
    canSave: connected && !saving,
    onSave: handleSaveOneClick,
    onDiscard: handleDiscardDraft,
  });

  usePageShortcuts({
    onSave:
      connected && (dirty || Boolean(saveError)) && !saving
        ? () => void handleSaveOneClick()
        : undefined,
    onRefresh: connected && !saving ? () => void handleReload() : () => void retryLoad(),
  });

  const previewActive = Boolean(state?.preview.active || state?.preview.pending);

  return (
    <section data-page="targets" className="space-y-5">
      <PageHeader
        title={t('targets.ui.title', 'Targets & Groups')}
        description={t('targets.ui.short_subtitle', 'Map computers to display input ports')}
        tooltip={t(
          'targets.ui.subtitle',
          '为每台电脑创建切换目标并指定各显示器对应的输入口；支持直接选用常用接口，一键保存立即生效。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          connected ? (
            <div className="flex flex-wrap items-center gap-2">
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
        <PageSkeleton variant="list" label={t('common.loading_page', 'Loading page content…')} />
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
      ) : loadError && !state ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void retryLoad()}
          copyText={loadErrorCopyText}
          copyLabel={t('common.copy_details', 'Copy details')}
          copiedLabel={t('common.copied', 'Copied')}
          copyFailedLabel={t('common.copy_failed', 'Copy failed')}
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
          {/* 旧数据态静默刷新失败警示条 */}
          {staleError && (
            <div
              role="status"
              data-testid="targets-stale-banner"
              className="flex flex-wrap items-center justify-between gap-2.5 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5"
            >
              <div className="flex items-center gap-2 min-w-0 flex-1 text-[12.5px] text-[var(--text-primary)]">
                <AlertTriangle
                  className="h-4 w-4 text-[var(--warning-dot)] shrink-0"
                  aria-hidden="true"
                />
                <span className="truncate">
                  {t(
                    'targets.stale_refresh_warning',
                    'Failed to refresh targets; showing cached data.',
                  )}
                  {` (${staleError})`}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {staleErrorCopyText && (
                  <Button
                    variant="ghost"
                    size="sm"
                    icon={<Copy className="h-3.5 w-3.5" />}
                    onClick={() => {
                      void copyToClipboard(staleErrorCopyText).then((ok) => {
                        toast({
                          title: ok
                            ? t('common.copied', 'Copied')
                            : t('common.copy_failed', 'Copy failed'),
                          tone: ok ? 'success' : 'warning',
                        });
                      });
                    }}
                  >
                    {t('common.copy_details', 'Copy details')}
                  </Button>
                )}
                <Button
                  variant="secondary"
                  size="sm"
                  icon={<RefreshCw className="h-3.5 w-3.5" />}
                  onClick={() => void retryLoad()}
                >
                  {t('common.retry', 'Retry')}
                </Button>
              </div>
            </div>
          )}

          {/* 远端配置更新提示（脏态下不覆盖本地草稿） */}
          {remoteUpdated && (
            <RemoteUpdateBanner
              message={t(
                'targets.remote_updated',
                'Remote configuration has changed. Reload to apply the latest state or keep your draft.',
              )}
              reloadLabel={t('common.reload_latest', 'Reload latest')}
              keepLabel={t('common.keep_draft', 'Keep draft')}
              reloading={reloading}
              onReload={() => void handleReload()}
              onKeep={handleKeepDraft}
            />
          )}

          {/* 未保存草稿浮条：一键保存生效（0 提交弹窗，0 勾选框） */}
          {(dirty || saveError) && (
            <TargetsDraftBar
              saveError={saveError}
              saving={saving}
              onDiscard={handleDiscardDraft}
              onSave={() => void handleSaveOneClick()}
              t={t}
            />
          )}

          {/* 5 秒安全预览实时倒计时与恢复状态反馈卡片 */}
          <TargetsPreviewCard
            preview={state.preview}
            displayNames={displayNames}
            targetNames={targetNames}
            querying={queryingPreview}
            onQuery={() => void handleQueryPreview()}
          />

          {/* 预览轮询连续失败止损提示 */}
          {pollHalted && previewActive && (
            <div
              role="status"
              data-testid="preview-poll-halted-banner"
              className="flex flex-wrap items-center justify-between gap-2.5 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5"
            >
              <div className="flex items-center gap-2 min-w-0 flex-1 text-[12.5px] text-[var(--text-primary)]">
                <AlertTriangle
                  className="h-4 w-4 text-[var(--warning-dot)] shrink-0"
                  aria-hidden="true"
                />
                <span className="truncate">
                  {t(
                    'targets.preview_poll_halted',
                    'Preview status polling paused after repeated failures',
                  )}
                  {pollError ? ` (${pollError})` : ''}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {pollErrorCopyText && (
                  <Button
                    variant="ghost"
                    size="sm"
                    icon={<Copy className="h-3.5 w-3.5" />}
                    onClick={() => {
                      void copyToClipboard(pollErrorCopyText).then((ok) => {
                        toast({
                          title: ok
                            ? t('common.copied', 'Copied')
                            : t('common.copy_failed', 'Copy failed'),
                          tone: ok ? 'success' : 'warning',
                        });
                      });
                    }}
                  >
                    {t('common.copy_details', 'Copy details')}
                  </Button>
                )}
                <Button
                  variant="secondary"
                  size="sm"
                  loading={queryingPreview}
                  icon={<RefreshCw className="h-3.5 w-3.5" />}
                  onClick={() => void handleQueryPreview()}
                >
                  {t('common.retry', 'Retry')}
                </Button>
              </div>
            </div>
          )}

          {/* 1. 目标主机 × 显示器输入映射矩阵（核心功能置顶） */}
          <TargetsMatrixCard
            displays={state.displays}
            presence={state.presence}
            draftTargets={draftTargets}
            schemeOptions={schemeOptions}
            previewBlockedReasons={previewBlockedReasons}
            saving={saving}
            startingPreviewId={startingPreviewId}
            onAddTarget={handleAddTarget}
            onUpdateTargetName={handleUpdateTargetName}
            onTargetInputChange={handleTargetInputChange}
            onStartPreview={(id) => void handleStartPreview(id)}
            onRequestDeleteTarget={setConfirmAction}
            onNavigateDisplays={() => navigate('displays')}
            t={t}
          />

          {/* 2. 可选屏组管理 */}
          <GroupsCard
            displays={state.displays}
            presence={state.presence}
            draftGroups={draftGroups}
            saving={saving}
            onAddGroup={handleAddGroup}
            onUpdateGroupName={handleUpdateGroupName}
            onToggleGroupMember={handleToggleGroupMember}
            onRequestDeleteGroup={setConfirmAction}
            t={t}
          />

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
            closeLabel={t('common.close', 'Close')}
            danger
          />
        </>
      )}
    </section>
  );
}
