import { AlertTriangle, RefreshCw, Save, Usb, Zap } from 'lucide-react';
import type React from 'react';
import { useEffect } from 'react';
import {
  Button,
  Card,
  CardFooter,
  CardHeader,
  ConfirmModal,
  SegmentedControl,
  Switch,
} from '../../components/ui';
import { useUnsavedDraftGuard } from '../../context/AppContext';
import { usePageShortcuts } from '../../hooks/useAppShortcuts';
import type { RulesStateResponse } from '../../types/api';
import type { RuleFormErrorField, RuleFormState, TriggerMode } from './rules/formModel';
import { RuleActionEditor } from './rules/RuleActionEditor';
import { RuleConditionEditor } from './rules/RuleConditionEditor';
import { RulesListCard } from './rules/RulesListCard';
import { useRulesTabState } from './rules/useRulesTabState';

export interface RulesTabProps {
  state: RulesStateResponse;
  onStateChange?: (next: RulesStateResponse) => void;
  onRefresh: () => Promise<void>;
  reloadToken?: number;
  onDirtyChange?: (dirty: boolean) => void;
  onRemoteConflict?: () => void;
  onGoToTargets?: () => void;
}

const ERROR_FIELD_ELEMENT_MAP: Record<RuleFormErrorField, string> = {
  id: '#rule-id-input',
  vid: '#rule-usb-vid',
  pid: '#rule-usb-pid',
  targetId: '#rule-target-select',
  groupId: '#rule-group-select',
  displayIds: '#rule-form-error',
  priority: '#rule-priority',
  debounceMs: '#rule-debounce',
  cooldownMs: '#rule-cooldown',
  extraAttributes: '[data-rule-extra-attr-input="first"]',
};

export function RulesTab({
  state,
  onStateChange,
  onRefresh,
  reloadToken,
  onDirtyChange,
  onRemoteConflict,
  onGoToTargets,
}: RulesTabProps) {
  const {
    t,
    form,
    setForm,
    formDirty,
    formError,
    errorField,
    setErrorField,
    busy,
    deleteTarget,
    setDeleteTarget,
    eventOptions,
    targetOptions,
    groupOptions,
    showUsbInputs,
    showSessionInput,
    showNameInput,
    summarizeTrigger,
    toggleDisplaySelection,
    addExtraAttribute,
    updateExtraAttribute,
    removeExtraAttribute,
    handleCreateNew,
    handleEditRule,
    handleDiscardForm,
    handleValidate,
    handleSaveOneClick,
    handleToggleRule,
    handleConfirmDelete,
  } = useRulesTabState(state, onStateChange, onRefresh, {
    reloadToken,
    onDirtyChange,
    onRemoteConflict,
  });

  const patchForm = (patch: Partial<RuleFormState>) => {
    setForm((prev) => (prev ? { ...prev, ...patch } : prev));
    if (errorField) {
      setErrorField(null);
    }
  };

  useEffect(() => {
    if (!errorField) return;
    const selector = ERROR_FIELD_ELEMENT_MAP[errorField];
    const el = document.querySelector<HTMLElement>(selector);
    el?.focus();
  }, [errorField]);

  useUnsavedDraftGuard({
    id: 'automation-rules-draft',
    dirty: formDirty,
    label: t('automation.tab.rules', 'Event Rules'),
    canSave: state.writable && !busy,
    onSave: handleSaveOneClick,
    onDiscard: handleDiscardForm,
  });

  usePageShortcuts({
    onSave: form && state.writable && !busy ? () => void handleSaveOneClick() : undefined,
  });

  const handleFormKeyDown = (ev: React.KeyboardEvent<HTMLFormElement>) => {
    if (ev.key === 'Enter' && (ev.nativeEvent.isComposing || ev.nativeEvent.keyCode === 229)) {
      ev.preventDefault();
    }
  };

  const handleSubmit = (ev: React.FormEvent<HTMLFormElement>) => {
    ev.preventDefault();
    if (!state.writable || busy) return;
    void handleSaveOneClick();
  };

  const errorId = 'rule-form-error';

  return (
    <div className="space-y-4">
      {/* 只读或引擎未运行提示 */}
      {(!state.writable || !state.engine_available) && (
        <Card subtle padding="sm" className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2 text-[12.5px] text-[var(--text-secondary)]">
            <AlertTriangle className="h-4 w-4 text-[var(--warning)] shrink-0" aria-hidden="true" />
            <span className="break-words">
              {!state.writable
                ? t(
                    'rules.readonly_hint',
                    'Rules are currently read-only because no writable rules file is configured.',
                  )
                : t(
                    'rules.connected_stopped',
                    'Daemon connected, but the automation rule engine is currently stopped.',
                  )}
            </span>
          </div>
          <Button
            size="sm"
            variant="ghost"
            icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() => void onRefresh()}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        </Card>
      )}

      {/* 规则列表卡片 */}
      <RulesListCard
        state={state}
        busy={busy}
        summarizeTrigger={summarizeTrigger}
        onCreateNew={handleCreateNew}
        onToggleRule={(rule, enabled) => void handleToggleRule(rule, enabled)}
        onEditRule={handleEditRule}
        onRequestDelete={setDeleteTarget}
        onGoToTargets={onGoToTargets}
        t={t}
      />

      {/* 可视化规则编辑器 */}
      {form && (
        <Card>
          <CardHeader
            title={
              form.isNew
                ? t('rules.new', 'New rule')
                : `${t('rules.edit', 'Edit rule')}: ${form.id}`
            }
            description={undefined}
            tooltip={t(
              'rules.draft_save_hint',
              'Configure trigger conditions and switch action, then click Save & Apply.',
            )}
            tooltipLabel={t('common.more_info', 'More information')}
            action={
              <Switch
                checked={form.enabled}
                onChange={(enabled) => patchForm({ enabled })}
                label={t('rules.enable_after_save', 'Enable this rule after saving')}
              />
            }
          />

          <form onSubmit={handleSubmit} onKeyDown={handleFormKeyDown} className="space-y-4">
            {/* 基本标识与触发模式互斥切换 */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
              <div>
                <label
                  htmlFor="rule-id-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.id', 'Rule identifier')}
                </label>
                <input
                  id="rule-id-input"
                  type="text"
                  className="dk-input"
                  disabled={!form.isNew}
                  placeholder={t('rules.id_placeholder', 'For example work-desktop')}
                  aria-invalid={errorField === 'id' || undefined}
                  aria-describedby={errorField === 'id' ? errorId : undefined}
                  value={form.id}
                  onChange={(ev) => patchForm({ id: ev.target.value })}
                />
              </div>

              <div>
                <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                  {t('automation.trigger_mode', 'Trigger Mode')}
                </div>
                <SegmentedControl<TriggerMode>
                  fullWidth
                  ariaLabel={t('automation.trigger_mode', 'Trigger Mode')}
                  value={form.triggerMode}
                  onChange={(triggerMode) => patchForm({ triggerMode })}
                  options={[
                    {
                      value: 'event',
                      label: t('automation.mode.event', 'Instant Event'),
                      icon: <Zap className="h-3.5 w-3.5" aria-hidden="true" />,
                    },
                    {
                      value: 'usb_state',
                      label: t('automation.mode.usb_state', 'USB Presence State'),
                      icon: <Usb className="h-3.5 w-3.5" aria-hidden="true" />,
                      disabled: !state.usb_state_available && form.isNew,
                    },
                  ]}
                />
                {!state.usb_state_available && state.usb_state_reason && (
                  <p className="mt-1 text-[11.5px] text-[var(--warning)]">
                    {state.usb_state_reason}
                  </p>
                )}
              </div>
            </div>

            <RuleConditionEditor
              form={form}
              eventOptions={eventOptions}
              showUsbInputs={showUsbInputs}
              showSessionInput={showSessionInput}
              showNameInput={showNameInput}
              errorField={errorField}
              errorId={errorId}
              onPatchForm={patchForm}
              onAddExtraAttribute={addExtraAttribute}
              onUpdateExtraAttribute={updateExtraAttribute}
              onRemoveExtraAttribute={removeExtraAttribute}
              t={t}
            />

            <RuleActionEditor
              form={form}
              groupsCount={state.groups.length}
              displays={state.displays}
              targetOptions={targetOptions}
              groupOptions={groupOptions}
              errorField={errorField}
              errorId={errorId}
              onPatchForm={patchForm}
              onToggleDisplay={toggleDisplaySelection}
              onGoToTargets={onGoToTargets}
              t={t}
            />

            {formError && (
              <div
                id={errorId}
                role="alert"
                tabIndex={-1}
                className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger)]"
              >
                {formError}
              </div>
            )}

            <CardFooter>
              <Button type="button" variant="ghost" onClick={handleDiscardForm} disabled={busy}>
                {t('common.cancel', 'Cancel changes')}
              </Button>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="secondary"
                  loading={busy}
                  onClick={() => void handleValidate()}
                >
                  {t('rules.validate', 'Validate')}
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  loading={busy}
                  disabled={!state.writable}
                  icon={<Save className="h-3.5 w-3.5" aria-hidden="true" />}
                >
                  {t('targets.ui.save_apply', 'Save & Apply')}
                </Button>
              </div>
            </CardFooter>
          </form>
        </Card>
      )}

      {/* 删除确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void handleConfirmDelete()}
        title={t('common.delete', 'Delete')}
        description={
          deleteTarget ? `${deleteTarget.id} — ${summarizeTrigger(deleteTarget.when)}` : undefined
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
