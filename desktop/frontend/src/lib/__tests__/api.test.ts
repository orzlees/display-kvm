import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  api,
  automationApi,
  bootstrapRequest,
  diagnosticsApi,
  displaysApi,
  getToken,
  hotkeysApi,
  isRetryableBusyError,
  loggingApi,
  setToken,
  settingsApi,
  TOKEN_HEADER,
  targetsApi,
  toApiError,
  workbenchApi,
} from '../api';

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      'content-type': 'application/json',
      ...headers,
    },
  });
}

describe('API 客户端模块化拆分与核心传输契约', () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    setToken('');
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    setToken('');
    vi.unstubAllGlobals();
  });

  it('并发 bootstrap 去重为单次请求并缓存 session token 供变更接口使用', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ token: 'tok-concurrent', platform: 'darwin' }))
      .mockResolvedValueOnce(jsonResponse({ view: { connected: true } }));

    const [a, b] = await Promise.all([api.bootstrap(), api.bootstrap()]);
    expect(a.token).toBe('tok-concurrent');
    expect(b.token).toBe('tok-concurrent');
    expect(getToken()).toBe('tok-concurrent');
    expect(fetchMock).toHaveBeenCalledTimes(1);

    await api.refresh();
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const [url, init] = fetchMock.mock.calls[1];
    expect(url).toBe('/api/v1/refresh');
    expect(init?.method).toBe('POST');
    const refreshHeaders = (init?.headers ?? {}) as Record<string, string>;
    expect(refreshHeaders[TOKEN_HEADER]).toBe('tok-concurrent');
  });

  it('缺少 token 时变更请求自动触发 bootstrap 获取令牌后再发出请求', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ token: 'tok-auto' }))
      .mockResolvedValueOnce(jsonResponse({ valid: true }));

    const res = await api.validateRules({ generation: 'g1', rules: [] });
    expect(res.valid).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/bootstrap');
    expect(fetchMock.mock.calls[1][0]).toBe('/api/v1/rules/validate');
    const ruleHeaders = (fetchMock.mock.calls[1][1]?.headers ?? {}) as Record<string, string>;
    expect(ruleHeaders[TOKEN_HEADER]).toBe('tok-auto');
  });

  it('updateSettings 在 HTTP 409 且非错误载荷时透传冲突响应，普通失败抛结构化 ApiError', async () => {
    setToken('tok-settings');
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        {
          revision: 3,
          theme: 'dark',
          result: {
            configuration: { attempted: true, succeeded: true, unknown: false },
            service: { attempted: true, succeeded: false, unknown: false, message: 'denied' },
            desktop: { attempted: false, succeeded: false, unknown: false },
          },
        },
        409,
      ),
    );

    const partial = await api.updateSettings({ theme: 'dark', service_enabled: true });
    expect(partial.revision).toBe(3);
    expect(partial.result?.service.succeeded).toBe(false);

    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        {
          error: 'invalid level',
          code: 'invalid_request',
          field: 'level',
          retryable: false,
        },
        400,
      ),
    );

    await expect(api.updateLogging({ level: 'bogus' })).rejects.toMatchObject({
      name: 'ApiError',
      status: 400,
      code: 'invalid_request',
      field: 'level',
      retryable: false,
      message: 'invalid level',
    });
    await expect(
      Promise.reject(new ApiError(500, { code: 'internal', error: 'boom' })),
    ).rejects.toBeInstanceOf(ApiError);
  });

  it('loggingApi 覆盖全部 6 个后端日志端点且与 barrel api 保持一致', async () => {
    setToken('tok-logging');
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ revision: 1, effective_dir: '/tmp/logs' }))
      .mockResolvedValueOnce(jsonResponse({ revision: 2, config: { level: 'debug' } }))
      .mockResolvedValueOnce(jsonResponse({ revision: 3, config: { level: 'info' } }))
      .mockResolvedValueOnce(jsonResponse({ path: '/var/log/dk', canceled: false }))
      .mockResolvedValueOnce(jsonResponse({ opened: true, dir: '/var/log/dk' }))
      .mockResolvedValueOnce(
        jsonResponse({ dir: '/var/log/dk', removed_files: 2, freed_bytes: 2048, source: 'daemon' }),
      );

    await api.getLogging();
    await api.updateLogging({ level: 'debug', max_size_mb: 20 });
    await api.resetLogging();
    await api.pickLoggingDir({ dir: '/tmp/logs' });
    await api.openLoggingDir({ dir: '/var/log/dk' });
    const cleaned = await api.cleanLogging({ retention_days: 7 });

    expect(cleaned.removed_files).toBe(2);
    expect(fetchMock.mock.calls.map(([url, init]) => `${init?.method || 'GET'} ${url}`)).toEqual([
      'GET /api/v1/logging',
      'PUT /api/v1/logging',
      'POST /api/v1/logging/reset',
      'POST /api/v1/logging/pick-dir',
      'POST /api/v1/logging/open-dir',
      'POST /api/v1/logging/clean',
    ]);
    expect(api.getLogging).toBe(loggingApi.getLogging);
    expect(api.cleanLogging).toBe(loggingApi.cleanLogging);
  });

  it('各业务域 API 模块完整聚合到 barrel api 且正确编码路径段', async () => {
    setToken('tok-encode');
    fetchMock.mockResolvedValueOnce(jsonResponse({ connected: true }));

    await displaysApi.deleteDisplayScheme('disp/1#a', 'sch/2');
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/displays/disp%2F1%23a/schemes/sch%2F2');

    // 验证所有域模块均已重导出到聚合 api
    for (const domainApi of [
      workbenchApi,
      displaysApi,
      targetsApi,
      automationApi,
      hotkeysApi,
      diagnosticsApi,
      settingsApi,
      loggingApi,
    ]) {
      for (const key of Object.keys(domainApi)) {
        expect(typeof api[key as keyof typeof api]).toBe('function');
      }
    }
  });

  it('bootstrapRequest 隔离单方取消，force: true 底层同样不绑 signal 且失败时清理共享缓存', async () => {
    let resolveFirst: ((res: Response) => void) | undefined;
    let resolveSecond: ((res: Response) => void) | undefined;
    let rejectThird: ((err: unknown) => void) | undefined;

    fetchMock
      .mockImplementationOnce(
        () =>
          new Promise<Response>((resolve) => {
            resolveFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<Response>((resolve) => {
            resolveSecond = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<Response>((_resolve, reject) => {
            rejectThird = reject;
          }),
      )
      .mockResolvedValueOnce(jsonResponse({ token: 'tok-recovered', platform: 'darwin' }));

    // 1. 并发无 force 调用共享同一底层请求，取消 A 不影响 B 且底层 fetch 不绑定 signal
    const ctrlA = new AbortController();
    const ctrlB = new AbortController();
    const reqA = api.bootstrap(ctrlA.signal);
    const reqB = bootstrapRequest(ctrlB.signal);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][1]?.signal).toBeUndefined();

    ctrlA.abort();
    await expect(reqA).rejects.toMatchObject({
      name: 'ApiError',
      status: 0,
      code: 'canceled',
      retryable: false,
    });

    // 2. force: true 绕过旧请求并传入 signal；底层 fetch 仍无 signal 绑定，且取消该方不影响共享新请求
    const ctrlForce = new AbortController();
    const reqForce = api.bootstrap({ signal: ctrlForce.signal, force: true });
    const reqForcePeer = api.bootstrap();
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[1][1]?.signal).toBeUndefined();

    ctrlForce.abort();
    await expect(reqForce).rejects.toMatchObject({
      name: 'ApiError',
      code: 'canceled',
      retryable: false,
    });

    // 新请求先返回，随后旧请求晚到不得覆盖较新的 sessionToken
    resolveSecond?.(jsonResponse({ token: 'tok-new', platform: 'darwin' }));
    const resForcePeer = await reqForcePeer;
    expect(resForcePeer.token).toBe('tok-new');
    expect(getToken()).toBe('tok-new');

    resolveFirst?.(jsonResponse({ token: 'tok-stale', platform: 'darwin' }));
    const resB = await reqB;
    expect(resB.token).toBe('tok-stale');
    expect(getToken()).toBe('tok-new');

    // 3. force: true 底层 reject 时必须清理共享缓存，后续请求可重新发起并恢复
    const reqFail = bootstrapRequest({ force: true });
    expect(fetchMock).toHaveBeenCalledTimes(3);
    rejectThird?.(new TypeError('network down'));
    await expect(reqFail).rejects.toMatchObject({
      name: 'ApiError',
      code: 'transport',
      retryable: true,
    });

    const recovered = await bootstrapRequest();
    expect(recovered.token).toBe('tok-recovered');
    expect(fetchMock).toHaveBeenCalledTimes(4);

    // 4. 传入已中止的 signal（即使 force: true）直接拒绝且不发请求
    const aborted = new AbortController();
    aborted.abort();
    await expect(bootstrapRequest({ signal: aborted.signal, force: true })).rejects.toMatchObject({
      code: 'canceled',
      retryable: false,
    });
    expect(fetchMock).toHaveBeenCalledTimes(4);
  });

  it('区分 AbortError 与网络错误，并拒绝 200 畸形 JSON 而不是吞错返回 null', async () => {
    const abortErr = Object.assign(new Error('The operation was aborted'), { name: 'AbortError' });
    fetchMock.mockRejectedValueOnce(abortErr);
    await expect(api.getWorkbench()).rejects.toMatchObject({
      name: 'ApiError',
      status: 0,
      code: 'canceled',
      retryable: false,
    });

    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    await expect(api.getWorkbench()).rejects.toMatchObject({
      name: 'ApiError',
      status: 0,
      code: 'transport',
      retryable: true,
    });

    fetchMock.mockResolvedValueOnce(
      new Response('{not-valid-json', {
        status: 200,
        headers: { 'content-type': 'application/json; charset=utf-8' },
      }),
    );
    await expect(api.getWorkbench()).rejects.toMatchObject({
      name: 'ApiError',
      status: 200,
      code: 'transport',
      retryable: false,
    });
  });

  it('3 路并发 403 authentication_failed 收敛为单次重签，且禁止二次重试、bootstrap 自递归与 permission_denied 重试', async () => {
    setToken('tok-expired');
    let bootCalls = 0;
    fetchMock.mockImplementation(async (input, init) => {
      const url = String(input);
      const headers = (init?.headers ?? {}) as Record<string, string>;
      if (url === '/api/v1/bootstrap') {
        bootCalls++;
        // 让 3 路并发请求在同一窗口内加入同一 reauthPromise
        await new Promise((resolve) => setTimeout(resolve, 10));
        return jsonResponse({ token: 'tok-fresh', platform: 'darwin' });
      }
      if (headers[TOKEN_HEADER] === 'tok-expired') {
        return jsonResponse({ error: 'token expired', code: 'authentication_failed' }, 403);
      }
      return jsonResponse({ view: { connected: true } });
    });

    const results = await Promise.all([api.refresh(), api.refresh(), api.refresh()]);
    expect(results).toHaveLength(3);
    expect(bootCalls).toBe(1);
    expect(getToken()).toBe('tok-fresh');

    // 二次仍返回 403 authentication_failed：最多重签 1 次后直接抛出，禁止无限递归
    fetchMock.mockReset();
    let persistBootCalls = 0;
    fetchMock.mockImplementation(async (input) => {
      if (String(input) === '/api/v1/bootstrap') {
        persistBootCalls++;
        return jsonResponse({ token: 'tok-still-bad', platform: 'darwin' });
      }
      return jsonResponse({ error: 'still invalid', code: 'authentication_failed' }, 403);
    });
    await expect(api.refresh()).rejects.toMatchObject({
      status: 403,
      code: 'authentication_failed',
    });
    expect(persistBootCalls).toBe(1);

    // /api/v1/bootstrap 自身返回 403 authentication_failed 绝不自递归
    fetchMock.mockReset();
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'bad boot', code: 'authentication_failed' }, 403),
    );
    await expect(bootstrapRequest({ force: true })).rejects.toMatchObject({
      status: 403,
      code: 'authentication_failed',
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // 403 permission_denied 零重试、零 bootstrap
    fetchMock.mockReset();
    setToken('tok-ok');
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: 'forbidden', code: 'permission_denied' }, 403),
    );
    await expect(api.refresh()).rejects.toMatchObject({
      status: 403,
      code: 'permission_denied',
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // 收到 403 authentication_failed 时若并发请求已刷新 sessionToken，跳过二次 bootstrap 直接携新令牌单次重发
    fetchMock.mockReset();
    setToken('tok-stale-sent');
    let bootSkipCalls = 0;
    fetchMock.mockImplementation(async (input, init) => {
      const url = String(input);
      const headers = (init?.headers ?? {}) as Record<string, string>;
      if (url === '/api/v1/bootstrap') {
        bootSkipCalls++;
        return jsonResponse({ token: 'tok-unexpected' });
      }
      if (headers[TOKEN_HEADER] === 'tok-stale-sent') {
        // 模拟另一并发请求已率先刷新全局 sessionToken
        setToken('tok-already-refreshed');
        return jsonResponse({ error: 'token expired', code: 'authentication_failed' }, 403);
      }
      expect(headers[TOKEN_HEADER]).toBe('tok-already-refreshed');
      return jsonResponse({ view: { connected: true } });
    });
    const refreshedRes = await api.refresh();
    expect(refreshedRes.view.connected).toBe(true);
    expect(bootSkipCalls).toBe(0);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('displaysApi.bindDisplaysBatch 发送正确路径与载荷并返回 DisplaysStateResponse', async () => {
    setToken('tok-bind');
    fetchMock.mockResolvedValueOnce(jsonResponse({ connected: true, generation: 'g2' }));

    const res = await displaysApi.bindDisplaysBatch({
      generation: 'g1',
      confirmed: true,
      bindings: [
        { display_id: 'left', backend_id: 'dev-2' },
        { display_id: 'right', backend_id: 'dev-1', name: 'Right' },
      ],
    });
    expect(res.generation).toBe('g2');
    expect(api.bindDisplaysBatch).toBe(displaysApi.bindDisplaysBatch);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('/api/v1/displays/bind-batch');
    expect(init?.method).toBe('POST');
    expect(JSON.parse(String(init?.body))).toEqual({
      generation: 'g1',
      confirmed: true,
      bindings: [
        { display_id: 'left', backend_id: 'dev-2' },
        { display_id: 'right', backend_id: 'dev-1', name: 'Right' },
      ],
    });
  });

  it('isRetryableBusyError、toApiError 与 exportDiagnostics 错误归一化行为正确', async () => {
    expect(isRetryableBusyError(new ApiError(409, { code: 'busy', retryable: true }))).toBe(true);
    expect(isRetryableBusyError(new ApiError(504, { code: 'timeout', retryable: true }))).toBe(
      true,
    );
    expect(isRetryableBusyError(new ApiError(409, { code: 'conflict', retryable: false }))).toBe(
      false,
    );
    expect(isRetryableBusyError(new ApiError(500, { code: 'internal', retryable: true }))).toBe(
      false,
    );
    expect(isRetryableBusyError(new Error('plain'))).toBe(false);

    const existing = new ApiError(400, { code: 'invalid_request', error: 'bad' });
    expect(toApiError(existing)).toBe(existing);
    expect(toApiError(Object.assign(new Error('canceled'), { name: 'AbortError' }))).toMatchObject({
      code: 'canceled',
      retryable: false,
    });
    expect(toApiError(new Error('oops'), 'transport')).toMatchObject({
      code: 'transport',
      message: 'oops',
    });

    fetchMock.mockRejectedValueOnce(Object.assign(new Error('aborted'), { name: 'AbortError' }));
    await expect(diagnosticsApi.exportDiagnostics()).rejects.toMatchObject({
      name: 'ApiError',
      code: 'canceled',
      retryable: false,
    });

    fetchMock.mockRejectedValueOnce(new TypeError('offline'));
    await expect(diagnosticsApi.exportDiagnostics()).rejects.toMatchObject({
      name: 'ApiError',
      code: 'transport',
      retryable: true,
    });

    fetchMock.mockResolvedValueOnce(
      new Response('gateway error', { status: 502, headers: { 'content-type': 'text/plain' } }),
    );
    await expect(diagnosticsApi.exportDiagnostics()).rejects.toMatchObject({
      name: 'ApiError',
      status: 502,
      message: 'gateway error',
    });
  });
});
