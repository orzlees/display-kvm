import { Save } from 'lucide-react';
import type { SelectOption } from '../../../components/ui';
import {
  Button,
  Card,
  CardFooter,
  CardHeader,
  SegmentedControl,
  Select,
  Switch,
} from '../../../components/ui';
import type { SchedulesStateResponse } from '../../../types/api';
import {
  type ActionMode,
  type ScheduleFormState,
  type ScopeMode,
  type TranslateFn,
  WEEKDAY_KEYS,
  type WeekdayKey,
} from './formModel';
import { TimezonePickerRow } from './TimezonePickerRow';

export interface ScheduleFormCardProps {
  form: ScheduleFormState;
  state: SchedulesStateResponse;
  timezoneOptions: SelectOption[];
  targetOptions: SelectOption[];
  groupOptions: SelectOption[];
  previewNext: string;
  locale: string;
  formError: string;
  busy: boolean;
  onPatchForm: (patch: Partial<ScheduleFormState>) => void;
  onToggleWeekday: (day: WeekdayKey) => void;
  onToggleDisplay: (displayId: string) => void;
  onUseLocalTimezone: () => void;
  onPreviewNext: () => void;
  onCancel: () => void;
  onValidate: () => void;
  onSave: () => void;
  t: TranslateFn;
}

export function ScheduleFormCard({
  form,
  state,
  timezoneOptions,
  targetOptions,
  groupOptions,
  previewNext,
  locale,
  formError,
  busy,
  onPatchForm,
  onToggleWeekday,
  onToggleDisplay,
  onUseLocalTimezone,
  onPreviewNext,
  onCancel,
  onValidate,
  onSave,
  t,
}: ScheduleFormCardProps) {
  const weekdayLabels: Record<WeekdayKey, string> = {
    mon: t('automation.weekday.mon', 'Mon'),
    tue: t('automation.weekday.tue', 'Tue'),
    wed: t('automation.weekday.wed', 'Wed'),
    thu: t('automation.weekday.thu', 'Thu'),
    fri: t('automation.weekday.fri', 'Fri'),
    sat: t('automation.weekday.sat', 'Sat'),
    sun: t('automation.weekday.sun', 'Sun'),
  };

  return (
    <Card>
      <CardHeader
        title={
          form.isNew
            ? t('schedules.add', 'Add Schedule')
            : `${t('schedules.edit', 'Edit Schedule')}: ${form.id}`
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

      <div className="space-y-4">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
          <div>
            <label
              htmlFor="schedule-id-input"
              className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
            >
              {t('schedules.id', 'Schedule ID')}
            </label>
            <input
              id="schedule-id-input"
              type="text"
              className="dk-input"
              disabled={!form.isNew}
              placeholder={t('schedules.id_placeholder', 'e.g. morning-work')}
              value={form.id}
              onChange={(ev) => onPatchForm({ id: ev.target.value })}
            />
          </div>

          <div>
            <label
              htmlFor="schedule-time-input"
              className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
            >
              {t('schedules.time', 'Time (24h)')}
            </label>
            <input
              id="schedule-time-input"
              type="time"
              className="dk-input tabular-nums font-mono"
              value={form.time}
              onChange={(ev) => onPatchForm({ time: ev.target.value })}
            />
          </div>
        </div>

        {/* 星期选择器 */}
        <div>
          <div className="flex items-center justify-between gap-2 mb-1.5">
            <span className="text-[12.5px] font-medium text-[var(--text-secondary)]">
              {t('schedules.daily', 'Repeat Days')}
            </span>
            <span className="text-[11.5px] text-[var(--text-tertiary)]">
              {t(
                'automation.daily_schedule_note',
                'Daemon schedules run daily at the configured wall-clock time.',
              )}
            </span>
          </div>
          <fieldset
            className="flex flex-wrap gap-1.5 border-0 p-0 m-0"
            aria-label={t('schedules.daily', 'Repeat Days')}
          >
            {WEEKDAY_KEYS.map((day) => {
              const selected = form.weekdays.includes(day);
              return (
                <button
                  key={day}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => onToggleWeekday(day)}
                  className={[
                    'h-[30px] min-w-[44px] px-2.5 rounded-[var(--radius-sm)] border text-[12px] font-medium transition-colors cursor-pointer',
                    selected
                      ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                      : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)] hover:border-[var(--border-strong)]',
                  ].join(' ')}
                >
                  {weekdayLabels[day]}
                </button>
              );
            })}
          </fieldset>
        </div>

        {/* IANA 时区搜索下拉 + 一键使用本机时区 + 下次触发预览 */}
        <TimezonePickerRow
          timezone={form.timezone}
          timezoneOptions={timezoneOptions}
          previewNext={previewNext}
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
              {t('automation.schedule_mode', 'Execution Action')}
            </div>
            <SegmentedControl<ActionMode>
              ariaLabel={t('automation.schedule_mode', 'Execution Action')}
              value={form.actionMode}
              onChange={(actionMode) => onPatchForm({ actionMode })}
              options={[
                {
                  value: 'direct',
                  label: t('automation.schedule_direct', 'Direct Switch Target'),
                },
                {
                  value: 'timer_only',
                  label: t('automation.schedule_timer_only', 'Emit timer event only (Advanced)'),
                },
              ]}
            />
          </div>

          {form.actionMode === 'direct' ? (
            <div className="space-y-3">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <Select
                  id="schedule-target-select"
                  label={t('rules.target', 'Target Host')}
                  options={targetOptions}
                  value={form.targetId}
                  placeholder={t('rules.choose_target', 'Select target…')}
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
            role="alert"
            className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger)]"
          >
            {formError}
          </div>
        )}
      </div>

      <CardFooter>
        <Button variant="ghost" onClick={onCancel} disabled={busy}>
          {t('common.cancel', 'Cancel')}
        </Button>
        <div className="flex items-center gap-2">
          <Button variant="secondary" loading={busy} onClick={onValidate}>
            {t('common.validate', 'Validate')}
          </Button>
          <Button
            variant="primary"
            loading={busy}
            icon={<Save className="h-3.5 w-3.5" />}
            onClick={onSave}
          >
            {t('targets.ui.save_apply', '保存生效')}
          </Button>
        </div>
      </CardFooter>
    </Card>
  );
}
