import type {
  ApiErrorPayload,
  BootstrapResponse,
  ErrorCode,
  PresentationDiagnostic,
} from '../../types/api';

export const TOKEN_HEADER = 'X-DisplayKVM-Token';

export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode;
  readonly field?: string;
  readonly retryable: boolean;
  readonly diagnostic?: PresentationDiagnostic;

  constructor(status: number, payload: Partial<ApiErrorPayload>, fallbackMessage?: string) {
    const message = payload.error || fallbackMessage || `Request failed (${status})`;
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = payload.code || 'internal';
    this.field = payload.field;
    this.retryable = Boolean(payload.retryable);
    this.diagnostic = payload.diagnostic;
  }
}

let sessionToken = '';
let pendingBootstrap: Promise<BootstrapResponse> | null = null;

export function getToken(): string {
  return sessionToken;
}

export function setToken(token: string): void {
  sessionToken = token;
}

export function encodeSegment(id: string): string {
  return encodeURIComponent(id);
}

function isMutating(method: string): boolean {
  const m = method.toUpperCase();
  return m === 'POST' || m === 'PUT' || m === 'PATCH' || m === 'DELETE';
}

export interface RequestOptions {
  method?: string;
  body?: unknown;
  signal?: AbortSignal;
  skipTokenEnsure?: boolean;
  acceptConflictPayload?: boolean;
}

export async function bootstrapRequest(signal?: AbortSignal): Promise<BootstrapResponse> {
  if (pendingBootstrap && !signal) {
    return pendingBootstrap;
  }
  const req = requestJSON<BootstrapResponse>('/api/v1/bootstrap', {
    method: 'GET',
    signal,
    skipTokenEnsure: true,
  }).then((data) => {
    if (data.token) {
      sessionToken = data.token;
    }
    return data;
  });

  if (!signal) {
    pendingBootstrap = req.finally(() => {
      pendingBootstrap = null;
    });
    return pendingBootstrap;
  }
  return req;
}

async function ensureToken(): Promise<string> {
  if (sessionToken) {
    return sessionToken;
  }
  const boot = await bootstrapRequest();
  return boot.token;
}

export async function requestJSON<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = (opts.method || 'GET').toUpperCase();
  const headers: Record<string, string> = {
    Accept: 'application/json',
  };

  if (isMutating(method)) {
    const token = opts.skipTokenEnsure ? sessionToken : await ensureToken();
    if (token) {
      headers[TOKEN_HEADER] = token;
    }
    headers['Content-Type'] = 'application/json';
  }

  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers,
      cache: 'no-store',
      signal: opts.signal,
      body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
    });
  } catch (err) {
    throw new ApiError(
      0,
      {
        code: 'transport',
        retryable: true,
        error: err instanceof Error ? err.message : 'Network request failed',
      },
      'Network request failed',
    );
  }

  const contentType = response.headers.get('content-type') || '';
  const isJSON = contentType.includes('application/json');
  let parsed: unknown = null;

  if (isJSON) {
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
    // settings.go 在部分自启保存失败时返回 HTTP 409 + 完整 SettingsResponse（含 result/file_result），
    // 非统一 ErrorResponse，调用方显式允许时透传该结构以保留分项证据。
    if (
      opts.acceptConflictPayload &&
      response.status === 409 &&
      parsed &&
      typeof parsed === 'object' &&
      !('error' in parsed)
    ) {
      return parsed as T;
    }

    const payload: Partial<ApiErrorPayload> =
      parsed && typeof parsed === 'object' ? (parsed as Partial<ApiErrorPayload>) : {};
    throw new ApiError(response.status, payload, response.statusText);
  }

  return parsed as T;
}
