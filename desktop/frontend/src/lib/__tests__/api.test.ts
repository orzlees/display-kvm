import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  api,
  automationApi,
  diagnosticsApi,
  displaysApi,
  getToken,
  hotkeysApi,
  loggingApi,
  setToken,
  settingsApi,
  TOKEN_HEADER,
  targetsApi,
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
});
