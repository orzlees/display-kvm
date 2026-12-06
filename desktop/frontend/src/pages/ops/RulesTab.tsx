import { AlertTriangle, RefreshCw, Save, Usb, Zap } from 'lucide-react';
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
import type { RuleFormState, TriggerMode } from './rules/formModel';
import { RuleActionEditor } from './rules/RuleActionEditor';
import { RuleConditionEditor } from './rules/RuleConditionEditor';
import { RulesListCard } from './rules/RulesListCard';
import { useRulesTabState } from './rules/useRulesTabState';

export interface RulesTabProps {
  state: RulesStateResponse;
  onStateChange?: (next: RulesStateResponse) => void;
  onRefresh: () => Promise<void>;
}

export function RulesTab({ state, onStateChange, onRefresh }: RulesTabProps) {
  const {
    t,
    form,
    setForm,
    formDirty,
    formError,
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
    handleCreateNew,
    handleEditRule,
    handleDiscardForm,
    handleValidate,
    handleSaveOneClick,
    handleToggleRule,
    handleConfirmDelete,
  } = useRulesTabState(state, onStateChange, onRefresh);

  const patchForm = (patch: Partial<RuleFormState>) => {
    setForm((prev) => (prev ? { ...prev, ...patch } : prev));
  };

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

  return (
    <div className="space-y-4">
      {/* 只读或引擎未运行提示 */}
      {(!state.writable || !state.engine_available) && (
        <Card subtle padding="sm" className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 text-[12.5px] text-[var(--text-secondary)]">
            <AlertTriangle className="h-4 w-4 text-[var(--warning)] shrink-0" />
            <span>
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
            icon={<RefreshCw className="h-3.5 w-3.5" />}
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
        t={t}
      />

      {/* 可视化规则编辑器（无手写 JSON） */}
      {form && (
        <Card>
          <CardHeader
            title={
              form.isNew
                ? t('rules.new', 'New Rule')
                : `${t('rules.edit', 'Edit Rule')}: ${form.id}`
            }
            description={undefined}
            tooltip={t(
              'rules.draft_save_hint',
              '配置触发条件与切屏目标后，点击「保存生效」即可立即启用。',
            )}
            tooltipLabel={t('common.more_info', 'More information')}
            action={
              <Switch
                checked={form.enabled}
                onChange={(enabled) => patchForm({ enabled })}
                label={t('rules.enable_after_save', 'Enable after save')}
              />
            }
          />

          <div className="space-y-4">
            {/* 基本标识与触发模式互斥切换 */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
              <div>
                <label
                  htmlFor="rule-id-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.id', 'Rule ID')}
                </label>
                <input
                  id="rule-id-input"
                  type="text"
                  className="dk-input"
                  disabled={!form.isNew}
                  placeholder={t('rules.id_placeholder', 'e.g. work-usb-dock')}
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
                      label: t('automation.mode.event', 'Transient Event'),
                      icon: <Zap className="h-3.5 w-3.5" />,
                    },
                    {
                      value: 'usb_state',
                      label: t('automation.mode.usb_state', 'USB Persistent State'),
                      icon: <Usb className="h-3.5 w-3.5" />,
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
              onPatchForm={patchForm}
              t={t}
            />

            <RuleActionEditor
              form={form}
              groupsCount={state.groups.length}
              displays={state.displays}
              targetOptions={targetOptions}
              groupOptions={groupOptions}
              onPatchForm={patchForm}
              onToggleDisplay={toggleDisplaySelection}
              t={t}
            />

            {formError && (
              <div
                role="alert"
                className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger)]"
              >
                {formError}
              </div>
            )}
          </div>

          <CardFooter>
            <Button variant="ghost" onClick={() => setForm(null)} disabled={busy}>
              {t('common.cancel', 'Cancel')}
            </Button>
            <div className="flex items-center gap-2">
              <Button variant="secondary" loading={busy} onClick={() => void handleValidate()}>
                {t('rules.validate', 'Validate')}
              </Button>
              <Button
                variant="primary"
                loading={busy}
                icon={<Save className="h-3.5 w-3.5" />}
                onClick={() => void handleSaveOneClick()}
              >
                {t('targets.ui.save_apply', '保存生效')}
              </Button>
            </div>
          </CardFooter>
        </Card>
      )}

      {/* 删除确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void handleConfirmDelete()}
        title={t('common.delete', 'Delete Rule')}
        description={
          deleteTarget ? `${deleteTarget.id} — ${summarizeTrigger(deleteTarget.when)}` : undefined
        }
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel')}
        danger
        loading={busy}
      />
    </div>
  );
}
