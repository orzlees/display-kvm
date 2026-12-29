import { describe, expect, it } from 'vitest';
import type { HotkeyBinding, HotkeyStatus } from '../../../types/api';
import {
  consumeTrackedRevision,
  hasExternalPendingHistory,
  sameHotkeyStatuses,
  trackBoundedRevision,
  validateBindings,
} from '../hotkeysHelpers';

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

describe('validateBindings', () => {
  it('enforces required accelerator, target, group, and displays under explicit scopes', () => {
    const missingAccel: HotkeyBinding = {
      id: 'hotkey-1',
      enabled: true,
      accelerator: '   ',
      action: { target_id: 'mac' },
    };
    expect(validateBindings([missingAccel], { 'hotkey-1': 'all' }, mockT)).toContain('hotkey-1');

    const missingTarget: HotkeyBinding = {
      id: 'hotkey-1',
      enabled: true,
      accelerator: 'Ctrl+Alt+1',
      action: { target_id: '' },
    };
    expect(validateBindings([missingTarget], { 'hotkey-1': 'all' }, mockT)).toContain(
      'Target is required',
    );

    const missingGroup: HotkeyBinding = {
      id: 'hotkey-1',
      enabled: true,
      accelerator: 'Ctrl+Alt+1',
      action: { target_id: 'mac', group_id: '  ' },
    };
    expect(validateBindings([missingGroup], { 'hotkey-1': 'group' }, mockT)).toContain(
      'Display group is required',
    );

    // Explicit 'displays' scope with empty display_ids must fail instead of collapsing to 'all'
    const emptyDisplays: HotkeyBinding = {
      id: 'hotkey-1',
      enabled: true,
      accelerator: 'Ctrl+Alt+1',
      action: { target_id: 'mac', display_ids: [] },
    };
    expect(validateBindings([emptyDisplays], { 'hotkey-1': 'displays' }, mockT)).toContain(
      'Select at least one display',
    );
  });

  it('rejects case-insensitive duplicate enabled accelerators but allows disabled duplicates', () => {
    const enabledConflict: HotkeyBinding[] = [
      {
        id: 'hotkey-1',
        enabled: true,
        accelerator: 'CmdOrCtrl+Shift+1',
        action: { target_id: 'a' },
      },
      {
        id: 'hotkey-2',
        enabled: true,
        accelerator: 'cmdorctrl+shift+1',
        action: { target_id: 'b' },
      },
    ];
    expect(validateBindings(enabledConflict, {}, mockT)).toContain('Duplicate shortcut');

    const disabledDuplicate: HotkeyBinding[] = [
      {
        id: 'hotkey-1',
        enabled: true,
        accelerator: 'CmdOrCtrl+Shift+1',
        action: { target_id: 'a' },
      },
      {
        id: 'hotkey-2',
        enabled: false,
        accelerator: 'cmdorctrl+shift+1',
        action: { target_id: 'b' },
      },
    ];
    expect(validateBindings(disabledDuplicate, {}, mockT)).toBeNull();
  });
});

describe('sameHotkeyStatuses', () => {
  const base: HotkeyStatus = {
    id: 'hotkey-1',
    accelerator: 'Ctrl+Alt+1',
    enabled: true,
    state: 'active',
  };

  it('handles null, length mismatch, and normalized optional reason', () => {
    expect(sameHotkeyStatuses(null, null)).toBe(true);
    expect(sameHotkeyStatuses(null, [])).toBe(false);
    expect(sameHotkeyStatuses([base], [])).toBe(false);
    expect(sameHotkeyStatuses([base], [{ ...base, reason: '' }])).toBe(true);
    expect(sameHotkeyStatuses([base], [{ ...base, reason: 'already registered' }])).toBe(false);
    expect(sameHotkeyStatuses([base], [{ ...base, state: 'conflict' }])).toBe(false);
  });
});

describe('history revision helpers', () => {
  it('distinguishes self-saved revision from external history events', () => {
    expect(hasExternalPendingHistory([10], 10)).toBe(false);
    expect(hasExternalPendingHistory([10, 11], 10)).toBe(true);
    expect(hasExternalPendingHistory([undefined], 10)).toBe(true);
    expect(hasExternalPendingHistory([10], undefined)).toBe(true);
  });

  it('bounds tracked self-saved revisions and consumes each revision at most once', () => {
    const set = new Set<number>();
    trackBoundedRevision(set, 1, 2);
    trackBoundedRevision(set, 2, 2);
    trackBoundedRevision(set, 3, 2);
    expect(consumeTrackedRevision(set, 1)).toBe(false);
    expect(consumeTrackedRevision(set, 2)).toBe(true);
    expect(consumeTrackedRevision(set, 2)).toBe(false);
    expect(consumeTrackedRevision(set, Number.NaN)).toBe(false);
  });
});
