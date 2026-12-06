import type {
  AutomationRule,
  EventKind,
  RuleCondition,
  RulesStateResponse,
  SwitchRequest,
} from '../../../types/api';
import { formatHexUint16, parseUint16Input } from '../formatters';

export type TriggerMode = 'event' | 'usb_state';
export type ScopeMode = 'all' | 'group' | 'displays';

export interface AttrPair {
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

export const ALL_EVENT_KINDS: EventKind[] = [
  'usb_added',
  'usb_removed',
  'resume',
  'session_started',
  'timer',
  'custom',
];

export type TranslateFn = (
  k: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
) => string;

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
    .map(([key, value]) => ({ key, value }));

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
): { rule?: AutomationRule; error?: string } {
  const id = draft.id.trim();
  if (!id) {
    return { error: t('rules.id', 'Rule ID is required.') };
  }
  if (!draft.targetId) {
    return { error: t('rules.choose_target', 'Please choose a switch target.') };
  }

  const vidParsed = parseUint16Input(draft.vid);
  if (vidParsed.error) {
    return {
      error: t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).'),
    };
  }
  const pidParsed = parseUint16Input(draft.pid);
  if (pidParsed.error) {
    return {
      error: t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).'),
    };
  }

  const usb: RuleCondition['usb'] = {};
  if (vidParsed.value !== undefined) usb.vendor_id = vidParsed.value;
  if (pidParsed.value !== undefined) usb.product_id = pidParsed.value;
  if (draft.serial.trim()) usb.serial = draft.serial.trim();
  if (draft.path.trim()) usb.path = draft.path.trim();
  const hasUsb = Object.keys(usb).length > 0;

  let when: RuleCondition;
  if (draft.triggerMode === 'usb_state') {
    // 持续状态模式与瞬时事件互斥，绝不混带 kind/source/name/attributes 字段
    when = {
      usb_present: draft.usbPresent === 'present',
      ...(hasUsb ? { usb } : {}),
    };
  } else {
    const attributes: Record<string, string> = {};
    if (draft.sessionId.trim()) {
      attributes.session_id = draft.sessionId.trim();
    }
    for (const pair of draft.extraAttributes) {
      const k = pair.key.trim();
      const v = pair.value.trim();
      if (k && v) {
        attributes[k] = v;
      }
    }
    when = {
      kind: draft.eventKind,
      ...(draft.source.trim() ? { source: draft.source.trim() } : {}),
      ...(draft.name.trim() ? { name: draft.name.trim() } : {}),
      ...(hasUsb ? { usb } : {}),
      ...(Object.keys(attributes).length > 0 ? { attributes } : {}),
    };
  }

  const action: SwitchRequest = { target_id: draft.targetId };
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

  const priority = parseOptionalInt(draft.priority, true);
  if (priority === null) {
    return { error: t('automation.invalid_priority', 'Priority must be an integer.') };
  }
  const debounceMs = parseOptionalInt(draft.debounceMs, false);
  if (debounceMs === null) {
    return {
      error: t('automation.invalid_debounce', 'Debounce must be a non-negative integer (ms).'),
    };
  }
  const cooldownMs = parseOptionalInt(draft.cooldownMs, false);
  if (cooldownMs === null) {
    return {
      error: t('automation.invalid_cooldown', 'Cooldown must be a non-negative integer (ms).'),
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
