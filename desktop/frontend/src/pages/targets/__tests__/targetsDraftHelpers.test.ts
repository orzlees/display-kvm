import { describe, expect, it } from 'vitest';
import { BUILT_IN_PORT_PRESETS } from '../../core/format';
import {
  type BuiltInPortPreset,
  extractConfig,
  isDraftEqualToBase,
  isTargetsConfigEqual,
  MAX_TARGET_NAME_LENGTH,
  resolvePresenceDisplay,
  sanitizeTargetsDraft,
  validateTargetsDraft,
} from '../targetsDraftHelpers';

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

const presetMap = new Map<string, BuiltInPortPreset>(
  BUILT_IN_PORT_PRESETS.map((p) => [p.schemeId, p]),
);

describe('sanitizeTargetsDraft', () => {
  it('trims names, prunes dangling/duplicate display references, and collects missing preset autoSchemes', () => {
    const dpPreset = BUILT_IN_PORT_PRESETS[0];
    const hdmiPreset = BUILT_IN_PORT_PRESETS[1];
    const result = sanitizeTargetsDraft(
      {
        targets: [
          {
            id: 't1',
            name: '  Work Mac  ',
            _localKey: 't1',
            inputs: [
              { display_id: 'd1', scheme_id: dpPreset.schemeId },
              // duplicate display_id on same target must be ignored
              { display_id: 'd1', scheme_id: hdmiPreset.schemeId },
              // dangling display_id must be dropped
              { display_id: 'd-removed', scheme_id: dpPreset.schemeId },
              // unknown scheme_id not in existing or presets must be dropped
              { display_id: 'd2', scheme_id: 'nonexistent-scheme' },
            ],
          },
          {
            id: 't2',
            name: 'Gaming PC',
            _localKey: 't2',
            inputs: [
              // same preset referenced again should not duplicate autoSchemes
              { display_id: 'd1', scheme_id: dpPreset.schemeId },
              // already-existing scheme should not be added to autoSchemes
              { display_id: 'd2', scheme_id: 'existing-custom' },
            ],
          },
        ],
        groups: [
          {
            id: 'g1',
            name: '  Desk Pair  ',
            _localKey: 'g1',
            display_ids: ['d1', 'd-removed', 'd1', 'd2'],
          },
        ],
      },
      new Set(['d1', 'd2']),
      new Set(['existing-custom']),
      presetMap,
    );

    expect(result.cleanTargets).toEqual([
      {
        id: 't1',
        name: 'Work Mac',
        inputs: [{ display_id: 'd1', scheme_id: dpPreset.schemeId }],
      },
      {
        id: 't2',
        name: 'Gaming PC',
        inputs: [
          { display_id: 'd1', scheme_id: dpPreset.schemeId },
          { display_id: 'd2', scheme_id: 'existing-custom' },
        ],
      },
    ]);
    expect(result.cleanGroups).toEqual([
      {
        id: 'g1',
        name: 'Desk Pair',
        display_ids: ['d1', 'd2'],
      },
    ]);
    expect(result.autoSchemes).toEqual([
      {
        id: dpPreset.schemeId,
        protocol: dpPreset.protocol,
        vcp_code: dpPreset.vcp_code,
        value: dpPreset.value,
      },
    ]);
  });

  it('does not emit autoSchemes when preset id is already persisted in existingSchemeIds', () => {
    const dpPreset = BUILT_IN_PORT_PRESETS[0];
    const result = sanitizeTargetsDraft(
      {
        targets: [
          {
            id: 't1',
            name: 'Mac',
            _localKey: 't1',
            inputs: [{ display_id: 'd1', scheme_id: dpPreset.schemeId }],
          },
        ],
        groups: [],
      },
      new Set(['d1']),
      new Set([dpPreset.schemeId]),
      presetMap,
    );
    expect(result.autoSchemes).toEqual([]);
    expect(result.cleanTargets[0].inputs).toEqual([
      { display_id: 'd1', scheme_id: dpPreset.schemeId },
    ]);
  });
});

describe('validateTargetsDraft', () => {
  it('rejects empty, over-length, and case-insensitive duplicate target names', () => {
    expect(validateTargetsDraft([{ id: '', name: '', inputs: [] }], [], mockT)).toBe(
      'Computer name cannot be empty',
    );

    const exactMax = 'a'.repeat(MAX_TARGET_NAME_LENGTH);
    expect(validateTargetsDraft([{ id: '', name: exactMax, inputs: [] }], [], mockT)).toBeNull();

    const tooLong = 'a'.repeat(MAX_TARGET_NAME_LENGTH + 1);
    expect(validateTargetsDraft([{ id: '', name: tooLong, inputs: [] }], [], mockT)).toContain(
      String(MAX_TARGET_NAME_LENGTH),
    );

    expect(
      validateTargetsDraft(
        [
          { id: 't1', name: 'Workstation', inputs: [] },
          { id: 't2', name: 'workstation', inputs: [] },
        ],
        [],
        mockT,
      ),
    ).toContain('Duplicate computer name: workstation');
  });

  it('rejects invalid group names and groups without displays', () => {
    const validTarget = [{ id: 't1', name: 'Mac', inputs: [] }];

    expect(
      validateTargetsDraft(validTarget, [{ id: '', name: '', display_ids: ['d1'] }], mockT),
    ).toBe('Group name cannot be empty');

    expect(
      validateTargetsDraft(
        validTarget,
        [{ id: '', name: 'g'.repeat(MAX_TARGET_NAME_LENGTH + 1), display_ids: ['d1'] }],
        mockT,
      ),
    ).toContain(String(MAX_TARGET_NAME_LENGTH));

    expect(
      validateTargetsDraft(
        validTarget,
        [
          { id: 'g1', name: 'Main', display_ids: ['d1'] },
          { id: 'g2', name: 'MAIN', display_ids: ['d2'] },
        ],
        mockT,
      ),
    ).toContain('Duplicate group name: MAIN');

    expect(
      validateTargetsDraft(validTarget, [{ id: 'g1', name: 'Empty', display_ids: [] }], mockT),
    ).toContain('must include at least one display');
  });
});

describe('targetsDraftHelpers presence & equality semantics', () => {
  it('resolves online, stale, and offline display presence with available taking precedence', () => {
    expect(resolvePresenceDisplay({ available: true, stale: true, reason: '' }, mockT).status).toBe(
      'online',
    );
    expect(
      resolvePresenceDisplay({ available: false, stale: true, reason: '' }, mockT).status,
    ).toBe('stale');
    expect(resolvePresenceDisplay(undefined, mockT).status).toBe('offline');
  });

  it('detects generation change in isTargetsConfigEqual while keeping isDraftEqualToBase true', () => {
    const baseState = {
      connected: true,
      ready: true,
      generation: 'gen-1',
      revision: 1,
      dirty: false,
      can_reload: true,
      displays: [{ id: 'd1', name: 'Main', identity: {} }],
      input_schemes: [],
      targets: [{ id: 't1', name: 'Mac', inputs: [] }],
      groups: [],
      presence: {},
      preview: { active: false, unknown: false, pending: false },
    };
    const cfg1 = extractConfig(baseState);
    const cfg2 = extractConfig({ ...baseState, generation: 'gen-2' });

    expect(isTargetsConfigEqual(cfg1, cfg2)).toBe(false);
    expect(
      isDraftEqualToBase(
        {
          targets: [{ id: 't1', name: 'Mac', inputs: [], _localKey: 't1' }],
          groups: [],
        },
        cfg2,
      ),
    ).toBe(true);
  });
});
