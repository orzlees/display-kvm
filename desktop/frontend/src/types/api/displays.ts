import type {
  Binding,
  CalibrationMetadata,
  CalibrationSession,
  CommitStatus,
  Device,
  DeviceCapabilities,
  Display,
  DisplayID,
  ExecutionState,
  IdentityHints,
  InputObservation,
  InputProtocol,
  InputScheme,
  ModelError,
  PresentationDiagnostic,
  RuntimeGeneration,
  SwitchResult,
  Target,
  TargetID,
  VCPResult,
} from './common';
import type { DisplayDDCStatus } from './workbench';

export interface InputPreset {
  id: string;
  label: string;
  protocol: InputProtocol;
  vcp_code: number;
  value: number;
}

export type DisplayMatchStatus = 'matched' | 'ambiguous' | 'missing' | 'unconfirmed';

export interface DisplayDiagnosticSnapshot {
  display_id: DisplayID;
  probed_at: string;
  ddc_status: DisplayDDCStatus | (string & {});
  ddc_message?: string;
  readable: boolean;
  protocols: string[];
  current_input_code?: number;
  current_input_value?: number;
  current_input_label?: string;
  diagnostic?: HardwareDiagnostic;
}

export interface DisplayItemView {
  id: DisplayID;
  name: string;
  identity: IdentityHints;
  binding?: Binding;
  match_status: DisplayMatchStatus;
  ddc_status?: DisplayDDCStatus | (string & {});
  ddc_message?: string;
  current_input_value?: number;
  current_input_label?: string;
  probed_at?: string;
  diagnostic?: PresentationDiagnostic;
  mapped_targets: TargetID[];
  calibrations: CalibrationMetadata[];
}

export interface DisplayCandidateView {
  backend_id: string;
  name: string;
  identity: IdentityHints;
  claimed: boolean;
}

export type EvidenceBasis = 'unknown' | 'readback' | 'manual';

// 注意：internal/diagnostics.Diagnostic 与 BackendDiagnostic、TrialProgress 使用 Go 原生 PascalCase JSON 键。
export interface HardwareDiagnostic {
  Display: Display;
  Candidates: Device[] | null;
  BackendIssue: ModelError | null;
  IdentityIssue: ModelError | null;
  Capabilities: DeviceCapabilities;
  CapabilityIssue: ModelError | null;
  Observation: InputObservation | null;
  ObservationIssue: ModelError | null;
  InputConfidence: EvidenceBasis;
  CanCalibrate: boolean;
  Note: string;
}

export interface BackendDiagnostic {
  Available: boolean;
  Devices: Device[] | null;
  Issue: ModelError | null;
  Note: string;
}

export interface CalibrationEvidence {
  display_id: DisplayID;
  target_id: TargetID;
  port_name: string;
  scheme: InputScheme;
  basis: EvidenceBasis;
  observation?: InputObservation;
  observation_issue?: ModelError;
  confirmed_at?: string;
}

export interface DisplayCalibrationState {
  session: CalibrationSession | null;
  evidence?: CalibrationEvidence;
  can_save: boolean;
}

export interface TrialProgress {
  Next: number;
  Total: number;
  Running: boolean;
  Stopped: boolean;
  Results: SwitchResult[] | null;
  Warning: string;
}

export interface DisplayTrialState {
  session: CalibrationSession | null;
  progress: TrialProgress;
  running: boolean;
  uncertain: boolean;
  can_step: boolean;
  can_stop: boolean;
  observed: Record<string, boolean>;
}

export interface DisplayCommitState extends CommitStatus {
  can_apply: boolean;
  can_query: boolean;
}

export interface DisplaysStateResponse {
  connected: boolean;
  busy: boolean;
  generation: RuntimeGeneration;
  displays: DisplayItemView[];
  candidates: DisplayCandidateView[];
  targets: Target[];
  input_schemes: InputScheme[];
  input_presets: InputPreset[];
  diagnostic?: HardwareDiagnostic;
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>;
  calibration?: DisplayCalibrationState;
  trial?: DisplayTrialState;
  commit?: DisplayCommitState;
  can_scan: boolean;
  can_bind: boolean;
}

export interface DisplayTestInputResponse {
  display_id: DisplayID;
  state: ExecutionState;
  sent_at?: string;
  observation?: InputObservation;
  current_input_label?: string;
  message: string;
}

export interface DisplayInspectResponse {
  diagnostic: HardwareDiagnostic;
  display_diagnostic?: DisplayDiagnosticSnapshot;
  state: DisplaysStateResponse;
}

export interface DisplayVCPResponse {
  generation: RuntimeGeneration;
  result: VCPResult;
}

export interface DisplaysBindBatchItem {
  display_id: DisplayID;
  name?: string;
  backend_id: string;
}

export interface DisplaysBindBatchPayload {
  generation?: RuntimeGeneration;
  confirmed: boolean;
  bindings: DisplaysBindBatchItem[];
}
