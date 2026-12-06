import type { ScheduleItem, SchedulesStateResponse, SwitchRequest } from '../../../types/api';
import { detectLocalTimezone } from '../timezones';

export type ActionMode = 'direct' | 'timer_only';
export type ScopeMode = 'all' | 'group' | 'displays';

export const WEEKDAY_KEYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const;
export type WeekdayKey = (typeof WEEKDAY_KEYS)[number];

export interface ScheduleFormState {
  isNew: boolean;
  id: string;
  enabled: boolean;
  time: string;
  timezone: string;
  weekdays: WeekdayKey[];
  actionMode: ActionMode;
  targetId: string;
  scope: ScopeMode;
  groupId: string;
  displayIds: string[];
}

export type TranslateFn = (
  k: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
) => string;

export function createEmptyScheduleForm(state: SchedulesStateResponse): ScheduleFormState {
  const defaultTz = state.local_timezone || detectLocalTimezone('UTC');
  return {
    isNew: true,
    id: '',
    enabled: true,
    time: '09:00',
    timezone: defaultTz,
    weekdays: [...WEEKDAY_KEYS],
    actionMode: state.targets.length > 0 ? 'direct' : 'timer_only',
    targetId: state.targets[0]?.id ?? '',
    scope: 'all',
    groupId: state.groups[0]?.id ?? '',
    displayIds: [],
  };
}

export function scheduleToForm(
  item: ScheduleItem,
  state: SchedulesStateResponse,
): ScheduleFormState {
  const hasAction = Boolean(item.action?.target_id);
  let scope: ScopeMode = 'all';
  if (item.action?.group_id) {
    scope = 'group';
  } else if (item.action?.display_ids && item.action.display_ids.length > 0) {
    scope = 'displays';
  }
  return {
    isNew: false,
    id: item.id,
    enabled: item.enabled,
    time: item.time,
    timezone: item.timezone,
    weekdays: [...WEEKDAY_KEYS],
    actionMode: hasAction ? 'direct' : 'timer_only',
    targetId: item.action?.target_id ?? state.targets[0]?.id ?? '',
    scope,
    groupId: item.action?.group_id ?? state.groups[0]?.id ?? '',
    displayIds: item.action?.display_ids ? [...item.action.display_ids] : [],
  };
}

export function buildScheduleFromForm(
  draft: ScheduleFormState,
  t: TranslateFn,
): { item?: ScheduleItem; error?: string } {
  const id = draft.id.trim();
  if (!id) {
    return { error: t('schedules.id', 'Schedule ID is required.') };
  }
  if (!/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(draft.time)) {
    return { error: t('schedules.time_hint', 'Time must be in 24-hour HH:MM format.') };
  }
  const timezone = draft.timezone.trim();
  if (!timezone || timezone === 'Local') {
    return { error: t('schedules.zone_hint', 'Please choose an explicit IANA timezone or UTC.') };
  }

  let action: SwitchRequest | undefined;
  if (draft.actionMode === 'direct') {
    if (!draft.targetId) {
      return { error: t('rules.choose_target', 'Please choose a switch target.') };
    }
    action = { target_id: draft.targetId };
    if (draft.scope === 'group') {
      if (!draft.groupId) {
        return { error: t('rules.error.choose_group', 'Please select a display group.') };
      }
      action.group_id = draft.groupId;
    } else if (draft.scope === 'displays') {
      if (draft.displayIds.length === 0) {
        return { error: t('rules.error.choose_display', 'Please select at least one display.') };
      }
      action.display_ids = [...draft.displayIds];
    }
  }

  // 后端 scheduler.Schedule 严格执行 DisallowUnknownFields，仅发送协议定义的 5 个字段
  return {
    item: {
      id,
      enabled: draft.enabled,
      time: draft.time,
      timezone,
      ...(action ? { action } : {}),
    },
  };
}
