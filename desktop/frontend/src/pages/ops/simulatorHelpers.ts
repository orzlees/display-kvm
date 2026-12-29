import type { BadgeTone } from '../../components/ui';
import type { TranslateFn } from '../../context/I18nContext';
import type { EventKind, HardwareEvent, RuleDecision } from '../../types/api';
import { parseUint16Input } from './formatters';
import { buildCleanUsbFilter, normalizeEventAttributes } from './sharedModels';

export const PAGE_STEP = 100;

const ISO_TIMESTAMP_RE =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:\d{2})$/;

export type SimErrorField = 'source' | 'observedAt' | 'vid' | 'pid' | 'extraAttrs';

export interface AttrRow {
  id: string;
  key: string;
  value: string;
}

export interface SimulationFormInput {
  kind: EventKind;
  source: string;
  name: string;
  observedAt: string;
  vid: string;
  pid: string;
  serial: string;
  path: string;
  sessionId: string;
  extraAttrs: AttrRow[];
}

export type BuildSimulationEventResult =
  | { ok: true; event: HardwareEvent }
  | { ok: false; field: SimErrorField; error: string };

export interface KeyedRuleDecision {
  dec: RuleDecision;
  order: number;
  rowKey: string;
}

export const DEFAULT_SOURCES: Record<EventKind, string> = {
  usb_added: 'usb',
  usb_removed: 'usb',
  resume: 'power',
  session_started: 'session',
  timer: 'scheduler',
  custom: 'simulator',
};

export const ERROR_FIELD_SELECTOR: Record<SimErrorField, string> = {
  source: '#sim-source-input',
  observedAt: '#sim-observed-at',
  vid: '#sim-usb-vid',
  pid: '#sim-usb-pid',
  extraAttrs: '[data-sim-attr-input="first"]',
};

export function isValidIsoTimestamp(raw: string): boolean {
  const trimmed = raw.trim();
  if (!ISO_TIMESTAMP_RE.test(trimmed)) return false;
  return !Number.isNaN(Date.parse(trimmed));
}

export function cmpStr(a: string, b: string): number {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

export function decisionTone(reason: string): BadgeTone {
  switch (reason) {
    case 'ready':
    case 'submitted':
    case 'completed':
      return 'success';
    case 'conflict':
      return 'danger';
    case 'pending':
    case 'cooldown':
    case 'in_flight':
      return 'warning';
    default:
      return 'neutral';
  }
}

export function filterAndSortDecisions(
  decisions: RuleDecision[] | null,
  filter: string,
  targetMap: Map<string, string>,
): KeyedRuleDecision[] {
  if (!decisions) return [];
  const q = filter.trim().toLowerCase();
  const keyed = decisions.map((dec, order) => ({
    dec,
    order,
    rowKey: `${dec.rule_id || 'rule'}-${dec.event_id || 'ev'}-${dec.reason}-${dec.request?.target_id || ''}-${order}`,
  }));
  const matched = q
    ? keyed.filter(({ dec }) => {
        const targetId = dec.request?.target_id ?? '';
        const targetName = targetId ? (targetMap.get(targetId) ?? targetId) : '';
        const hay = [dec.rule_id ?? '', dec.reason ?? '', targetId, targetName]
          .join(' ')
          .toLowerCase();
        return hay.includes(q);
      })
    : keyed;

  return [...matched].sort((a, b) => {
    const ruleCmp = cmpStr(a.dec.rule_id ?? '', b.dec.rule_id ?? '');
    if (ruleCmp !== 0) return ruleCmp;
    const reasonCmp = cmpStr(a.dec.reason ?? '', b.dec.reason ?? '');
    if (reasonCmp !== 0) return reasonCmp;
    const targetCmp = cmpStr(a.dec.request?.target_id ?? '', b.dec.request?.target_id ?? '');
    if (targetCmp !== 0) return targetCmp;
    return a.order - b.order;
  });
}

function buildUsbPayload(
  input: Pick<SimulationFormInput, 'vid' | 'pid' | 'serial' | 'path'>,
  t: TranslateFn,
): { ok: true; usb?: HardwareEvent['usb'] } | { ok: false; field: SimErrorField; error: string } {
  if (parseUint16Input(input.vid).error) {
    return {
      ok: false,
      field: 'vid',
      error: t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).'),
    };
  }
  if (parseUint16Input(input.pid).error) {
    return {
      ok: false,
      field: 'pid',
      error: t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).'),
    };
  }
  const cleanUsb = buildCleanUsbFilter(input, t);
  if (cleanUsb.error) {
    return { ok: false, field: 'vid', error: cleanUsb.error };
  }
  return {
    ok: true,
    // K02/K04：严禁在未填 VID/PID 时强注 vendor_id:0 / product_id:0；types/ 冻结不可改，此处仅做编译期类型收窄
    usb: cleanUsb.usb ? (cleanUsb.usb as HardwareEvent['usb']) : undefined,
  };
}

export function buildSimulationEvent(
  input: SimulationFormInput,
  t: TranslateFn,
  now: () => Date = () => new Date(),
): BuildSimulationEventResult {
  const trimmedSource = input.source.trim();
  if (!trimmedSource) {
    return {
      ok: false,
      field: 'source',
      error: t('rules.preview_source_placeholder', 'Event source is required.'),
    };
  }

  const currentNow = now();
  const effectiveObserved = input.observedAt.trim() || currentNow.toISOString();
  if (!isValidIsoTimestamp(effectiveObserved)) {
    return {
      ok: false,
      field: 'observedAt',
      error: t(
        'simulator.error.observed_at_invalid',
        'Observed time must be a valid ISO-8601 timestamp.',
      ),
    };
  }

  const event: HardwareEvent = {
    id: `sim-${currentNow.getTime()}`,
    kind: input.kind,
    source: trimmedSource,
    observed_at: effectiveObserved,
  };

  if ((input.kind === 'timer' || input.kind === 'custom') && input.name.trim()) {
    event.name = input.name.trim();
  }

  if (input.kind === 'usb_added' || input.kind === 'usb_removed') {
    const usbRes = buildUsbPayload(input, t);
    if (!usbRes.ok) return usbRes;
    if (usbRes.usb) event.usb = usbRes.usb;
  }

  const attrsRes = normalizeEventAttributes(input.sessionId, input.extraAttrs, {
    includeSession: input.kind === 'session_started',
    t,
  });
  if (attrsRes.error) {
    return { ok: false, field: 'extraAttrs', error: attrsRes.error };
  }
  if (attrsRes.attributes) {
    event.attributes = attrsRes.attributes;
  }

  return { ok: true, event };
}
