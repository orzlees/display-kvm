import type { NamedOption, SwitchRequest } from '../../types/api';

// 解析十进制或 0x 十六进制 uint16 数值（用于 USB VID / PID）
export function parseUint16Input(raw: string): { value?: number; error?: string } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { value: undefined };
  }
  let parsed: number;
  if (/^0x[0-9a-f]+$/i.test(trimmed)) {
    parsed = Number.parseInt(trimmed.slice(2), 16);
  } else if (/^[0-9]+$/.test(trimmed)) {
    parsed = Number.parseInt(trimmed, 10);
  } else {
    return { error: 'invalid_number' };
  }
  if (!Number.isInteger(parsed) || parsed < 0 || parsed > 0xffff) {
    return { error: 'out_of_range' };
  }
  return { value: parsed };
}

export function formatHexUint16(value?: number): string {
  if (value === undefined || value === null) return '';
  return `0x${value.toString(16).toUpperCase().padStart(4, '0')}`;
}

export function formatTimestamp(iso?: string, locale?: string): string {
  if (!iso) return '—';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat(locale || undefined, {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hour12: false,
    }).format(date);
  } catch {
    return iso;
  }
}

export function formatOptionName(id: string | undefined, options: NamedOption[]): string {
  if (!id) return '—';
  const found = options.find((opt) => opt.id === id);
  return found ? found.name || found.id : id;
}

export function summarizeSwitchScope(
  action: SwitchRequest | undefined,
  groups: NamedOption[],
  displays: NamedOption[],
  allLabel: string,
): string {
  if (!action) return allLabel;
  if (action.group_id) {
    return formatOptionName(action.group_id, groups);
  }
  if (action.display_ids && action.display_ids.length > 0) {
    return action.display_ids.map((id) => formatOptionName(id, displays)).join(', ');
  }
  return allLabel;
}

export function buildTimestampedFilename(baseFilename: string, now = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  const stamp = [
    now.getFullYear(),
    pad(now.getMonth() + 1),
    pad(now.getDate()),
    '-',
    pad(now.getHours()),
    pad(now.getMinutes()),
    pad(now.getSeconds()),
  ].join('');
  const clean = baseFilename.replace(/\.json$/i, '') || 'displaykvm-diagnostics';
  return `${clean}-${stamp}.json`;
}
