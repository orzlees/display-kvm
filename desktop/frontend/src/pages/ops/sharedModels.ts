import type { USBMatch } from '../../types/api';
import { parseUint16Input } from './formatters';

export type TranslateFn = (
  k: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
) => string;

export type ScopeMode = 'all' | 'group' | 'displays';

export type UsbFilter = USBMatch;

export interface RawUsbFilterInput {
  vid: string;
  pid: string;
  serial?: string;
  path?: string;
}

export interface AttributeRowInput {
  key: string;
  value: string;
}

export interface NormalizeEventAttributesOptions {
  includeSession?: boolean;
  t?: TranslateFn;
}

/**
 * 构建干净的 USB 过滤条件对象：未填 VID/PID 时绝不强注 vendor_id:0 / product_id:0，
 * 避免仅按 serial/path 匹配时误伤真实过滤语义。
 */
export function buildCleanUsbFilter(
  raw: RawUsbFilterInput,
  t?: TranslateFn,
): { usb?: UsbFilter; error?: string } {
  const vidParsed = parseUint16Input(raw.vid);
  if (vidParsed.error) {
    return {
      error: t
        ? t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).')
        : 'Invalid VID: enter decimal or 0x hex (0–65535).',
    };
  }
  const pidParsed = parseUint16Input(raw.pid);
  if (pidParsed.error) {
    return {
      error: t
        ? t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).')
        : 'Invalid PID: enter decimal or 0x hex (0–65535).',
    };
  }

  const usb: UsbFilter = {};
  if (vidParsed.value !== undefined) {
    usb.vendor_id = vidParsed.value;
  }
  if (pidParsed.value !== undefined) {
    usb.product_id = pidParsed.value;
  }
  const serial = raw.serial?.trim();
  if (serial) {
    usb.serial = serial;
  }
  const path = raw.path?.trim();
  if (path) {
    usb.path = path;
  }

  if (Object.keys(usb).length === 0) {
    return {};
  }
  return { usb };
}

/**
 * 归一化事件属性映射：
 * - 跳过全空行
 * - 拒绝半填键值对（只填 key 或只填 value）
 * - 拒绝 extraRows 覆盖保留键 session_id
 */
export function normalizeEventAttributes(
  sessionId: string,
  extraRows: AttributeRowInput[],
  opts: NormalizeEventAttributesOptions = {},
): { attributes?: Record<string, string>; error?: string } {
  const { includeSession = true, t } = opts;
  const attributes: Record<string, string> = {};

  const trimmedSession = sessionId.trim();
  if (includeSession && trimmedSession) {
    attributes.session_id = trimmedSession;
  }

  for (const row of extraRows) {
    const key = row.key.trim();
    const value = row.value.trim();
    if (!key && !value) {
      continue;
    }
    if (!key || !value) {
      return {
        error: t
          ? t(
              'simulator.error.attr_incomplete',
              'Each extra attribute row must have both a key and a value.',
            )
          : 'Each extra attribute row must have both a key and a value.',
      };
    }
    if (key === 'session_id') {
      return {
        error: t
          ? t(
              'simulator.error.reserved_session_id',
              'session_id is reserved; use the dedicated Session ID field instead.',
            )
          : 'session_id is reserved; use the dedicated Session ID field instead.',
      };
    }
    attributes[key] = value;
  }

  if (Object.keys(attributes).length === 0) {
    return {};
  }
  return { attributes };
}
