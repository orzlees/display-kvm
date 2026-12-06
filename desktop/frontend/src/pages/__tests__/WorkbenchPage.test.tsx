// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useApp } from '../../context/AppContext';
import { setToken, TOKEN_HEADER } from '../../lib/api';
import type { BootstrapResponse, WorkbenchResponse } from '../../types/api';
import { fallbackStartCommand } from '../core/format';
import { WorkbenchPage } from '../WorkbenchPage';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeConnectedWorkbench(overrides?: Partial<WorkbenchResponse>): WorkbenchResponse {
  return {
    view: {
      generation: 3,
      revision: 1,
      connected: true,
      connecting: false,
      busy: false,
      connectionMessage: '已连接后台',
      message: '',
      selection: { kind: 'display', displayID: '', groupID: '', targetID: '', generation: 3 },
      canSwitch: true,
      blockedReason: '',
      displays: [
        { id: 'disp-1', name: 'Studio Left', available: true, reason: '', selected: false },
        { id: 'disp-2', name: 'Studio Right', available: true, reason: '', selected: false },
      ],
      groups: [{ id: 'grp-desk', name: 'Dual Desk' }],
      targets: [
        { id: 'tgt-mac', name: 'MacBook Pro' },
        { id: 'tgt-pc', name: 'Workstation PC' },
      ],
      results: [],
      requestID: '',
      attemptTarget: '',
      summary: '',
      appearance: 'light',
      trayMessage: '',
      unconfiguredCount: 0,
    },
    groups: [
      {
        id: 'grp-desk',
        name: 'Dual Desk',
        display_ids: ['disp-1', 'disp-2'],
        targets: [
          { target_id: 'tgt-mac', target_name: 'MacBook Pro', ready: true, display_count: 2 },
          {
            target_id: 'tgt-pc',
            target_name: 'Workstation PC',
            ready: false,
            blocked_reason: 'Display offline',
            display_count: 2,
          },
        ],
      },
    ],
    displays: [
      {
        id: 'disp-1',
        name: 'Studio Left',
        available: true,
        reason: '',
        selected: false,
        ddc_status: 'ok',
        current_input_value: 15,
        current_input_label: 'DisplayPort 1 (15)',
        targets: [
          { target_id: 'tgt-mac', target_name: 'MacBook Pro', ready: true, display_count: 1 },
        ],
      },
    ],
    unconfigured_count: 0,
    start_commands: ['displaykvmd -settings "$HOME/.config/displaykvm/settings.json"'],
    ...overrides,
  };
}

function makeBootstrap(workbench: WorkbenchResponse, connected = true): BootstrapResponse {
  return {
    token: 'wb-token-001',
    platform: 'darwin',
    theme: 'light',
    language: { preference: 'en', locale: 'en', revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: { preference: 'en', locale: 'en', revision: 1, messages: {} },
    daemon: {
      connected,
      connecting: false,
      busy: false,
      message: connected ? 'Connected' : 'Daemon is not running',
    },
    workbench,
    hotkeys: [],
  };
}

function PageHarness() {
  const { activePage } = useApp();
  return (
    <div>
      <span data-testid="active-page">{activePage}</span>
      <WorkbenchPage />
    </div>
  );
}

describe('WorkbenchPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('');
    window.localStorage.clear();
    window.history.replaceState({}, '', '/');
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('renders offline 1-click start daemon button, collapsed manual command details, and starts daemon', async () => {
    const offlineWb = makeConnectedWorkbench({
      view: {
        ...makeConnectedWorkbench().view,
        connected: false,
        connectionMessage: 'Cannot reach local daemon',
      },
      groups: [],
      displays: [],
    });
    const onlineWb = makeConnectedWorkbench();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    let startDaemonCalls = 0;
    const vcpUrls: string[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/vcp')) {
        vcpUrls.push(url);
      }
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(offlineWb, false));
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        expect(new Headers(init.headers).get(TOKEN_HEADER)).toBe('wb-token-001');
        startDaemonCalls++;
        return jsonResponse(onlineWb);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <PageHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('daemon-offline-card')).toBeTruthy();
    });

    // 手动命令行启动默认折叠在 <details> 中，且保留复制能力（须使用真实 -settings 参数）
    const manualDetails = screen.getByTestId('manual-start-details') as HTMLDetailsElement;
    expect(manualDetails.open).toBe(false);
    expect(screen.getByText(/displaykvmd -settings/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(offlineWb.start_commands[0]);
    });

    // 快捷跳转至设置页配置自启
    fireEvent.click(screen.getByRole('button', { name: 'Configure Autostart' }));
    expect(screen.getByTestId('active-page').textContent).toBe('settings');

    // 点击主按钮「一键启动后台服务」调用 POST /api/v1/daemon/start 并恢复工作台
    fireEvent.click(screen.getByTestId('start-daemon-primary'));
    await waitFor(() => {
      expect(startDaemonCalls).toBe(1);
      expect(screen.getByText('Dual Desk')).toBeTruthy();
    });

    // 工作台恢复在线后也不应发起任何 VCP 轮询
    expect(vcpUrls).toHaveLength(0);
    expect(document.querySelector('[data-vcp-display]')).toBeNull();
  });

  it('renders 2-step onboarding card when online with no targets and navigates to displays/targets', async () => {
    const emptyTargetsWb = makeConnectedWorkbench({
      groups: [],
      displays: [
        {
          id: 'disp-1',
          name: 'Studio Left',
          available: true,
          reason: '',
          selected: false,
          targets: [],
        },
      ],
    });
    const vcpUrls: string[] = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/vcp')) vcpUrls.push(url);
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(emptyTargetsWb, true));
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <PageHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('workbench-onboarding')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: '前往绑定显示器' }));
    expect(screen.getByTestId('active-page').textContent).toBe('displays');

    fireEvent.click(screen.getByRole('button', { name: '前往配置电脑目标' }));
    expect(screen.getByTestId('active-page').textContent).toBe('targets');

    expect(vcpUrls).toHaveLength(0);
  });

  it('renders current-port badge, switches via one-click card, confirms picture inline, and never polls VCP', async () => {
    const initialWb = makeConnectedWorkbench();
    const switchedWb: WorkbenchResponse = {
      ...initialWb,
      view: {
        ...initialWb.view,
        requestID: 'req-switch-42',
        attemptTarget: 'MacBook Pro',
        selection: {
          kind: 'group',
          groupID: 'grp-desk',
          displayID: '',
          targetID: 'tgt-mac',
          generation: 3,
        },
        results: [
          {
            displayID: 'disp-1',
            name: 'Studio Left',
            state: 'sent',
            label: 'Sent',
            detail: 'Command sent',
            tone: 'notice',
            manualConfirmed: false,
            sentAt: '2026-12-01T10:00:00Z',
            observation: { value: 0, observed_at: '2026-12-01T10:00:01Z' },
          },
        ],
      },
    };
    const confirmedWb: WorkbenchResponse = {
      ...switchedWb,
      view: {
        ...switchedWb.view,
        results: [
          {
            ...switchedWb.view.results[0],
            manualConfirmed: true,
          },
        ],
      },
    };

    const vcpUrls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/vcp')) vcpUrls.push(url);
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(initialWb, true));
      if (url === '/api/v1/switch' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body));
        expect(body).toEqual({
          kind: 'group',
          group_id: 'grp-desk',
          target_id: 'tgt-mac',
          generation: 3,
        });
        return jsonResponse(switchedWb, 202);
      }
      if (url === '/api/v1/switch/confirm' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body));
        expect(body).toEqual({ request_id: 'req-switch-42', display_id: 'disp-1' });
        return jsonResponse(confirmedWb);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <WorkbenchPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('Dual Desk')).toBeTruthy();
    });

    // 验证当前输入口徽章显示，且工作台无 VCP 控制条、零 /vcp 请求
    expect(screen.getByTestId('current-port-disp-1').textContent).toBe('DisplayPort 1 (15)');
    expect(document.querySelector('[data-vcp-display]')).toBeNull();
    expect(vcpUrls).toHaveLength(0);

    // 点击屏组目标大卡片执行一键切屏
    const groupCardContainer = document.querySelector(
      '[data-switch-card="group:grp-desk:tgt-mac"]',
    ) as HTMLElement;
    expect(groupCardContainer).toBeTruthy();
    const switchBtn = groupCardContainer.querySelector('button') as HTMLButtonElement;
    fireEvent.click(switchBtn);

    // 验证逐屏证据（含合法读回值 0）与内联「我已看到画面」确认按钮
    await waitFor(() => {
      expect(screen.getByText('#0')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'I see the picture' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'I see the picture' }));
    await waitFor(() => {
      expect(screen.getByText('Picture Confirmed')).toBeTruthy();
    });
    expect(vcpUrls).toHaveLength(0);
  });

  it('fallbackStartCommand uses -settings and unified default path across darwin, linux, and windows without --config', () => {
    const darwinCmd = fallbackStartCommand('darwin');
    const linuxCmd = fallbackStartCommand('linux');
    const windowsCmd = fallbackStartCommand('windows');

    for (const cmd of [darwinCmd, linuxCmd]) {
      expect(cmd).toContain('-settings');
      expect(cmd).toContain('$HOME/.config/displaykvm/settings.json');
      expect(cmd).not.toContain('--config');
    }
    expect(windowsCmd).toContain('displaykvmd.exe -settings');
    expect(windowsCmd).toContain('%USERPROFILE%\\.config\\displaykvm\\settings.json');
    expect(windowsCmd).not.toContain('--config');
  });
});
