import type { TranslateFn } from '../context/AppContext';
import { type ApiError, getUpdateBusyReason, toApiError } from '../lib/api';
import {
  isUpdateActiveStatus,
  UPDATE_KNOWN_BUSY_REASONS,
  type UpdateViewResponse,
} from '../types/update';

export interface UpdateInlineNotice {
  tone: 'info' | 'success' | 'warning' | 'danger';
  message: string;
  detail?: string;
  code?: string;
  retryable?: boolean;
  /** 仅在更新处于活跃态（checking/downloading/staging/applying）期间展示，脱离活跃态后自动清除 */
  transientForActive?: boolean;
}

export function errNotice(
  tone: 'warning' | 'danger',
  message: string,
  apiErr: ApiError,
  retryable = apiErr.retryable,
  code = apiErr.code,
): UpdateInlineNotice {
  return { tone, message, detail: apiErr.message, code, retryable };
}

export function classifyUpdateError(
  scope: 'config' | 'trigger',
  err: unknown,
  t: TranslateFn,
): UpdateInlineNotice {
  const apiErr = toApiError(err, scope === 'config' ? 'internal' : 'transport');
  if (scope === 'config' && apiErr.status === 409) {
    return errNotice(
      'warning',
      t('settings.update.error.config_conflict', 'Save conflict.'),
      apiErr,
      true,
    );
  }
  if (scope === 'config' && apiErr.status === 503) {
    return errNotice(
      'danger',
      t('settings.update.error.config_unknown', 'Write outcome unknown.'),
      apiErr,
      true,
    );
  }
  if (scope === 'trigger' && apiErr.status === 429) {
    return errNotice(
      'warning',
      t('settings.update.error.rate_limited', 'Rate-limited.'),
      apiErr,
      true,
    );
  }
  if (scope === 'trigger' && apiErr.status === 409) {
    return errNotice(
      'warning',
      t('settings.update.error.lock_busy', 'Update lock busy.'),
      apiErr,
      true,
    );
  }
  return {
    tone: 'danger',
    message: apiErr.message,
    code: apiErr.code,
    retryable: apiErr.retryable,
  };
}

export function classifyRestartError(
  err: unknown,
  t: TranslateFn,
): { notice: UpdateInlineNotice; shouldRefresh: boolean } {
  const apiErr = toApiError(err, 'internal');
  const busyReason = getUpdateBusyReason(err);
  if (apiErr.status === 409 && busyReason) {
    const reasonLabel = UPDATE_KNOWN_BUSY_REASONS.has(busyReason)
      ? t(`settings.update.busy_reason.${busyReason}`, busyReason)
      : t('common.unknown', 'Unknown');
    const message = t(
      'settings.update.error.restart_busy_with_reason',
      { reason: reasonLabel },
      t('settings.update.error.restart_busy', 'System busy.'),
    );
    const detail = apiErr.message && apiErr.message !== busyReason ? apiErr.message : undefined;
    return {
      shouldRefresh: false,
      notice: {
        tone: 'warning',
        message,
        detail,
        code: busyReason,
        retryable: true,
      },
    };
  }
  if (apiErr.status === 409) {
    return {
      shouldRefresh: true,
      notice: errNotice(
        'danger',
        t('settings.update.error.staged_invalid', 'Staged update invalid.'),
        apiErr,
        false,
      ),
    };
  }
  return {
    shouldRefresh: false,
    notice: {
      tone: 'danger',
      message: apiErr.message,
      code: apiErr.code,
      retryable: apiErr.retryable,
    },
  };
}

export function buildCheckNotice(
  next: UpdateViewResponse,
  t: TranslateFn,
): UpdateInlineNotice | null {
  if (next.state.status === 'up_to_date') {
    return { tone: 'success', message: t('settings.update.notice.up_to_date', 'Up to date.') };
  }
  if (next.state.status === 'available' || next.state.status === 'available_manual_only') {
    return {
      tone: 'info',
      message: t('settings.update.notice.update_found', {
        version: next.state.target_version || '',
      }),
    };
  }
  if (isUpdateActiveStatus(next.state.status)) {
    const isStaging = next.state.status === 'downloading' || next.state.status === 'staging';
    return {
      tone: 'info',
      message: isStaging
        ? t('settings.update.notice.stage_started', 'Staging.')
        : t(`settings.update.status.${next.state.status}`, next.state.status),
      transientForActive: true,
    };
  }
  return null;
}
