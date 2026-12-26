import type { TranslateFn } from '../../context/AppContext';
import { ApiError } from '../../lib/api';
import type {
  HistoryListResponse,
  LoggingResponse,
  LogLevel,
  RuntimeSettingsResponse,
  SettingsResponse,
} from '../../types/api';
import type { LoggingDraft } from './LoggingSettingsCard';
import type { RuntimePathsDraft } from './types';

export const VALID_LOG_LEVELS = new Set(['debug', 'info', 'warn', 'error']);
export const MAX_PATH_LENGTH = 4096;

export const DEFAULT_LOGGING_DRAFT: LoggingDraft = {
  dir: '',
  level: 'info',
  maxSizeMB: '20',
  autoClean: true,
  retentionDays: '14',
};

export type NormalizedPlatform = 'windows' | 'darwin' | 'linux' | 'unknown';

export function normalizePlatform(platform?: string): NormalizedPlatform {
  const raw = (platform || '').trim().toLowerCase();
  if (raw === 'windows' || raw === 'win32' || raw === 'win') return 'windows';
  if (raw === 'darwin' || raw === 'macos' || raw === 'mac') return 'darwin';
  if (raw === 'linux') return 'linux';
  return 'unknown';
}

const WINDOWS_DRIVE_ABS_RE = /^[A-Za-z]:[\\/]/;
const WINDOWS_BARE_DRIVE_RE = /^[A-Za-z]:[\\/]*$/;
const WINDOWS_UNC_RE = /^\\\\[^\\/\s]+\\[^\\/\s]+/;
const POSIX_BARE_ROOT_RE = /^\/+$/;

/**
 * 跨平台可选绝对路径校验：
 * - 按 effectivePlatform 严格隔离 Windows（盘符/UNC）与 POSIX（/ 开头），防止跨平台误配；
 * - 段级 '..' 遍历检查使用 split(/[\\/]+/).includes('..')，避免误杀 '/opt/app..v2'；
 * - dir 模式拒绝裸根目录（'/' 或 'C:'/'C:\'/'C://'）；exe 模式拒绝尾随分隔符。
 */
export function validateOptionalAbsolutePath(
  raw: string,
  opts: { platform?: string; kind: 'dir' | 'exe'; t: TranslateFn },
): string | undefined {
  const { platform, kind, t } = opts;
  const trimmed = raw.trim();
  if (trimmed === '') return undefined;

  const invalidMsg =
    kind === 'dir'
      ? t(
          'settings.logging.error.invalid_dir',
          'Log directory must be empty (default) or a valid absolute path.',
        )
      : t('settings.error.absolute_path', 'Use an absolute file path.');

  if (/[\0\r\n]/.test(trimmed)) {
    return invalidMsg;
  }

  if (trimmed.length > MAX_PATH_LENGTH) {
    return t('settings.runtime.invalid_path_too_long', 'Path exceeds the maximum allowed length.');
  }

  if (trimmed.split(/[\\/]+/).includes('..')) {
    return t(
      'settings.runtime.invalid_path_traversal',
      "Path must not contain '..' parent traversal segments.",
    );
  }

  const plat = normalizePlatform(platform);
  const trailingSepMsg = t(
    'settings.runtime.invalid_path_trailing_sep',
    'Executable path must not end with a directory separator.',
  );

  if (plat === 'windows') {
    if (WINDOWS_BARE_DRIVE_RE.test(trimmed)) {
      return kind === 'exe' && /[\\/]$/.test(trimmed) ? trailingSepMsg : invalidMsg;
    }
    const isWinAbs = WINDOWS_DRIVE_ABS_RE.test(trimmed) || WINDOWS_UNC_RE.test(trimmed);
    if (!isWinAbs) {
      return invalidMsg;
    }
    if (kind === 'exe' && /[\\/]$/.test(trimmed)) {
      return trailingSepMsg;
    }
    return undefined;
  }

  if (plat === 'darwin' || plat === 'linux') {
    if (!trimmed.startsWith('/')) {
      return invalidMsg;
    }
    if (kind === 'dir' && POSIX_BARE_ROOT_RE.test(trimmed)) {
      return invalidMsg;
    }
    if (kind === 'exe' && trimmed.endsWith('/')) {
      return trailingSepMsg;
    }
    return undefined;
  }

  // unknown 平台兜底：允许任一合法绝对形态，但仍执行裸根与尾斜杠限制
  if (trimmed.startsWith('/')) {
    if (kind === 'dir' && POSIX_BARE_ROOT_RE.test(trimmed)) {
      return invalidMsg;
    }
    if (kind === 'exe' && trimmed.endsWith('/')) {
      return trailingSepMsg;
    }
    return undefined;
  }
  if (WINDOWS_BARE_DRIVE_RE.test(trimmed)) {
    return kind === 'exe' && /[\\/]$/.test(trimmed) ? trailingSepMsg : invalidMsg;
  }
  if (WINDOWS_DRIVE_ABS_RE.test(trimmed) || WINDOWS_UNC_RE.test(trimmed)) {
    if (kind === 'exe' && /[\\/]$/.test(trimmed)) {
      return trailingSepMsg;
    }
    return undefined;
  }
  return invalidMsg;
}

export function parseStrictNonNegativeInt(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(parsed)) return null;
  return parsed;
}

export function loggingResponseToDraft(resp: LoggingResponse): LoggingDraft {
  return {
    dir: resp.config?.dir ?? '',
    level: (resp.config?.level || 'info') as LogLevel,
    maxSizeMB: String(resp.config?.max_size_mb ?? 20),
    autoClean: Boolean(resp.config?.auto_clean ?? true),
    retentionDays: String(resp.config?.retention_days ?? 14),
  };
}

export function isLoggingConfigEqual(a: LoggingDraft, b: LoggingDraft): boolean {
  return (
    a.dir.trim() === b.dir.trim() &&
    a.level === b.level &&
    a.maxSizeMB.trim() === b.maxSizeMB.trim() &&
    a.autoClean === b.autoClean &&
    a.retentionDays.trim() === b.retentionDays.trim()
  );
}

export function runtimeResponseToDraft(resp: RuntimeSettingsResponse): RuntimePathsDraft {
  return {
    toolPath: resp.runtime?.tool_path ?? '',
    busctlPath: resp.runtime?.busctl_path ?? '',
    udevadmPath: resp.runtime?.udevadm_path ?? '',
  };
}

export function isRuntimePathsEqual(
  a: RuntimePathsDraft,
  b: RuntimePathsDraft,
  isLinux: boolean,
): boolean {
  if (a.toolPath.trim() !== b.toolPath.trim()) return false;
  if (isLinux && a.busctlPath.trim() !== b.busctlPath.trim()) return false;
  if (isLinux && a.udevadmPath.trim() !== b.udevadmPath.trim()) return false;
  return true;
}

export function formatFreedBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function extractErrorMessage(err: unknown): string {
  return err instanceof ApiError ? err.message : err instanceof Error ? err.message : String(err);
}

export function isAbortLike(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  if (err instanceof ApiError && err.code === 'canceled') return true;
  if (typeof err === 'object' && err !== null && 'name' in err) {
    return (err as { name?: unknown }).name === 'AbortError';
  }
  return false;
}

function invalidResponseError(t: TranslateFn): Error {
  return new Error(
    t('settings.error.invalid_response', 'The service returned an unexpected settings response.'),
  );
}

export function normalizeSettingsResponse(resp: unknown, t: TranslateFn): SettingsResponse {
  if (!resp || typeof resp !== 'object') {
    throw invalidResponseError(t);
  }
  const obj = resp as Partial<SettingsResponse>;
  if (typeof obj.revision !== 'number' || !Number.isFinite(obj.revision)) {
    throw invalidResponseError(t);
  }
  return obj as SettingsResponse;
}

export function normalizeLoggingResponse(resp: unknown, t: TranslateFn): LoggingResponse {
  if (!resp || typeof resp !== 'object') {
    throw invalidResponseError(t);
  }
  const obj = resp as Partial<LoggingResponse>;
  if (
    typeof obj.revision !== 'number' ||
    !Number.isFinite(obj.revision) ||
    !obj.config ||
    typeof obj.config !== 'object'
  ) {
    throw invalidResponseError(t);
  }
  return obj as LoggingResponse;
}

export function normalizeHistoryResponse(resp: unknown, t: TranslateFn): HistoryListResponse {
  if (!resp || typeof resp !== 'object') {
    throw invalidResponseError(t);
  }
  const obj = resp as Partial<HistoryListResponse> & { items?: unknown };
  if (typeof obj.revision !== 'number' || !Number.isFinite(obj.revision)) {
    throw invalidResponseError(t);
  }
  // 后端 desktop/api/history.go 在异常时可能返回 items: null/undefined，仅非空非数组视为畸形响应
  if (obj.items !== undefined && obj.items !== null && !Array.isArray(obj.items)) {
    throw invalidResponseError(t);
  }
  const minSteps =
    typeof obj.min_steps === 'number' && Number.isFinite(obj.min_steps) && obj.min_steps >= 0
      ? Math.floor(obj.min_steps)
      : 0;
  const maxAllowedSteps =
    typeof obj.max_allowed_steps === 'number' &&
    Number.isFinite(obj.max_allowed_steps) &&
    obj.max_allowed_steps >= minSteps
      ? Math.floor(obj.max_allowed_steps)
      : Math.max(minSteps, 50);
  const maxSteps =
    typeof obj.max_steps === 'number' && Number.isFinite(obj.max_steps) ? obj.max_steps : 10;

  return {
    ...(obj as HistoryListResponse),
    min_steps: minSteps,
    max_allowed_steps: maxAllowedSteps,
    max_steps: maxSteps,
    items: Array.isArray(obj.items) ? obj.items : [],
  };
}

export function normalizeRuntimeResponse(resp: unknown, t: TranslateFn): RuntimeSettingsResponse {
  if (!resp || typeof resp !== 'object') {
    throw invalidResponseError(t);
  }
  const obj = resp as Partial<RuntimeSettingsResponse>;
  if (
    typeof obj.revision !== 'number' ||
    !Number.isFinite(obj.revision) ||
    !obj.runtime ||
    typeof obj.runtime !== 'object'
  ) {
    throw invalidResponseError(t);
  }
  return obj as RuntimeSettingsResponse;
}

export function isImeComposingKeyEvent(ev: {
  nativeEvent?: { isComposing?: boolean };
  keyCode?: number;
}): boolean {
  return Boolean(ev.nativeEvent?.isComposing) || ev.keyCode === 229;
}

export function stopImeComposingKeyEvent(ev: {
  stopPropagation: () => void;
  nativeEvent?: { isComposing?: boolean; stopPropagation?: () => void };
  keyCode?: number;
}): void {
  if (!isImeComposingKeyEvent(ev)) return;
  ev.stopPropagation();
  ev.nativeEvent?.stopPropagation?.();
}
