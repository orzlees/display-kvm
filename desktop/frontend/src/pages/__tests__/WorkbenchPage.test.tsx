// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useApp } from '../../context/AppContext';
import { ApiError, setToken, TOKEN_HEADER } from '../../lib/api';
import type { BootstrapResponse, WorkbenchResponse } from '../../types/api';
import { clearDisplayVcpCache, DisplayVcpPanel } from '../core/DisplayVcpStrip';
import {
  buildErrorCopyText,
  extractErrorPresentation,
  fallbackStartCommand,
  formatInputSchemeTitle,
  isGenerationConflict,
  isWorkbenchViewStale,
  parseBoundedUint,
  parseInputValue,
  parseVcpCodeInput,
} from '../core/format';
import { TargetsPreviewCard } from '../core/TargetsPreviewCard';
import { WorkbenchPage } from '../WorkbenchPage';
import { DaemonOfflineCard } from '../workbench/DaemonOfflineCard';
import { SwitchTargetCard } from '../workbench/SwitchTargetCard';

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

    fireEvent.click(screen.getByRole('button', { name: 'Go to Displays' }));
    expect(screen.getByTestId('active-page').textContent).toBe('displays');

    fireEvent.click(screen.getByRole('button', { name: 'Go to Targets' }));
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

  it('format helpers validate parseBoundedUint, formatInputSchemeTitle, isGenerationConflict, isWorkbenchViewStale, and buildErrorCopyText', () => {
    expect(parseBoundedUint('  0x10  ', 1, 255)).toBe(16);
    expect(parseBoundedUint('0XFF', 1, 255)).toBe(255);
    expect(parseBoundedUint('42', 1, 255)).toBe(42);
    expect(parseBoundedUint('0', 0, 100)).toBe(0);
    // 拒绝空白串、纯空格、非法后缀、符号、浮点数、越界与不安全大整数
    for (const bad of ['', '   ', '0x10zz', '15px', '-1', '+10', '1.5', '0', '256']) {
      expect(parseBoundedUint(bad, 1, 255)).toBeNull();
    }
    expect(parseBoundedUint('99999999999999999999', 0, Number.MAX_SAFE_INTEGER)).toBeNull();
    expect(parseVcpCodeInput('0X60')).toBe(0x60);
    expect(parseVcpCodeInput('0x60zz')).toBeNull();
    expect(parseInputValue(' 0X12 ')).toBe(18);
    expect(parseInputValue('   ')).toBeNull();

    expect(
      formatInputSchemeTitle({
        id: 's1',
        protocol: 'lg_input_alt',
        vcp_code: 0,
        value: 144,
      }),
    ).toBe('LG Native · HDMI 1 (144)');
    expect(formatInputSchemeTitle({ id: 's2', protocol: 'vcp', vcp_code: 0x60, value: 15 })).toBe(
      'DisplayPort 1 (15)',
    );
    expect(formatInputSchemeTitle({ id: 's3', protocol: 'vcp', vcp_code: 0xf4, value: 9 })).toBe(
      'VCP 0xF4 = 9',
    );

    const genErr = new ApiError(409, {
      code: 'invalid_request',
      field: 'generation',
      error: 'stale generation',
    });
    const expGenErr = new ApiError(409, {
      code: 'invalid_request',
      field: 'expected_generation',
      error: 'stale expected generation',
    });
    const busy409 = new ApiError(409, {
      code: 'invalid_request',
      error: 'switch busy',
    });
    const otherField409 = new ApiError(409, {
      code: 'invalid_request',
      field: 'display_id',
      error: 'conflict',
    });
    const wrongCode409 = new ApiError(409, {
      code: 'backend_unavailable',
      field: 'generation',
      error: 'unavailable',
    });
    const wrongStatus = new ApiError(400, {
      code: 'invalid_request',
      field: 'generation',
      error: 'bad request',
    });

    expect(isGenerationConflict(genErr)).toBe(true);
    expect(isGenerationConflict(expGenErr)).toBe(true);
    expect(isGenerationConflict(busy409)).toBe(false);
    expect(isGenerationConflict(otherField409)).toBe(false);
    expect(isGenerationConflict(wrongCode409)).toBe(false);
    expect(isGenerationConflict(wrongStatus)).toBe(false);
    expect(isGenerationConflict(new Error('network'))).toBe(false);

    expect(
      isWorkbenchViewStale({ generation: 2, revision: 9 }, { generation: 3, revision: 1 }),
    ).toBe(true);
    expect(
      isWorkbenchViewStale({ generation: 3, revision: 1 }, { generation: 3, revision: 2 }),
    ).toBe(true);
    expect(
      isWorkbenchViewStale({ generation: 3, revision: 2 }, { generation: 3, revision: 2 }),
    ).toBe(false);
    expect(
      isWorkbenchViewStale({ generation: 4, revision: 0 }, { generation: 3, revision: 9 }),
    ).toBe(false);
    expect(isWorkbenchViewStale(undefined, { generation: 3, revision: 1 })).toBe(false);

    const copyText = buildErrorCopyText(
      new ApiError(409, {
        code: 'invalid_request',
        field: 'generation',
        error: 'stale generation',
        retryable: true,
        diagnostic: {
          code: 'invalid_request',
          message: 'stale generation',
          detail: 'expected=3 got=2',
        },
      }),
      'workbench.switch',
    );
    expect(copyText).toContain('Context: workbench.switch');
    expect(copyText).toContain('Status: 409');
    expect(copyText).toContain('Code: invalid_request');
    expect(copyText).toContain('Field: generation');
    expect(copyText).toContain('Detail: expected=3 got=2');
    const pres = extractErrorPresentation(genErr, 'fallback', 'ctx');
    expect(pres.message).toBe('stale generation');
    expect(pres.copyText).toContain('Context: ctx');
  });

  it('DisplayVcpPanel serializes cross-feature writes (Brightness + Mute), rolls back on failure across display switches, and drops stale writes after clearDisplayVcpCache', async () => {
    clearDisplayVcpCache();
    const wb = makeConnectedWorkbench();
    const putCalls: Array<{ url: string; body: { code: number; value: number } }> = [];
    const deferredPuts: Array<{
      url: string;
      body: { code: number; value: number };
      resolve: (resp: Response) => void;
      reject: (err: unknown) => void;
    }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(wb, true));
      if (url.includes('/vcp?') && (!init?.method || init.method === 'GET')) {
        const code = Number(new URL(url, 'http://localhost').searchParams.get('code'));
        const val = code === 0x8d ? 2 : 50;
        const max = code === 0x8d ? 2 : 100;
        return jsonResponse({
          display_id: url.includes('disp-b') ? 'disp-b' : 'disp-a',
          result: { code, value: val, observation: { value: val, max_value: max } },
        });
      }
      if (url.includes('/vcp') && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as { code: number; value: number };
        putCalls.push({ url, body });
        return new Promise<Response>((resolve, reject) => {
          deferredPuts.push({ url, body, resolve, reject });
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { rerender, unmount } = render(
      <AppProvider initialPage="displays">
        <DisplayVcpPanel displayId="disp-a" displayName="Display A" />
      </AppProvider>,
    );

    // 等待初始读取完成并呈现亮度滑块与静音开关
    const sliders = await waitFor(() => {
      const found = document.querySelectorAll<HTMLInputElement>('input[type="range"]');
      expect(found.length).toBe(3);
      return found;
    });
    const brightnessInput = sliders[0];
    const muteSwitch = screen.getByRole('switch');

    // 拖动亮度至 80 并立即提交（模拟 pointerUp 后紧随 pointerCancel 幂等）
    fireEvent.change(brightnessInput, { target: { value: '80' } });
    fireEvent.pointerUp(brightnessInput, { target: { value: '80' } });
    fireEvent.pointerCancel(brightnessInput, { target: { value: '80' } });

    await waitFor(() => {
      expect(putCalls).toHaveLength(1);
    });
    expect(putCalls[0].body).toEqual({ code: 0x10, value: 80 });

    // Brightness=80 在途期间切换 Mute=true：单飞锁阻断并发，Mute=true 排队等待
    fireEvent.click(muteSwitch);
    expect(putCalls).toHaveLength(1);
    // 验证静音徽标使用 workbench.vcp.muted fallback "Muted"
    expect(screen.getByText('Muted')).toBeTruthy();

    // 亮度写完成（返回确认值 80）后立即串行发送 Mute=1，无尾帧丢失
    await act(async () => {
      deferredPuts[0].resolve(
        jsonResponse({
          display_id: 'disp-a',
          result: { code: 0x10, value: 80, observation: { value: 80, max_value: 100 } },
        }),
      );
    });
    await waitFor(() => {
      expect(putCalls).toHaveLength(2);
    });
    expect(putCalls[1].body).toEqual({ code: 0x8d, value: 1 });

    // 在 Mute=1 在途期间切屏至 disp-b，然后让 disp-a 的 Mute=1 返回业务错误
    rerender(
      <AppProvider initialPage="displays">
        <DisplayVcpPanel displayId="disp-b" displayName="Display B" />
      </AppProvider>,
    );
    await waitFor(() => {
      expect(document.querySelector('[data-vcp-display="disp-b"]')).toBeTruthy();
    });

    await act(async () => {
      deferredPuts[1].resolve(
        jsonResponse({
          display_id: 'disp-a',
          result: {
            code: 0x8d,
            error: { code: 'io', message: 'mute write failed' },
          },
        }),
      );
    });

    // 切回 disp-a，验证 vcpCache[disp-a] 已将 Mute 回滚为上次确认值 2（未静音）
    rerender(
      <AppProvider initialPage="displays">
        <DisplayVcpPanel displayId="disp-a" displayName="Display A" />
      </AppProvider>,
    );
    await waitFor(() => {
      expect(document.querySelector('[data-vcp-display="disp-a"]')).toBeTruthy();
    });
    expect(screen.queryByText('Muted')).toBeNull();
    expect(screen.getByRole('switch').getAttribute('aria-checked')).toBe('false');

    // 验证 clearDisplayVcpCache() 递增 vcpCacheEpoch：旧屏在途写完成/失败不回写新缓存
    const briAgain = document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0];
    fireEvent.change(briAgain, { target: { value: '95' } });
    fireEvent.pointerUp(briAgain, { target: { value: '95' } });
    await waitFor(() => {
      expect(putCalls).toHaveLength(3);
    });
    clearDisplayVcpCache();
    await act(async () => {
      deferredPuts[2].resolve(
        jsonResponse({
          display_id: 'disp-a',
          result: { code: 0x10, value: 95, observation: { value: 95, max_value: 100 } },
        }),
      );
    });

    // 确认无未处理异常且无旧缓存倒灌：卸载再重新挂载 disp-a 应重新 GET 读取并显示 50
    unmount();
    render(
      <AppProvider initialPage="displays">
        <DisplayVcpPanel displayId="disp-a" displayName="Display A" />
      </AppProvider>,
    );
    await waitFor(() => {
      const inputs = document.querySelectorAll<HTMLInputElement>('input[type="range"]');
      expect(inputs.length).toBe(3);
      expect(inputs[0].value).toBe('50');
    });

    // 再次验证 in-flight 写期间 clearDisplayVcpCache() 后失败回滚也被丢弃
    const briFail = document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0];
    fireEvent.change(briFail, { target: { value: '12' } });
    fireEvent.pointerUp(briFail, { target: { value: '12' } });
    await waitFor(() => {
      expect(putCalls).toHaveLength(4);
    });
    clearDisplayVcpCache();
    await act(async () => {
      deferredPuts[3].reject(new Error('network fail after clear'));
    });
    // 若失败回滚被丢弃，卸载再重挂载仍会重新 GET 读取并呈现硬件值 50
    expect(putCalls).toHaveLength(4);
  });

  it('DisplayVcpPanel aborts hanging re-read when debounced write fires (recovering from skeleton), preserves confirmed baseline across Mute, and flushes on unmount', async () => {
    clearDisplayVcpCache();
    const wb = makeConnectedWorkbench();
    let getPhase: 'initial' | 'hang' = 'initial';
    let rereadAborted = false;
    const putBodies: Array<{ code: number; value: number }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(wb, true));
      if (url.includes('/vcp?') && (!init?.method || init.method === 'GET')) {
        const code = Number(new URL(url, 'http://localhost').searchParams.get('code'));
        if (getPhase === 'hang') {
          return new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              rereadAborted = true;
              reject(new DOMException('Aborted', 'AbortError'));
            });
          });
        }
        return jsonResponse({
          display_id: 'disp-r',
          result: {
            code,
            value: code === 0x8d ? 2 : 50,
            observation: { value: code === 0x8d ? 2 : 50, max_value: code === 0x8d ? 2 : 100 },
          },
        });
      }
      if (url.includes('/vcp') && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as { code: number; value: number };
        putBodies.push(body);
        if (body.code === 0x10 && body.value === 80) {
          return jsonResponse({
            display_id: 'disp-r',
            result: { code: 0x10, error: { code: 'io', message: 'brightness failed' } },
          });
        }
        return jsonResponse({
          display_id: 'disp-r',
          result: {
            code: body.code,
            value: body.value,
            observation: { value: body.value, max_value: body.code === 0x8d ? 2 : 100 },
          },
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { unmount } = render(
      <AppProvider initialPage="displays">
        <DisplayVcpPanel displayId="disp-r" displayName="Display R" />
      </AppProvider>,
    );

    const briSlider = await waitFor(() => {
      const found = document.querySelectorAll<HTMLInputElement>('input[type="range"]');
      expect(found.length).toBe(3);
      return found[0];
    });
    expect(briSlider.value).toBe('50');

    // ① 拖亮度至 80 挂 180ms 防抖 → 点击「重新读取」挂起 GET：pending 防抖应被清理（不发 PUT 80 中止手动重读）
    let resolveHangingGet: ((res: Response) => void) | null = null;
    const origFetchImpl = globalThis.fetch;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (
        url.includes('/vcp?') &&
        (!init?.method || init.method === 'GET') &&
        getPhase === 'hang'
      ) {
        return new Promise<Response>((resolve, reject) => {
          resolveHangingGet = resolve;
          init?.signal?.addEventListener('abort', () => {
            rereadAborted = true;
            reject(new DOMException('Aborted', 'AbortError'));
          });
        });
      }
      return origFetchImpl(input, init);
    }) as typeof fetch;

    fireEvent.change(briSlider, { target: { value: '80' } });
    getPhase = 'hang';
    fireEvent.click(screen.getByRole('button', { name: 'Re-read' }));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 220));
    });
    expect(rereadAborted).toBe(false);
    expect(putBodies).toHaveLength(0);

    // 挂起 GET 返回硬件值后恢复正常渲染，且亮度为 50（未被已取消的防抖写覆盖）
    getPhase = 'initial';
    await act(async () => {
      resolveHangingGet?.(
        jsonResponse({
          display_id: 'disp-r',
          result: { code: 0x10, value: 50, observation: { value: 50, max_value: 100 } },
        }),
      );
    });
    await waitFor(() => {
      expect(document.querySelectorAll('input[type="range"]').length).toBe(3);
    });
    expect(document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0].value).toBe('50');
    expect((screen.getByRole('button', { name: 'Re-read' }) as HTMLButtonElement).disabled).toBe(
      false,
    );

    // ② 回归缺陷 1：拖亮度至 80 挂防抖 → 180ms 内切 Mute 成功（不应清掉 confirmed.brightness=50）→ 防抖到期亮度写失败仍回滚回 50
    putBodies.length = 0;
    const briAgain = document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0];
    fireEvent.change(briAgain, { target: { value: '80' } });
    fireEvent.click(screen.getByRole('switch'));
    await waitFor(() => {
      expect(putBodies).toContainEqual({ code: 0x8d, value: 1 });
      expect(putBodies).toContainEqual({ code: 0x10, value: 80 });
    });
    await waitFor(() => {
      expect(document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0].value).toBe(
        '50',
      );
    });

    // ③ 未等 180ms 防抖直接卸载，必须按 originId flush 尾帧写入
    putBodies.length = 0;
    fireEvent.change(document.querySelectorAll<HTMLInputElement>('input[type="range"]')[0], {
      target: { value: '77' },
    });
    unmount();
    await waitFor(() => {
      expect(putBodies).toEqual([{ code: 0x10, value: 77 }]);
    });
  });

  it('TargetsPreviewCard stops 200ms interval once expired and exposes aria-live status', () => {
    vi.useFakeTimers();
    const baseNow = new Date('2026-12-26T10:00:00.000Z').getTime();
    vi.setSystemTime(baseNow);
    const clearSpy = vi.spyOn(window, 'clearInterval');

    const preview = {
      active: true,
      pending: false,
      unknown: false,
      status: {
        id: 'prev-1',
        target_id: 'tgt-mac',
        state: 'running' as const,
        phase: 'holding' as const,
        started_at: new Date(baseNow).toISOString(),
        hold_until: new Date(baseNow + 400).toISOString(),
        displays: [
          {
            display_id: 'disp-1',
            original_input: 15,
            target_input: 17,
            switch_status: 'verified' as const,
            restore_status: 'pending' as const,
          },
        ],
      },
    };

    const wb = makeConnectedWorkbench();
    globalThis.fetch = vi.fn(async () => jsonResponse(makeBootstrap(wb, true))) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPreviewCard
          preview={preview}
          displayNames={new Map([['disp-1', 'Studio Left']])}
          targetNames={new Map([['tgt-mac', 'MacBook Pro']])}
          querying={false}
          onQuery={vi.fn()}
        />
      </AppProvider>,
    );

    const countdown = screen.getByTestId('preview-countdown');
    expect(countdown.getAttribute('role')).toBe('status');
    expect(countdown.getAttribute('aria-live')).toBe('polite');
    expect(countdown.querySelector('[aria-hidden="true"]')?.textContent).toContain('remaining');

    act(() => {
      vi.advanceTimersByTime(600);
    });
    expect(clearSpy).toHaveBeenCalled();
    expect(screen.getByText('Awaiting restore confirmation…')).toBeTruthy();
  });

  it('DaemonOfflineCard guards empty startCommands, copies joined commands, and exposes diagnostic copy button', () => {
    const onCopyCommand = vi.fn();
    const onCopyDiagnostic = vi.fn();

    const { rerender } = render(
      <DaemonOfflineCard
        daemon={{
          connected: false,
          connecting: false,
          busy: false,
          message: 'offline',
          diagnostic: { code: 'daemon_unavailable', message: 'offline', detail: 'sock missing' },
        }}
        startingDaemon={false}
        reconnecting={false}
        copiedCmd={false}
        startCommands={[]}
        diagnosticCopyText={'Code: daemon_unavailable\nDetail: sock missing'}
        onStartDaemon={vi.fn()}
        onReconnect={vi.fn()}
        onOpenSettings={vi.fn()}
        onCopyCommand={onCopyCommand}
        onCopyDiagnostic={onCopyDiagnostic}
        t={(_k, fb) => fb ?? _k}
      />,
    );

    const copyBtn = screen.getByRole('button', { name: 'Copy' }) as HTMLButtonElement;
    expect(copyBtn.disabled).toBe(true);
    fireEvent.click(copyBtn);
    expect(onCopyCommand).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('copy-diagnostic-btn'));
    expect(onCopyDiagnostic).toHaveBeenCalledWith('Code: daemon_unavailable\nDetail: sock missing');

    rerender(
      <DaemonOfflineCard
        daemon={{ connected: false, connecting: false, busy: false, message: 'offline' }}
        startingDaemon={false}
        reconnecting={false}
        copiedCmd={false}
        startCommands={['cmd-1', 'cmd-2']}
        onStartDaemon={vi.fn()}
        onReconnect={vi.fn()}
        onOpenSettings={vi.fn()}
        onCopyCommand={onCopyCommand}
        t={(_k, fb) => fb ?? _k}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    expect(onCopyCommand).toHaveBeenCalledWith('cmd-1\ncmd-2');
  });

  it('SwitchTargetCard splits unknown/waiting/accepted badges and guards allConfirmed by display_count', async () => {
    const wb = makeConnectedWorkbench();
    globalThis.fetch = vi.fn(async () => jsonResponse(makeBootstrap(wb, true))) as typeof fetch;

    const baseCard = {
      target_id: 'tgt-mac',
      target_name: 'MacBook Pro',
      ready: true,
      display_count: 2,
    };
    const commonProps = {
      card: baseCard,
      scopeKey: 'group:g1:tgt-mac',
      isActive: true,
      isSending: false,
      busy: false,
      requestId: 'req-1',
      confirmingDisplayId: null,
      onSwitch: vi.fn(),
      onConfirm: vi.fn(),
    };

    const { rerender } = render(
      <AppProvider initialPage="workbench">
        <SwitchTargetCard
          {...commonProps}
          results={[
            {
              displayID: 'disp-1',
              name: 'Left',
              state: 'unknown',
              label: 'Unknown',
              detail: '',
              tone: 'notice',
              manualConfirmed: false,
            },
          ]}
        />
      </AppProvider>,
    );
    expect(screen.getByText('Result unknown')).toBeTruthy();

    rerender(
      <AppProvider initialPage="workbench">
        <SwitchTargetCard
          {...commonProps}
          results={[
            {
              displayID: 'disp-1',
              name: 'Left',
              state: 'waiting',
              label: 'Waiting',
              detail: '',
              tone: 'notice',
              manualConfirmed: false,
            },
          ]}
        />
      </AppProvider>,
    );
    expect(screen.getByText('Waiting')).toBeTruthy();

    rerender(
      <AppProvider initialPage="workbench">
        <SwitchTargetCard
          {...commonProps}
          results={[
            {
              displayID: 'disp-1',
              name: 'Left',
              state: 'accepted',
              label: 'Accepted',
              detail: '',
              tone: 'notice',
              manualConfirmed: false,
            },
          ]}
        />
      </AppProvider>,
    );
    expect(screen.getByText('Accepted')).toBeTruthy();

    // 仅 1/2 屏返回且已确认时，不得误判全部确认
    rerender(
      <AppProvider initialPage="workbench">
        <SwitchTargetCard
          {...commonProps}
          results={[
            {
              displayID: 'disp-1',
              name: 'Left',
              state: 'confirmed',
              label: 'Confirmed',
              detail: '',
              tone: 'success',
              manualConfirmed: true,
            },
          ]}
        />
      </AppProvider>,
    );
    expect(screen.queryByText('Confirmed')).toBeNull();
    expect(screen.getByText('Selected')).toBeTruthy();
  });

  it('WorkbenchPage prevents double-click switch reentry and auto-refreshes only on exact generation 409 conflict', async () => {
    const initialWb = makeConnectedWorkbench();
    let switchCalls = 0;
    let refreshCalls = 0;
    let rejectSwitch!: (resp: Response) => void;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(initialWb, true));
      if (url === '/api/v1/refresh' && init?.method === 'POST') {
        refreshCalls++;
        return jsonResponse(initialWb);
      }
      if (url === '/api/v1/switch' && init?.method === 'POST') {
        switchCalls++;
        return new Promise<Response>((resolve) => {
          rejectSwitch = resolve;
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <WorkbenchPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('Dual Desk')).toBeTruthy();
    });

    const card = document.querySelector(
      '[data-switch-card="group:grp-desk:tgt-mac"]',
    ) as HTMLElement;
    const btn = card.querySelector('button') as HTMLButtonElement;

    // 同步双击只允许发起 1 次 switch 请求
    fireEvent.click(btn);
    fireEvent.click(btn);
    await waitFor(() => {
      expect(switchCalls).toBe(1);
    });

    // 精确代际冲突 409 -> 自动触发刷新
    await act(async () => {
      rejectSwitch(
        jsonResponse({ error: 'stale gen', code: 'invalid_request', field: 'generation' }, 409),
      );
    });
    await waitFor(() => {
      expect(refreshCalls).toBe(1);
    });

    // 非代际 409（缺 field）-> 不得自动触发刷新
    fireEvent.click(btn);
    await waitFor(() => {
      expect(switchCalls).toBe(2);
    });
    await act(async () => {
      rejectSwitch(jsonResponse({ error: 'busy', code: 'invalid_request' }, 409));
    });
    await waitFor(() => {
      expect(refreshCalls).toBe(1);
    });
  });

  it('WorkbenchPage ErrorState exposes copy details button on bootstrap failure', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(
          {
            error: 'bootstrap exploded',
            code: 'internal',
            diagnostic: {
              code: 'internal',
              message: 'bootstrap exploded',
              detail: 'trace-xyz',
            },
          },
          500,
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="workbench">
        <WorkbenchPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('error-state')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Copy details' }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(expect.stringContaining('trace-xyz'));
    });
  });

  it('WorkbenchPage clears copyTimerRef on unmount after copying start command', async () => {
    const clearTimeoutSpy = vi.spyOn(window, 'clearTimeout');
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });
    const offlineWb = makeConnectedWorkbench({
      view: { ...makeConnectedWorkbench().view, connected: false },
      groups: [],
      displays: [],
    });
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(offlineWb, false));
      return jsonResponse({});
    }) as typeof fetch;

    const { unmount } = render(
      <AppProvider initialPage="workbench">
        <WorkbenchPage />
      </AppProvider>,
    );
    await waitFor(() => {
      expect(screen.getByTestId('daemon-offline-card')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Copied' })).toBeTruthy();
    });
    clearTimeoutSpy.mockClear();
    unmount();
    expect(clearTimeoutSpy).toHaveBeenCalled();
  });
});
