import { AlertTriangle, Keyboard, Plus, RefreshCw, Save } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import { Button, Card, ConfirmModal, EmptyState, ErrorState, PageSkeleton } from '../components/ui';
import { useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { HotkeyBindingCard } from './hotkeys/HotkeyBindingCard';
import { useHotkeysState } from './hotkeys/useHotkeysState';

export function HotkeysPage() {
  const {
    t,
    loading,
    loadError,
    saving,
    data,
    draft,
    dirty,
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
    onRefresh: !loading && !saving && !recordingId ? () => void loadHotkeys() : undefined,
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
          '绑定系统级键盘快捷键，在任意应用前台按下组合键即可立刻切换显示器输入。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void loadHotkeys()}
              disabled={loading || saving}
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

      {/* 删除快捷键确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleConfirmDelete}
        title={t('common.delete', 'Remove Hotkey')}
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
