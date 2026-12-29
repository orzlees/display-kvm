import type { ApiErrorPayload } from '../../types/api';
import type {
  UpdateApplyRestartResponse,
  UpdateBusyErrorPayload,
  UpdateConfigPutRequest,
  UpdateOpenReleaseResponse,
  UpdateTriggerRequest,
  UpdateViewResponse,
} from '../../types/update';
import {
  ApiError,
  bootstrapRequest,
  fetchWithApiError,
  getToken,
  requestJSON,
  TOKEN_HEADER,
} from './client';

export class UpdateApiError extends ApiError {
  readonly busyReason?: string;

  constructor(
    status: number,
    payload: Partial<ApiErrorPayload> & Partial<UpdateBusyErrorPayload>,
    fallbackMessage?: string,
  ) {
    super(status, payload, fallbackMessage);
    this.name = 'UpdateApiError';
    this.busyReason =
      typeof payload.busy_reason === 'string' && payload.busy_reason.trim()
        ? payload.busy_reason.trim()
        : undefined;
  }
}

export function getUpdateBusyReason(err: unknown): string | undefined {
  if (err instanceof UpdateApiError) {
    return err.busyReason;
  }
  return undefined;
}

async function resolveSessionToken(signal?: AbortSignal): Promise<string> {
  const cached = getToken();
  if (cached) {
    return cached;
  }
  const boot = await bootstrapRequest({ signal });
  return boot.token;
}

async function postApplyRestartInternal(
  signal: AbortSignal | undefined,
  retried: boolean,
): Promise<UpdateApplyRestartResponse> {
  const sentToken = await resolveSessionToken(signal);
  const headers: Record<string, string> = {
    Accept: 'application/json',
    'Content-Type': 'application/json',
  };
  if (sentToken) {
    headers[TOKEN_HEADER] = sentToken;
  }

  const response = await fetchWithApiError('/api/v1/update/apply-restart', {
    method: 'POST',
    headers,
    cache: 'no-store',
    signal,
    body: '{}',
  });

  const contentType = response.headers.get('content-type') || '';
  let parsed: unknown = null;
  if (contentType.includes('application/json')) {
    try {
      parsed = await response.json();
    } catch {
      parsed = null;
    }
  } else {
    const text = await response.text().catch(() => '');
    parsed = text ? { error: text } : null;
  }

  if (!response.ok) {
    const payload =
      parsed && typeof parsed === 'object'
        ? (parsed as Partial<ApiErrorPayload> & Partial<UpdateBusyErrorPayload>)
        : {};
    // 令牌过期时与 client.ts 保持一致，仅对 authentication_failed 单次刷新重发。
    if (!retried && response.status === 403 && payload.code === 'authentication_failed') {
      const latest = getToken();
      if (!latest || latest === sentToken) {
        await bootstrapRequest({ force: true, signal });
      }
      return postApplyRestartInternal(signal, true);
    }
    throw new UpdateApiError(response.status, payload, response.statusText);
  }

  if (!parsed || typeof parsed !== 'object') {
    throw new UpdateApiError(
      response.status,
      { code: 'transport', retryable: false, error: 'Invalid JSON response' },
      'Invalid JSON response',
    );
  }
  return parsed as UpdateApplyRestartResponse;
}

export const updateApi = {
  getUpdate(signal?: AbortSignal): Promise<UpdateViewResponse> {
    return requestJSON<UpdateViewResponse>('/api/v1/update', { signal });
  },

  updateUpdateConfig(payload: UpdateConfigPutRequest): Promise<UpdateViewResponse> {
    return requestJSON<UpdateViewResponse>('/api/v1/update/config', {
      method: 'PUT',
      body: payload,
    });
  },

  checkForUpdate(payload: UpdateTriggerRequest = {}): Promise<UpdateViewResponse> {
    return requestJSON<UpdateViewResponse>('/api/v1/update/check', {
      method: 'POST',
      body: payload,
    });
  },

  stageUpdate(payload: UpdateTriggerRequest = {}): Promise<UpdateViewResponse> {
    return requestJSON<UpdateViewResponse>('/api/v1/update/stage', {
      method: 'POST',
      body: payload,
    });
  },

  applyUpdateRestart(signal?: AbortSignal): Promise<UpdateApplyRestartResponse> {
    return postApplyRestartInternal(signal, false);
  },

  openUpdateRelease(url: string): Promise<UpdateOpenReleaseResponse> {
    return requestJSON<UpdateOpenReleaseResponse>('/api/v1/update/open-release', {
      method: 'POST',
      body: { url },
    });
  },
};
