import { ApiError } from '../../lib/api';
import type { AppView, InputProtocol, InputScheme, PresentationDiagnostic } from '../../types/api';

export interface QuickPortPreset {
  id: string;
  schemeId: string;
  label: string;
  protocol: InputProtocol;
  vcp_code: number;
  value: number;
}

/**
 * 标准 MCCS VCP 0x60 常用输入口预设，用于显示器快捷配置及目标映射矩阵一键选用。
 */
export const BUILT_IN_PORT_PRESETS: QuickPortPreset[] = [
  {
    id: 'dp1',
    schemeId: 'preset-dp1',
    label: 'DisplayPort 1 (15)',
    protocol: 'vcp',
    vcp_code: 0x60,
    value: 15,
  },
  {
    id: 'dp2',
    schemeId: 'preset-dp2',
    label: 'DisplayPort 2 (16)',
    protocol: 'vcp',
    vcp_code: 0x60,
    value: 16,
  },
  {
    id: 'hdmi1',
    schemeId: 'preset-hdmi1',
    label: 'HDMI 1 (17)',
    protocol: 'vcp',
    vcp_code: 0x60,
    value: 17,
  },
  {
    id: 'hdmi2',
    schemeId: 'preset-hdmi2',
    label: 'HDMI 2 (18)',
    protocol: 'vcp',
    vcp_code: 0x60,
    value: 18,
  },
  {
    id: 'usbc',
    schemeId: 'preset-usbc',
    label: 'USB-C (27)',
    protocol: 'vcp',
    vcp_code: 0x60,
    value: 27,
  },
];

/**
 * 兼容别名：标准 VCP 0x60 常用输入预设。
 */
export const INPUT_PRESETS: QuickPortPreset[] = BUILT_IN_PORT_PRESETS;

/**
 * LG 专用替代输入协议（lg_input_alt，底层自动走 0x50 / 0xF4，vcp_code 固定为 0）常用输入口预设。
 */
export const LG_INPUT_PRESETS: QuickPortPreset[] = [
  {
    id: 'lg-hdmi1',
    schemeId: 'preset-lg-hdmi1',
    label: 'HDMI 1 (144)',
    protocol: 'lg_input_alt',
    vcp_code: 0,
    value: 144,
  },
  {
    id: 'lg-hdmi2',
    schemeId: 'preset-lg-hdmi2',
    label: 'HDMI 2 (145)',
    protocol: 'lg_input_alt',
    vcp_code: 0,
    value: 145,
  },
  {
    id: 'lg-dp1',
    schemeId: 'preset-lg-dp1',
    label: 'DisplayPort 1 (208)',
    protocol: 'lg_input_alt',
    vcp_code: 0,
    value: 208,
  },
  {
    id: 'lg-dp2',
    schemeId: 'preset-lg-dp2',
    label: 'DisplayPort 2 (209)',
    protocol: 'lg_input_alt',
    vcp_code: 0,
    value: 209,
  },
  {
    id: 'lg-usbc',
    schemeId: 'preset-lg-usbc',
    label: 'USB-C / DP 3 (210)',
    protocol: 'lg_input_alt',
    vcp_code: 0,
    value: 210,
  },
];

const VCP_TO_LG_VALUE_MAP: Record<number, number> = {
  15: 208,
  16: 209,
  17: 144,
  18: 145,
  27: 210,
};

const LG_TO_VCP_VALUE_MAP: Record<number, number> = {
  208: 15,
  209: 16,
  144: 17,
  145: 18,
  210: 27,
};

/**
 * 在标准 VCP 0x60 与 LG 专用协议间换算常见输入预设值，避免切换协议时将 15/17/18 误发给 lg_input_alt。
 * 非预设自定义值返回 null，由调用方保留原输入。
 */
export function mapInputValueBetweenProtocols(
  value: number,
  from: InputProtocol,
  to: InputProtocol,
): number | null {
  if (from === to) return value;
  if (from === 'vcp' && to === 'lg_input_alt') {
    return VCP_TO_LG_VALUE_MAP[value] ?? null;
  }
  if (from === 'lg_input_alt' && to === 'vcp') {
    return LG_TO_VCP_VALUE_MAP[value] ?? null;
  }
  return null;
}

export type FormatTranslateFn = (
  key: string,
  valuesOrFallback?: Record<string, string | number> | string,
  fallback?: string,
) => string;

export function formatInputPortValue(
  value: number,
  protocol?: string,
  t?: FormatTranslateFn,
): string {
  const customLabel = () =>
    t ? t('displays.input_value_label', { value }, `Input ${value}`) : `Input ${value}`;
  if (protocol === 'lg_input_alt') {
    switch (value) {
      case 144:
        return 'HDMI 1 (144)';
      case 145:
        return 'HDMI 2 (145)';
      case 208:
        return 'DisplayPort 1 (208)';
      case 209:
        return 'DisplayPort 2 (209)';
      case 210:
        return 'USB-C / DP 3 (210)';
      default:
        return customLabel();
    }
  }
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
      return customLabel();
  }
}

/**
 * 解析无符号整数输入（支持十进制及 0x/0X 十六进制），先 trim 并执行整串词法校验与安全整数边界检查。
 * 拒绝空白串、纯空格、负数、浮点数及非法后缀（如 "0x10zz"）。
 */
export function parseBoundedUint(raw: string, min: number, max: number): number | null {
  const s = raw.trim();
  if (!/^(?:0[xX][0-9a-fA-F]+|\d+)$/.test(s)) return null;
  const n = Number(s);
  if (!Number.isSafeInteger(n) || n < min || n > max) return null;
  return n;
}

/**
 * 解析十进制或 0x/0X 十六进制 VCP 特性码（合法范围 1..255）。
 */
export function parseVcpCodeInput(raw: string): number | null {
  return parseBoundedUint(raw, 1, 255);
}

/**
 * 解析十进制或 0x/0X 十六进制输入源数值（合法范围 1..65535）。
 */
export function parseInputValue(raw: string): number | null {
  return parseBoundedUint(raw, 1, 65535);
}

export function formatHexByte(code: number): string {
  return `0x${code.toString(16).toUpperCase().padStart(2, '0')}`;
}

/**
 * 格式化输入方案可读标题（不含 scheme.id），统一 LG 专用前缀与 fallback。
 */
export function formatInputSchemeTitle(scheme: InputScheme, t?: FormatTranslateFn): string {
  if (scheme.protocol === 'lg_input_alt') {
    const lgPrefix = t ? t('displays.scheme_lg_prefix', 'LG Native') : 'LG Native';
    return `${lgPrefix} · ${formatInputPortValue(scheme.value, 'lg_input_alt', t)}`;
  }
  const code = typeof scheme.vcp_code === 'number' && scheme.vcp_code > 0 ? scheme.vcp_code : 0x60;
  if (code === 0x60) {
    return formatInputPortValue(scheme.value, 'vcp', t);
  }
  return `VCP ${formatHexByte(code)} = ${scheme.value}`;
}

export function formatSchemeLabel(scheme: InputScheme, t?: FormatTranslateFn): string {
  if (scheme.protocol === 'lg_input_alt') {
    const lgPrefix = t ? t('displays.scheme_lg_prefix', 'LG Native') : 'LG Native';
    return `${scheme.id} · ${lgPrefix} · ${formatInputPortValue(scheme.value, 'lg_input_alt', t)}`;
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

/**
 * 构造供 ErrorState / Toast 一键复制的排障摘要文本，不含会话令牌或密钥。
 */
export function buildErrorCopyText(err: unknown, context?: string): string {
  const lines: string[] = [];
  if (context) lines.push(`Context: ${context}`);
  const msg = extractErrorMessage(err);
  lines.push(`Message: ${msg}`);
  if (err instanceof ApiError) {
    lines.push(`Status: ${err.status}`);
    lines.push(`Code: ${err.code}`);
    if (err.field) lines.push(`Field: ${err.field}`);
    lines.push(`Retryable: ${String(err.retryable)}`);
    if (err.diagnostic?.detail && err.diagnostic.detail !== msg) {
      lines.push(`Detail: ${err.diagnostic.detail}`);
    }
  }
  return lines.join('\n');
}

export interface ErrorPresentation {
  message: string;
  diagnostic?: PresentationDiagnostic;
  copyText: string;
}

/**
 * 统一提取错误文案、诊断对象与复制排障摘要。
 */
export function extractErrorPresentation(
  err: unknown,
  fallback = 'Operation failed',
  context?: string,
): ErrorPresentation {
  return {
    message: extractErrorMessage(err, fallback),
    diagnostic: extractDiagnostic(err),
    copyText: buildErrorCopyText(err, context),
  };
}

/**
 * 精确判定服务端代际乐观锁冲突：仅匹配 409 + invalid_request + field ∈ {generation, expected_generation}，
 * 避免将忙碌或预览占用等其他 409 误判为代际过期而触发自动刷新。
 */
export function isGenerationConflict(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    err.status === 409 &&
    err.code === 'invalid_request' &&
    (err.field === 'generation' || err.field === 'expected_generation')
  );
}

/**
 * 比较工作台视图代际与修订号，与 DaemonContext.tsx 保持一致。
 */
export function isWorkbenchViewStale(
  nextView: Pick<AppView, 'generation' | 'revision'> | undefined,
  prevView: Pick<AppView, 'generation' | 'revision'> | undefined,
): boolean {
  if (!nextView || !prevView) return false;
  if (typeof nextView.generation === 'number' && typeof prevView.generation === 'number') {
    if (nextView.generation < prevView.generation) {
      return true;
    }
    if (
      nextView.generation === prevView.generation &&
      typeof nextView.revision === 'number' &&
      typeof prevView.revision === 'number' &&
      nextView.revision < prevView.revision
    ) {
      return true;
    }
  }
  return false;
}

export function fallbackStartCommand(platform: string): string {
  switch (platform) {
    case 'windows':
      // 保持 -settings 与 %USERPROFILE% 默认路径格式以兼容 cmd.exe 与既有契约测试；
      // 若用户通过 PowerShell 执行，可将 %USERPROFILE% 替换为 $env:USERPROFILE。
      return 'displaykvmd.exe -settings "%USERPROFILE%\\.config\\displaykvm\\settings.json"';
    default:
      // macOS 与 Linux 统一默认配置路径与 -settings 绝对路径参数
      return 'displaykvmd -settings "$HOME/.config/displaykvm/settings.json"';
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
