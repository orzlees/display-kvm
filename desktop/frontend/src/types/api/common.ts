// 基础标识、错误模型、通用硬件与会话契约类型定义。

export type DisplayID = string;
export type TargetID = string;
export type GroupID = string;
export type SchemeID = string;
export type RequestID = string;
export type RuntimeGeneration = string;

export type ThemePreference = 'system' | 'light' | 'dark';
export type ResolvedTheme = 'light' | 'dark';
export type LanguagePreference = 'system' | 'zh-CN' | 'en';
export type LocaleCode = 'zh-CN' | 'en';

export type ErrorCode =
  | 'invalid_config'
  | 'invalid_request'
  | 'unsupported_version'
  | 'unsupported_protocol'
  | 'identity_ambiguous'
  | 'not_found'
  | 'unsupported_operation'
  | 'permission_denied'
  | 'unreachable'
  | 'backend_unavailable'
  | 'canceled'
  | 'timeout'
  | 'transport'
  | 'io'
  | 'authentication_failed'
  | 'message_too_large'
  | 'daemon_unavailable'
  | 'internal'
  | (string & {});

export interface ModelError {
  code: ErrorCode;
  message: string;
  field?: string;
  retryable?: boolean;
}

export interface PresentationDiagnostic {
  code: ErrorCode;
  message: string;
  field?: string;
  retryable?: boolean;
  detail: string;
}

export interface ApiErrorPayload {
  error: string;
  code: ErrorCode;
  field?: string;
  retryable?: boolean;
  diagnostic?: PresentationDiagnostic;
}

export interface I18nCatalog {
  preference: LanguagePreference | (string & {});
  locale: LocaleCode | (string & {});
  revision: number;
  messages: Record<string, string>;
}

export interface LanguageInfo {
  preference: LanguagePreference | (string & {});
  locale: LocaleCode | (string & {});
  revision: number;
  supported: string[];
}

export interface DaemonStatus {
  connected: boolean;
  connecting: boolean;
  busy: boolean;
  message: string;
  diagnostic?: PresentationDiagnostic;
}

export type HotkeyStatusState = 'active' | 'conflict' | 'unsupported' | 'disabled';

export interface HotkeyStatus {
  id: string;
  accelerator: string;
  enabled: boolean;
  state: HotkeyStatusState;
  reason?: string;
}

export interface ThemeEventPayload {
  theme?: ThemePreference;
  preference?: ThemePreference;
  effective?: ResolvedTheme;
  systemDark?: boolean;
}

export interface IdentityHints {
  manufacturer?: string;
  product_code?: string;
  serial?: string;
  edid_sha256?: string;
  path?: string;
}

export interface Binding {
  path: string;
}

export interface Display {
  id: DisplayID;
  name: string;
  identity: IdentityHints;
  binding?: Binding;
}

export interface Device {
  backend_id: string;
  name: string;
  identity: IdentityHints;
}

export type InputProtocol = 'vcp' | 'lg_input_alt';

export interface InputScheme {
  id: SchemeID;
  protocol: InputProtocol;
  vcp_code?: number;
  value: number;
}

export interface TargetInput {
  display_id: DisplayID;
  scheme_id: SchemeID;
}

export interface Target {
  id: TargetID;
  name: string;
  inputs: TargetInput[];
}

export interface Group {
  id: GroupID;
  name: string;
  display_ids: DisplayID[];
}

export interface DeviceCapabilities {
  protocols: InputProtocol[];
  can_read_input: boolean;
  unavailable_reason?: string;
}

export interface InputObservation {
  value?: number;
  observed_at: string;
}

export interface VCPObservation {
  code: number;
  value: number;
  max_value?: number;
  observed_at: string;
}

export interface VCPResult {
  display_id: DisplayID;
  code: number;
  value?: number;
  observation?: VCPObservation;
  sent_at?: string;
  error?: ModelError;
}

export const VCP_CODE = {
  BRIGHTNESS: 0x10,
  CONTRAST: 0x12,
  VOLUME: 0x62,
  MUTE: 0x8d,
} as const;

export type ExecutionState = 'accepted' | 'sent' | 'confirmed' | 'failed' | 'unknown';

export interface DisplayResult {
  display_id: DisplayID;
  state: ExecutionState;
  desired_value: number;
  sent_at?: string;
  observation?: InputObservation;
  error?: ModelError;
}

export interface SwitchResult {
  request_id: RequestID;
  displays: DisplayResult[];
  error?: ModelError;
}

export interface SwitchRequest {
  id?: RequestID;
  target_id: TargetID;
  display_ids?: DisplayID[];
  group_id?: GroupID;
  timeout_ms?: number;
}

export interface CalibrationMetadata {
  display_id: DisplayID;
  target_id: TargetID;
  port_name: string;
  scheme: InputScheme;
  basis: string;
  observation?: InputObservation;
  observation_issue?: ModelError;
  confirmed_at?: string | null;
}

export type CommitPhase =
  | 'accepted'
  | 'saving'
  | 'saved'
  | 'applying'
  | 'applied'
  | 'failed'
  | 'unknown';

export interface CommitStatus {
  id: RequestID;
  kind: string;
  phase: CommitPhase;
  prepared_generation?: RuntimeGeneration;
  effective_generation?: RuntimeGeneration;
  saved: boolean | null;
  effective: boolean | null;
  error?: ModelError;
}

export interface CalibrationSession {
  id: string;
  kind: string;
  generation: RuntimeGeneration;
  expires_at: string;
  evidence?: unknown;
  progress?: unknown;
}

export interface ManagementCommitResponse {
  generation: RuntimeGeneration;
  commit?: CommitStatus;
  session?: CalibrationSession;
  data?: unknown;
}

export interface NamedOption {
  id: string;
  name: string;
}

export type PageId =
  | 'workbench'
  | 'displays'
  | 'targets'
  | 'automation'
  | 'hotkeys'
  | 'diagnostics'
  | 'settings';

export interface NavigateEventPayload {
  route: string;
}

export interface SettingsHistoryEventPayload {
  action?: string;
  revision?: number;
  [key: string]: unknown;
}
