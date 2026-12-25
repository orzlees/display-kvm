import type {
  DaemonStatus,
  DisplayID,
  ExecutionState,
  GroupID,
  HotkeyStatus,
  I18nCatalog,
  InputObservation,
  LanguageInfo,
  PresentationDiagnostic,
  RequestID,
  TargetID,
  ThemePreference,
} from './common';

export interface AppSelection {
  kind: 'display' | 'group' | (string & {});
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
  state: ExecutionState | 'waiting' | (string & {});
  label: string;
  detail: string;
  tone: 'notice' | 'success' | 'error' | (string & {});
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
  appearance: ThemePreference | (string & {});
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
  ddc_status?: DisplayDDCStatus | (string & {});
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

export interface BootstrapResponse {
  token: string;
  platform: string;
  theme: ThemePreference | (string & {});
  language: LanguageInfo;
  i18n: I18nCatalog;
  daemon: DaemonStatus;
  workbench: WorkbenchResponse;
  hotkeys: HotkeyStatus[];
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
