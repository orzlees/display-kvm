import type { InputScheme, PresentationDiagnostic } from '../../types/api';
import { ApiError } from '../../lib/api';

export interface QuickPortPreset {
  id: string;
  schemeId: string;
  label: string;
  protocol: 'vcp';
  vcp_code: number;
  value: number;
}

/**
 * 标准 MCCS VCP 0x60 常用输入口预设，用于显示器快捷配置及目标映射矩阵一键选用。
 */
export const BUILT_IN_PORT_PRESETS: QuickPortPreset[] = [
  { id: 'dp1', schemeId: 'preset-dp1', label: 'DisplayPort 1 (15)', protocol: 'vcp', vcp_code: 0x60, value: 15 },
  { id: 'dp2', schemeId: 'preset-dp2', label: 'DisplayPort 2 (16)', protocol: 'vcp', vcp_code: 0x60, value: 16 },
  { id: 'hdmi1', schemeId: 'preset-hdmi1', label: 'HDMI 1 (17)', protocol: 'vcp', vcp_code: 0x60, value: 17 },
  { id: 'hdmi2', schemeId: 'preset-hdmi2', label: 'HDMI 2 (18)', protocol: 'vcp', vcp_code: 0x60, value: 18 },
  { id: 'usbc', schemeId: 'preset-usbc', label: 'USB-C (27)', protocol: 'vcp', vcp_code: 0x60, value: 27 },
];

export function formatInputPortValue(value: number): string {
  switch (value) {
    case 1:
      return 'VGA 1 (1)';
    case 2:
      return 'VGA 2 (2)';
    case 3:
      return 'DVI 1 (3)';
    case 4:
      return 'DVI 2 (4)';
    case 15:
      return 'DisplayPort 1 (15)';
    case 16:
      return 'DisplayPort 2 (16)';
    case 17:
      return 'HDMI 1 (17)';
    case 18:
      return 'HDMI 2 (18)';
    case 27:
      return 'USB-C (27)';
    default:
      return `输入值 ${value}`;
  }
}

/**
 * 解析十进制或 0x 十六进制 VCP 特性码（合法范围 1..255）。
 */
export function parseVcpCodeInput(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const isHex = /^0x[0-9a-fA-F]+$/.test(trimmed);
  const isDec = /^[0-9]+$/.test(trimmed);
  if (!isHex && !isDec) return null;
  const parsed = isHex ? Number.parseInt(trimmed.slice(2), 16) : Number.parseInt(trimmed, 10);
  if (!Number.isInteger(parsed) || parsed < 1 || parsed > 255) return null;
  return parsed;
}

/**
 * 解析十进制或 0x 十六进制输入源数值（合法范围 1..65535）。
 */
export function parseInputValue(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const isHex = /^0x[0-9a-fA-F]+$/.test(trimmed);
  const isDec = /^[0-9]+$/.test(trimmed);
  if (!isHex && !isDec) return null;
  const parsed = isHex ? Number.parseInt(trimmed.slice(2), 16) : Number.parseInt(trimmed, 10);
  if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) return null;
  return parsed;
}

export function formatHexByte(code: number): string {
  return `0x${code.toString(16).toUpperCase().padStart(2, '0')}`;
}

export function formatSchemeLabel(scheme: InputScheme): string {
  if (scheme.protocol === 'lg_input_alt') {
    return `${scheme.id} · LG (${scheme.value} / 0x${scheme.value.toString(16).toUpperCase()})`;
  }
  const code = typeof scheme.vcp_code === 'number' && scheme.vcp_code > 0 ? scheme.vcp_code : 0x60;
  return `${scheme.id} · VCP ${formatHexByte(code)} = ${scheme.value}`;
}

export function formatShortTime(iso?: string | null): string {
  if (!iso) return '';
  const dt = new Date(iso);
  if (Number.isNaN(dt.getTime())) return iso;
  return dt.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export function extractErrorMessage(err: unknown, fallback = 'Operation failed'): string {
  if (err instanceof ApiError) {
    return err.message || err.diagnostic?.message || fallback;
  }
  if (err instanceof Error) {
    return err.message || fallback;
  }
  return fallback;
}

export function extractDiagnostic(err: unknown): PresentationDiagnostic | undefined {
  if (err instanceof ApiError) {
    return err.diagnostic;
  }
  return undefined;
}

export function fallbackStartCommand(platform: string): string {
  switch (platform) {
    case 'darwin':
      return 'displaykvmd --config ~/Library/Application\\ Support/DisplayKVM/settings.json';
    case 'windows':
      return 'displaykvmd.exe --config "%APPDATA%\\DisplayKVM\\settings.json"';
    default:
      return 'displaykvmd --config ~/.config/DisplayKVM/settings.json';
  }
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // 回退至 textarea 拷贝，兼容受限 WebView 上下文
    }
  }
  if (typeof document === 'undefined') return false;
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', 'true');
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}
