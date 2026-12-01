// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useApp } from '../../context/AppContext';
import { setToken, TOKEN_HEADER } from '../../lib/api';
import { VCP_CODE, type BootstrapResponse, type WorkbenchResponse } from '../../types/api';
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
        targets: [
          { target_id: 'tgt-mac', target_name: 'MacBook Pro', ready: true, display_count: 1 },
        ],
      },
    ],
    unconfigured_count: 0,
    start_commands: ['displaykvmd --config ~/Library/Application\\ Support/DisplayKVM/settings.json'],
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

  it('renders disconnected onboarding card with copy command, reconnect, and settings navigation', async () => {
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

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(offlineWb, false));
      if (url === '/api/v1/reconnect' && init?.method === 'POST') {
        expect(new Headers(init.headers).get(TOKEN_HEADER)).toBe('wb-token-001');
        return jsonResponse(onlineWb);
      }
      if (url.includes('/vcp')) {
        return jsonResponse({ error: 'unsupported', code: 'unsupported_operation' }, 400);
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
    expect(screen.getByText(/displaykvmd --config/)).toBeTruthy();

    // 一键复制启动命令
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(offlineWb.start_commands[0]);
    });

    // 快捷跳转至设置页配置自启
    fireEvent.click(screen.getByRole('button', { name: 'Configure Autostart' }));
    expect(screen.getByTestId('active-page').textContent).toBe('settings');

    // 一键重连后台并恢复工作台矩阵
    const reconnectBtns = screen.getAllByRole('button', { name: 'Reconnect' });
    fireEvent.click(reconnectBtns[0]);
    await waitFor(() => {
      expect(screen.getByText('Dual Desk')).toBeTruthy();
    });
  });

  it('switches via one-click target card, renders per-display evidence (incl. value 0), and confirms picture inline', async () => {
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

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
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
      if (url.includes('/vcp')) {
        return jsonResponse({ error: 'unsupported', code: 'unsupported_operation' }, 400);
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
  });

  it('debounces VCP slider updates including value 0, toggles mute, and hides unsupported VCP controls', async () => {
    const wb = makeConnectedWorkbench({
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
        {
          id: 'disp-2',
          name: 'Legacy Monitor',
          available: true,
          reason: '',
          selected: false,
          targets: [],
        },
      ],
    });

    const vcpWrites: Array<{ url: string; body: { code: number; value: number } }> = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(wb, true));

      if (url.startsWith('/api/v1/displays/disp-1/vcp') && (!init?.method || init.method === 'GET')) {
        const code = Number(new URL(url, 'http://localhost').searchParams.get('code'));
        if (code === VCP_CODE.BRIGHTNESS) {
          return jsonResponse({
            generation: 'g1',
            result: {
              display_id: 'disp-1',
              code,
              observation: { code, value: 65, max_value: 100, observed_at: '2026-12-01T10:00:00Z' },
            },
          });
        }
        if (code === VCP_CODE.MUTE) {
          return jsonResponse({
            generation: 'g1',
            result: {
              display_id: 'disp-1',
              code,
              observation: { code, value: 2, observed_at: '2026-12-01T10:00:00Z' },
            },
          });
        }
        // Contrast 与 Volume 返回不支持，应优雅隐藏
        return jsonResponse({
          generation: 'g1',
          result: {
            display_id: 'disp-1',
            code,
            error: { code: 'unsupported_operation', message: 'Not supported' },
          },
        });
      }

      if (url.startsWith('/api/v1/displays/disp-2/vcp')) {
        // disp-2 全部 VCP 均不支持，整张控制卡应被折叠隐藏
        return jsonResponse({ error: 'unsupported', code: 'unsupported_operation' }, 400);
      }

      if (url === '/api/v1/displays/disp-1/vcp' && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as { code: number; value: number };
        vcpWrites.push({ url, body });
        return jsonResponse({
          generation: 'g1',
          result: {
            display_id: 'disp-1',
            code: body.code,
            value: body.value,
            observation: { code: body.code, value: body.value, max_value: 100, observed_at: '2026-12-01T10:00:05Z' },
          },
        });
      }

      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <WorkbenchPage />
      </AppProvider>,
    );

    // 等待 VCP 探测完成
    await waitFor(() => {
      expect(screen.getByLabelText('Brightness')).toBeTruthy();
    });

    // 验证不支持的 Contrast / Volume 与全不支持的 Legacy Monitor 控制卡已隐藏
    expect(screen.queryByLabelText('Contrast')).toBeNull();
    expect(screen.queryByLabelText('Volume')).toBeNull();
    expect(document.querySelector('[data-vcp-display="disp-2"]')).toBeNull();

    // 使用 fake timers 验证滑块防抖合并并完整支持 value === 0
    vi.useFakeTimers();
    const brightnessSlider = screen.getByLabelText('Brightness') as HTMLInputElement;
    fireEvent.change(brightnessSlider, { target: { value: '30' } });
    fireEvent.change(brightnessSlider, { target: { value: '10' } });
    fireEvent.change(brightnessSlider, { target: { value: '0' } });

    expect(vcpWrites.length).toBe(0);
    await act(async () => {
      vi.advanceTimersByTime(220);
    });
    vi.useRealTimers();

    await waitFor(() => {
      expect(vcpWrites).toHaveLength(1);
      expect(vcpWrites[0].body).toEqual({ code: VCP_CODE.BRIGHTNESS, value: 0 });
    });

    // 验证静音开关（MCCS 0x8D: 静音写 1）
    const muteSwitch = screen.getByRole('switch');
    fireEvent.click(muteSwitch);
    await waitFor(() => {
      expect(vcpWrites.some((w) => w.body.code === VCP_CODE.MUTE && w.body.value === 1)).toBe(true);
    });
  });
});
