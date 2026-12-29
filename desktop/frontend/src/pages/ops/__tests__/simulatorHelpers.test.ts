import { describe, expect, it } from 'vitest';
import type { RuleDecision } from '../../../types/api';
import {
  buildSimulationEvent,
  filterAndSortDecisions,
  type SimulationFormInput,
} from '../simulatorHelpers';

const mockT = (
  key: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
): string => {
  const template = typeof paramsOrFb === 'string' ? paramsOrFb : (fb ?? key);
  if (typeof paramsOrFb === 'object' && paramsOrFb !== null) {
    return template.replace(/\{(\w+)\}/g, (_, k) => String(paramsOrFb[k] ?? ''));
  }
  return template;
};

const fixedNow = () => new Date('2026-01-15T10:00:00.000Z');

function baseInput(overrides: Partial<SimulationFormInput> = {}): SimulationFormInput {
  return {
    kind: 'usb_added',
    source: 'usb',
    name: '',
    observedAt: '2026-01-15T10:00:00Z',
    vid: '',
    pid: '',
    serial: '',
    path: '',
    sessionId: '',
    extraAttrs: [],
    ...overrides,
  };
}

describe('buildSimulationEvent', () => {
  it('validates required source and ISO-8601 observedAt timestamp', () => {
    const emptySource = buildSimulationEvent(baseInput({ source: '   ' }), mockT, fixedNow);
    expect(emptySource).toMatchObject({ ok: false, field: 'source' });

    const badTime = buildSimulationEvent(
      baseInput({ observedAt: '2026-01-15 10:00:00' }),
      mockT,
      fixedNow,
    );
    expect(badTime).toMatchObject({ ok: false, field: 'observedAt' });

    const emptyTime = buildSimulationEvent(baseInput({ observedAt: '' }), mockT, fixedNow);
    expect(emptyTime.ok).toBe(true);
    if (emptyTime.ok) {
      expect(emptyTime.event.observed_at).toBe('2026-01-15T10:00:00.000Z');
      expect(emptyTime.event.id).toBe(`sim-${fixedNow().getTime()}`);
    }
  });

  it('validates USB VID/PID and preserves K02/K04 invariant (never injects zero vendor/product ids)', () => {
    expect(buildSimulationEvent(baseInput({ vid: '0x10000' }), mockT, fixedNow)).toMatchObject({
      ok: false,
      field: 'vid',
    });
    expect(buildSimulationEvent(baseInput({ pid: '-1' }), mockT, fixedNow)).toMatchObject({
      ok: false,
      field: 'pid',
    });

    const serialOnly = buildSimulationEvent(baseInput({ serial: '  SN-42  ' }), mockT, fixedNow);
    expect(serialOnly.ok).toBe(true);
    if (serialOnly.ok) {
      expect(serialOnly.event.usb).toEqual({ serial: 'SN-42' });
      expect('vendor_id' in (serialOnly.event.usb ?? {})).toBe(false);
      expect('product_id' in (serialOnly.event.usb ?? {})).toBe(false);
    }

    const withHex = buildSimulationEvent(
      baseInput({ vid: '0x1234', pid: '4660', path: '/dev/bus/usb/001' }),
      mockT,
      fixedNow,
    );
    expect(withHex.ok).toBe(true);
    if (withHex.ok) {
      expect(withHex.event.usb).toEqual({
        vendor_id: 0x1234,
        product_id: 4660,
        path: '/dev/bus/usb/001',
      });
    }
  });

  it('attaches name only for timer/custom and validates session_id vs extra attributes', () => {
    const timerEv = buildSimulationEvent(
      baseInput({ kind: 'timer', source: 'scheduler', name: '  morning-switch  ', vid: 'not-num' }),
      mockT,
      fixedNow,
    );
    expect(timerEv.ok).toBe(true);
    if (timerEv.ok) {
      expect(timerEv.event.name).toBe('morning-switch');
      expect(timerEv.event.usb).toBeUndefined();
    }

    const sessionConflict = buildSimulationEvent(
      baseInput({
        kind: 'session_started',
        source: 'session',
        sessionId: 'sess-1',
        extraAttrs: [{ id: 'a1', key: 'session_id', value: 'dup' }],
      }),
      mockT,
      fixedNow,
    );
    expect(sessionConflict).toMatchObject({ ok: false, field: 'extraAttrs' });

    const sessionOk = buildSimulationEvent(
      baseInput({
        kind: 'session_started',
        source: 'session',
        sessionId: 'sess-1',
        extraAttrs: [{ id: 'a1', key: 'seat', value: 'seat0' }],
      }),
      mockT,
      fixedNow,
    );
    expect(sessionOk.ok).toBe(true);
    if (sessionOk.ok) {
      expect(sessionOk.event.attributes).toEqual({ session_id: 'sess-1', seat: 'seat0' });
    }
  });
});

describe('filterAndSortDecisions', () => {
  const decisions: RuleDecision[] = [
    { rule_id: 'r-b', event_id: 'e1', reason: 'ready', request: { target_id: 't2' } },
    { rule_id: 'r-a', event_id: 'e1', reason: 'ready', request: { target_id: 't-z' } },
    { rule_id: 'r-a', event_id: 'e1', reason: 'ready', request: { target_id: 't-a' } },
    { rule_id: 'r-a', event_id: 'e1', reason: 'cooldown', request: { target_id: 't-m' } },
  ];

  it('sorts deterministically by rule_id, reason, target_id, and filters by target display name', () => {
    const targetMap = new Map([
      ['t2', 'Office Dock'],
      ['t-z', 'Studio Mac'],
      ['t-a', 'Gaming Rig'],
    ]);
    const sorted = filterAndSortDecisions(decisions, '', targetMap);
    expect(
      sorted.map((x) => `${x.dec.rule_id}:${x.dec.reason}:${x.dec.request?.target_id}`),
    ).toEqual(['r-a:cooldown:t-m', 'r-a:ready:t-a', 'r-a:ready:t-z', 'r-b:ready:t2']);

    const filtered = filterAndSortDecisions(decisions, 'office dock', targetMap);
    expect(filtered).toHaveLength(1);
    expect(filtered[0].dec.rule_id).toBe('r-b');
  });
});
