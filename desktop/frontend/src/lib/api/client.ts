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
let reauthPromise: Promise<BootstrapResponse> | null = null;
let bootstrapSeq = 0;
let appliedBootstrapSeq = 0;

export type BootstrapRequestOptions =
  | AbortSignal
  | {
      signal?: AbortSignal;
      force?: boolean;
    };

function isAbortError(err: unknown): boolean {
  return (
    typeof err === 'object' &&
    err !== null &&
    'name' in err &&
    (err as { name?: unknown }).name === 'AbortError'
  );
}

function makeCanceledError(signal?: AbortSignal): ApiError {
  const reason = signal?.reason;
  const message =
    reason instanceof Error
      ? reason.message
      : typeof reason === 'string' && reason
        ? reason
        : 'Request canceled';
  return new ApiError(
    0,
    {
      code: 'canceled',
      retryable: false,
      error: message,
    },
    'Request canceled',
  );
}

function raceAbort<T>(promise: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) {
    return promise;
  }
  if (signal.aborted) {
    // 吞掉已脱离调用方的共享 promise 潜在 rejection，避免产生未处理的拒绝告警。
    promise.catch(() => {});
    return Promise.reject(makeCanceledError(signal));
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      reject(makeCanceledError(signal));
    };
    signal.addEventListener('abort', onAbort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener('abort', onAbort);
        resolve(value);
      },
      (err) => {
        signal.removeEventListener('abort', onAbort);
        reject(err);
      },
    );
  });
}

function parseBootstrapOptions(opts?: BootstrapRequestOptions): {
  signal?: AbortSignal;
  force: boolean;
} {
  if (!opts) {
    return { force: false };
  }
  if (typeof AbortSignal !== 'undefined' && opts instanceof AbortSignal) {
    return { signal: opts, force: false };
  }
  if ('aborted' in opts && typeof opts.aborted === 'boolean') {
    return { signal: opts as AbortSignal, force: false };
  }
  const normalized = opts as { signal?: AbortSignal; force?: boolean };
  return {
    signal: normalized.signal,
    force: Boolean(normalized.force),
  };
}

export function isRetryableBusyError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 409 || err.status === 504) && err.retryable;
}

export function isConflictError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409;
}

export async function fetchWithApiError(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init);
  } catch (err) {
    if (isAbortError(err)) {
      throw new ApiError(
        0,
        {
          code: 'canceled',
          retryable: false,
          error: err instanceof Error ? err.message : 'Request canceled',
        },
        'Request canceled',
      );
    }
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
}

export async function readApiErrorPayload(response: Response): Promise<Partial<ApiErrorPayload>> {
  const contentType = response.headers.get('content-type') || '';
  if (contentType.includes('application/json')) {
    try {
      const parsed = (await response.json()) as unknown;
      return parsed && typeof parsed === 'object' ? (parsed as Partial<ApiErrorPayload>) : {};
    } catch {
      return {};
    }
  }
  const text = await response.text().catch(() => '');
  return text ? { error: text } : {};
}

export function toApiError(err: unknown, fallbackCode: ErrorCode = 'internal'): ApiError {
  if (err instanceof ApiError) {
    return err;
  }
  if (isAbortError(err)) {
    return new ApiError(
      0,
      {
        code: 'canceled',
        retryable: false,
        error: err instanceof Error ? err.message : 'Request canceled',
      },
      'Request canceled',
    );
  }
  return new ApiError(0, {
    code: fallbackCode,
    retryable: false,
    error: err instanceof Error ? err.message : String(err),
  });
}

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

export async function bootstrapRequest(opts?: BootstrapRequestOptions): Promise<BootstrapResponse> {
  const { signal, force } = parseBootstrapOptions(opts);
  if (signal?.aborted) {
    throw makeCanceledError(signal);
  }

  if (!pendingBootstrap || force) {
    // 共享底层 bootstrap 请求绝不绑定单方 signal（含 force: true 场景），
    // 各调用方统一经 raceAbort 隔离取消，并按 promise 引用精确清理缓存防旧请求误清新引用。
    const seq = ++bootstrapSeq;
    const current = requestJSONInternal<BootstrapResponse>(
      '/api/v1/bootstrap',
      {
        method: 'GET',
        skipTokenEnsure: true,
      },
      true,
    ).then((data) => {
      if (data.token && seq >= appliedBootstrapSeq) {
        appliedBootstrapSeq = seq;
        sessionToken = data.token;
      }
      return data;
    });
    pendingBootstrap = current;
    const clear = () => {
      if (pendingBootstrap === current) {
        pendingBootstrap = null;
      }
    };
    // 用双分支 then 而非无 catch 的 finally，防止共享请求失败时衍生出未处理的 rejected promise。
    current.then(clear, clear);
  }

  return raceAbort(pendingBootstrap, signal);
}

function runSingleFlightReauth(): Promise<BootstrapResponse> {
  if (!reauthPromise) {
    sessionToken = '';
    const current = bootstrapRequest({ force: true });
    reauthPromise = current;
    const clear = () => {
      if (reauthPromise === current) {
        reauthPromise = null;
      }
    };
    current.then(clear, clear);
  }
  return reauthPromise;
}

async function ensureToken(signal?: AbortSignal): Promise<string> {
  if (sessionToken) {
    return sessionToken;
  }
  const boot = await bootstrapRequest({ signal });
  return boot.token;
}

export async function requestJSON<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  return requestJSONInternal<T>(path, opts, false);
}

async function requestJSONInternal<T>(
  path: string,
  opts: RequestOptions,
  retried: boolean,
): Promise<T> {
  const method = (opts.method || 'GET').toUpperCase();
  const headers: Record<string, string> = {
    Accept: 'application/json',
  };

  let sentToken: string | undefined;
  if (isMutating(method)) {
    const token = opts.skipTokenEnsure ? sessionToken : await ensureToken(opts.signal);
    sentToken = token;
    if (token) {
      headers[TOKEN_HEADER] = token;
    }
    headers['Content-Type'] = 'application/json';
  }

  const response = await fetchWithApiError(path, {
    method,
    headers,
    cache: 'no-store',
    signal: opts.signal,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });

  const contentType = response.headers.get('content-type') || '';
  const isJSON = contentType.includes('application/json');
  let parsed: unknown = null;
  let jsonParseError: unknown = null;

  if (isJSON) {
    try {
      parsed = await response.json();
    } catch (err) {
      jsonParseError = err;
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
    const pathname = path.split('?')[0];
    // 仅对 token 失效（authentication_failed）做单一在途重签并单次重发，
    // 严格排除 permission_denied、bootstrap 自身及已重试请求，避免权限绕过或递归雪崩。
    if (
      !retried &&
      pathname !== '/api/v1/bootstrap' &&
      response.status === 403 &&
      payload.code === 'authentication_failed'
    ) {
      // 若并发请求已刷新 sessionToken，跳过二次重签直接携新令牌单次重发
      if (sentToken !== undefined && sessionToken && sessionToken !== sentToken) {
        if (opts.signal?.aborted) {
          throw makeCanceledError(opts.signal);
        }
        return requestJSONInternal<T>(path, opts, true);
      }
      await raceAbort(runSingleFlightReauth(), opts.signal);
      if (opts.signal?.aborted) {
        throw makeCanceledError(opts.signal);
      }
      return requestJSONInternal<T>(path, opts, true);
    }

    throw new ApiError(response.status, payload, response.statusText);
  }

  if (jsonParseError !== null) {
    throw new ApiError(
      response.status,
      {
        code: 'transport',
        retryable: false,
        error:
          jsonParseError instanceof Error
            ? `Invalid JSON response: ${jsonParseError.message}`
            : 'Invalid JSON response',
      },
      'Invalid JSON response',
    );
  }

  return parsed as T;
}
