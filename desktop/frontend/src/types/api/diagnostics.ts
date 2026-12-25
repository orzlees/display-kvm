import type { EventCapability, TimerRuntimeState } from './automation';
import type { DisplayID, NamedOption, PresentationDiagnostic, RuntimeGeneration } from './common';
import type { BackendDiagnostic, HardwareDiagnostic } from './displays';

export type DiagnosticsHealth = 'healthy' | 'degraded' | 'disconnected';

export interface DiagnosticsStateResponse {
  platform: string;
  connected: boolean;
  generation?: RuntimeGeneration;
  health: DiagnosticsHealth;
  capabilities: EventCapability[];
  timer: TimerRuntimeState;
  displays: NamedOption[];
  backend?: BackendDiagnostic;
  per_display: Record<DisplayID, HardwareDiagnostic>;
  last_run_at?: string;
  can_save_file?: boolean;
  error?: PresentationDiagnostic;
}

export interface DiagnosticsRunBackendResponse {
  scope: 'backend';
  generation: RuntimeGeneration;
  backend: BackendDiagnostic;
  capabilities: EventCapability[];
  timer: TimerRuntimeState;
  ran_at: string;
}

export interface DiagnosticsRunDisplayResponse {
  scope: 'display';
  generation: RuntimeGeneration;
  display_id: DisplayID;
  diagnostic: HardwareDiagnostic;
  ran_at: string;
}

export type DiagnosticsRunResponse = DiagnosticsRunBackendResponse | DiagnosticsRunDisplayResponse;

// 后端 handleDiagnosticsExportSave 强制通过原生保存对话框选路并拒绝请求直接传 path。
export interface DiagnosticsExportSavePayload {
  filename?: string;
}

export interface DiagnosticsExportSaveResponse {
  saved: boolean;
  canceled: boolean;
  path?: string;
  bytes?: number;
  filename?: string;
}
