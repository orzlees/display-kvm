import { describe, expect, it, vi } from 'vitest';
import enLocale from '../../../../../i18n/locales/en.json';
import zhLocale from '../../../../../i18n/locales/zh-CN.json';
import { formatTimestamp } from '../formatters';
import {
  captureKeyboardEvent,
  isImeComposingKey,
  resolveMainKey,
  splitAcceleratorParts,
} from '../hotkeyFormat';
import { buildCleanUsbFilter, normalizeEventAttributes } from '../sharedModels';

const K01_KEYS = [
  'automation.stale_refresh_error',
  'automation.refresh_failed',
  'automation.empty_targets_hint',
  'automation.go_to_targets',
  'automation.remote_update_message',
  'automation.error.load_partial',
  'automation.list_truncated',
  'rules.error.id_required',
  'rules.error.not_found_remote',
  'rules.extra_attributes_label',
  'rules.extra_attributes_usb_warning',
  'rules.toggle_aria',
  'rules.records.empty_filtered',
  'schedules.error.id_required',
  'schedules.error.not_found_remote',
  'schedules.daily_badge',
  'schedules.toggle_aria',
  'schedules.next_trigger_preview',
  'simulator.error.observed_at_invalid',
  'simulator.error.attr_incomplete',
  'simulator.error.reserved_session_id',
  'simulator.attr_key_aria',
  'simulator.attr_value_aria',
  'diagnostics.toast.backend_done',
  'diagnostics.toast.display_done',
  'diagnostics.stale_refresh_error',
  'diagnostics.raw_details_backend',
  'diagnostics.raw_details_display',
  'diagnostics.detected_devices',
  'diagnostics.service_status',
  'diagnostics.export_unavailable',
  'settings.stale_refresh_error',
  'settings.remote_update_message',
  'settings.error.invalid_response',
  'settings.profile.new_saved',
  'settings.profile.save_as_saved',
  'settings.profile.picker_unavailable',
  'settings.logging.clean_confirm_title',
  'settings.logging.clean_confirm_desc',
  'settings.logging.clean_save_first',
  'settings.logging.reset_confirm_title',
  'settings.logging.reset_confirm_desc',
  'settings.history.restore_confirm_title',
  'settings.history.restore_confirm_desc',
  'settings.history.invalid_max_steps_range',
  'settings.runtime.footer_hint',
  'settings.runtime.invalid_path_traversal',
  'settings.runtime.invalid_path_trailing_sep',
  'settings.runtime.invalid_path_too_long',
  'settings.nav.quick_jump',
  'settings.nav.dirty_dot',
] as const;

function extractPlaceholders(text: string): string[] {
  const matches = text.match(/\{[a-zA-Z0-9_]+\}/g) ?? [];
  return [...new Set(matches)].sort();
}

function makeKeyEvent(init: Partial<KeyboardEvent> & { key: string }): KeyboardEvent {
  return {
    key: init.key,
    code: init.code ?? '',
    keyCode: init.keyCode ?? 0,
    metaKey: Boolean(init.metaKey),
    ctrlKey: Boolean(init.ctrlKey),
    altKey: Boolean(init.altKey),
    shiftKey: Boolean(init.shiftKey),
    isComposing: Boolean(init.isComposing),
  } as KeyboardEvent;
}

describe('K01 locale catalog assertions', () => {
  const en = enLocale as Record<string, string>;
  const zh = zhLocale as Record<string, string>;

  it('keeps en.json and zh-CN.json symmetric at 1552 keys', () => {
    const enKeys = Object.keys(en).sort();
    const zhKeys = Object.keys(zh).sort();
    expect(enKeys).toHaveLength(1552);
    expect(zhKeys).toHaveLength(1552);
    expect(enKeys).toEqual(zhKeys);
  });

  it('contains all 51 K01 keys with non-empty values and matching placeholders', () => {
    expect(K01_KEYS).toHaveLength(51);
    expect(new Set(K01_KEYS).size).toBe(51);
    for (const key of K01_KEYS) {
      expect(typeof en[key], `en missing ${key}`).toBe('string');
      expect(typeof zh[key], `zh missing ${key}`).toBe('string');
      expect(en[key].trim().length, `en empty ${key}`).toBeGreaterThan(0);
      expect(zh[key].trim().length, `zh empty ${key}`).toBeGreaterThan(0);
      expect(extractPlaceholders(en[key]), `placeholder mismatch ${key}`).toEqual(
        extractPlaceholders(zh[key]),
      );
    }
  });

  it('defines automation.list_truncated compatible with progressive expand button', () => {
    expect(en['automation.list_truncated']).toContain('{shown}');
    expect(en['automation.list_truncated']).toContain('{total}');
    expect(en['automation.list_truncated'].toLowerCase()).toContain('show more');
    expect(zh['automation.list_truncated']).toContain('{shown}');
    expect(zh['automation.list_truncated']).toContain('{total}');
    expect(zh['automation.list_truncated']).toContain('展开更多');
  });
});

describe('formatters.ts DateTimeFormat LRU cache', () => {
  it('reuses Intl.DateTimeFormat for the same locale and handles empty/invalid ISO safely', () => {
    const spy = vi.spyOn(Intl, 'DateTimeFormat');
    try {
      const sample = '2026-12-26T10:20:30Z';
      const first = formatTimestamp(sample, 'en-GB');
      const second = formatTimestamp('2026-12-27T01:02:03Z', 'en-GB');
      expect(first).toBeTruthy();
      expect(second).toBeTruthy();
      expect(spy).toHaveBeenCalledTimes(1);

      expect(formatTimestamp('', 'en-GB')).toBe('—');
      expect(formatTimestamp(undefined, 'en-GB')).toBe('—');
      expect(formatTimestamp('not-a-timestamp', 'en-GB')).toBe('not-a-timestamp');
      expect(spy).toHaveBeenCalledTimes(1);
    } finally {
      spy.mockRestore();
    }
  });

  it('evicts oldest entry when distinct locales exceed cache limit of 16', () => {
    const spy = vi.spyOn(Intl, 'DateTimeFormat');
    try {
      const locales = [
        'en-US',
        'en-AU',
        'en-CA',
        'en-IE',
        'en-NZ',
        'en-ZA',
        'fr-FR',
        'fr-CA',
        'de-DE',
        'de-AT',
        'es-ES',
        'es-MX',
        'it-IT',
        'pt-BR',
        'nl-NL',
        'sv-SE',
      ];
      // 填满 16 个桶
      for (const locale of locales) {
        formatTimestamp('2026-12-26T10:20:30Z', locale);
      }
      expect(spy).toHaveBeenCalledTimes(16);

      // 命中第 1 个桶，LRU 应将其移至尾部（接下来淘汰的是 en-AU 而非 en-US）
      formatTimestamp('2026-12-26T10:20:30Z', 'en-US');
      expect(spy).toHaveBeenCalledTimes(16);

      // 新增第 17 个 locale，触发淘汰 en-AU
      formatTimestamp('2026-12-26T10:20:30Z', 'ja-JP');
      expect(spy).toHaveBeenCalledTimes(17);

      // 热点 en-US 仍命中缓存
      formatTimestamp('2026-12-26T10:20:30Z', 'en-US');
      expect(spy).toHaveBeenCalledTimes(17);

      // 被淘汰的 en-AU 需重新构造
      formatTimestamp('2026-12-26T10:20:30Z', 'en-AU');
      expect(spy).toHaveBeenCalledTimes(18);
    } finally {
      spy.mockRestore();
    }
  });
});

describe('timezones.ts static baseline cache', () => {
  it('calls Intl.supportedValuesOf only once and isolates caller mutations', async () => {
    vi.resetModules();
    const intlObj = Intl as unknown as { supportedValuesOf?: (key: string) => string[] };
    const orig = intlObj.supportedValuesOf;
    const mockSupported = vi.fn(() => ['UTC', 'Asia/Tokyo', 'Europe/London', 'Pacific/Honolulu']);
    intlObj.supportedValuesOf = mockSupported;
    try {
      const { listTimezones } = await import('../timezones');
      const first = listTimezones(['  America/New_York  ', 'Local', '']);
      expect(first[0]).toBe('America/New_York');
      expect(first).not.toContain('Local');
      expect(mockSupported).toHaveBeenCalledTimes(1);

      // 外部原地变异返回数组不应污染静态缓存
      first.push('Fake/Timezone');
      first.sort();

      // Double-N 重复调用仍仅触发 1 次底层枚举
      for (let i = 0; i < 10; i++) {
        const next = listTimezones(['Asia/Tokyo']);
        expect(next[0]).toBe('Asia/Tokyo');
        expect(next).not.toContain('Fake/Timezone');
        expect(next.filter((tz) => tz === 'Asia/Tokyo')).toHaveLength(1);
      }
      expect(mockSupported).toHaveBeenCalledTimes(1);
    } finally {
      intlObj.supportedValuesOf = orig;
    }
  });
});

describe('hotkeyFormat.ts normalization and IME guard', () => {
  it.each([
    { label: 'isComposing=true', ev: { key: 'a', isComposing: true, keyCode: 65 }, expected: true },
    { label: "key==='Process'", ev: { key: 'Process', isComposing: false }, expected: true },
    {
      label: 'keyCode===229',
      ev: { key: 'Enter', isComposing: false, keyCode: 229 },
      expected: true,
    },
    {
      label: 'normal Escape',
      ev: { key: 'Escape', isComposing: false, keyCode: 27 },
      expected: false,
    },
    { label: 'normal letter', ev: { key: 'a', isComposing: false, keyCode: 65 }, expected: false },
    {
      label: 'normal Enter',
      ev: { key: 'Enter', isComposing: false, keyCode: 13 },
      expected: false,
    },
  ])('isImeComposingKey handles $label', ({ ev, expected }) => {
    expect(isImeComposingKey(makeKeyEvent(ev))).toBe(expected);
  });

  it('blocks IME composition events without cancelling or capturing', () => {
    const composing = makeKeyEvent({ key: 'a', code: 'KeyA', metaKey: true, isComposing: true });
    const processKey = makeKeyEvent({ key: 'Process', code: 'KeyA', ctrlKey: true });
    const imeEsc229 = makeKeyEvent({
      key: 'Escape',
      code: 'Escape',
      isComposing: false,
      keyCode: 229,
    });
    const imeMetaA229 = makeKeyEvent({
      key: 'a',
      code: 'KeyA',
      metaKey: true,
      isComposing: false,
      keyCode: 229,
    });
    const pureEsc = makeKeyEvent({
      key: 'Escape',
      code: 'Escape',
      isComposing: false,
      keyCode: 27,
    });

    expect(resolveMainKey(composing)).toBeNull();
    expect(resolveMainKey(processKey)).toBeNull();
    expect(resolveMainKey(imeEsc229)).toBeNull();
    expect(resolveMainKey(imeMetaA229)).toBeNull();
    expect(captureKeyboardEvent(composing, 'darwin')).toEqual({ kind: 'modifier_only' });
    expect(captureKeyboardEvent(processKey, 'win32')).toEqual({ kind: 'modifier_only' });
    expect(captureKeyboardEvent(imeEsc229, 'darwin')).toEqual({ kind: 'modifier_only' });
    expect(captureKeyboardEvent(imeMetaA229, 'darwin')).toEqual({ kind: 'modifier_only' });
    expect(captureKeyboardEvent(pureEsc, 'darwin')).toEqual({ kind: 'cancel' });
  });

  it('normalizes Equal, NumpadAdd, and literal + to =', () => {
    expect(
      captureKeyboardEvent(makeKeyEvent({ key: '=', code: 'Equal', metaKey: true }), 'darwin'),
    ).toEqual({ kind: 'captured', accelerator: 'Cmd+=' });
    expect(
      captureKeyboardEvent(makeKeyEvent({ key: '+', code: 'NumpadAdd', ctrlKey: true }), 'win32'),
    ).toEqual({ kind: 'captured', accelerator: 'Ctrl+=' });
    expect(captureKeyboardEvent(makeKeyEvent({ key: '+', metaKey: true }), 'darwin')).toEqual({
      kind: 'captured',
      accelerator: 'Cmd+=',
    });
  });

  it('recognizes Super as modifier-only and falls back to ev.code for macOS Option+punctuation', () => {
    expect(
      captureKeyboardEvent(
        makeKeyEvent({ key: 'Super', code: 'MetaLeft', metaKey: true }),
        'linux',
      ),
    ).toEqual({ kind: 'modifier_only' });

    expect(
      captureKeyboardEvent(
        makeKeyEvent({ key: '≠', code: 'Equal', metaKey: true, altKey: true }),
        'darwin',
      ),
    ).toEqual({ kind: 'captured', accelerator: 'Cmd+Option+=' });

    expect(
      captureKeyboardEvent(makeKeyEvent({ key: '–', code: 'Minus', altKey: true }), 'darwin'),
    ).toEqual({ kind: 'captured', accelerator: 'Option+-' });

    expect(
      captureKeyboardEvent(makeKeyEvent({ key: '“', code: 'BracketLeft', altKey: true }), 'darwin'),
    ).toEqual({ kind: 'captured', accelerator: 'Option+[' });
  });

  it('rejects unsupported Hyper key and preserves Batch-10 hotkey behavior', () => {
    expect(
      captureKeyboardEvent(makeKeyEvent({ key: 'Hyper', code: 'Hyper', ctrlKey: true }), 'linux'),
    ).toEqual({ kind: 'unsupported_key' });
    expect(captureKeyboardEvent(makeKeyEvent({ key: 'Escape' }), 'darwin')).toEqual({
      kind: 'cancel',
    });
    expect(captureKeyboardEvent(makeKeyEvent({ key: 'a', code: 'KeyA' }), 'darwin')).toEqual({
      kind: 'missing_modifier',
    });
    expect(
      captureKeyboardEvent(
        makeKeyEvent({ key: '2', code: 'Digit2', metaKey: true, shiftKey: true }),
        'darwin',
      ),
    ).toEqual({ kind: 'captured', accelerator: 'Cmd+Shift+2' });
    expect(splitAcceleratorParts('Cmd+Option+=')).toEqual(['Cmd', 'Option', '=']);
  });
});

describe('sharedModels.ts pure helpers', () => {
  it('buildCleanUsbFilter never injects vendor_id:0 or product_id:0 when omitted', () => {
    const serialOnly = buildCleanUsbFilter({ vid: '', pid: '', serial: ' SN-01 ', path: '  ' });
    expect(serialOnly.error).toBeUndefined();
    expect(serialOnly.usb).toEqual({ serial: 'SN-01' });
    expect(serialOnly.usb).not.toHaveProperty('vendor_id');
    expect(serialOnly.usb).not.toHaveProperty('product_id');

    const pathOnly = buildCleanUsbFilter({ vid: '  ', pid: '', path: '1-2.3' });
    expect(pathOnly.usb).toEqual({ path: '1-2.3' });
    expect(pathOnly.usb).not.toHaveProperty('vendor_id');
    expect(pathOnly.usb).not.toHaveProperty('product_id');

    // 全部留空返回空对象
    expect(buildCleanUsbFilter({ vid: '', pid: '', serial: '', path: '' })).toEqual({});

    // 显式输入 0 应保留
    expect(buildCleanUsbFilter({ vid: '0', pid: '0x0000' })).toEqual({
      usb: { vendor_id: 0, product_id: 0 },
    });
    expect(buildCleanUsbFilter({ vid: '0x046d', pid: '1234' })).toEqual({
      usb: { vendor_id: 0x046d, product_id: 1234 },
    });
  });

  it('buildCleanUsbFilter reports invalid and out-of-range VID/PID errors', () => {
    const t = (k: string, fb?: Record<string, string | number> | string) =>
      typeof fb === 'string' ? `${k}:${fb}` : k;
    expect(buildCleanUsbFilter({ vid: '0x10000', pid: '' }, t).error).toContain(
      'automation.invalid_vid',
    );
    expect(buildCleanUsbFilter({ vid: '0x1234', pid: '-1' }, t).error).toContain(
      'automation.invalid_pid',
    );
    expect(buildCleanUsbFilter({ vid: 'xyz', pid: '' }).error).toBeTruthy();
  });

  it('normalizeEventAttributes rejects half-filled rows and reserved session_id override', () => {
    const t = (k: string, fb?: Record<string, string | number> | string) =>
      typeof fb === 'string' ? `${k}:${fb}` : k;

    // 正常合并并跳过全空行
    expect(
      normalizeEventAttributes(
        '  sess-1  ',
        [
          { key: '  ', value: '' },
          { key: 'dock', value: 'thunderbolt' },
        ],
        { includeSession: true, t },
      ),
    ).toEqual({
      attributes: { session_id: 'sess-1', dock: 'thunderbolt' },
    });

    // includeSession: false 不注入 session_id
    expect(
      normalizeEventAttributes('sess-1', [{ key: 'env', value: 'office' }], {
        includeSession: false,
      }),
    ).toEqual({
      attributes: { env: 'office' },
    });

    // 半填行必须报错
    expect(normalizeEventAttributes('', [{ key: 'only-key', value: '  ' }], { t }).error).toContain(
      'simulator.error.attr_incomplete',
    );
    expect(normalizeEventAttributes('', [{ key: '', value: 'only-val' }], { t }).error).toContain(
      'simulator.error.attr_incomplete',
    );

    // extraRows 禁止覆盖保留键 session_id（无论 sessionId 是否填写）
    expect(
      normalizeEventAttributes('sess-1', [{ key: 'session_id', value: 'hijack' }], { t }).error,
    ).toContain('simulator.error.reserved_session_id');
    expect(
      normalizeEventAttributes('', [{ key: ' session_id ', value: 'hijack' }], {
        includeSession: false,
        t,
      }).error,
    ).toContain('simulator.error.reserved_session_id');

    // 全空返回 {}
    expect(normalizeEventAttributes('  ', [{ key: '', value: '' }])).toEqual({});
  });
});
