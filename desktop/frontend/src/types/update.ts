// 与 desktop/api/update*.go、internal/update/{state,topology,manifest}.go
// 及 internal/settings/update.go 对齐的前端更新契约与纯函数判定。

export type UpdateStatus =
  | 'idle'
  | 'checking'
  | 'up_to_date'
  | 'available'
  | 'available_manual_only'
  | 'downloading'
  | 'staging'
  | 'staged_pending_restart'
  | 'applying'
  | 'applied_relaunching'
  | 'failed';

export type UpdateManagerSource = 'daemon' | 'desktop_offline' | (string & {});

export type UpdateTopology =
  | 'macos-app'
  | 'windows-desktop'
  | 'linux-merged'
  | 'core-only'
  | 'split-manual'
  | (string & {});

export type UpdateCheckIntervalDays = 1 | 7 | 15;

export const UPDATE_CHECK_INTERVAL_DAYS: readonly UpdateCheckIntervalDays[] = [1, 7, 15];

export interface UpdateConfig {
  auto_check: boolean;
  auto_install: boolean;
  include_prerelease: boolean;
  check_interval_days: UpdateCheckIntervalDays | number;
}

export interface UpdateHolderLease {
  pid: number;
  started_at_unix_nano: number;
  role: string;
}

export interface UpdateState {
  schema_version: number;
  status: UpdateStatus;
  reason?: string;
  diagnostic_code?: string;
  topology?: UpdateTopology;
  install_dir?: string;
  last_desktop_install_dir?: string;
  etag?: string;
  etag_include_prerelease?: boolean;
  last_checked_at?: string;
  next_allowed_check_at?: string;
  target_version?: string;
  target_prerelease?: boolean;
  published_at?: string;
  release_url?: string;
  release_notes?: string;
  asset_names?: string[];
  staged_dir?: string;
  staged_meta_sha256?: string;
  holder?: UpdateHolderLease;
  last_error_code?: string;
  last_error_message?: string;
  last_error_at?: string;
}

export interface UpdateViewResponse {
  desktop_version: string;
  daemon_version?: string;
  daemon_connected: boolean;
  manager_source: UpdateManagerSource;
  topology: UpdateTopology;
  trusted_key_ids: string[];
  busy_for_restart: boolean;
  busy_reason?: string;
  config: UpdateConfig;
  state: UpdateState;
  effective_auto_install: boolean;
  can_apply_restart: boolean;
}

export interface UpdateConfigPutRequest {
  revision?: number;
  auto_check?: boolean;
  auto_install?: boolean;
  include_prerelease?: boolean;
  check_interval_days?: UpdateCheckIntervalDays;
}

export interface UpdateTriggerRequest {
  force?: boolean;
}

export interface UpdateApplyRestartResponse {
  accepted: boolean;
  target_version: string;
  quit_delay_ms: number;
}

export interface UpdateOpenReleaseRequest {
  url: string;
}

export interface UpdateOpenReleaseResponse {
  opened: boolean;
  url: string;
}

export interface UpdateBusyErrorPayload {
  error?: string;
  code?: string;
  retryable?: boolean;
  busy_reason?: string;
}

export const ALL_UPDATE_STATUSES: ReadonlySet<string> = new Set<UpdateStatus>([
  'idle',
  'checking',
  'up_to_date',
  'available',
  'available_manual_only',
  'downloading',
  'staging',
  'staged_pending_restart',
  'applying',
  'applied_relaunching',
  'failed',
]);

const UPDATE_BADGE_STATUSES: ReadonlySet<string> = new Set<UpdateStatus>([
  'available',
  'available_manual_only',
  'staged_pending_restart',
]);

const UPDATE_ACTIVE_STATUSES: ReadonlySet<string> = new Set<UpdateStatus>([
  'checking',
  'downloading',
  'staging',
  'applying',
]);

const UPDATE_BUSY_STATUSES: ReadonlySet<string> = new Set<UpdateStatus>([
  'checking',
  'downloading',
  'staging',
  'applying',
  'applied_relaunching',
]);

/**
 * 侧边栏设置导航徽标仅在发现可更新版本或已暂存待重启 3 种状态下点亮；
 * idle/checking/up_to_date/downloading/staging/applying/applied_relaunching/failed 及未知态一律不亮。
 */
export function shouldShowUpdateBadge(status: UpdateStatus | string | null | undefined): boolean {
  return typeof status === 'string' && UPDATE_BADGE_STATUSES.has(status);
}

/**
 * 与后端 update.IsActiveStatus 对齐：用于判断是否需要开启受控轻量轮询等待后台状态收敛。
 */
export function isUpdateActiveStatus(status: UpdateStatus | string | null | undefined): boolean {
  return typeof status === 'string' && UPDATE_ACTIVE_STATUSES.has(status);
}

/**
 * 判断更新流程是否正处于进行中或正在重启态，用于互斥禁用重复触发按钮。
 */
export function isUpdateBusyStatus(status: UpdateStatus | string | null | undefined): boolean {
  return typeof status === 'string' && UPDATE_BUSY_STATUSES.has(status);
}

/**
 * 校验响应或 SSE 载荷是否符合 UpdateViewResponse 基本结构，防止数组、非法 status 或缺省桩对象污染前端状态。
 */
export function isUpdateViewResponse(raw: unknown): raw is UpdateViewResponse {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return false;
  const candidate = raw as Partial<UpdateViewResponse>;
  if (typeof candidate.desktop_version !== 'string') return false;
  if (!candidate.state || typeof candidate.state !== 'object' || Array.isArray(candidate.state)) {
    return false;
  }
  if (
    typeof candidate.state.status !== 'string' ||
    !ALL_UPDATE_STATUSES.has(candidate.state.status)
  ) {
    return false;
  }
  if (
    !candidate.config ||
    typeof candidate.config !== 'object' ||
    Array.isArray(candidate.config)
  ) {
    return false;
  }
  return (
    typeof candidate.config.auto_check === 'boolean' &&
    typeof candidate.config.auto_install === 'boolean' &&
    typeof candidate.config.include_prerelease === 'boolean' &&
    typeof candidate.config.check_interval_days === 'number' &&
    Number.isFinite(candidate.config.check_interval_days)
  );
}

export function normalizeUpdateCheckInterval(days: number | undefined): UpdateCheckIntervalDays {
  if (days === 1 || days === 7 || days === 15) {
    return days;
  }
  return 1;
}

export const UPDATE_KNOWN_TOPOLOGIES: ReadonlySet<string> = new Set([
  'macos-app',
  'windows-desktop',
  'linux-merged',
  'core-only',
  'split-manual',
]);

export const UPDATE_KNOWN_REASONS: ReadonlySet<string> = new Set([
  'trusted_keys_unconfigured',
  'dev_build_manual_only',
  'signature_unavailable',
  'updater_version_too_old',
  'signature_invalid',
  'manifest_mismatch',
  'checksum_mismatch',
  'downgrade_rejected',
  'recovered_from_stale_lease',
]);

export const UPDATE_KNOWN_DIAGS: ReadonlySet<string> = new Set([
  'linux_split_install_layout',
  'split_install_layout',
  'macos_darwin_amd64_unsupported',
  'insufficient_disk_space',
  'macos_readonly_dmg',
  'macos_app_translocation',
  'macos_root_applications_perm',
  'install_dir_not_writable',
  'windows_unsupported_drive',
  'macos_quarantine_clear_failed',
  'macos_codesign_invalid',
]);

export const UPDATE_MANUAL_ONLY_REASONS: ReadonlySet<string> = new Set([
  'trusted_keys_unconfigured',
  'dev_build_manual_only',
  'signature_unavailable',
  'updater_version_too_old',
  'downgrade_rejected',
]);

export const UPDATE_MANUAL_ONLY_DIAGS: ReadonlySet<string> = new Set([
  'linux_split_install_layout',
  'split_install_layout',
  'macos_darwin_amd64_unsupported',
  'macos_readonly_dmg',
  'macos_app_translocation',
  'macos_root_applications_perm',
  'install_dir_not_writable',
  'windows_unsupported_drive',
]);

/**
 * 判断当前更新视图是否允许点击「下载并暂存」：
 * - available 态始终允许；
 * - failed 态仅在存在目标版本、非分目录拓扑、已配置信任公钥、非手动更新限制且无已知手动更新原因/诊断码时允许重试，
 *   避免暴露注定失败的暂存按钮。
 */
export function canStageUpdate(view: UpdateViewResponse | null, status: UpdateStatus): boolean {
  if (status === 'available') return true;
  if (status !== 'failed' || !view) return false;
  if (!view.state.target_version) return false;
  if (view.topology === 'split-manual') return false;
  if (!Array.isArray(view.trusted_key_ids) || view.trusted_key_ids.length === 0) return false;
  if (view.config.auto_check && view.config.auto_install && !view.effective_auto_install) {
    return false;
  }
  const { reason, diagnostic_code: diag, last_error_code: errCode } = view.state;
  if (
    (reason && UPDATE_MANUAL_ONLY_REASONS.has(reason)) ||
    (errCode && UPDATE_MANUAL_ONLY_REASONS.has(errCode))
  ) {
    return false;
  }
  if (
    (diag && UPDATE_MANUAL_ONLY_DIAGS.has(diag)) ||
    (errCode && UPDATE_MANUAL_ONLY_DIAGS.has(errCode))
  ) {
    return false;
  }
  return true;
}

export const UPDATE_KNOWN_BUSY_REASONS: ReadonlySet<string> = new Set([
  'desktop_busy',
  'apply_restart_in_progress',
  'shutting_down',
  'applying_commit',
  'active_preview',
  'active_trial',
]);
