import { AlertTriangle, Copy, Keyboard, Plus, RefreshCw, Save } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  Card,
  ConfirmModal,
  EmptyState,
  ErrorState,
  PageSkeleton,
  RemoteUpdateBanner,
} from '../components/ui';
import { useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { copyToClipboard } from './core/format';
import { HotkeyBindingCard } from './hotkeys/HotkeyBindingCard';
import { getScopeMode, useHotkeysState } from './hotkeys/useHotkeysState';

export function HotkeysPage() {
  const {
    t,
    toast,
    loading,
    loadError,
    loadErrorCopy,
    saving,
    data,
    draft,
    dirty,
    scopeById,
    remoteUpdated,
    handleReloadRemote,
    handleKeepDraft,
    recordingId,
    recordHint,
    deleteTarget,
    setDeleteTarget,
    statusById,
    targetOptions,
    groupOptions,
    loadHotkeys,
    enterRecording,
    exitRecording,
    updateBinding,
    handleAddBinding,
    handleConfirmDelete,
    handleRecorderKeyDown,
    handleScopeChange,
    toggleDisplayForBinding,
    handleSave,
    handleDiscard,
  } = useHotkeysState();

  useUnsavedDraftGuard({
    id: 'hotkeys-draft',
    dirty,
    label: t('nav.hotkeys', 'Hotkeys'),
    canSave: !saving,
    onSave: handleSave,
    onDiscard: handleDiscard,
  });

  usePageShortcuts({
    onSave: dirty && !saving && !recordingId ? () => void handleSave() : undefined,
    onRefresh:
      !loading && !saving && !recordingId
        ? () => void loadHotkeys({ silent: Boolean(data) })
        : undefined,
  });

  return (
    <section
      data-page="hotkeys"
      data-hotkey-recording={recordingId ? 'true' : undefined}
      className="space-y-5"
    >
      <PageHeader
        title={t('hotkeys.title', 'Global Hotkeys')}
        description={t('hotkeys.short_subtitle', 'Configure system-wide switch shortcuts')}
        tooltip={t(
          'hotkeys.subtitle',
          'Bind system-wide shortcuts to switch display inputs instantly from any foreground app.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void loadHotkeys({ silent: Boolean(data) })}
              disabled={loading || saving || Boolean(recordingId)}
            >
              {t('common.refresh', 'Refresh')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={handleAddBinding}
              disabled={loading || saving}
            >
              {t('hotkeys.add', 'Add Hotkey')}
            </Button>
            {dirty && (
              <Button size="sm" variant="ghost" onClick={handleDiscard} disabled={saving}>
                {t('common.discard', 'Discard')}
              </Button>
            )}
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={loading || !dirty}
              icon={<Save className="h-3.5 w-3.5" />}
              onClick={() => void handleSave()}
            >
              {t('common.save_changes', 'Save Changes')}
            </Button>
          </>
        }
      />

      {/* 脏态遇远端更新提示横幅 */}
      {remoteUpdated && (
        <RemoteUpdateBanner
          message={t(
            'hotkeys.remote_updated',
            'Hotkey settings changed in the background. Reload latest or keep editing your draft.',
          )}
          reloadLabel={t('hotkeys.reload_latest', 'Reload latest')}
          keepLabel={t('hotkeys.keep_draft', 'Keep draft')}
          onReload={handleReloadRemote}
          onKeep={handleKeepDraft}
        />
      )}

      {/* 旧数据态刷新失败：非阻塞 Stale 警示条，保留既有列表与草稿 */}
      {loadError && data && (
        <Card
          subtle
          padding="sm"
          role="alert"
          data-testid="hotkeys-stale-banner"
          className="border-[var(--warning-border)] bg-[var(--warning-soft)]/60 flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex items-center gap-2 text-[12.5px] text-[var(--warning)] min-w-0 flex-1">
            <AlertTriangle className="h-4 w-4 shrink-0" />
            <span className="break-words">{loadError}</span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {loadErrorCopy && (
              <Button
                size="sm"
                variant="ghost"
                icon={<Copy className="h-3.5 w-3.5" />}
                onClick={() => {
                  void copyToClipboard(loadErrorCopy).then((ok) => {
                    toast({
                      title: ok
                        ? t('common.copied', 'Copied')
                        : t('common.copy_failed', 'Copy failed'),
                      tone: ok ? 'success' : 'warning',
                    });
                  });
                }}
              >
                {t('common.copy', 'Copy')}
              </Button>
            )}
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void loadHotkeys({ silent: true })}
              disabled={loading || saving || Boolean(recordingId)}
            >
              {t('common.retry', 'Retry')}
            </Button>
          </div>
        </Card>
      )}

      {/* 录制期间已暂停全局热键横幅 */}
      {recordingId && (
        <Card
          subtle
          padding="sm"
          role="status"
          className="border-[var(--accent-border)] bg-[var(--accent-soft)]/50 flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex items-center gap-2 text-[12.5px] text-[var(--accent)] font-medium">
            <Keyboard className="h-4 w-4 shrink-0" />
            <span>
              {t(
                'hotkeys.paused_notice',
                'Global hotkeys are paused while recording so existing shortcuts will not trigger.',
              )}
            </span>
          </div>
          <Button size="sm" variant="secondary" onClick={exitRecording}>
            {t('common.cancel', 'Cancel')}
          </Button>
        </Card>
      )}

      {/* 平台受限提醒 */}
      {data && !data.supported && (
        <Card
          subtle
          padding="sm"
          className="flex items-center gap-2 text-[12.5px] text-[var(--warning)]"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>
            {t(
              'hotkeys.unsupported_banner',
              'Global hotkeys are not supported in the current runtime environment.',
            )}
          </span>
        </Card>
      )}

      {loading ? (
        <PageSkeleton variant="list" label={t('common.loading_page', 'Loading page content…')} />
      ) : loadError && !data ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          copyText={loadErrorCopy}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadHotkeys()}
        />
      ) : draft.length === 0 ? (
        <EmptyState
          icon={<Keyboard className="h-5 w-5" />}
          title={t('hotkeys.empty_title', 'No global hotkeys configured')}
          description={t(
            'hotkeys.empty_desc',
            'Add a shortcut binding to switch display inputs from anywhere.',
          )}
          action={
            <Button
              variant="primary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={handleAddBinding}
            >
              {t('hotkeys.add', 'Add Hotkey')}
            </Button>
          }
        />
      ) : (
        <div className="space-y-3">
          {draft.map((binding) => (
            <HotkeyBindingCard
              key={binding.id}
              binding={binding}
              status={statusById.get(binding.id)}
              supported={Boolean(data?.supported)}
              groups={data?.groups ?? []}
              displays={data?.displays ?? []}
              targetOptions={targetOptions}
              groupOptions={groupOptions}
              scopeMode={scopeById[binding.id] ?? getScopeMode(binding.action)}
              isRecording={recordingId === binding.id}
              recordHint={recordHint}
              onEnterRecording={enterRecording}
              onExitRecording={exitRecording}
              onRecorderKeyDown={handleRecorderKeyDown}
              onUpdateBinding={updateBinding}
              onScopeChange={handleScopeChange}
              onToggleDisplay={toggleDisplayForBinding}
              onRequestDelete={setDeleteTarget}
              t={t}
            />
          ))}
        </div>
      )}

      {/* 长列表滚动后底部吸底未保存草稿操作条 */}
      {dirty && (
        <section
          aria-label={t('common.unsaved', 'Unsaved changes')}
          data-testid="hotkeys-unsaved-bar"
          className="sticky bottom-3 z-20 flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-lg)] border border-[var(--accent-border)] bg-[var(--bg-surface)]/95 px-4 py-3 shadow-md backdrop-blur"
        >
          <span className="text-[13px] font-medium text-[var(--text-primary)]">
            {t('common.unsaved', 'Unsaved changes')}
          </span>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="ghost" onClick={handleDiscard} disabled={saving}>
              {t('common.discard', 'Discard')}
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={loading || !dirty}
              icon={<Save className="h-3.5 w-3.5" />}
              onClick={() => void handleSave()}
            >
              {t('common.save_changes', 'Save Changes')}
            </Button>
          </div>
        </section>
      )}

      {/* 删除快捷键确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleConfirmDelete}
        title={t('hotkeys.delete_title', 'Delete hotkey')}
        description={
          deleteTarget
            ? `${deleteTarget.id}${deleteTarget.accelerator ? ` (${deleteTarget.accelerator})` : ''}`
            : undefined
        }
        confirmLabel={t('common.delete', 'Remove')}
        cancelLabel={t('common.cancel', 'Cancel')}
        closeLabel={t('common.close', 'Close')}
        danger
      />
    </section>
  );
}
