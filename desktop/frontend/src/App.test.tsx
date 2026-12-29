import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { Suspense } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App, lazyWithRetry, PageErrorBoundary } from './App';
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
        'nav.settings_update_available': '有可用更新',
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

function ThrowOnDemand({ shouldThrow }: { shouldThrow: boolean }) {
  if (shouldThrow) {
    throw new Error('Lazy chunk exploded');
  }
  return <div data-testid="recovered-page">Healthy</div>;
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
    const emptyDisplaysState = {
      connected: true,
      busy: false,
      generation: 'g1',
      displays: [],
      candidates: [],
      targets: [],
      input_schemes: [],
      input_presets: [],
      diagnostics: {},
      can_scan: true,
      can_bind: true,
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(boot);
      }
      if (url === '/api/v1/displays') {
        return jsonResponse(emptyDisplaysState);
      }
      if (url === '/api/v1/displays/probe-all' && init?.method === 'POST') {
        return jsonResponse(emptyDisplaysState);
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

    // 切换导航至显示器与设置页（非首页懒加载分包，等待加载完成并确认未落入 ErrorBoundary）
    fireEvent.click(screen.getByRole('button', { name: '显示器' }));
    expect(await screen.findByRole('heading', { level: 1, name: '显示器与校准' })).toBeTruthy();
    await waitFor(() => {
      expect(screen.queryByTestId('page-skeleton')).toBeNull();
      expect(screen.getAllByRole('button', { name: 'Scan Displays' }).length).toBeGreaterThan(0);
    });
    expect(screen.queryByTestId('error-state')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: '设置' }));
    expect(await screen.findByRole('heading', { level: 1, name: '设置' })).toBeTruthy();
    expect(screen.queryByTestId('error-state')).toBeNull();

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

    // 在线态点击侧边栏停止按钮 -> 先弹出 ConfirmModal，取消不调用 stop API
    fireEvent.click(screen.getByTestId('sidebar-stop-daemon'));
    const cancelDialog = await screen.findByRole('dialog');
    expect(stopCalls).toBe(0);
    fireEvent.click(within(cancelDialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(stopCalls).toBe(0);

    // 再次点击并确认停服 -> 调用 POST /api/v1/daemon/stop
    fireEvent.click(screen.getByTestId('sidebar-stop-daemon'));
    const confirmDialog = await screen.findByRole('dialog');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: '停止后台服务' }));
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
    const failDialog = await screen.findByRole('dialog');
    fireEvent.click(within(failDialog).getByRole('button', { name: '停止后台服务' }));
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

    // darwin 下按 Ctrl+3 不应触发切页；按 Cmd+3 跳转目标页
    fireEvent.keyDown(window, { key: '3', ctrlKey: true });
    expect(screen.getByRole('heading', { level: 1, name: '设置' })).toBeTruthy();
    fireEvent.keyDown(window, { key: '3', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 输入框聚焦时严格屏蔽所有应用内快捷键（不切页、不误触）
    const newTargetInput = screen.getByLabelText('New computer name');
    newTargetInput.focus();
    fireEvent.keyDown(newTargetInput, { key: '1', metaKey: true });
    fireEvent.keyDown(newTargetInput, { key: ',', metaKey: true });
    expect(screen.getByTestId('targets-matrix')).toBeTruthy();

    // 添加草稿并失焦后，Cmd+S 触发目标页保存
    fireEvent.change(newTargetInput, { target: { value: 'PC' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add Target' }));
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

    fireEvent.click(
      within(screen.getByTestId('error-state')).getByRole('button', { name: 'Retry' }),
    );
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '工作台' })).toBeTruthy();
    });
  });

  it('infers macOS safe zone on first frame before bootstrap resolves, avoids offline red dot while loading/failed, and overrides with Windows bootstrap', async () => {
    const origPlatformDesc = Object.getOwnPropertyDescriptor(window.navigator, 'platform');
    Object.defineProperty(window.navigator, 'platform', {
      configurable: true,
      value: 'MacIntel',
    });

    let resolveBoot!: (resp: Response) => void;
    const pendingBoot = new Promise<Response>((resolve) => {
      resolveBoot = resolve;
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return pendingBoot;
      }
      return jsonResponse({});
    }) as typeof fetch;

    try {
      const { container } = render(<App />);
      // bootstrap 未返回前即渲染 macOS 52px 安全区，且状态胶囊为 loading（不误报离线）
      expect(screen.getByTestId('mac-titlebar-safe-zone')).toBeTruthy();
      expect(
        container.querySelector('[data-daemon-state]')?.getAttribute('data-daemon-state'),
      ).toBe('loading');

      // 服务端下发 windows 后应无条件覆盖平台与安全区
      await act(async () => {
        resolveBoot(jsonResponse(makeBootstrap({ platform: 'windows' })));
      });
      await waitFor(() => {
        expect(document.documentElement.dataset.platform).toBe('windows');
      });
      expect(screen.queryByTestId('mac-titlebar-safe-zone')).toBeNull();
      expect(container.querySelector('header')?.className).toContain('h-[var(--titlebar-height)]');
    } finally {
      if (origPlatformDesc) {
        Object.defineProperty(window.navigator, 'platform', origPlatformDesc);
      } else {
        delete (window.navigator as unknown as Record<string, unknown>).platform;
      }
    }
  });

  it('sets data-mica only on Windows when resolved theme matches system theme and keeps wails-nodrag on header tooltips', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ platform: 'windows', theme: 'light' }));
      }
      if (url === '/api/v1/settings' && init?.method === 'PUT') {
        return jsonResponse({ revision: 2, theme: 'dark', language: 'zh-CN' });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App />);
    await waitFor(() => {
      expect(document.documentElement.dataset.platform).toBe('windows');
      expect(document.documentElement.dataset.mica).toBe('true');
    });

    // 顶栏工具栏按钮外层 Tooltip 包装必须带 wails-nodrag 防止拖拽区域吞悬停
    const collapseBtn = screen.getByTestId('sidebar-collapse-toggle');
    const helpBtn = screen.getByTestId('shortcut-help-toggle');
    expect(collapseBtn.parentElement?.className).toContain('wails-nodrag');
    expect(helpBtn.parentElement?.className).toContain('wails-nodrag');

    // 切换至显式反色主题（默认系统浅色 -> 应用深色），data-mica 必须置 false
    fireEvent.click(screen.getByRole('button', { name: '设置' }));
    const darkRadio = await screen.findByRole('radio', { name: '深色' });
    fireEvent.click(darkRadio);
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('dark');
      expect(document.documentElement.dataset.mica).toBe('false');
    });

    // 检查引导失败胶囊状态为 error 而非 offline，且无离线红点
    cleanup();
    globalThis.fetch = vi.fn(async () =>
      jsonResponse({ error: 'Boot failed' }, 503),
    ) as typeof fetch;
    const failedRender = render(<App />);
    await waitFor(() => {
      expect(
        failedRender.container
          .querySelector('[data-daemon-state]')
          ?.getAttribute('data-daemon-state'),
      ).toBe('error');
    });
    expect(screen.getByTestId('sidebar-retry-bootstrap')).toBeTruthy();
    expect(container.isConnected).toBe(false);
  });

  it('auto-collapses narrow drawer on navigation, exposes refresh in collapsed online state, and guards shortcut help modal', async () => {
    let refreshCount = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap());
      }
      if (url === '/api/v1/refresh' && init?.method === 'POST') {
        refreshCount += 1;
        return jsonResponse(makeBootstrap().workbench);
      }
      return jsonResponse({});
    }) as typeof fetch;

    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      writable: true,
      value: 860,
    });

    const { container } = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId('sidebar-refresh-daemon')).toBeTruthy();
    });

    const aside = container.querySelector('aside');
    expect(aside?.getAttribute('data-collapsed')).toBe('true');

    // 收起态在线胶囊保留刷新入口
    fireEvent.click(screen.getByTestId('sidebar-refresh-daemon'));
    await waitFor(() => {
      expect(refreshCount).toBe(1);
    });

    // 窄窗展开抽屉后点击导航项自动收起
    fireEvent.click(screen.getByTestId('sidebar-collapse-toggle'));
    expect(aside?.getAttribute('data-collapsed')).toBe('false');
    expect(screen.getByTestId('sidebar-backdrop')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: '设置' }));
    await waitFor(() => {
      expect(aside?.getAttribute('data-collapsed')).toBe('true');
    });

    // 窄窗再次展开抽屉后经快捷键切页（Cmd+1 回工作台）亦自动收起抽屉
    fireEvent.click(screen.getByTestId('sidebar-collapse-toggle'));
    expect(aside?.getAttribute('data-collapsed')).toBe('false');
    expect(screen.getByTestId('sidebar-backdrop')).toBeTruthy();
    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(
        container.querySelector('[data-nav-id="workbench"]')?.getAttribute('aria-current'),
      ).toBe('page');
      expect(aside?.getAttribute('data-collapsed')).toBe('true');
      expect(screen.queryByTestId('sidebar-backdrop')).toBeNull();
    });
    // 切回设置页，保持后续断言起始页不变
    fireEvent.keyDown(window, { key: ',', metaKey: true });
    await waitFor(() => {
      expect(
        container.querySelector('[data-nav-id="settings"]')?.getAttribute('aria-current'),
      ).toBe('page');
    });

    // 点击顶栏快捷键速查入口按钮打开速查弹窗，关闭后再验证 `?` 快捷键入口
    fireEvent.click(screen.getByTestId('shortcut-help-toggle'));
    expect(await screen.findByTestId('shortcut-help-list')).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });

    // 无主修饰键 `?` 打开速查弹窗；已有弹窗时再按 `?` 不叠层
    fireEvent.keyDown(window, { key: '?' });
    expect(await screen.findByTestId('shortcut-help-list')).toBeTruthy();
    fireEvent.keyDown(window, { key: '?' });
    expect(screen.getAllByRole('dialog').length).toBe(1);
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });

    // 输入框内键入 `?` 不触发速查且 defaultPrevented === false
    const input = document.createElement('input');
    document.body.appendChild(input);
    input.focus();
    const inputEv = new KeyboardEvent('keydown', { key: '?', bubbles: true, cancelable: true });
    input.dispatchEvent(inputEv);
    expect(inputEv.defaultPrevented).toBe(false);
    expect(screen.queryByRole('dialog')).toBeNull();
    input.remove();

    // 下拉 listbox 展开时屏蔽 `?` 与 Cmd+1 切页
    const listbox = document.createElement('div');
    listbox.setAttribute('role', 'listbox');
    document.body.appendChild(listbox);
    try {
      const lbEv = new KeyboardEvent('keydown', { key: '?', bubbles: true, cancelable: true });
      window.dispatchEvent(lbEv);
      expect(lbEv.defaultPrevented).toBe(false);
      expect(screen.queryByRole('dialog')).toBeNull();

      fireEvent.keyDown(window, { key: '1', metaKey: true });
      expect(
        container.querySelector('[data-nav-id="settings"]')?.getAttribute('aria-current'),
      ).toBe('page');
    } finally {
      listbox.remove();
    }

    // 未注册 onSave 的页面（设置页无显式保存处理器）按 Cmd+S 不拦截默认行为
    const saveEv = new KeyboardEvent('keydown', {
      key: 's',
      metaKey: true,
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(saveEv);
    expect(saveEv.defaultPrevented).toBe(false);
  });

  it('recovers PageErrorBoundary on page switch and Retry click', async () => {
    const consoleErr = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      let shouldThrow = true;
      const { rerender } = render(
        <PageErrorBoundary
          resetKey="displays"
          title="Failed to load"
          retryLabel="Retry"
          copyLabel="Copy details"
          copiedLabel="Copied"
          copyFailedLabel="Copy failed"
          renderContent={() => <ThrowOnDemand shouldThrow={shouldThrow} />}
        />,
      );

      expect(screen.getByTestId('error-state')).toBeTruthy();
      expect(screen.getByText('Lazy chunk exploded')).toBeTruthy();

      // 切换页面（resetKey 改变）自动清空错误状态并恢复渲染
      shouldThrow = false;
      rerender(
        <PageErrorBoundary
          resetKey="settings"
          title="Failed to load"
          retryLabel="Retry"
          copyLabel="Copy details"
          copiedLabel="Copied"
          copyFailedLabel="Copy failed"
          renderContent={() => <ThrowOnDemand shouldThrow={shouldThrow} />}
        />,
      );
      expect(screen.getByTestId('recovered-page')).toBeTruthy();

      // 再次抛错后点击 Retry，由 renderContent 重新求值自愈
      shouldThrow = true;
      rerender(
        <PageErrorBoundary
          resetKey="targets"
          title="Failed to load"
          retryLabel="Retry"
          copyLabel="Copy details"
          copiedLabel="Copied"
          copyFailedLabel="Copy failed"
          renderContent={() => <ThrowOnDemand shouldThrow={shouldThrow} />}
        />,
      );
      expect(screen.getByTestId('error-state')).toBeTruthy();
      shouldThrow = false;
      fireEvent.click(
        within(screen.getByTestId('error-state')).getByRole('button', { name: 'Retry' }),
      );
      expect(screen.getByTestId('recovered-page')).toBeTruthy();
    } finally {
      consoleErr.mockRestore();
    }
  });

  it('retries async lazyWithRetry import when clicking Retry inside PageErrorBoundary without parent rerender', async () => {
    const consoleErr = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      let attempts = 0;
      const getPage = lazyWithRetry(async () => {
        attempts += 1;
        if (attempts === 1) {
          throw new Error('Transient chunk load error');
        }
        return {
          default: () => <div data-testid="async-recovered">Loaded on attempt {attempts}</div>,
        };
      });

      render(
        <PageErrorBoundary
          resetKey="displays"
          title="Failed to load"
          retryLabel="Retry"
          copyLabel="Copy details"
          copiedLabel="Copied"
          copyFailedLabel="Copy failed"
          renderContent={() => {
            const LazyComp = getPage();
            return (
              <Suspense fallback={<div data-testid="loading">Loading…</div>}>
                <LazyComp />
              </Suspense>
            );
          }}
        />,
      );

      expect(await screen.findByTestId('error-state')).toBeTruthy();
      expect(screen.getByText('Transient chunk load error')).toBeTruthy();
      expect(attempts).toBe(1);

      // 不触发父组件 rerender，仅点击 Retry：必须发起第 2 次 import() 并成功渲染健康页面
      fireEvent.click(
        within(screen.getByTestId('error-state')).getByRole('button', { name: 'Retry' }),
      );
      expect(await screen.findByTestId('async-recovered')).toBeTruthy();
      expect(screen.getByTestId('async-recovered').textContent).toBe('Loaded on attempt 2');
      expect(attempts).toBe(2);

      // 成功后再次获取必须缓存同一 lazy 引用
      expect(getPage()).toBe(getPage());
    } finally {
      consoleErr.mockRestore();
    }
  });

  it('lights sidebar settings update badge strictly for available, available_manual_only, and staged_pending_restart in expanded and collapsed states', async () => {
    const litStatuses = new Set(['available', 'available_manual_only', 'staged_pending_restart']);
    const allStatuses = [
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
    ] as const;

    for (const status of allStatuses) {
      globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
        const url = typeof input === 'string' ? input : input.toString();
        if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
        if (url === '/api/v1/update') {
          return jsonResponse({
            desktop_version: 'v1.0.0',
            daemon_connected: true,
            manager_source: 'daemon',
            topology: 'macos-app',
            trusted_key_ids: ['k1'],
            busy_for_restart: false,
            config: {
              auto_check: true,
              auto_install: true,
              include_prerelease: false,
              check_interval_days: 1,
            },
            state: { schema_version: 1, status, target_version: 'v1.1.0' },
            effective_auto_install: true,
            can_apply_restart: status === 'staged_pending_restart',
          });
        }
        return jsonResponse({});
      }) as typeof fetch;

      render(<App />);
      await waitFor(() => {
        expect(document.querySelector('[data-nav-id="settings"]')).toBeTruthy();
      });

      if (litStatuses.has(status)) {
        await waitFor(() => {
          expect(screen.getByTestId('nav-settings-update-badge')).toBeTruthy();
        });
        // 展开态设置导航按钮附带无障碍可更新提示，屏幕阅读器可感知
        expect(screen.getByRole('button', { name: /设置.*有可用更新/ })).toBeTruthy();
        // 收起侧边栏后依然点亮徽标且 aria-label 包含可更新提示
        fireEvent.click(screen.getByTestId('sidebar-collapse-toggle'));
        expect(screen.getByTestId('nav-settings-update-badge')).toBeTruthy();
        expect(screen.getByRole('button', { name: '设置 (有可用更新)' })).toBeTruthy();
      } else {
        await waitFor(() => {
          expect(screen.queryByTestId('nav-settings-update-badge')).toBeNull();
        });
        expect(screen.getByRole('button', { name: '设置' })).toBeTruthy();
      }
      cleanup();
    }
  });

  it('continues active staging poll in DaemonProvider after leaving Settings to Workbench, lights sidebar badge, and keeps EventSource count at 1', async () => {
    class CountingEventSource {
      static instances: CountingEventSource[] = [];
      url: string;
      onerror: (() => void) | null = null;
      constructor(url: string) {
        this.url = url;
        CountingEventSource.instances.push(this);
      }
      addEventListener() {}
      close() {}
    }
    CountingEventSource.instances = [];
    vi.stubGlobal('EventSource', CountingEventSource as unknown as typeof EventSource);

    let updatePhase: 'available' | 'staging' | 'staged_pending_restart' = 'available';
    let updateGets = 0;

    const makeView = (status: 'available' | 'staging' | 'staged_pending_restart') => ({
      desktop_version: 'v1.0.0',
      daemon_connected: true,
      manager_source: 'daemon',
      topology: 'macos-app',
      trusted_key_ids: ['k1'],
      busy_for_restart: false,
      config: {
        auto_check: true,
        auto_install: true,
        include_prerelease: false,
        check_interval_days: 1,
      },
      state: { schema_version: 1, status, target_version: 'v1.2.0' },
      effective_auto_install: true,
      can_apply_restart: status === 'staged_pending_restart',
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        updateGets += 1;
        return jsonResponse(makeView(updatePhase));
      }
      if (url === '/api/v1/update/stage' && method === 'POST') {
        updatePhase = 'staging';
        return jsonResponse(makeView('staging'));
      }
      if (url === '/api/v1/settings') {
        return jsonResponse({
          revision: 1,
          version: '1',
          loaded: true,
          uncertain: false,
          file_unknown: false,
          language: 'zh-CN',
          theme: 'light',
          config_path: '/tmp/settings.json',
          active_config_path: '/tmp/settings.json',
          config_known: true,
          profile_exists: true,
          unsaved_document: false,
          document_available: true,
          service: { supported: true, known: true, enabled: false },
          desktop: { supported: true, known: true, enabled: false },
          can_pick: false,
          can_save_file: true,
          can_save: true,
        });
      }
      if (url === '/api/v1/logging') {
        return jsonResponse({
          revision: 1,
          daemon_connected: true,
          config: { dir: '', level: 'info', max_size_mb: 20, auto_clean: true, retention_days: 7 },
          effective_dir: '/tmp/logs',
          effective_file: '/tmp/logs/app.log',
          default_dir: '/tmp/logs',
          using_default_dir: true,
        });
      }
      if (url === '/api/v1/settings/history') {
        return jsonResponse({
          revision: 1,
          max_steps: 10,
          min_steps: 0,
          max_allowed_steps: 50,
          enabled: true,
          can_undo: false,
          daemon_connected: true,
          items: [],
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    try {
      render(<App />);
      await waitFor(() => {
        expect(CountingEventSource.instances).toHaveLength(1);
        expect(screen.getByTestId('nav-settings-update-badge')).toBeTruthy();
      });

      // 切到设置页并等待 UpdateSection 渲染完成
      fireEvent.click(document.querySelector('[data-nav-id="settings"]') as HTMLElement);
      await waitFor(() => {
        expect(screen.getByTestId('update-stage-btn')).toBeTruthy();
      });

      // 启用 fake timers 后点击暂存进入 staging（此时侧边栏徽标熄灭）
      vi.useFakeTimers();
      await act(async () => {
        fireEvent.click(screen.getByTestId('update-stage-btn'));
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'staging',
      );
      expect(screen.queryByTestId('nav-settings-update-badge')).toBeNull();

      // 立即切回工作台（卸载 UpdateSection）
      await act(async () => {
        fireEvent.click(document.querySelector('[data-nav-id="workbench"]') as HTMLElement);
        await Promise.resolve();
      });
      expect(screen.queryByTestId('update-section-content')).toBeNull();
      expect(screen.queryByTestId('nav-settings-update-badge')).toBeNull();

      // 后端收敛为 staged_pending_restart，DaemonProvider 全局轮询推进后侧边栏徽标自动点亮
      updatePhase = 'staged_pending_restart';
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1550);
      });
      expect(screen.getByTestId('nav-settings-update-badge')).toBeTruthy();
      expect(screen.getByRole('button', { name: /设置.*有可用更新/ })).toBeTruthy();

      // 收敛后全局轮询自动停止，不再发起额外 GET /api/v1/update，且 EventSource 实例仍严格为 1
      const getsAfterConverge = updateGets;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(4500);
      });
      expect(updateGets).toBe(getsAfterConverge);
      expect(CountingEventSource.instances).toHaveLength(1);
    } finally {
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  });
});
