import type {
  CommitStatus,
  Display,
  DisplayID,
  Group,
  InputScheme,
  PresentationDiagnostic,
  RuntimeGeneration,
  Target,
  TargetID,
} from './common';

export interface TargetPresenceView {
  available: boolean;
  stale: boolean;
  reason: string;
  diagnostic?: PresentationDiagnostic;
}

export interface TargetCommitView extends CommitStatus {
  can_apply: boolean;
  can_cancel: boolean;
  can_query: boolean;
}

export type InputPreviewState = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled';
export type InputPreviewPhase =
  | 'queued'
  | 'pre_read'
  | 'switching'
  | 'holding'
  | 'restoring'
  | 'finished';

export interface InputPreviewDisplayResult {
  display_id: DisplayID;
  original_input?: number;
  target_input: number;
  observed_input?: number;
  switch_status: 'pending' | 'skipped' | 'verified' | 'unknown' | 'failed';
  restore_status: 'pending' | 'not_needed' | 'restored' | 'unknown' | 'failed' | 'conflict';
  detail?: string;
}

export interface InputPreviewStatus {
  state: InputPreviewState;
  phase: InputPreviewPhase;
  target_id: TargetID;
  active_display_id?: DisplayID;
  started_at: string;
  finished_at?: string;
  hold_until?: string;
  displays: InputPreviewDisplayResult[];
}

export interface TargetPreviewView {
  session_id?: string;
  active: boolean;
  unknown: boolean;
  pending: boolean;
  status?: InputPreviewStatus;
  error?: PresentationDiagnostic;
}

export interface TargetsStateResponse {
  connected: boolean;
  ready: boolean;
  generation: RuntimeGeneration;
  revision: number;
  dirty: boolean;
  can_reload: boolean;
  displays: Display[];
  input_schemes: InputScheme[];
  groups: Group[];
  targets: Target[];
  presence: Record<DisplayID, TargetPresenceView>;
  commit?: TargetCommitView;
  preview: TargetPreviewView;
}

export interface TargetItemCreatedResponse {
  id: string;
  state: TargetsStateResponse;
}
