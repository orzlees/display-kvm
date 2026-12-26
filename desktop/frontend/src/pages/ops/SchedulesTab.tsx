import { AlertTriangle, Clock, RefreshCw } from 'lucide-react';
import { Badge, Button, Card, ConfirmModal } from '../../components/ui';
import { useUnsavedDraftGuard } from '../../context/AppContext';
import { usePageShortcuts } from '../../hooks/useAppShortcuts';
import type { SchedulesStateResponse } from '../../types/api';
import type { ScheduleFormState } from './schedules/formModel';
import { ScheduleFormCard } from './schedules/ScheduleFormCard';
import { SchedulesListCard } from './schedules/SchedulesListCard';
import { useSchedulesTabState } from './schedules/useSchedulesTabState';

export interface SchedulesTabProps {
  state: SchedulesStateResponse;
  onStateChange?: (next: SchedulesStateResponse) => void;
  onRefresh: () => Promise<void>;
  reloadToken?: number;
  onDirtyChange?: (dirty: boolean) => void;
  onRemoteConflict?: () => void;
  onGoToTargets?: () => void;
}

export function SchedulesTab({
  state,
  onStateChange,
  onRefresh,
  reloadToken,
  onDirtyChange,
  onRemoteConflict,
  onGoToTargets,
}: SchedulesTabProps) {
  const {
    t,
    locale,
    form,
    setForm,
    formDirty,
    formError,
    errorField,
    setErrorField,
    previewNext,
    previewLoading,
    busy,
    deleteTarget,
    setDeleteTarget,
    statusById,
    timezoneOptions,
    targetOptions,
    groupOptions,
    handleCreateNew,
    handleEditSchedule,
    handleDiscardForm,
    handleUseLocalTimezone,
    handlePreviewNext,
    handleValidate,
    handleSaveOneClick,
    handleToggleSchedule,
    handleConfirmDelete,
    toggleDisplay,
  } = useSchedulesTabState(state, onStateChange, onRefresh, {
    reloadToken,
    onDirtyChange,
    onRemoteConflict,
  });

  const patchForm = (patch: Partial<ScheduleFormState>) => {
    setForm((prev) => (prev ? { ...prev, ...patch } : prev));
    if (errorField) {
      setErrorField(null);
    }
  };

  useUnsavedDraftGuard({
    id: 'automation-schedules-draft',
    dirty: formDirty,
    label: t('automation.tab.schedules', 'Schedules'),
    canSave: state.writable && !busy,
    onSave: handleSaveOneClick,
    onDiscard: handleDiscardForm,
  });

  usePageShortcuts({
    onSave: form && state.writable && !busy ? () => void handleSaveOneClick() : undefined,
  });

  return (
    <div className="space-y-4">
      {/* 定时引擎状态胶囊 */}
      <Card subtle padding="sm">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12.5px]">
          <div className="flex flex-wrap items-center gap-2">
            <Clock className="h-4 w-4 text-[var(--accent)] shrink-0" aria-hidden="true" />
            <span className="font-medium text-[var(--text-primary)]">
              {t('diagnostics.timer_state', 'Scheduler Runtime')}
            </span>
            <Badge tone={state.timer.running ? 'success' : 'neutral'} dot size="sm">
              {state.timer.running
                ? t('common.active', 'Active')
                : t('common.inactive', 'Inactive')}
            </Badge>
            {!state.timer.skip_guaranteed && (
              <Badge tone="warning" size="sm">
                {t('schedules.limited_skip', 'Limited missed-trigger skip')}
              </Badge>
            )}
            {state.timer.reason && (
              <span className="text-[12px] text-[var(--text-secondary)]">{state.timer.reason}</span>
            )}
          </div>
          <Button
            size="sm"
            variant="ghost"
            icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() => void onRefresh()}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        </div>
      </Card>

      {!state.writable && (
        <Card
          subtle
          padding="sm"
          className="flex items-center gap-2 text-[12.5px] text-[var(--warning)]"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
          <span>
            {t(
              'schedules.readonly_path',
              'Schedules are read-only because no writable schedules file is configured.',
            )}
          </span>
        </Card>
      )}

      {/* 已保存日程列表 */}
      <SchedulesListCard
        state={state}
        statusById={statusById}
        locale={locale}
        busy={busy}
        onCreateNew={handleCreateNew}
        onToggleSchedule={(item, enabled) => void handleToggleSchedule(item, enabled)}
        onEditSchedule={handleEditSchedule}
        onRequestDelete={setDeleteTarget}
        onGoToTargets={onGoToTargets}
        t={t}
      />

      {/* 定时任务编辑器 */}
      {form && (
        <ScheduleFormCard
          form={form}
          state={state}
          timezoneOptions={timezoneOptions}
          targetOptions={targetOptions}
          groupOptions={groupOptions}
          previewNext={previewNext}
          previewLoading={previewLoading}
          locale={locale}
          formError={formError}
          errorField={errorField}
          busy={busy}
          onPatchForm={patchForm}
          onToggleDisplay={toggleDisplay}
          onUseLocalTimezone={handleUseLocalTimezone}
          onPreviewNext={() => void handlePreviewNext()}
          onCancel={handleDiscardForm}
          onValidate={() => void handleValidate()}
          onSave={() => void handleSaveOneClick()}
          onGoToTargets={onGoToTargets}
          t={t}
        />
      )}

      {/* 删除确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void handleConfirmDelete()}
        title={t('common.delete', 'Delete')}
        description={
          deleteTarget
            ? `${deleteTarget.id} · ${deleteTarget.time} (${deleteTarget.timezone})`
            : undefined
        }
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel changes')}
        closeLabel={t('common.close', 'Close')}
        danger
        loading={busy}
      />
    </div>
  );
}
