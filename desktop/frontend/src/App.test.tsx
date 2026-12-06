import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from './App';
import { ApiError, api, setToken, TOKEN_HEADER } from './lib/api';
import type { BootstrapResponse } from './types/api';

function makeBootstrap(overrides?: Partial<BootstrapResponse>): BootstrapResponse {
  return {
    token: 'test-session-token-123',
    platform: 'darwin',
    theme: 'light',
    language: {
      preference: 'zh-CN',
      locale: 'zh-CN',
      revision: 1,
      supported: ['system', 'zh-CN', 'en'],
    },
    i18n: {
      preference: 'zh-CN',
      locale: 'zh-CN',
      revision: 1,
      messages: {
        'nav.workbench': '工作台',
        'nav.displays': '显示器',
        'nav.targets': '屏组与目标',
        'nav.automation': '自动化',
        'nav.hotkeys': '快捷键',
        'nav.diagnostics': '诊断中心',
        'nav.settings': '设置',
        'nav.daemon_connected': '后台在线',
        'theme.label': '外观主题',
        'theme.system': '跟随系统',
        'theme.light': '浅色',
        'theme.dark': '深色',
        'workbench.title': '工作台',
        'displays.title': '显示器与校准',
        'settings.ui.title': '设置',
      },
    },
    daemon: {
      connected: true,
      connecting: false,
      busy: false,
      message: '已连接后台',
    },
    workbench: {
      view: {
        generation: 1,
        revision: 1,
        connected: true,
        connecting: false,
        busy: false,
        connectionMessage: '已连接后台',
        message: '',
        selection: { kind: 'display', displayID: '', groupID: '', targetID: '', generation: 1 },
        canSwitch: false,
        blockedReason: '',
        displays: [],
        groups: [],
        targets: [],
        results: [],
        requestID: '',
        attemptTarget: '',
        summary: '',
        appearance: 'light',
        trayMessage: '',
        unconfiguredCount: 0,
      },
      groups: [],
      displays: [],
      unconfigured_count: 0,
      start_commands: [],
    },
    hotkeys: [],
    ...overrides,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('AppShell, navigation, theme, i18n, and API client', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('');
    window.localStorage.clear();
    window.history.replaceState({}, '', '/');
    document.documentElement.dataset.theme = 'light';
    delete document.documentElement.dataset.platform;
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      writable: true,
      value: 1080,
    });
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('renders i18n navigation items, switches pages, and persists theme toggle with token header', async () => {
    const boot = makeBootstrap();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(boot);
      }
      if (url === '/api/v1/settings' && init?.method === 'PUT') {
        const headers = new Headers(init.headers);
        expect(headers.get(TOKEN_HEADER)).toBe('test-session-token-123');
        expect(headers.get('Content-Type')).toBe('application/json');
        return jsonResponse({ revision: 2, theme: 'dark', language: 'zh-CN' });
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(<App />);

    // 验证 i18n 词典从 bootstrap 渲染全部 7 个侧边栏导航项
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '工作台' })).toBeTruthy();
    });
    expect(screen.getByRole('button', { name: '显示器' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '屏组与目标' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '自动化' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '快捷键' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '诊断中心' })).toBeTruthy();
    expect(screen.getByRole('button', { name: '设置' })).toBeTruthy();
    expect(screen.getByText('后台在线')).toBeTruthy();

    // 切换导航至显示器与设置页
    fireEvent.click(screen.getByRole('button', { name: '显示器' }));
    expect(screen.getByRole('heading', { level: 1, name: '显示器与校准' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: '设置' }));
    expect(screen.getByRole('heading', { level: 1, name: '设置' })).toBeTruthy();

    // 切换外观主题至深色并验证 data-theme 同步与 PUT /api/v1/settings 调用
    fireEvent.click(screen.getByRole('radio', { name: '深色' }));
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('dark');
    });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/settings',
      expect.objectContaining({ method: 'PUT' }),
    );

    // 验证 desktop:language 实时事件切换 i18n 文案
    act(() => {
      window.dispatchEvent(
        new CustomEvent('desktop:language', {
          detail: {
            preference: 'en',
            locale: 'en',
            revision: 2,
            messages: {
              ...boot.i18n.messages,
              'nav.workbench': 'Workbench',
              'settings.ui.title': 'Settings',
            },
          },
        }),
      );
    });
    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1, name: 'Settings' })).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Workbench' })).toBeTruthy();
    });
  });

  it('renders dedicated 52px macOS traffic-light safe zone separate from sidebar brand and keeps compact 38px titlebar on Windows', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ platform: 'darwin' }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId('mac-titlebar-safe-zone')).toBeTruthy();
    });

    const safeZone = screen.getByTestId('mac-titlebar-safe-zone');
    const brand = screen.getByTestId('sidebar-brand');
    const header = container.querySelector('header');

    expect(safeZone.textContent).toBe('');
    expect(safeZone.children.length).toBe(0);
    expect(safeZone.className).toContain('wails-drag');
    expect(safeZone.className).toContain('h-[var(--titlebar-height-mac)]');
    expect(safeZone.nextElementSibling).toBe(brand);
    expect(brand.textContent).toContain('DisplayKVM');
    expect(brand.className).not.toContain('pl-[78px]');
    expect(header?.className).toContain('h-[var(--titlebar-height-mac)]');

    cleanup();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ platform: 'windows' }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    const winRender = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId('sidebar-brand')).toBeTruthy();
    });
    expect(screen.queryByTestId('mac-titlebar-safe-zone')).toBeNull();
    const winBrand = screen.getByTestId('sidebar-brand');
    const winHeader = winRender.container.querySelector('header');
    expect(winBrand.className).toContain('h-[var(--titlebar-height)]');
    expect(winBrand.className).toContain('pl-4');
    expect(winHeader?.className).toContain('h-[var(--titlebar-height)]');
  });

  it('stops daemon from sidebar online capsule via POST /api/v1/daemon/stop and surfaces backend errors cleanly', async () => {
    let daemonOnline = true;
    let stopCalls = 0;
    let startCalls = 0;
    let failNextStop = false;

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        const boot = makeBootstrap({
          daemon: {
            connected: daemonOnline,
            connecting: false,
            busy: false,
            message: daemonOnline ? '已连接后台' : '后台离线',
          },
        });
        boot.workbench.view.connected = daemonOnline;
        boot.workbench.view.connectionMessage = daemonOnline ? '已连接后台' : '后台离线';
        boot.i18n.messages = {
          ...boot.i18n.messages,
          'nav.daemon_disconnected': '后台离线',
          'workbench.stop_daemon': '停止后台服务',
          'workbench.daemon_stopped': '后台服务已停止',
          'workbench.start_daemon': '一键启动后台服务',
          'workbench.start_daemon_short': '启动',
        };
        return jsonResponse(boot);
      }
      if (url === '/api/v1/daemon/stop' && init?.method === 'POST') {
        stopCalls += 1;
        const headers = new Headers(init.headers);
        expect(headers.get(TOKEN_HEADER)).toBe('test-session-token-123');
        if (failNextStop) {
          return jsonResponse({ error: '无法停止外部托管后台', code: 'permission_denied' }, 403);
        }
        daemonOnline = false;
        return jsonResponse({
          stopped: true,
          message: '后台服务已停止',
          daemon: { connected: false, connecting: false, busy: false, message: '后台离线' },
        });
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        startCalls += 1;
        daemonOnline = true;
        const boot = makeBootstrap();
        return jsonResponse(boot.workbench);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(<App />);

    await waitFor(() => {
      expect(screen.getByTestId('sidebar-stop-daemon')).toBeTruthy();
    });

    // 在线态点击侧边栏停止按钮 -> 直连 POST /api/v1/daemon/stop（无确认弹窗）
    fireEvent.click(screen.getByTestId('sidebar-stop-daemon'));
    await waitFor(() => {
      expect(stopCalls).toBe(1);
      expect(screen.getByTestId('sidebar-start-daemon')).toBeTruthy();
      expect(screen.getAllByText('后台离线').length).toBeGreaterThan(0);
      expect(screen.getByText('后台服务已停止')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 离线态再启动回来，然后验证停止失败时透出后端错误信息
    fireEvent.click(screen.getByTestId('sidebar-start-daemon'));
    await waitFor(() => {
      expect(startCalls).toBe(1);
      expect(screen.getByTestId('sidebar-stop-daemon')).toBeTruthy();
    });

    failNextStop = true;
    fireEvent.click(screen.getByTestId('sidebar-stop-daemon'));
    await waitFor(() => {
      expect(stopCalls).toBe(2);
      expect(screen.getByText('无法停止外部托管后台')).toBeTruthy();
    });
    // 失败时维持在线状态
    expect(screen.getByTestId('sidebar-stop-daemon')).toBeTruthy();
  });

  it('parses unified Go API error envelopes into typed ApiError', async () => {
    setToken('tok-err');
    globalThis.fetch = vi.fn(async () =>
      jsonResponse(
        {
          error: '输入值超出范围',
          code: 'invalid_request',
          field: 'value',
          retryable: false,
        },
        400,
      ),
    ) as typeof fetch;

    await expect(api.setDisplayVCP('disp-1', { code: 0x10, value: 999 })).rejects.toSatisfy(
      (err: unknown) =>
        err instanceof ApiError &&
        err.status === 400 &&
        err.code === 'invalid_request' &&
        err.field === 'value' &&
        err.message === '输入值超出范围',
    );
  });

  it('sets data-platform="windows" for Mica transparency and isolates macOS/Linux solid surfaces', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ platform: 'windows' }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App />);
    await waitFor(() => {
      expect(document.documentElement.dataset.platform).toBe('windows');
    });
    expect(container.querySelector('[data-platform="windows"]')).toBeTruthy();

    cleanup();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ platform: 'linux' }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    const linuxRender = render(<App />);
    await waitFor(() => {
      expect(document.documentElement.dataset.platform).toBe('linux');
    });
    expect(linuxRender.container.querySelector('[data-platform="linux"]')).toBeTruthy();
  });

  it('supports manual sidebar collapse toggle and auto-collapses for 860px narrow windows with icon tooltips', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap());
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId('sidebar-collapse-toggle')).toBeTruthy();
    });

    const aside = container.querySelector('aside');
    const toggleBtn = screen.getByTestId('sidebar-collapse-toggle');
    expect(aside?.getAttribute('data-collapsed')).toBe('false');

    // 手动收起侧边栏并校验导航图标按钮通过键盘聚焦展示 Tooltip
    fireEvent.click(toggleBtn);
    expect(aside?.getAttribute('data-collapsed')).toBe('true');
    const displaysNavBtn = screen.getByRole('button', { name: '显示器' });
    fireEvent.focus(displaysNavBtn);
    expect(screen.getByRole('tooltip').textContent).toContain('显示器');
    fireEvent.keyDown(document, { key: 'Escape' });

    // 手动展开恢复
    fireEvent.click(toggleBtn);
    expect(aside?.getAttribute('data-collapsed')).toBe('false');

    // 窄窗 860px 自动收起，宽窗 1080px 自动恢复展开
    act(() => {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        writable: true,
        value: 860,
      });
      window.dispatchEvent(new Event('resize'));
    });
    expect(aside?.getAttribute('data-collapsed')).toBe('true');

    act(() => {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        writable: true,
        value: 1080,
      });
      window.dispatchEvent(new Event('resize'));
    });
    expect(aside?.getAttribute('data-collapsed')).toBe('false');
  });

  it('handles global shortcuts (Cmd/Ctrl+1..7, comma, R, S) and blocks them in inputs and hotkey recording', async () => {
    let refreshCount = 0;
    let saveTargetsCount = 0;
    const boot = makeBootstrap();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(boot);
      if (url === '/api/v1/refresh' && method === 'POST') {
        refreshCount += 1;
        return jsonResponse(boot.workbench);
      }
      if (url === '/api/v1/workbench' && method === 'GET') {
        return jsonResponse(boot.workbench);
      }
      if (url === '/api/v1/targets' && method === 'GET') {
        return jsonResponse({
          connected: true,
          ready: true,
          generation: 'g1',
          revision: 1,
          dirty: false,
          can_reload: true,
          displays: [{ id: 'd1', name: 'Main', identity: {} }],
          input_schemes: [{ id: 'dp1', protocol: 'vcp', vcp_code: 0x60, value: 15 }],
          groups: [],
          targets: [{ id: 't1', name: 'Mac', inputs: [] }],
          presence: { d1: { available: true, stale: false, reason: '' } },
          preview: { active: false, unknown: false, pending: false },
        });
      }
      if (url === '/api/v1/targets/save' && method === 'POST') {
        saveTargetsCount += 1;
        return jsonResponse({
          connected: true,
          ready: true,
          generation: 'g2',
          revision: 2,
          dirty: false,
          can_reload: true,
          displays: [{ id: 'd1', name: 'Main', identity: {} }],
          input_schemes: [{ id: 'dp1', protocol: 'vcp', vcp_code: 0x60, value: 15 }],
          groups: [],
          targets: [
            { id: 't1', name: 'Mac', inputs: [] },
            { id: 't2', name: 'PC', inputs: [] },
          ],
          presence: { d1: { available: true, stale: false, reason: '' } },
          preview: { active: false, unknown: false, pending: false },
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(<App />);
    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1, name: '工作台' })).toBeTruthy();
    });

    // Cmd+R 触发当前页刷新
    fireEvent.keyDown(window, { key: 'r', metaKey: true });
    await waitFor(() => {
      expect(refreshCount).toBe(1);
    });

    // Cmd+, 跳转设置页
    fireEvent.keyDown(window, { key: ',', metaKey: true });
    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1, name: '设置' })).toBeTruthy();
    });

    // Ctrl+3 跳转目标页
    fireEvent.keyDown(window, { key: '3', ctrlKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 输入框聚焦时严格屏蔽所有应用内快捷键（不切页、不误触）
    const newTargetInput = screen.getByLabelText('新电脑名称');
    newTargetInput.focus();
    fireEvent.keyDown(newTargetInput, { key: '1', metaKey: true });
    fireEvent.keyDown(newTargetInput, { key: ',', metaKey: true });
    expect(screen.getByTestId('targets-matrix')).toBeTruthy();

    // 添加草稿并失焦后，Cmd+S 触发目标页保存
    fireEvent.change(newTargetInput, { target: { value: 'PC' } });
    fireEvent.click(screen.getByRole('button', { name: '添加电脑目标' }));
    (document.activeElement as HTMLElement | null)?.blur?.();
    fireEvent.keyDown(window, { key: 's', metaKey: true });
    await waitFor(() => {
      expect(saveTargetsCount).toBe(1);
    });

    // 热键录制态标记存在时严格屏蔽切页快捷键
    const recordingMarker = document.createElement('div');
    recordingMarker.dataset.hotkeyRecording = 'true';
    document.body.appendChild(recordingMarker);
    try {
      fireEvent.keyDown(window, { key: '1', metaKey: true });
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    } finally {
      recordingMarker.remove();
    }
  });

  it('shows ErrorState on bootstrap failure and recovers cleanly when clicking Retry', async () => {
    let failFirst = true;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        if (failFirst) {
          failFirst = false;
          return jsonResponse({ error: 'Bootstrap service temporarily unavailable' }, 503);
        }
        return jsonResponse(makeBootstrap());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId('error-state')).toBeTruthy();
    });
    expect(screen.getByText('Bootstrap service temporarily unavailable')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '工作台' })).toBeTruthy();
    });
  });
});
