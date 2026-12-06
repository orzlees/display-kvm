import type {
  CommitStatus,
  DisplayID,
  ModelError,
  NamedOption,
  RuntimeGeneration,
  SwitchRequest,
  SwitchResult,
} from './common';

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
