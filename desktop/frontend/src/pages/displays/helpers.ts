import type { BadgeTone } from '../../components/ui';
import type {
  DisplayDiagnosticSnapshot,
  DisplayID,
  DisplayItemView,
  DisplayTestInputResponse,
  InputScheme,
} from '../../types/api';
import { formatHexByte, formatInputPortValue } from '../core/format';

export type SelectionKind =
  | { type: 'display'; id: DisplayID }
  | { type: 'candidate'; backendId: string }
  | null;

export type DetailTab = 'ports' | 'vcp';

export interface TestInputFeedback extends DisplayTestInputResponse {
  detail?: string;
}

export interface ResolvedDisplayDiag {
  ddcStatus?: string;
  ddcMessage?: string;
  currentInputLabel?: string;
  protocols: string[];
  probed: boolean;
}

export function normalizeTestInputFeedback(
  resp: DisplayTestInputResponse,
  fallbackMessage: string,
): TestInputFeedback {
  const raw = resp as TestInputFeedback;
  const rawMessage = typeof raw.message === 'string' ? raw.message.trim() : '';
  const rawDetail = typeof raw.detail === 'string' ? raw.detail.trim() : '';
  const detail = rawDetail && rawDetail !== rawMessage ? rawDetail : undefined;
  return {
    ...raw,
    message: rawMessage || detail || fallbackMessage,
    detail: rawMessage ? detail : undefined,
  };
}

export function resolveDisplayDiag(
  display: DisplayItemView,
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>,
): ResolvedDisplayDiag {
  const snap = diagnostics?.[display.id];
  const ddcStatus = display.ddc_status || snap?.ddc_status;
  const ddcMessage = display.ddc_message || snap?.ddc_message;
  const currentInputLabel = display.current_input_label || snap?.current_input_label;
  const protocols = snap?.protocols?.length
    ? snap.protocols
    : (snap?.diagnostic?.Capabilities?.protocols ?? []);
  const probed = Boolean(ddcStatus || display.probed_at || snap?.probed_at);
  return { ddcStatus, ddcMessage, currentInputLabel, protocols, probed };
}

export function ddcBadgeInfo(
  display: DisplayItemView,
  diagnostics: Record<DisplayID, DisplayDiagnosticSnapshot> | undefined,
  probing: boolean,
  t: (k: string, fb?: string) => string,
): { tone: BadgeTone; label: string; detail?: string } {
  if (display.match_status === 'missing') {
    return {
      tone: 'neutral',
      label: t('displays.ddc.disconnected', '未连接'),
      detail: display.diagnostic?.message,
    };
  }
  const { ddcStatus, ddcMessage } = resolveDisplayDiag(display, diagnostics);
  if (ddcStatus === 'ok') {
    return {
      tone: 'success',
      label: t('displays.ddc.ok', 'DDC 正常'),
    };
  }
  if (ddcStatus === 'read_unsupported' || ddcStatus === 'error') {
    return {
      tone: 'warning',
      label: t('displays.ddc.read_unsupported', 'DDC 读回不可用'),
      detail: ddcMessage,
    };
  }
  if (probing) {
    return {
      tone: 'neutral',
      label: t('displays.probing', '探测中…'),
    };
  }
  return {
    tone: 'neutral',
    label: t('displays.ddc.unprobed', '未探测'),
  };
}

export function schemeReadableTitle(
  scheme: InputScheme,
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string,
): string {
  if (scheme.protocol === 'lg_input_alt') {
    return `${t('displays.scheme_lg_prefix', 'LG 专用')} · ${formatInputPortValue(scheme.value, 'lg_input_alt', t)}`;
  }
  const code = typeof scheme.vcp_code === 'number' && scheme.vcp_code > 0 ? scheme.vcp_code : 0x60;
  if (code === 0x60) {
    return formatInputPortValue(scheme.value, 'vcp', t);
  }
  return `VCP ${formatHexByte(code)} = ${scheme.value}`;
}
