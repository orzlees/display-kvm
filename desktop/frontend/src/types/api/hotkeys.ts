import type { HotkeyStatus, NamedOption, SwitchRequest } from './common';

export interface HotkeyBinding {
  id: string;
  enabled: boolean;
  accelerator: string;
  action: SwitchRequest;
}

export interface HotkeysResponse {
  revision: number;
  bindings: HotkeyBinding[];
  statuses: HotkeyStatus[];
  paused: boolean;
  supported: boolean;
  persisted: boolean;
  targets: NamedOption[];
  groups: NamedOption[];
  displays: NamedOption[];
}

export interface HotkeysPausedEventPayload {
  paused: boolean;
  reason?: string;
}

export interface HotkeysPauseResponse {
  paused: boolean;
  supported: boolean;
  statuses?: HotkeyStatus[];
}
