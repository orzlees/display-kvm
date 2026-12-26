import type {
  AutomationRule,
  EventKind,
  RuleCondition,
  RulesStateResponse,
  SwitchRequest,
} from '../../../types/api';
import { formatHexUint16, parseUint16Input } from '../formatters';
import {
  buildCleanUsbFilter,
  normalizeEventAttributes,
  type ScopeMode,
  type TranslateFn,
} from '../sharedModels';

export type { ScopeMode, TranslateFn };

export type TriggerMode = 'event' | 'usb_state';

export type RuleFormErrorField =
  | 'id'
  | 'vid'
  | 'pid'
  | 'targetId'
  | 'groupId'
  | 'displayIds'
  | 'priority'
  | 'debounceMs'
  | 'cooldownMs'
  | 'extraAttributes';

export interface AttrPair {
  id?: string;
  key: string;
  value: string;
}

export interface RuleFormState {
  isNew: boolean;
  id: string;
  enabled: boolean;
  triggerMode: TriggerMode;
  eventKind: EventKind;
  usbPresent: 'present' | 'absent';
  source: string;
  name: string;
  vid: string;
  pid: string;
  serial: string;
  path: string;
  sessionId: string;
  extraAttributes: AttrPair[];
  targetId: string;
  scope: ScopeMode;
  groupId: string;
  displayIds: string[];
  priority: string;
  debounceMs: string;
  cooldownMs: string;
}

export interface ConditionVisibility {
  showUsb: boolean;
  showSession: boolean;
  showName: boolean;
}

export const ALL_EVENT_KINDS: EventKind[] = [
  'usb_added',
  'usb_removed',
  'resume',
  'session_started',
  'timer',
  'custom',
];

export function getEventKindLabel(kind: EventKind, t: TranslateFn): string {
  const fallbacks: Record<EventKind, string> = {
    usb_added: 'USB Device Added',
    usb_removed: 'USB Device Removed',
    session_started: 'Session Started',
    resume: 'System Wake / Resume',
    timer: 'Timer Event',
    custom: 'Custom Event',
  };
  return t(`rules.event.${kind}`, fallbacks[kind]);
}

export function createEmptyRuleForm(state: RulesStateResponse): RuleFormState {
  const firstAvailable = state.capabilities.find((c) => c.available)?.kind ?? 'usb_added';
  return {
    isNew: true,
    id: '',
    enabled: true,
    triggerMode: 'event',
    eventKind: firstAvailable,
    usbPresent: 'present',
    source: '',
    name: '',
    vid: '',
    pid: '',
    serial: '',
    path: '',
    sessionId: '',
    extraAttributes: [],
    targetId: state.targets[0]?.id ?? '',
    scope: 'all',
    groupId: state.groups[0]?.id ?? '',
    displayIds: [],
    priority: '',
    debounceMs: '',
    cooldownMs: '',
  };
}

export function ruleToForm(rule: AutomationRule): RuleFormState {
  const isStateRule = rule.when.usb_present !== undefined;
  const attrs = rule.when.attributes ?? {};
  const sessionId = attrs.session_id ?? '';
  const extraAttributes: AttrPair[] = Object.entries(attrs)
    .filter(([k]) => k !== 'session_id')
    .map(([key, value], idx) => ({ id: `attr-${idx + 1}`, key, value }));

  let scope: ScopeMode = 'all';
  if (rule.action.group_id) {
    scope = 'group';
  } else if (rule.action.display_ids && rule.action.display_ids.length > 0) {
    scope = 'displays';
  }

  return {
    isNew: false,
    id: rule.id,
    enabled: rule.enabled,
    triggerMode: isStateRule ? 'usb_state' : 'event',
    eventKind: rule.when.kind ?? 'usb_added',
    usbPresent: rule.when.usb_present === false ? 'absent' : 'present',
    source: rule.when.source ?? '',
    name: rule.when.name ?? '',
    vid: rule.when.usb?.vendor_id !== undefined ? formatHexUint16(rule.when.usb.vendor_id) : '',
    pid: rule.when.usb?.product_id !== undefined ? formatHexUint16(rule.when.usb.product_id) : '',
    serial: rule.when.usb?.serial ?? '',
    path: rule.when.usb?.path ?? '',
    sessionId,
    extraAttributes,
    targetId: rule.action.target_id,
    scope,
    groupId: rule.action.group_id ?? '',
    displayIds: rule.action.display_ids ? [...rule.action.display_ids] : [],
    priority: rule.priority !== undefined ? String(rule.priority) : '',
    debounceMs: rule.debounce_ms !== undefined ? String(rule.debounce_ms) : '',
    cooldownMs: rule.cooldown_ms !== undefined ? String(rule.cooldown_ms) : '',
  };
}

/**
 * 语义快照序列化：忽略行内 UI 标识与空白附加属性行，确保新建空白表单初始 formDirty 为 false。
 */
export function serializeRuleFormSemantics(draft: RuleFormState): string {
  const cleanExtras = draft.extraAttributes
    .map((p) => ({ key: p.key.trim(), value: p.value.trim() }))
    .filter((p) => p.key !== '' || p.value !== '');
  return JSON.stringify({
    id: draft.id.trim(),
    enabled: draft.enabled,
    triggerMode: draft.triggerMode,
    eventKind: draft.eventKind,
    usbPresent: draft.usbPresent,
    source: draft.source.trim(),
    name: draft.name.trim(),
    vid: draft.vid.trim(),
    pid: draft.pid.trim(),
    serial: draft.serial.trim(),
    path: draft.path.trim(),
    sessionId: draft.sessionId.trim(),
    extraAttributes: cleanExtras,
    targetId: draft.targetId,
    scope: draft.scope,
    groupId: draft.groupId,
    displayIds: [...draft.displayIds].sort(),
    priority: draft.priority.trim(),
    debounceMs: draft.debounceMs.trim(),
    cooldownMs: draft.cooldownMs.trim(),
  });
}

export function summarizeRuleTrigger(when: RuleCondition, t: TranslateFn): string {
  if (when.usb_present !== undefined) {
    const base = when.usb_present
      ? t('automation.usb_present', 'USB Present')
      : t('automation.usb_absent', 'USB Absent');
    const details: string[] = [];
    if (when.usb?.vendor_id !== undefined)
      details.push(`VID ${formatHexUint16(when.usb.vendor_id)}`);
    if (when.usb?.product_id !== undefined)
      details.push(`PID ${formatHexUint16(when.usb.product_id)}`);
    if (when.usb?.serial) details.push(`SN ${when.usb.serial}`);
    return details.length > 0 ? `${base} (${details.join(' · ')})` : base;
  }
  const kindText = when.kind ? getEventKindLabel(when.kind, t) : t('common.unknown', 'Unknown');
  const extras: string[] = [];
  if (when.name) extras.push(when.name);
  if (when.usb?.vendor_id !== undefined) extras.push(`VID ${formatHexUint16(when.usb.vendor_id)}`);
  if (when.usb?.product_id !== undefined)
    extras.push(`PID ${formatHexUint16(when.usb.product_id)}`);
  if (when.attributes?.session_id) extras.push(`session=${when.attributes.session_id}`);
  return extras.length > 0 ? `${kindText} (${extras.join(' · ')})` : kindText;
}

function parseOptionalInt(raw: string, allowNegative: boolean): number | undefined | null {
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const num = Number.parseInt(trimmed, 10);
  if (!Number.isFinite(num) || String(num) !== trimmed) return null;
  if (!allowNegative && num < 0) return null;
  return num;
}

export function buildRuleFromForm(
  draft: RuleFormState,
  t: TranslateFn,
  visibility?: ConditionVisibility,
): { rule?: AutomationRule; error?: string; errorField?: RuleFormErrorField } {
  const id = draft.id.trim();
  if (!id) {
    return { error: t('rules.error.id_required', 'Rule ID is required.'), errorField: 'id' };
  }
  if (!draft.targetId) {
    return {
      error: t('rules.choose_target', 'Please choose a switch target.'),
      errorField: 'targetId',
    };
  }

  const showUsb =
    visibility?.showUsb ??
    (draft.triggerMode === 'usb_state' ||
      draft.eventKind === 'usb_added' ||
      draft.eventKind === 'usb_removed');
  const showSession =
    visibility?.showSession ??
    (draft.triggerMode === 'event' && draft.eventKind === 'session_started');
  const showName =
    visibility?.showName ??
    (draft.triggerMode === 'event' &&
      (draft.eventKind === 'timer' || draft.eventKind === 'custom'));

  let usb: RuleCondition['usb'] | undefined;
  if (showUsb) {
    if (parseUint16Input(draft.vid).error) {
      return {
        error: t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).'),
        errorField: 'vid',
      };
    }
    if (parseUint16Input(draft.pid).error) {
      return {
        error: t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).'),
        errorField: 'pid',
      };
    }
    const cleanUsb = buildCleanUsbFilter(
      {
        vid: draft.vid,
        pid: draft.pid,
        serial: draft.serial,
        path: draft.path,
      },
      t,
    );
    if (cleanUsb.error) {
      return { error: cleanUsb.error, errorField: 'vid' };
    }
    usb = cleanUsb.usb;
  }

  let when: RuleCondition;
  if (draft.triggerMode === 'usb_state') {
    // 持续状态模式与瞬时事件互斥，绝不混带 kind/source/name/attributes 字段
    when = {
      usb_present: draft.usbPresent === 'present',
      ...(usb ? { usb } : {}),
    };
  } else {
    const attrsRes = normalizeEventAttributes(draft.sessionId, draft.extraAttributes, {
      includeSession: showSession,
      t,
    });
    if (attrsRes.error) {
      return { error: attrsRes.error, errorField: 'extraAttributes' };
    }
    when = {
      kind: draft.eventKind,
      ...(draft.source.trim() ? { source: draft.source.trim() } : {}),
      ...(showName && draft.name.trim() ? { name: draft.name.trim() } : {}),
      ...(usb ? { usb } : {}),
      ...(attrsRes.attributes ? { attributes: attrsRes.attributes } : {}),
    };
  }

  const action: SwitchRequest = { target_id: draft.targetId };
  if (draft.scope === 'group') {
    if (!draft.groupId) {
      return {
        error: t('rules.error.choose_group', 'Please select a display group.'),
        errorField: 'groupId',
      };
    }
    action.group_id = draft.groupId;
  } else if (draft.scope === 'displays') {
    if (draft.displayIds.length === 0) {
      return {
        error: t('rules.error.choose_display', 'Please select at least one display.'),
        errorField: 'displayIds',
      };
    }
    action.display_ids = [...draft.displayIds];
  }

  const priority = parseOptionalInt(draft.priority, true);
  if (priority === null) {
    return {
      error: t('automation.invalid_priority', 'Priority must be an integer.'),
      errorField: 'priority',
    };
  }
  const debounceMs = parseOptionalInt(draft.debounceMs, false);
  if (debounceMs === null) {
    return {
      error: t('automation.invalid_debounce', 'Debounce must be a non-negative integer (ms).'),
      errorField: 'debounceMs',
    };
  }
  const cooldownMs = parseOptionalInt(draft.cooldownMs, false);
  if (cooldownMs === null) {
    return {
      error: t('automation.invalid_cooldown', 'Cooldown must be a non-negative integer (ms).'),
      errorField: 'cooldownMs',
    };
  }

  const rule: AutomationRule = {
    id,
    enabled: draft.enabled,
    ...(priority !== undefined ? { priority } : {}),
    ...(debounceMs !== undefined ? { debounce_ms: debounceMs } : {}),
    ...(cooldownMs !== undefined ? { cooldown_ms: cooldownMs } : {}),
    when,
    action,
  };
  return { rule };
}
