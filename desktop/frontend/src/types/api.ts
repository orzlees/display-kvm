// 与 desktop/api/*.go、desktop/app/presentation/view.go、desktop/views/startup/backend.go
// 及 internal/{model,config,automation,scheduler,diagnostics,settings,controltools} 严格对齐的类型定义。

// ---- 基础标识与通用枚举 ----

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
  | string;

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

// ---- i18n 与 Bootstrap / Events ----

export interface I18nCatalog {
  preference: LanguagePreference | string;
  locale: LocaleCode | string;
  revision: number;
  messages: Record<string, string>;
}

export interface LanguageInfo {
  preference: LanguagePreference | string;
  locale: LocaleCode | string;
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

export interface BootstrapResponse {
  token: string;
  platform: string;
  theme: ThemePreference | string;
  language: LanguageInfo;
  i18n: I18nCatalog;
  daemon: DaemonStatus;
  workbench: WorkbenchResponse;
  hotkeys: HotkeyStatus[];
}

// ---- 核心硬件与配置模型 ----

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

// ---- 提交与会话契约 ----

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

// ---- 1. 工作台 (/api/v1/workbench) ----

export interface AppSelection {
  kind: 'display' | 'group' | string;
  displayID: DisplayID;
  groupID: GroupID;
  targetID: TargetID;
  generation: number;
}

export interface AppOption {
  id: string;
  name: string;
}

export interface AppDisplayView {
  id: DisplayID;
  name: string;
  available: boolean;
  reason: string;
  selected: boolean;
  diagnostic?: PresentationDiagnostic;
}

export interface AppResultView {
  displayID: DisplayID;
  name: string;
  state: ExecutionState | 'waiting' | string;
  label: string;
  detail: string;
  tone: 'notice' | 'success' | 'error' | string;
  manualConfirmed: boolean;
  sentAt?: string;
  observation?: InputObservation;
  diagnostic?: PresentationDiagnostic;
}

export interface AppView {
  generation: number;
  revision: number;
  connected: boolean;
  connecting: boolean;
  busy: boolean;
  connectionMessage: string;
  message: string;
  selection: AppSelection;
  canSwitch: boolean;
  blockedReason: string;
  displays: AppDisplayView[];
  groups: AppOption[];
  targets: AppOption[];
  results: AppResultView[];
  requestID: RequestID;
  attemptTarget: string;
  summary: string;
  appearance: ThemePreference | string;
  trayMessage: string;
  unconfiguredCount: number;
  connectionDiagnostic?: PresentationDiagnostic;
  messageDiagnostic?: PresentationDiagnostic;
  blockedDiagnostic?: PresentationDiagnostic;
}

export interface WorkbenchTargetCard {
  target_id: TargetID;
  target_name: string;
  ready: boolean;
  blocked_reason?: string;
  display_count: number;
}

export interface WorkbenchGroup {
  id: GroupID;
  name: string;
  display_ids: DisplayID[];
  targets: WorkbenchTargetCard[];
}

export type DisplayDDCStatus = 'ok' | 'read_unsupported' | 'error';

export interface WorkbenchDisplay {
  id: DisplayID;
  name: string;
  available: boolean;
  reason: string;
  selected: boolean;
  ddc_status?: DisplayDDCStatus | string;
  ddc_message?: string;
  current_input_value?: number;
  current_input_label?: string;
  diagnostic?: PresentationDiagnostic;
  targets: WorkbenchTargetCard[];
}

export interface WorkbenchResponse {
  view: AppView;
  groups: WorkbenchGroup[];
  displays: WorkbenchDisplay[];
  unconfigured_count: number;
  start_commands: string[];
}

export interface DaemonStopResponse {
  stopped?: boolean;
  already_stopped?: boolean;
  message?: string;
  daemon?: DaemonStatus;
  state?: WorkbenchResponse;
  // 兼容与 POST /api/v1/daemon/start 对称的 WorkbenchResponse 平铺返回
  view?: AppView;
  groups?: WorkbenchGroup[];
  displays?: WorkbenchDisplay[];
  unconfigured_count?: number;
  start_commands?: string[];
}

export interface SwitchSelectionPayload {
  kind: 'display' | 'group';
  display_id?: DisplayID;
  group_id?: GroupID;
  target_id?: TargetID;
  generation: number;
}

export interface SwitchConfirmPayload {
  request_id: RequestID;
  display_id: DisplayID;
}

// ---- 2. 显示器与校准 (/api/v1/displays) ----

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
  ddc_status: DisplayDDCStatus | string;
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
  ddc_status?: DisplayDDCStatus | string;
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

// ---- 3. 屏组与目标主机 (/api/v1/targets) ----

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
export type InputPreviewPhase = 'queued' | 'pre_read' | 'switching' | 'holding' | 'restoring' | 'finished';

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

// ---- 4. 自动化中心：规则与定时任务 (/api/v1/rules, /api/v1/schedules) ----

export type EventKind =
  | 'usb_added'
  | 'usb_removed'
  | 'session_started'
  | 'resume'
  | 'custom'
  | 'timer';

export interface USBDevice {
  vendor_id: number;
  product_id: number;
  serial?: string;
  path?: string;
}

export interface HardwareEvent {
  id: string;
  kind: EventKind;
  source: string;
  observed_at: string;
  name?: string;
  usb?: USBDevice;
  attributes?: Record<string, string>;
}

export interface EventCapability {
  kind: EventKind;
  available: boolean;
  reason?: string;
  filter_fields: string[];
}

export interface USBMatch {
  vendor_id?: number;
  product_id?: number;
  serial?: string;
  path?: string;
}

export interface RuleCondition {
  kind?: EventKind;
  source?: string;
  name?: string;
  attributes?: Record<string, string>;
  usb?: USBMatch;
  usb_present?: boolean;
}

export interface AutomationRule {
  id: string;
  enabled: boolean;
  priority?: number;
  debounce_ms?: number;
  cooldown_ms?: number;
  when: RuleCondition;
  action: SwitchRequest;
}

export interface RuleDecision {
  rule_id?: string;
  event_id?: string;
  reason: string;
  request: SwitchRequest;
  display_ids?: DisplayID[];
}

export interface AutomationRecord {
  at: string;
  trigger: string;
  event?: HardwareEvent;
  decision: RuleDecision;
  result?: SwitchResult;
  error?: ModelError;
}

export interface NamedOption {
  id: string;
  name: string;
}

export interface RulesStateResponse {
  connected: boolean;
  generation: RuntimeGeneration;
  writable: boolean;
  engine_available: boolean;
  rules: AutomationRule[];
  capabilities: EventCapability[];
  usb_state_available: boolean;
  usb_state_reason?: string;
  usb_state_filter_fields: string[];
  targets: NamedOption[];
  groups: NamedOption[];
  displays: NamedOption[];
  records: AutomationRecord[];
  records_error?: string;
}

export interface RuleRecordsResponse {
  generation: RuntimeGeneration;
  engine_available: boolean;
  records: AutomationRecord[];
}

export interface RulePreviewResponse {
  generation: RuntimeGeneration;
  decisions: RuleDecision[];
}

export interface RuleMutationResponse {
  generation: RuntimeGeneration;
  commit?: CommitStatus;
  rules: AutomationRule[];
}

export interface ScheduleItem {
  id: string;
  enabled: boolean;
  time: string;
  timezone: string;
  action?: SwitchRequest;
}

export interface ScheduleStatus {
  schedule: ScheduleItem;
  missed_policy: string;
  next_trigger?: string;
}

export interface TimerRuntimeState {
  configured: boolean;
  running: boolean;
  resume_available: boolean;
  skip_guaranteed: boolean;
  reason?: string;
}

export interface SchedulesStateResponse {
  connected: boolean;
  generation: RuntimeGeneration;
  writable: boolean;
  schedules: ScheduleItem[];
  statuses: ScheduleStatus[];
  timer: TimerRuntimeState;
  targets: NamedOption[];
  groups: NamedOption[];
  displays: NamedOption[];
  local_timezone: string;
  commit?: CommitStatus;
}

export interface SchedulePreviewResponse {
  valid: boolean;
  time: string;
  timezone: string;
  next_trigger: string;
}

export interface ScheduleMutationResponse {
  generation: RuntimeGeneration;
  commit?: CommitStatus;
  schedules: ScheduleItem[];
}

// ---- 5. 全局快捷键 (/api/v1/hotkeys) ----

export interface HotkeyBinding {
  id: string;
  enabled: boolean;
  accelerator: string;
  action: SwitchRequest;
}

export interface HotkeysResponse {
  bindings: HotkeyBinding[];
  statuses: HotkeyStatus[];
  paused: boolean;
  supported: boolean;
  persisted: boolean;
  targets: NamedOption[];
  groups: NamedOption[];
  displays: NamedOption[];
}

export interface HotkeysPauseResponse {
  paused: boolean;
  supported: boolean;
  statuses?: HotkeyStatus[];
}

// ---- 6. 诊断中心 (/api/v1/diagnostics) ----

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

// ---- 7. 设置 (/api/v1/settings) ----

export interface LoginState {
  supported: boolean;
  known: boolean;
  enabled: boolean;
  ready?: boolean;
  error?: string;
}

export interface StartupOutcome {
  attempted: boolean;
  succeeded: boolean;
  unknown: boolean;
  message?: string;
  diagnostic?: PresentationDiagnostic;
}

export interface StartupProblem {
  field?: string;
  message: string;
  diagnostic?: PresentationDiagnostic;
}

export interface StartupSaveResult {
  configuration: StartupOutcome;
  service: StartupOutcome;
  desktop: StartupOutcome;
  problems?: StartupProblem[];
}

export interface SettingsResponse {
  revision: number;
  version: string;
  loaded: boolean;
  uncertain: boolean;
  file_unknown: boolean;
  language: LanguagePreference | string;
  theme: ThemePreference | string;
  config_path: string;
  active_config_path: string;
  config_known: boolean;
  profile_exists: boolean;
  config_error?: string;
  unsaved_document: boolean;
  document_available: boolean;
  document_error?: string;
  pending_overwrite?: { path: string };
  service: LoginState;
  desktop: LoginState;
  can_pick: boolean;
  can_save_file: boolean;
  can_save: boolean;
  read_error?: string;
  read_diagnostic?: PresentationDiagnostic;
  result?: StartupSaveResult;
  file_result?: StartupOutcome;
  canceled?: boolean;
  overwrite_required?: boolean;
}

export interface RuntimeToolsPaths {
  tool_path: string;
  busctl_path?: string;
  udevadm_path?: string;
}

export interface RuntimeSettingsResponse {
  revision: number;
  platform: string;
  path: string;
  document_available: boolean;
  unsaved_document: boolean;
  file_unknown: boolean;
  runtime: RuntimeToolsPaths;
}

// ---- SPA 导航页面标识 ----

export type PageId =
  | 'workbench'
  | 'displays'
  | 'targets'
  | 'automation'
  | 'hotkeys'
  | 'diagnostics'
  | 'settings';
