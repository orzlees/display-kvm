// 与 desktop/api/history.go 与 internal/settings/history.go 对齐的配置改动历史类型定义。

export interface HistoryEntry {
  id: string;
  created_at: string;
  source: string;
  summary: string;
  revision: string;
}

export interface HistoryListResponse {
  revision: number;
  max_steps: number;
  min_steps: number;
  max_allowed_steps: number;
  enabled: boolean;
  can_undo: boolean;
  daemon_connected: boolean;
  config_path?: string;
  file_unknown: boolean;
  source: 'daemon' | 'local' | (string & {});
  items: HistoryEntry[];
}

export interface HistoryConfigPayload {
  revision?: number;
  max_steps: number;
}

export interface HistoryConfigResponse extends HistoryListResponse {
  persisted: boolean;
  daemon_synced?: boolean;
}

export interface HistoryUndoPayload {
  revision?: number;
}

export interface HistoryRestorePayload {
  snapshot_id: string;
  revision?: number;
}

export interface HistoryActionResponse {
  action: string;
  changed: boolean;
  restored_snapshot?: HistoryEntry;
  backup_snapshot_id?: string;
  daemon_connected: boolean;
  daemon_synced?: boolean;
  desktop_synced: boolean;
  persisted: boolean;
  generation?: string;
  revision: number;
  max_steps: number;
  min_steps: number;
  max_allowed_steps: number;
  enabled: boolean;
  can_undo: boolean;
  items: HistoryEntry[];
}
