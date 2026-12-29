import type { LanguagePreference, PresentationDiagnostic, ThemePreference } from './common';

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
  warnings?: StartupProblem[];
}

export interface SettingsResponse {
  revision: number;
  version: string;
  loaded: boolean;
  uncertain: boolean;
  file_unknown: boolean;
  language: LanguagePreference | (string & {});
  theme: ThemePreference | (string & {});
  history_max_steps?: number;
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

export type RuntimeToolField = 'tool_path' | 'busctl_path' | 'udevadm_path';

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
  can_pick?: boolean;
  runtime: RuntimeToolsPaths;
}

export interface RuntimePickToolResponse {
  field?: RuntimeToolField;
  path: string;
  canceled: boolean;
}

export * from '../update';
