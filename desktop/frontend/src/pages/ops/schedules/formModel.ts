import type { ScheduleItem, SchedulesStateResponse, SwitchRequest } from '../../../types/api';
import type { ScopeMode, TranslateFn } from '../sharedModels';
import { detectLocalTimezone } from '../timezones';

export type { ScopeMode, TranslateFn };

export type ActionMode = 'direct' | 'timer_only';

export type ScheduleFormErrorField =
  | 'id'
  | 'time'
  | 'timezone'
  | 'targetId'
  | 'groupId'
  | 'displayIds';

export interface ScheduleFormState {
  isNew: boolean;
  id: string;
  enabled: boolean;
  time: string;
  timezone: string;
  actionMode: ActionMode;
  targetId: string;
  scope: ScopeMode;
  groupId: string;
  displayIds: string[];
}

export function createEmptyScheduleForm(state: SchedulesStateResponse): ScheduleFormState {
  const defaultTz = state.local_timezone || detectLocalTimezone('UTC');
  return {
    isNew: true,
    id: '',
    enabled: true,
    time: '09:00',
    timezone: defaultTz,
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
    actionMode: hasAction ? 'direct' : 'timer_only',
    targetId: item.action?.target_id ?? state.targets[0]?.id ?? '',
    scope,
    groupId: item.action?.group_id ?? state.groups[0]?.id ?? '',
    displayIds: item.action?.display_ids ? [...item.action.display_ids] : [],
  };
}

/**
 * 语义快照序列化：忽略 isNew 标志并规范化空格与显示数组顺序，确保空白新建表单初始 formDirty 为 false。
 */
export function serializeScheduleFormSemantics(draft: ScheduleFormState): string {
  return JSON.stringify({
    id: draft.id.trim(),
    enabled: draft.enabled,
    time: draft.time.trim(),
    timezone: draft.timezone.trim(),
    actionMode: draft.actionMode,
    targetId: draft.actionMode === 'direct' ? draft.targetId : '',
    scope: draft.actionMode === 'direct' ? draft.scope : 'all',
    groupId: draft.actionMode === 'direct' && draft.scope === 'group' ? draft.groupId : '',
    displayIds:
      draft.actionMode === 'direct' && draft.scope === 'displays'
        ? [...draft.displayIds].sort()
        : [],
  });
}

export function buildScheduleFromForm(
  draft: ScheduleFormState,
  t: TranslateFn,
): { item?: ScheduleItem; error?: string; errorField?: ScheduleFormErrorField } {
  const id = draft.id.trim();
  if (!id) {
    return {
      error: t('schedules.error.id_required', 'Schedule ID is required.'),
      errorField: 'id',
    };
  }
  if (!/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(draft.time)) {
    return {
      error: t('schedules.time_hint', 'Use 24-hour HH:MM format, for example 09:00.'),
      errorField: 'time',
    };
  }
  const timezone = draft.timezone.trim();
  if (!timezone || timezone === 'Local') {
    return {
      error: t(
        'schedules.zone_hint',
        'Specify an IANA time zone explicitly, for example Asia/Shanghai or UTC.',
      ),
      errorField: 'timezone',
    };
  }

  let action: SwitchRequest | undefined;
  if (draft.actionMode === 'direct') {
    if (!draft.targetId) {
      return {
        error: t('rules.choose_target', 'Choose a switch target'),
        errorField: 'targetId',
      };
    }
    action = { target_id: draft.targetId };
    if (draft.scope === 'group') {
      if (!draft.groupId) {
        return {
          error: t('rules.error.choose_group', 'Choose the display group to apply.'),
          errorField: 'groupId',
        };
      }
      action.group_id = draft.groupId;
    } else if (draft.scope === 'displays') {
      if (draft.displayIds.length === 0) {
        return {
          error: t('rules.error.choose_display', 'Select at least one display.'),
          errorField: 'displayIds',
        };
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
