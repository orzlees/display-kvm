import { CalendarClock, Edit3, Plus, Trash2 } from 'lucide-react';
import { Badge, Button, Card, CardHeader, EmptyState, Switch } from '../../../components/ui';
import type { ScheduleItem, SchedulesStateResponse } from '../../../types/api';
import { formatOptionName, formatTimestamp, summarizeSwitchScope } from '../formatters';
import type { TranslateFn } from './formModel';

export interface SchedulesListCardProps {
  state: SchedulesStateResponse;
  statusById: Map<string, SchedulesStateResponse['statuses'][number]>;
  locale: string;
  busy: boolean;
  onCreateNew: () => void;
  onToggleSchedule: (item: ScheduleItem, enabled: boolean) => void;
  onEditSchedule: (item: ScheduleItem) => void;
  onRequestDelete: (item: ScheduleItem) => void;
  t: TranslateFn;
}

export function SchedulesListCard({
  state,
  statusById,
  locale,
  busy,
  onCreateNew,
  onToggleSchedule,
  onEditSchedule,
  onRequestDelete,
  t,
}: SchedulesListCardProps) {
  return (
    <Card>
      <CardHeader
        title={t('schedules.your_schedules', 'Schedules')}
        description={t(
          'schedules.description',
          'Schedule daily input switches with explicit IANA timezones.',
        )}
        action={
          <Button
            variant="primary"
            size="sm"
            disabled={!state.writable || busy}
            icon={<Plus className="h-3.5 w-3.5" />}
            onClick={onCreateNew}
          >
            {t('schedules.add', 'Add Schedule')}
          </Button>
        }
      />

      {state.schedules.length === 0 ? (
        <EmptyState
          compact
          icon={<CalendarClock className="h-5 w-5" />}
          title={t('automation.empty_schedules', 'No schedules configured')}
          description={t(
            'schedules.empty_hint',
            'Create a daily schedule to switch to a target automatically.',
          )}
        />
      ) : (
        <div className="space-y-2.5">
          {state.schedules.map((item) => {
            const status = statusById.get(item.id);
            const nextTriggerText = status?.next_trigger
              ? formatTimestamp(status.next_trigger, locale)
              : t('automation.no_next_trigger', 'Not scheduled');
            const directActionLabel = item.action
              ? `${formatOptionName(item.action.target_id, state.targets)} · ${summarizeSwitchScope(
                  item.action,
                  state.groups,
                  state.displays,
                  t('rules.all_displays', 'All mapped displays'),
                )}`
              : null;

            return (
              <div
                key={item.id}
                data-schedule-id={item.id}
                className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3"
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-[14px] font-semibold text-[var(--text-primary)] tabular-nums">
                      {item.time}
                    </span>
                    <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                      {item.id}
                    </span>
                    <Badge tone="neutral" size="sm">
                      {item.timezone}
                    </Badge>
                    <Badge tone={item.enabled ? 'success' : 'neutral'} dot size="sm">
                      {item.enabled
                        ? t('common.enabled', 'Enabled')
                        : t('common.disabled', 'Disabled')}
                    </Badge>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-[12px] text-[var(--text-secondary)]">
                    {directActionLabel ? (
                      <Badge tone="accent" size="sm">
                        {t('automation.schedule_direct', 'Direct Switch')}: {directActionLabel}
                      </Badge>
                    ) : (
                      <Badge tone="neutral" size="sm">
                        {t('automation.schedule_timer_only', 'Emit timer event only')}
                      </Badge>
                    )}
                    <span className="tabular-nums">
                      {t('automation.next_trigger', 'Next trigger')}: {nextTriggerText}
                    </span>
                  </div>
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  <Switch
                    size="sm"
                    checked={item.enabled}
                    disabled={!state.writable || busy}
                    onChange={(enabled) => onToggleSchedule(item, enabled)}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={!state.writable || busy}
                    icon={<Edit3 className="h-3.5 w-3.5" />}
                    onClick={() => onEditSchedule(item)}
                  >
                    {t('common.edit', 'Edit')}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={!state.writable || busy}
                    aria-label={`${t('common.delete', 'Delete')} ${item.id}`}
                    icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                    onClick={() => onRequestDelete(item)}
                  />
                </div>
              </div>
            );
          })}
        </div>
      )}
    </Card>
  );
}
