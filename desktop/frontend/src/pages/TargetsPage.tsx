import { Layers, Play, Power, RefreshCw, Save } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  ConfirmModal,
  EmptyState,
  ErrorState,
  PageSkeleton,
  RefreshErrorBanner,
  RemoteUpdateBanner,
} from '../components/ui';
import { useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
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
          "Add computer targets, pick each display's input port (including built-in presets), and save in one click.",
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
                {t('targets.ui.save_apply', 'Save & Apply')}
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
            'Connect to the backend and read its configuration to start editing.',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', 'Start Background Service')}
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
          description={t(
            'targets.unready_hint',
            'Reload the backend configuration to start editing.',
          )}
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
            <RefreshErrorBanner
              testId="targets-stale-banner"
              message={`${t(
                'targets.stale_refresh_warning',
                'Failed to refresh targets; showing cached data.',
              )} (${staleError})`}
              copyText={staleErrorCopyText}
              copyLabel={t('common.copy_details', 'Copy details')}
              copiedLabel={t('common.copied', 'Copied')}
              copyFailedLabel={t('common.copy_failed', 'Copy failed')}
              retryLabel={t('common.retry', 'Retry')}
              onRetry={() => void retryLoad()}
            />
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
            <RefreshErrorBanner
              testId="preview-poll-halted-banner"
              message={`${t(
                'targets.preview_poll_halted',
                'Preview status polling paused after repeated failures',
              )}${pollError ? ` (${pollError})` : ''}`}
              copyText={pollErrorCopyText}
              copyLabel={t('common.copy_details', 'Copy details')}
              copiedLabel={t('common.copied', 'Copied')}
              copyFailedLabel={t('common.copy_failed', 'Copy failed')}
              retryLabel={t('common.retry', 'Retry')}
              retrying={queryingPreview}
              onRetry={() => void handleQueryPreview()}
            />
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
                ? t('targets.remove_group', 'Remove group')
                : t('targets.remove_target', 'Remove target computer')
            }
            description={
              confirmAction
                ? `${confirmAction.kind === 'delete-group' ? confirmAction.group.name : confirmAction.target.name} — ${t(
                    'targets.confirm_remove',
                    'Remove this item from the draft? The backend configuration changes only after saving.',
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
