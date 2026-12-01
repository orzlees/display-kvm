// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import { VCP_CODE, type BootstrapResponse, type DisplaysStateResponse } from '../../types/api';
import { clearDisplayVcpCache } from '../core/DisplayVcpStrip';
import { DisplaysPage } from '../DisplaysPage';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'disp-token-001',
    platform: 'darwin',
    theme: 'light',
    language: { preference: 'en', locale: 'en', revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: { preference: 'en', locale: 'en', revision: 1, messages: {} },
    daemon: { connected: true, connecting: false, busy: false, message: 'Connected' },
    workbench: {
      view: {
        generation: 1,
        revision: 1,
        connected: true,
        connecting: false,
        busy: false,
        connectionMessage: 'Connected',
        message: '',
        selection: { kind: 'display', displayID: '', groupID: '', targetID: '', generation: 1 },
        canSwitch: true,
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
  };
}

function makeDisplaysState(overrides?: Partial<DisplaysStateResponse>): DisplaysStateResponse {
  return {
    connected: true,
    busy: false,
    generation: 'gen-10',
    displays: [
      {
        id: 'disp-main',
        name: 'Dell U2723QE',
        identity: { manufacturer: 'DEL', serial: 'SN-1001', path: 'i2c-1' },
        match_status: 'matched',
        mapped_targets: ['tgt-work'],
        calibrations: [],
      },
      {
        id: 'disp-ambig',
        name: 'Dual Identical Monitor',
        identity: { manufacturer: 'LG', product_code: '27GP950' },
        match_status: 'ambiguous',
        diagnostic: {
          code: 'identity_ambiguous',
          message: 'Multiple identical monitors matched; manual binding required.',
          detail: 'ambiguous',
        },
        mapped_targets: [],
        calibrations: [],
      },
    ],
    candidates: [],
    targets: [{ id: 'tgt-work', name: 'Work MacBook', inputs: [{ display_id: 'disp-main', scheme_id: 'in-1' }] }],
    input_schemes: [{ id: 'in-1', protocol: 'vcp', vcp_code: 0x60, value: 15 }],
    input_presets: [
      { id: 'dp1', label: 'DisplayPort 1', protocol: 'vcp', vcp_code: 0x60, value: 15 },
      { id: 'hdmi2', label: 'HDMI 2', protocol: 'vcp', vcp_code: 0x60, value: 18 },
      { id: 'usbc', label: 'USB-C / Thunderbolt', protocol: 'vcp', vcp_code: 0x60, value: 27 },
    ],
    can_scan: true,
    can_bind: false,
    ...overrides,
  };
}

function makeProbedState(overrides?: Partial<DisplaysStateResponse>): DisplaysStateResponse {
  return makeDisplaysState({
    displays: [
      {
        id: 'disp-main',
        name: 'Dell U2723QE',
        identity: { manufacturer: 'DEL', serial: 'SN-1001', path: 'i2c-1' },
        match_status: 'matched',
        mapped_targets: ['tgt-work'],
        calibrations: [],
        ddc_status: 'ok',
        current_input_value: 15,
        current_input_label: 'DisplayPort 1 (15)',
        probed_at: '2026-12-01T10:00:00Z',
      },
      {
        id: 'disp-ambig',
        name: 'Dual Identical Monitor',
        identity: { manufacturer: 'LG', product_code: '27GP950' },
        match_status: 'ambiguous',
        diagnostic: {
          code: 'identity_ambiguous',
          message: 'Multiple identical monitors matched; manual binding required.',
          detail: 'ambiguous',
        },
        mapped_targets: [],
        calibrations: [],
        ddc_status: 'read_unsupported',
        ddc_message: 'HDMI hub does not support DDC/CI readback',
        probed_at: '2026-12-01T10:00:01Z',
      },
    ],
    diagnostics: {
      'disp-main': {
        display_id: 'disp-main',
        probed_at: '2026-12-01T10:00:00Z',
        ddc_status: 'ok',
        readable: true,
        protocols: ['vcp'],
        current_input_code: 0x60,
        current_input_value: 15,
        current_input_label: 'DisplayPort 1 (15)',
      },
      'disp-ambig': {
        display_id: 'disp-ambig',
        probed_at: '2026-12-01T10:00:01Z',
        ddc_status: 'read_unsupported',
        ddc_message: 'HDMI hub does not support DDC/CI readback',
        readable: false,
        protocols: ['vcp'],
      },
    },
    ...overrides,
  });
}

describe('DisplaysPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    clearDisplayVcpCache();
    setToken('');
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('auto-probes on open (force:false), renders explicit DDC badges & current input, and re-probes on demand (force:true)', async () => {
    let serverState = makeDisplaysState();
    const probedState = makeProbedState();
    const probeBodies: Array<{ force?: boolean }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(serverState);
      }
      if (url === '/api/v1/displays/probe-all' && init?.method === 'POST') {
        probeBodies.push(JSON.parse(String(init.body)));
        serverState = probedState;
        return jsonResponse(probedState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    // 挂载自动触发非强制探测，显示 DDC 正常 + 当前输入口
    await waitFor(() => {
      expect(probeBodies).toEqual([{ force: false }]);
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC 正常');
      expect(screen.getByTestId('display-current-input').textContent).toContain('DisplayPort 1 (15)');
    });

    // 切换至 DDC 读回不可用的歧义显示器，验证显式状态、原因与歧义告警
    fireEvent.click(screen.getByText('Dual Identical Monitor'));
    await waitFor(() => {
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC 读回不可用');
      expect(screen.getByTestId('display-ddc-message').textContent).toContain(
        'HDMI hub does not support DDC/CI readback',
      );
      expect(screen.getByTestId('display-current-input').textContent).toContain('无法读回（仍可尝试切换）');
      expect(screen.getByText(/Multiple identical monitors matched/)).toBeTruthy();
    });

    // 点击「重新探测」强制探测（force: true）
    const reprobeBtns = screen.getAllByRole('button', { name: '重新探测' });
    fireEvent.click(reprobeBtns[0]);
    await waitFor(() => {
      expect(probeBodies).toEqual([{ force: false }, { force: true }]);
    });
  });

  it('scans unbound displays and completes 1-click quick-bind with zero checkboxes and zero modals', async () => {
    const probedState = makeProbedState();
    const scannedState = makeProbedState({
      can_bind: true,
      candidates: [
        {
          backend_id: 'dev-new-99',
          name: 'LG UltraFine',
          identity: { manufacturer: 'LGD', serial: 'LG-999', path: 'usb-2' },
          claimed: false,
        },
      ],
    });
    const boundState = makeProbedState({
      displays: [
        ...probedState.displays,
        {
          id: 'disp-lg-5k',
          name: 'Side LG 5K',
          identity: { manufacturer: 'LGD', serial: 'LG-999', path: 'usb-2' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
          ddc_status: 'ok',
          current_input_value: 27,
          current_input_label: 'USB-C (27)',
          probed_at: '2026-12-01T10:05:00Z',
        },
      ],
      candidates: [
        {
          backend_id: 'dev-new-99',
          name: 'LG UltraFine',
          identity: { manufacturer: 'LGD', serial: 'LG-999', path: 'usb-2' },
          claimed: true,
        },
      ],
    });

    const quickBindBodies: unknown[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(probedState);
      }
      if (url === '/api/v1/displays/probe-all' && init?.method === 'POST') {
        return jsonResponse(probedState);
      }
      if (url === '/api/v1/displays/scan' && init?.method === 'POST') {
        return jsonResponse(scannedState);
      }
      if (url === '/api/v1/displays/quick-bind' && init?.method === 'POST') {
        quickBindBodies.push(JSON.parse(String(init.body)));
        return jsonResponse(boundState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Scan Displays' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Scan Displays' }));
    await waitFor(() => {
      expect(screen.getByTestId('unbound-candidates-card')).toBeTruthy();
      expect(screen.getByText('LG UltraFine')).toBeTruthy();
    });

    // 选中候选设备改名并一键纳管（零勾选框、零确认弹窗）
    fireEvent.click(screen.getByText('LG UltraFine'));
    const bindPanel = screen.getByTestId('candidate-bind-panel');
    expect(within(bindPanel).queryAllByRole('checkbox')).toHaveLength(0);

    const nameInput = within(bindPanel).getByLabelText('显示器名称') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Side LG 5K' } });
    fireEvent.click(within(bindPanel).getByRole('button', { name: '一键纳管' }));

    await waitFor(() => {
      expect(quickBindBodies).toEqual([
        {
          backend_id: 'dev-new-99',
          name: 'Side LG 5K',
          generation: 'gen-10',
        },
      ]);
      expect(screen.getByRole('heading', { level: 2, name: 'Side LG 5K' })).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('adds schemes (preset, custom VCP 0xF4, LG alt), tests input in 1 click, and deletes via ConfirmModal', async () => {
    let currentState = makeProbedState();
    const upsertBodies: unknown[] = [];
    const testBodies: unknown[] = [];
    const deletedSchemeIds: string[] = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(currentState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST') return jsonResponse(currentState);
      if (url === '/api/v1/displays/disp-main/schemes' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          name?: string;
          protocol?: 'vcp' | 'lg_input_alt';
          vcp_code?: number;
          value: number;
        };
        upsertBodies.push(body);
        const newId = `scheme-${upsertBodies.length}`;
        currentState = {
          ...currentState,
          input_schemes: [
            ...currentState.input_schemes,
            {
              id: newId,
              protocol: body.protocol ?? 'vcp',
              vcp_code: body.vcp_code,
              value: body.value,
            },
          ],
        };
        return jsonResponse(currentState);
      }
      if (url === '/api/v1/displays/disp-main/test-input' && method === 'POST') {
        const body = JSON.parse(String(init?.body));
        testBodies.push(body);
        return jsonResponse({
          display_id: 'disp-main',
          state: 'confirmed',
          current_input_label: 'HDMI 2 (18)',
          message: '已切换并确认输入源 HDMI 2 (18)',
        });
      }
      if (url === '/api/v1/displays/disp-main/schemes/in-1' && method === 'DELETE') {
        deletedSchemeIds.push('in-1');
        currentState = {
          ...currentState,
          input_schemes: currentState.input_schemes.filter((s) => s.id !== 'in-1'),
        };
        return jsonResponse(currentState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });

    // 确认页内零勾选框、存在温和单行切回提示
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);
    expect(screen.getByText('切走画面后请使用显示器实体按键切回')).toBeTruthy();

    // 1. 已保存端口一键「测试切换」
    const savedRow = document.querySelector('[data-scheme-row="in-1"]') as HTMLElement;
    fireEvent.click(within(savedRow).getByRole('button', { name: '测试切换' }));
    await waitFor(() => {
      expect(testBodies[0]).toEqual({ scheme_id: 'in-1' });
      expect(screen.getByTestId('test-input-result').textContent).toContain('已切换并确认输入源');
    });

    // 2. 点击预设 HDMI 2 -> 展开高级选项改 VCP 码 0xF4 -> 1-click「添加并保存」（0 弹窗）
    const addForm = screen.getByTestId('add-port-form');
    fireEvent.click(within(addForm).getByRole('button', { name: 'HDMI 2 (18)' }));
    fireEvent.click(within(addForm).getByRole('button', { name: '自定义 VCP 特性码 / LG 专用协议（高级）' }));
    const vcpCodeInput = within(addForm).getByLabelText('VCP 特性码') as HTMLInputElement;
    expect(vcpCodeInput.value).toBe('0x60');
    fireEvent.change(vcpCodeInput, { target: { value: '0xF4' } });
    fireEvent.change(within(addForm).getByLabelText('端口备注名称（可选）'), {
      target: { value: 'HDMI 2 Custom' },
    });

    fireEvent.click(within(addForm).getByRole('button', { name: '添加并保存' }));
    await waitFor(() => {
      expect(upsertBodies[0]).toEqual({
        name: 'HDMI 2 Custom',
        protocol: 'vcp',
        vcp_code: 0xf4,
        value: 18,
      });
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 3. 切换 LG 专用协议验证不带 vcp_code，并点击「测试此输入」
    fireEvent.click(within(addForm).getByRole('radio', { name: 'LG 专用协议' }));
    expect(within(addForm).queryByLabelText('VCP 特性码')).toBeNull();
    fireEvent.change(within(addForm).getByLabelText('输入值（十进制或 0x 十六进制）'), {
      target: { value: '0xD0' },
    });
    fireEvent.click(within(addForm).getByRole('button', { name: '测试此输入' }));
    await waitFor(() => {
      expect(testBodies[1]).toEqual({
        protocol: 'lg_input_alt',
        value: 0xd0,
      });
    });

    // 4. 删除已保存端口保留 ConfirmModal 二次确认
    fireEvent.click(screen.getByRole('button', { name: 'Delete in-1' }));
    const confirmDialog = await screen.findByRole('dialog');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => {
      expect(deletedSchemeIds).toEqual(['in-1']);
      expect(document.querySelector('[data-scheme-row="in-1"]')).toBeNull();
    });
  });

  it('reads Tab 2 VCP controls strictly serially on demand, caches across tab switches, supports value 0 write, and re-reads on click', async () => {
    const probedState = makeProbedState();
    let inFlight = 0;
    let maxConcurrent = 0;
    const vcpGetCodes: number[] = [];
    const vcpWrites: Array<{ code: number; value: number }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(probedState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST') return jsonResponse(probedState);

      if (url.startsWith('/api/v1/displays/disp-main/vcp') && method === 'GET') {
        inFlight++;
        maxConcurrent = Math.max(maxConcurrent, inFlight);
        const code = Number(new URL(url, 'http://localhost').searchParams.get('code'));
        vcpGetCodes.push(code);
        await new Promise((resolve) => setTimeout(resolve, 10));
        inFlight--;

        if (code === VCP_CODE.BRIGHTNESS) {
          return jsonResponse({
            generation: 'gen-10',
            result: {
              display_id: 'disp-main',
              code,
              observation: { code, value: 65, max_value: 100, observed_at: '2026-12-01T10:00:00Z' },
            },
          });
        }
        if (code === VCP_CODE.MUTE) {
          return jsonResponse({
            generation: 'gen-10',
            result: {
              display_id: 'disp-main',
              code,
              observation: { code, value: 2, observed_at: '2026-12-01T10:00:00Z' },
            },
          });
        }
        return jsonResponse({
          generation: 'gen-10',
          result: {
            display_id: 'disp-main',
            code,
            error: { code: 'unsupported_operation', message: 'Not supported' },
          },
        });
      }

      if (url === '/api/v1/displays/disp-main/vcp' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as { code: number; value: number };
        vcpWrites.push(body);
        return jsonResponse({
          generation: 'gen-10',
          result: {
            display_id: 'disp-main',
            code: body.code,
            value: body.value,
            observation: { code: body.code, value: body.value, max_value: 100, observed_at: '2026-12-01T10:00:05Z' },
          },
        });
      }

      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });

    // 默认在 Tab 1「输入端口与测试」，绝不发起任何 VCP GET 请求
    expect(vcpGetCodes).toHaveLength(0);

    // 切换至 Tab 2「画质与音量」，触发严格串行逐项读取（0x10 -> 0x12 -> 0x62 -> 0x8D）
    fireEvent.click(screen.getByRole('radio', { name: '画质与音量' }));
    await waitFor(() => {
      expect(screen.getByLabelText('Brightness')).toBeTruthy();
    });

    expect(maxConcurrent).toBe(1);
    expect(vcpGetCodes).toEqual([
      VCP_CODE.BRIGHTNESS,
      VCP_CODE.CONTRAST,
      VCP_CODE.VOLUME,
      VCP_CODE.MUTE,
    ]);
    expect(screen.queryByLabelText('Contrast')).toBeNull();
    expect(screen.queryByLabelText('Volume')).toBeNull();

    // 防抖写入 value === 0 与静音开关
    vi.useFakeTimers();
    const brightnessSlider = screen.getByLabelText('Brightness') as HTMLInputElement;
    fireEvent.change(brightnessSlider, { target: { value: '30' } });
    fireEvent.change(brightnessSlider, { target: { value: '0' } });
    expect(vcpWrites).toHaveLength(0);
    await act(async () => {
      vi.advanceTimersByTime(220);
    });
    vi.useRealTimers();

    await waitFor(() => {
      expect(vcpWrites).toEqual([{ code: VCP_CODE.BRIGHTNESS, value: 0 }]);
    });

    fireEvent.click(screen.getByRole('switch'));
    await waitFor(() => {
      expect(vcpWrites.some((w) => w.code === VCP_CODE.MUTE && w.value === 1)).toBe(true);
    });

    // 切回 Tab 1 再切回 Tab 2：命中客户端缓存，不重复发起 GET /vcp
    fireEvent.click(screen.getByRole('radio', { name: '输入端口与测试' }));
    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('radio', { name: '画质与音量' }));
    await waitFor(() => {
      expect(screen.getByLabelText('Brightness')).toBeTruthy();
    });
    expect(vcpGetCodes).toHaveLength(4);

    // 点击「重新读取」强制重新串行读取
    fireEvent.click(screen.getByRole('button', { name: '重新读取' }));
    await waitFor(() => {
      expect(vcpGetCodes).toHaveLength(8);
    });
    expect(maxConcurrent).toBe(1);
  });
});
