import type { BadgeTone } from '../../components/ui';
import type {
  DiagnosticsHealth,
  DiagnosticsStateResponse,
  HardwareDiagnostic,
} from '../../types/api';

/**
 * 判断单屏诊断是否存在任何异常（必须包含 Readback 观测异常 ObservationIssue，
 * 与后端 desktop/api/diagnostics.go 口径严格一致）。
 */
export function hasDisplayIssues(diag: HardwareDiagnostic): boolean {
  return Boolean(
    diag.BackendIssue || diag.IdentityIssue || diag.CapabilityIssue || diag.ObservationIssue,
  );
}

/**
 * 统一派生诊断页整体健康态。
 * 严格返回 types/api/diagnostics.ts 既有合法枚举 'healthy' | 'degraded' | 'disconnected'，
 * 严禁写入非 DTO 字面量；顶层 error 归入 'degraded'，展示色由 healthBadgeTone 独立派生。
 */
export function deriveDiagnosticsHealth(
  state: Pick<DiagnosticsStateResponse, 'connected' | 'error' | 'backend' | 'per_display'>,
): DiagnosticsHealth {
  if (!state.connected) {
    return 'disconnected';
  }
  if (state.error) {
    return 'degraded';
  }
  if (state.backend && (!state.backend.Available || Boolean(state.backend.Issue))) {
    return 'degraded';
  }
  if (state.per_display && Object.values(state.per_display).some(hasDisplayIssues)) {
    return 'degraded';
  }
  return 'healthy';
}

/**
 * 由健康态与是否存在顶层 fatal error 独立派生 UI Badge 色调。
 */
export function healthBadgeTone(health: DiagnosticsHealth, hasFatalError = false): BadgeTone {
  switch (health) {
    case 'healthy':
      return 'success';
    case 'degraded':
      return hasFatalError ? 'danger' : 'warning';
    default:
      return 'danger';
  }
}

export function platformStackLabel(platform: string, unknownLabel: string): string {
  switch (platform) {
    case 'darwin':
      return 'macOS · m1ddc / IOKit';
    case 'windows':
      return 'Windows · DXVA2 + ADL / NVAPI';
    case 'linux':
      return 'Linux · ddcutil + i2c + udev + logind';
    default:
      return platform || unknownLabel;
  }
}
