// 与 desktop/api/logging.go 与 internal/settings/document.go 对齐的日志策略类型定义。

export type LogLevel = 'debug' | 'info' | 'warn' | 'error' | (string & {});

export interface LoggingSettings {
  dir: string;
  level: LogLevel;
  max_size_mb: number;
  auto_clean: boolean;
  retention_days: number;
}

export interface LoggingResponse {
  revision: number;
  config: LoggingSettings;
  effective_dir: string;
  default_dir: string;
  desktop_active_path?: string;
  daemon_active_path?: string;
  daemon_connected: boolean;
  daemon_synced?: boolean;
  desktop_synced?: boolean;
  persisted: boolean;
  config_path?: string;
  file_unknown: boolean;
  can_pick_dir: boolean;
  can_open_dir: boolean;
}

export interface LoggingUpdatePayload {
  revision?: number;
  dir?: string;
  level?: LogLevel;
  max_size_mb?: number;
  auto_clean?: boolean;
  retention_days?: number;
}

export interface LoggingPickDirPayload {
  dir?: string;
}

export interface LoggingPickDirResponse {
  path: string;
  canceled: boolean;
}

export interface LoggingOpenDirPayload {
  dir?: string;
}

export interface LoggingOpenDirResponse {
  opened: boolean;
  dir: string;
}

export interface LoggingCleanPayload {
  retention_days?: number;
}

export interface LoggingCleanResponse {
  dir: string;
  removed_files: number;
  freed_bytes: number;
  source: string;
}
