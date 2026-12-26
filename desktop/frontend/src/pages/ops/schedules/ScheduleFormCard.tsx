import { ArrowRight, Save } from 'lucide-react';
import type React from 'react';
import { useEffect } from 'react';
import type { SelectOption } from '../../../components/ui';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  CardHeader,
  SegmentedControl,
  Select,
  Switch,
} from '../../../components/ui';
import type { SchedulesStateResponse } from '../../../types/api';
import type {
  ActionMode,
  ScheduleFormErrorField,
  ScheduleFormState,
  ScopeMode,
  TranslateFn,
} from './formModel';
import { TimezonePickerRow } from './TimezonePickerRow';

export interface ScheduleFormCardProps {
  form: ScheduleFormState;
  state: SchedulesStateResponse;
  timezoneOptions: SelectOption[];
  targetOptions: SelectOption[];
  groupOptions: SelectOption[];
  previewNext: string;
  previewLoading?: boolean;
  locale: string;
  formError: string;
  errorField: ScheduleFormErrorField | null;
  busy: boolean;
  onPatchForm: (patch: Partial<ScheduleFormState>) => void;
  onToggleDisplay: (displayId: string) => void;
  onUseLocalTimezone: () => void;
  onPreviewNext: () => void;
  onCancel: () => void;
  onValidate: () => void;
  onSave: () => void;
  onGoToTargets?: () => void;
  t: TranslateFn;
}

const ERROR_FIELD_ELEMENT_MAP: Record<ScheduleFormErrorField, string> = {
  id: '#schedule-id-input',
  time: '#schedule-time-input',
  timezone: '#schedule-timezone-select',
  targetId: '#schedule-target-select',
  groupId: '#schedule-group-select',
  displayIds: '#schedule-form-error',
};

export function ScheduleFormCard({
  form,
  state,
  timezoneOptions,
  targetOptions,
  groupOptions,
  previewNext,
  previewLoading,
  locale,
  formError,
  errorField,
  busy,
  onPatchForm,
  onToggleDisplay,
  onUseLocalTimezone,
  onPreviewNext,
  onCancel,
  onValidate,
  onSave,
  onGoToTargets,
  t,
}: ScheduleFormCardProps) {
  const errorId = 'schedule-form-error';

  useEffect(() => {
    if (!errorField) return;
    const el = document.querySelector<HTMLElement>(ERROR_FIELD_ELEMENT_MAP[errorField]);
    el?.focus();
  }, [errorField]);

  const handleFormKeyDown = (ev: React.KeyboardEvent<HTMLFormElement>) => {
    if (ev.key === 'Enter' && (ev.nativeEvent.isComposing || ev.nativeEvent.keyCode === 229)) {
      ev.preventDefault();
    }
  };

  const handleSubmit = (ev: React.FormEvent<HTMLFormElement>) => {
    ev.preventDefault();
    if (!state.writable || busy) return;
    onSave();
  };

  return (
    <Card>
      <CardHeader
        title={
          form.isNew
            ? t('schedules.add', 'Add schedule')
            : `${t('schedules.edit', 'Edit schedule')}: ${form.id}`
        }
        tooltip={t(
          'schedules.start_hint',
          'Configure time, IANA timezone, and direct switch target.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          <Switch
            checked={form.enabled}
            onChange={(enabled) => onPatchForm({ enabled })}
            label={t('schedules.enable', 'Enabled')}
          />
        }
      />

      <form onSubmit={handleSubmit} onKeyDown={handleFormKeyDown} className="space-y-4">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
          <div>
            <label
              htmlFor="schedule-id-input"
              className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
            >
              {t('schedules.id', 'Schedule identifier')}
            </label>
            <input
              id="schedule-id-input"
              type="text"
              className="dk-input"
              disabled={!form.isNew}
              placeholder={t('schedules.id_placeholder', 'e.g. morning-work')}
              aria-invalid={errorField === 'id' || undefined}
              aria-describedby={errorField === 'id' ? errorId : undefined}
              value={form.id}
              onChange={(ev) => onPatchForm({ id: ev.target.value })}
            />
          </div>

          <div>
            <label
              htmlFor="schedule-time-input"
              className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
            >
              {t('schedules.time', 'Daily time')}
            </label>
            <input
              id="schedule-time-input"
              type="time"
              className="dk-input tabular-nums font-mono"
              aria-invalid={errorField === 'time' || undefined}
              aria-describedby={errorField === 'time' ? errorId : undefined}
              value={form.time}
              onChange={(ev) => onPatchForm({ time: ev.target.value })}
            />
          </div>
        </div>

        {/* 只读每日执行徽标：后端 Schedule 协议仅支持每日触发，不提供假星期切换 */}
        <div className="flex flex-wrap items-center gap-2 rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2">
          <Badge tone="neutral" size="sm" data-testid="schedule-daily-badge">
            {t('schedules.daily_badge', 'Daily')}
          </Badge>
          <span className="text-[12px] text-[var(--text-secondary)]">
            {t(
              'automation.daily_schedule_note',
              'Daemon schedules run daily at the configured wall-clock time.',
            )}
          </span>
        </div>

        {/* IANA 时区搜索下拉 + 一键使用本机时区 + 下次触发预览 */}
        <TimezonePickerRow
          timezone={form.timezone}
          timezoneOptions={timezoneOptions}
          previewNext={previewNext}
          previewLoading={previewLoading}
          error={
            errorField === 'timezone'
              ? t(
                  'schedules.zone_hint',
                  'Specify an IANA time zone explicitly, for example Asia/Shanghai or UTC.',
                )
              : undefined
          }
          locale={locale}
          onTimezoneChange={(timezone) => onPatchForm({ timezone })}
          onUseLocalTimezone={onUseLocalTimezone}
          onPreviewNext={onPreviewNext}
          t={t}
        />

        {/* 执行动作模式：直连切屏目标 vs 高级仅发射 timer 事件 */}
        <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3">
          <div>
            <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
              {t('automation.schedule_mode', 'Action Mode')}
            </div>
            <SegmentedControl<ActionMode>
              ariaLabel={t('automation.schedule_mode', 'Action Mode')}
              value={form.actionMode}
              onChange={(actionMode) => onPatchForm({ actionMode })}
              options={[
                {
                  value: 'direct',
                  label: t('automation.schedule_direct', 'Direct switch target'),
                },
                {
                  value: 'timer_only',
                  label: t('automation.schedule_timer_only', 'Emit timer event only (advanced)'),
                },
              ]}
            />
          </div>

          {form.actionMode === 'direct' ? (
            <div className="space-y-3">
              {targetOptions.length === 0 && (
                <div
                  data-testid="schedules-empty-targets-hint"
                  className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--text-primary)]"
                >
                  <span>
                    {t(
                      'automation.empty_targets_hint',
                      'No switch targets are configured yet. Create a target before enabling rules or schedules.',
                    )}
                  </span>
                  {onGoToTargets && (
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      icon={<ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />}
                      onClick={onGoToTargets}
                    >
                      {t('automation.go_to_targets', 'Go to Targets')}
                    </Button>
                  )}
                </div>
              )}

              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <Select
                  id="schedule-target-select"
                  label={t('rules.target', 'Target Host')}
                  options={targetOptions}
                  value={form.targetId}
                  placeholder={t('rules.choose_target', 'Choose a switch target')}
                  error={
                    errorField === 'targetId'
                      ? t('rules.choose_target', 'Choose a switch target')
                      : undefined
                  }
                  onChange={(targetId) => onPatchForm({ targetId })}
                />
                <div>
                  <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                    {t('rules.scope', 'Scope')}
                  </div>
                  <SegmentedControl<ScopeMode>
                    fullWidth
                    ariaLabel={t('rules.scope', 'Scope')}
                    value={form.scope}
                    onChange={(scope) => onPatchForm({ scope })}
                    options={[
                      { value: 'all', label: t('rules.scope_target', 'All Mapped') },
                      {
                        value: 'group',
                        label: t('rules.scope_group', 'Group'),
                        disabled: state.groups.length === 0,
                      },
                      {
                        value: 'displays',
                        label: t('rules.scope_displays', 'Displays'),
                        disabled: state.displays.length === 0,
                      },
                    ]}
                  />
                </div>
              </div>

              {form.scope === 'group' && (
                <Select
                  id="schedule-group-select"
                  label={t('rules.scope_group', 'Display Group')}
                  options={groupOptions}
                  value={form.groupId}
                  placeholder={t('rules.choose_group', 'Select group…')}
                  error={
                    errorField === 'groupId'
                      ? t('rules.error.choose_group', 'Choose the display group to apply.')
                      : undefined
                  }
                  onChange={(groupId) => onPatchForm({ groupId })}
                />
              )}

              {form.scope === 'displays' && (
                <div className="flex flex-wrap gap-2">
                  {state.displays.map((disp) => {
                    const active = form.displayIds.includes(disp.id);
                    return (
                      <button
                        key={disp.id}
                        type="button"
                        aria-pressed={active}
                        onClick={() => onToggleDisplay(disp.id)}
                        className={[
                          'px-2.5 py-1 rounded-[var(--radius-pill)] text-[12px] font-medium border transition-colors cursor-pointer',
                          active
                            ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                            : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)] hover:border-[var(--border-strong)]',
                        ].join(' ')}
                      >
                        {disp.name || disp.id}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          ) : (
            <p className="text-[12px] text-[var(--text-secondary)]">
              {t(
                'schedules.footer_rules',
                'Emits a timer event matched by event rules without binding a direct switch target.',
              )}
            </p>
          )}
        </div>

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
          <Button type="button" variant="ghost" onClick={onCancel} disabled={busy}>
            {t('common.cancel', 'Cancel changes')}
          </Button>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" loading={busy} onClick={onValidate}>
              {t('common.validate', 'Validate')}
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
  );
}
