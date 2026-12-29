import type { MutableRefObject } from 'react';
import type { TranslateFn } from '../../context/AppContext';
import type { LoggingDraft } from './LoggingSettingsCard';

export type SettingsDomain = 'settings' | 'logging' | 'history' | 'runtime';

export type SettingsSectionId =
  | 'general'
  | 'logging'
  | 'daemon-autostart'
  | 'profile-history'
  | 'update'
  | 'advanced';

export interface LoadSectionOptions {
  notifyOnError?: boolean;
  silent?: boolean;
  /** 显式确认的覆盖型动作（History Restore / 日志 Restore Defaults / 档案打开新建）强制重置基线与草稿并清零 remoteUpdated */
  forceHydrateDrafts?: boolean;
}

export interface SaveSectionOptions {
  /** 由 handleSaveAllDirty 串行保存多分区时跳过中间历史回拉，统一在末尾去重回拉 1 次 */
  skipHistoryRefresh?: boolean;
}

export type SettingsConfirmAction =
  | { kind: 'clean-logs-zero'; retentionDays: number }
  | { kind: 'reset-logging' }
  | { kind: 'restore-history'; snapshotId: string }
  | null;

export interface SettingsSyncContext {
  mountedRef: MutableRefObject<boolean>;
  latestRevisionRef: MutableRefObject<number | undefined>;
  selfSavedSettingsRevRef: MutableRefObject<number | undefined>;
  selfSavedLoggingRevRef: MutableRefObject<number | undefined>;
  selfSavedHistoryRevRef: MutableRefObject<number | undefined>;
  selfSavedRuntimeRevRef: MutableRefObject<number | undefined>;
  advanceRevision: (rev: number | undefined) => void;
  recordSelfSavedRevision: (domain: SettingsDomain, rev: number | undefined) => void;
  isSelfSavedRevision: (rev: number | undefined, domain?: SettingsDomain) => boolean;
  refreshHistoryCoalesced: (opts?: LoadSectionOptions) => void;
  t: TranslateFn;
  toast: (input: {
    title: string;
    description?: string;
    tone?: 'info' | 'success' | 'warning' | 'danger';
  }) => void;
}

export interface RuntimePathsDraft {
  toolPath: string;
  busctlPath: string;
  udevadmPath: string;
}

export type { LoggingDraft };
