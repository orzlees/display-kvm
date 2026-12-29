// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useApp } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import { type BootstrapResponse, type DisplaysStateResponse, VCP_CODE } from '../../types/api';
import { clearDisplayVcpCache } from '../core/DisplayVcpStrip';
import { DisplaysPage } from '../DisplaysPage';
import { buildRebindLookupContext, getDisplayCandidatePlans } from '../displays/helpers';

function NavAndWorkbenchProbe() {
  const { navigate, workbench, setWorkbench } = useApp();
  return (
    <div>
      <button type="button" data-testid="probe-nav-workbench" onClick={() => navigate('workbench')}>
        Go Workbench
      </button>
      <button
        type="button"
        data-testid="probe-go-offline"
        onClick={() =>
          setWorkbench((prev) =>
            prev
              ? {
                  ...prev,
                  view: { ...prev.view, connected: false, revision: prev.view.revision + 1 },
                }
              : prev,
          )
        }
      >
        Force Offline
      </button>
      <button
        type="button"
        data-testid="probe-go-online"
        onClick={() =>
          setWorkbench((prev) =>
            prev
              ? {
                  ...prev,
                  view: { ...prev.view, connected: true, revision: prev.view.revision + 1 },
                }
              : prev,
          )
        }
      >
        Force Online
      </button>
      <span data-testid="probe-wb-revision">{workbench?.view.revision ?? 0}</span>
      <span data-testid="probe-wb-connected">{String(workbench?.view.connected ?? false)}</span>
    </div>
  );
}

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
    targets: [
      {
        id: 'tgt-work',
        name: 'Work MacBook',
        inputs: [{ display_id: 'disp-main', scheme_id: 'in-1' }],
      },
    ],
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
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC Ready');
      expect(screen.getByTestId('display-current-input').textContent).toContain(
        'DisplayPort 1 (15)',
      );
    });

    // 切换至 DDC 读回不可用的歧义显示器，验证显式状态、原因与歧义告警
    fireEvent.click(screen.getByText('Dual Identical Monitor'));
    await waitFor(() => {
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC Readback Unavailable');
      expect(screen.getByTestId('display-ddc-message').textContent).toContain(
        'HDMI hub does not support DDC/CI readback',
      );
      expect(screen.getByTestId('display-current-input').textContent).toContain(
        'Current Input: Unreadable (switching may still work)',
      );
      expect(screen.getByText(/Multiple identical monitors matched/)).toBeTruthy();
    });

    // 点击「重新探测」强制探测（force: true）
    const reprobeBtns = screen.getAllByRole('button', { name: 'Re-probe' });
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

    const nameInput = within(bindPanel).getByLabelText('Display name') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Side LG 5K' } });
    fireEvent.click(within(bindPanel).getByRole('button', { name: 'One-Click Bind' }));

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

  it('adds vcp and lg_input_alt schemes with dynamic presets and value mapping, tests input in 1 click, and deletes via ConfirmModal', async () => {
    let currentState = makeProbedState();
    const upsertBodies: unknown[] = [];
    const testBodies: unknown[] = [];
    const deletedSchemeIds: string[] = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(currentState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(currentState);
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
          current_input_label: 'DisplayPort 1 (208)',
          message: '已切换并确认输入源 DisplayPort 1 (208)',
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

    // 确认页内零勾选框、无必被后端拒绝的自定义 VCP 特性码输入框，且存在温和单行切回提示
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);
    expect(screen.queryByLabelText('VCP 特性码')).toBeNull();
    expect(
      screen.getByText(
        "Use your monitor's physical buttons to switch back if the screen switches away.",
      ),
    ).toBeTruthy();

    // 1. 已保存端口一键「测试切换」
    const savedRow = document.querySelector('[data-scheme-row="in-1"]') as HTMLElement;
    fireEvent.click(within(savedRow).getByRole('button', { name: 'Test Switch' }));
    await waitFor(() => {
      expect(testBodies[0]).toEqual({ scheme_id: 'in-1' });
      const resultEl = screen.getByTestId('test-input-result');
      expect(resultEl.textContent).toContain('已切换并确认输入源');
      expect(resultEl.getAttribute('role')).toBe('status');
      expect(resultEl.getAttribute('aria-live')).toBe('polite');
    });

    // 2. 标准 DDC/CI 模式下默认占位符 15，选 HDMI 2 (18) 后提交固定 vcp_code: 96 (0x60)
    const addForm = screen.getByTestId('add-port-form');
    const valueInput = within(addForm).getByLabelText('Input Value') as HTMLInputElement;
    expect(valueInput.placeholder).toBe('15');
    expect(valueInput.value).toBe('15');
    expect(within(addForm).getByTestId('protocol-guidance').textContent).toContain('VCP 0x60');

    // 3. 切换至 LG 专用协议：自动换算 15 -> 208、占位符变为 208、展示 LG 预设（144/145/208/209/210）与平台/能力温和提示
    fireEvent.click(within(addForm).getByRole('radio', { name: 'LG alternative input protocol' }));
    expect(valueInput.value).toBe('208');
    expect(valueInput.placeholder).toBe('208');
    expect(within(addForm).queryByLabelText('VCP 特性码')).toBeNull();
    expect(within(addForm).getByTestId('protocol-guidance').textContent).toContain('0x50 / 0xF4');
    expect(within(addForm).getByTestId('lg-display-unsupported-hint').textContent).toContain(
      'lg_input_alt',
    );

    const presetsList = within(addForm).getByTestId('port-presets-list');
    expect(within(presetsList).getByRole('button', { name: 'HDMI 1 (144)' })).toBeTruthy();
    expect(within(presetsList).getByRole('button', { name: 'HDMI 2 (145)' })).toBeTruthy();
    expect(within(presetsList).getByRole('button', { name: 'DisplayPort 1 (208)' })).toBeTruthy();
    expect(within(presetsList).getByRole('button', { name: 'DisplayPort 2 (209)' })).toBeTruthy();
    expect(within(presetsList).getByRole('button', { name: 'USB-C / DP 3 (210)' })).toBeTruthy();

    // 4. 在 LG 协议下直接点「测试此输入」与「添加并保存」，均发送 protocol: 'lg_input_alt', vcp_code: 0, value: 208
    fireEvent.click(within(addForm).getByRole('button', { name: 'Test Input' }));
    await waitFor(() => {
      expect(testBodies[1]).toEqual({
        protocol: 'lg_input_alt',
        vcp_code: 0,
        value: 208,
      });
    });

    fireEvent.click(within(addForm).getByRole('button', { name: 'Add & Save' }));
    await waitFor(() => {
      expect(upsertBodies[0]).toEqual({
        protocol: 'lg_input_alt',
        vcp_code: 0,
        value: 208,
      });
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 5. 再选 LG HDMI 1 (144) 保存并校验已保存列表可读化展示（LG 专用 · HDMI 1 (144)）
    fireEvent.click(within(presetsList).getByRole('button', { name: 'HDMI 1 (144)' }));
    fireEvent.click(within(addForm).getByRole('button', { name: 'Add & Save' }));
    await waitFor(() => {
      expect(upsertBodies[1]).toEqual({
        name: 'HDMI 1',
        protocol: 'lg_input_alt',
        vcp_code: 0,
        value: 144,
      });
      const lgRow = document.querySelector('[data-scheme-row="scheme-2"]') as HTMLElement;
      expect(lgRow.textContent).toContain('LG Native · HDMI 1 (144)');
    });

    // 6. 切回标准 DDC/CI：144 自动换算为 17，占位符恢复 15，提交固定 vcp_code: 96
    fireEvent.click(within(addForm).getByRole('radio', { name: 'Standard DDC/CI' }));
    expect(valueInput.value).toBe('17');
    expect(valueInput.placeholder).toBe('15');
    fireEvent.click(within(addForm).getByRole('button', { name: 'Add & Save' }));
    await waitFor(() => {
      expect(upsertBodies[2]).toEqual({
        protocol: 'vcp',
        vcp_code: 96,
        value: 17,
      });
    });

    // 7. 删除已保存端口保留 ConfirmModal 二次确认
    fireEvent.click(screen.getByRole('button', { name: 'Delete in-1' }));
    const confirmDialog = await screen.findByRole('dialog');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => {
      expect(deletedSchemeIds).toEqual(['in-1']);
      expect(document.querySelector('[data-scheme-row="in-1"]')).toBeNull();
    });
  });

  it('displays backend readback-unchanged guidance and DDC failure details on test-input', async () => {
    const probedState = makeProbedState();
    let testCall = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(probedState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(probedState);
      if (url === '/api/v1/displays/disp-main/test-input' && method === 'POST') {
        testCall += 1;
        if (testCall === 1) {
          return jsonResponse({
            display_id: 'disp-main',
            state: 'sent',
            current_input_label: 'DisplayPort 1 (15)',
            message: '写后读回未变化，LG 显示器请改试 lg_input_alt',
            detail: 'readback stayed at 15 after writing 17',
          });
        }
        return jsonResponse({
          display_id: 'disp-main',
          state: 'failed',
          message: '输入切换测试失败',
          detail: 'DDC communication failure',
        });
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
      expect(screen.getByTestId('add-port-form')).toBeTruthy();
    });

    const addForm = screen.getByTestId('add-port-form');
    fireEvent.click(within(addForm).getByRole('button', { name: 'HDMI 1 (17)' }));
    fireEvent.click(within(addForm).getByRole('button', { name: 'Test Input' }));

    await waitFor(() => {
      const feedback = screen.getByTestId('test-input-result');
      expect(feedback.textContent).toContain('写后读回未变化，LG 显示器请改试 lg_input_alt');
      expect(screen.getByTestId('test-input-detail').textContent).toContain(
        'readback stayed at 15 after writing 17',
      );
    });

    // 第二次测试返回 DDC failure 详情
    fireEvent.click(within(addForm).getByRole('button', { name: 'Test Input' }));
    await waitFor(() => {
      const feedback = screen.getByTestId('test-input-result');
      expect(feedback.textContent).toContain('输入切换测试失败');
      expect(screen.getByTestId('test-input-detail').textContent).toContain(
        'DDC communication failure',
      );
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
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(probedState);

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
            observation: {
              code: body.code,
              value: body.value,
              max_value: 100,
              observed_at: '2026-12-01T10:00:05Z',
            },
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
    fireEvent.click(screen.getByRole('radio', { name: 'Picture & Volume' }));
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
    fireEvent.click(screen.getByRole('radio', { name: 'Input Ports & Test' }));
    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('radio', { name: 'Picture & Volume' }));
    await waitFor(() => {
      expect(screen.getByLabelText('Brightness')).toBeTruthy();
    });
    expect(vcpGetCodes).toHaveLength(4);

    // 点击「重新读取」强制重新串行读取
    fireEvent.click(screen.getByRole('button', { name: 'Re-read' }));
    await waitFor(() => {
      expect(vcpGetCodes).toHaveLength(8);
    });
    expect(maxConcurrent).toBe(1);
  });

  it('waits for async bootstrap before fetching displays, fetches once, and resets probing after completion', async () => {
    let resolveBootstrap: ((resp: Response) => void) | null = null;
    let resolveProbe: ((resp: Response) => void) | null = null;
    let displaysGetCount = 0;
    const probeBodies: Array<{ force?: boolean }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        return new Promise<Response>((resolve) => {
          resolveBootstrap = resolve;
        });
      }
      if (url === '/api/v1/displays' && method === 'GET') {
        displaysGetCount += 1;
        return jsonResponse(makeDisplaysState());
      }
      if (url === '/api/v1/displays/probe-all' && method === 'POST') {
        probeBodies.push(JSON.parse(String(init?.body)));
        return new Promise<Response>((resolve) => {
          resolveProbe = resolve;
        });
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    // 异步 bootstrap 尚未返回前，绝不提前发起 GET /api/v1/displays 或自动探测
    await act(async () => {
      await Promise.resolve();
    });
    expect(displaysGetCount).toBe(0);
    expect(probeBodies).toHaveLength(0);

    // 完成 bootstrap 后，仅发 1 次 GET /api/v1/displays 并进入自动探测态
    await act(async () => {
      resolveBootstrap?.(jsonResponse(makeBootstrap()));
    });

    await waitFor(() => {
      expect(displaysGetCount).toBe(1);
      expect(probeBodies).toEqual([{ force: false }]);
      const reprobeBtn = screen.getAllByRole('button', {
        name: 'Re-probe',
      })[0] as HTMLButtonElement;
      expect(reprobeBtn.getAttribute('aria-busy')).toBe('true');
      expect(reprobeBtn.disabled).toBe(true);
    });

    // 自动探测返回后，probing 正常复位且不重复触发 GET /api/v1/displays
    await act(async () => {
      resolveProbe?.(jsonResponse(makeProbedState()));
    });

    await waitFor(() => {
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC Ready');
      const reprobeBtn = screen.getAllByRole('button', {
        name: 'Re-probe',
      })[0] as HTMLButtonElement;
      expect(reprobeBtn.getAttribute('aria-busy')).toBeNull();
      expect(reprobeBtn.disabled).toBe(false);
    });
    expect(displaysGetCount).toBe(1);
  });

  it('handles bindDisplaysBatch: blocks duplicate/empty onboard IDs, confirms unconfirmed claimed candidate, swaps two matched displays via sidebar, swaps ambiguous, blocks missing claimed, and respects can_bind/can_scan', async () => {
    const batchPayloads: unknown[] = [];
    const baseState = makeProbedState({
      can_bind: true,
      can_scan: true,
      displays: [
        {
          id: 'disp-a',
          name: 'LG Left',
          identity: { manufacturer: 'LG', product_code: '27GP950', path: 'path-1' },
          binding: { path: 'path-1' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
          ddc_status: 'ok',
        },
        {
          id: 'disp-b',
          name: 'LG Right',
          identity: { manufacturer: 'LG', product_code: '27GP950', path: 'path-2' },
          binding: { path: 'path-2' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
          ddc_status: 'ok',
        },
        {
          id: 'disp-unconf',
          name: 'Unconfirmed Monitor',
          identity: { manufacturer: 'DEL', path: 'path-3' },
          binding: { path: 'path-3' },
          match_status: 'unconfirmed',
          mapped_targets: [],
          calibrations: [],
        },
        {
          id: 'disp-ambig',
          name: 'Ambiguous Monitor',
          identity: { manufacturer: 'LG', path: 'path-4' },
          binding: { path: 'path-4' },
          match_status: 'ambiguous',
          mapped_targets: [],
          calibrations: [],
        },
        {
          id: 'disp-missing',
          name: 'Offline Monitor',
          identity: { manufacturer: 'BENQ', path: 'path-offline' },
          binding: { path: 'path-offline' },
          match_status: 'missing',
          mapped_targets: [],
          calibrations: [],
        },
      ],
      candidates: [
        { backend_id: 'b1', name: 'LG #1', identity: { path: 'path-1' }, claimed: true },
        { backend_id: 'b2', name: 'LG #2', identity: { path: 'path-2' }, claimed: true },
        { backend_id: 'b3', name: 'Dell Unconf', identity: { path: 'path-3' }, claimed: true },
        { backend_id: 'b4', name: 'LG #4', identity: { path: 'path-4' }, claimed: true },
        {
          backend_id: 'b-new',
          name: 'New Monitor',
          identity: { path: 'path-new' },
          claimed: false,
        },
      ],
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(baseState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST') return jsonResponse(baseState);
      if (url === '/api/v1/displays/bind-batch' && method === 'POST') {
        batchPayloads.push(JSON.parse(String(init?.body)));
        return jsonResponse(baseState);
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
      expect(screen.getByTestId('swap-toggle-disp-a')).toBeTruthy();
    });

    // 1. 两台 'matched' 在线同型号屏通过侧边栏互换提交 2 项原子互换 payload
    fireEvent.click(screen.getByTestId('swap-toggle-disp-a'));
    const swapPanel = screen.getByTestId('sidebar-swap-panel-disp-a');
    fireEvent.click(within(swapPanel).getAllByRole('button', { name: 'Swap' })[0]);
    await waitFor(() => {
      expect(batchPayloads).toContainEqual({
        confirmed: true,
        bindings: [
          { display_id: 'disp-a', backend_id: 'b2' },
          { display_id: 'disp-b', backend_id: 'b1' },
        ],
        generation: 'gen-10',
      });
    });

    // 2. 'unconfirmed' 确认自身 claimed 候选提交 1 项 payload
    fireEvent.click(document.querySelector('[data-display-item="disp-unconf"]') as HTMLElement);
    const unconfRow = document.querySelector('[data-rebind-candidate="b3"]') as HTMLElement;
    fireEvent.click(within(unconfRow).getByRole('button', { name: 'Confirm / Rebind' }));
    await waitFor(() => {
      expect(batchPayloads).toContainEqual({
        confirmed: true,
        bindings: [{ display_id: 'disp-unconf', backend_id: 'b3' }],
        generation: 'gen-10',
      });
    });

    // 3. 'ambiguous' 选他屏占用且双端在线候选自动组装 2 项互换 payload
    fireEvent.click(document.querySelector('[data-display-item="disp-ambig"]') as HTMLElement);
    const ambigSwapRow = document.querySelector('[data-rebind-candidate="b2"]') as HTMLElement;
    fireEvent.click(within(ambigSwapRow).getByRole('button', { name: 'Swap with disp-b' }));
    await waitFor(() => {
      expect(batchPayloads).toContainEqual({
        confirmed: true,
        bindings: [
          { display_id: 'disp-ambig', backend_id: 'b2' },
          { display_id: 'disp-b', backend_id: 'b4' },
        ],
        generation: 'gen-10',
      });
    });

    // 4. 'missing' 离线屏禁用已占用候选
    fireEvent.click(document.querySelector('[data-display-item="disp-missing"]') as HTMLElement);
    const missingRow = document.querySelector('[data-rebind-candidate="b2"]') as HTMLElement;
    expect(
      (within(missingRow).getByRole('button', { name: 'Unavailable' }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);

    // 5. 新候选 onboard 拒绝既有 display_id 与空名
    const prevCount = batchPayloads.length;
    fireEvent.click(within(screen.getByTestId('unbound-candidates-card')).getByText('New Monitor'));
    const bindPanel = screen.getByTestId('candidate-bind-panel');
    const idInput = within(bindPanel).getByLabelText('Display ID (optional)') as HTMLInputElement;
    const nameInput = within(bindPanel).getByLabelText('Display name') as HTMLInputElement;
    fireEvent.change(idInput, { target: { value: 'disp-a' } });
    fireEvent.submit(bindPanel.querySelector('form') as HTMLFormElement);
    await waitFor(() => {
      expect(within(bindPanel).getByRole('alert').textContent).toContain('disp-a');
    });
    expect(batchPayloads).toHaveLength(prevCount);

    fireEvent.change(idInput, { target: { value: 'disp-new-id' } });
    fireEvent.change(nameInput, { target: { value: '   ' } });
    fireEvent.submit(bindPanel.querySelector('form') as HTMLFormElement);
    await waitFor(() => {
      expect(within(bindPanel).getByRole('alert').textContent).toContain('disp-new-id');
    });
    expect(batchPayloads).toHaveLength(prevCount);

    // 合法新 display_id 与非空名提交 bindDisplaysBatch
    fireEvent.change(nameInput, { target: { value: 'Fresh Monitor' } });
    fireEvent.submit(bindPanel.querySelector('form') as HTMLFormElement);
    await waitFor(() => {
      expect(batchPayloads).toContainEqual({
        confirmed: true,
        bindings: [{ display_id: 'disp-new-id', name: 'Fresh Monitor', backend_id: 'b-new' }],
        generation: 'gen-10',
      });
    });

    // 侧边栏批量纳管表单验证（拦截空名/碰撞）
    fireEvent.click(screen.getByTestId('toggle-batch-onboard'));
    const batchPanel = screen.getByTestId('batch-onboard-panel');
    const batchIdInput = within(batchPanel).getByLabelText('Display ID b-new') as HTMLInputElement;
    fireEvent.change(batchIdInput, { target: { value: 'disp-b' } });
    fireEvent.submit(batchPanel);
    await waitFor(() => {
      expect(within(batchPanel).getByRole('alert').textContent).toContain('disp-b');
    });
  });

  it('disables scan & bind controls when can_scan/can_bind are false, including empty state', async () => {
    const lockedEmptyState = makeDisplaysState({
      displays: [],
      candidates: [
        {
          backend_id: 'b-unclaimed',
          name: 'Locked Monitor',
          identity: { path: 'p-1' },
          claimed: false,
        },
      ],
      can_scan: false,
      can_bind: false,
    });
    let scanCalls = 0;
    let bindCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(lockedEmptyState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(lockedEmptyState);
      if (url === '/api/v1/displays/scan') {
        scanCalls += 1;
        return jsonResponse(lockedEmptyState);
      }
      if (url === '/api/v1/displays/quick-bind' || url === '/api/v1/displays/bind-batch') {
        bindCalls += 1;
        return jsonResponse(lockedEmptyState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      const scanBtn = screen.getByRole('button', { name: 'Scan Displays' }) as HTMLButtonElement;
      expect(scanBtn.disabled).toBe(true);
    });
    const quickBindBtns = screen.getAllByRole('button', {
      name: 'One-Click Bind',
    }) as HTMLButtonElement[];
    for (const btn of quickBindBtns) {
      expect(btn.disabled).toBe(true);
    }
    expect((screen.getByTestId('toggle-batch-onboard') as HTMLButtonElement).disabled).toBe(true);
    expect(scanCalls).toBe(0);
    expect(bindCalls).toBe(0);
  });

  it('keeps draft untouched and suppresses RemoteUpdateBanner on volatile runtime updates while updating DDC badge live; shows banner on config change and converges on undo/reload', async () => {
    let serverState = makeProbedState({
      displays: [
        {
          id: 'disp-main',
          name: 'Dell U2723QE',
          identity: { manufacturer: 'DEL', serial: 'SN-1001', path: 'i2c-1' },
          match_status: 'matched',
          mapped_targets: ['tgt-work'],
          calibrations: [],
          ddc_status: 'ok',
          current_input_label: 'DisplayPort 1 (15)',
          probed_at: '2026-12-01T10:00:00Z',
        },
      ],
      diagnostics: {
        'disp-main': {
          display_id: 'disp-main',
          probed_at: '2026-12-01T10:00:00Z',
          ddc_status: 'ok',
          readable: true,
          protocols: ['vcp'],
          current_input_label: 'DisplayPort 1 (15)',
        },
      },
    });
    let wbRev = 1;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(serverState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(serverState);
      if (url === '/api/v1/workbench') {
        const wb = makeBootstrap().workbench;
        wb.view.revision = wbRev;
        return jsonResponse(wb);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <NavAndWorkbenchProbe />
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC Ready');
    });

    // 进入脏态（输入港口备注名）
    const portNameInput = screen.getByLabelText('Port / Input Label') as HTMLInputElement;
    fireEvent.change(portNameInput, { target: { value: 'My Draft Port' } });

    // 1. 远端仅更新运行态易变字段（ddc_status: 'error'）-> 不弹 RemoteUpdateBanner 且即时刷新 DDC 徽标为 danger
    serverState = {
      ...serverState,
      displays: [
        {
          ...serverState.displays[0],
          ddc_status: 'error',
          ddc_message: 'DDC bus timeout',
          probed_at: '2026-12-01T10:01:00Z',
          current_input_value: 17,
          current_input_label: 'HDMI 1 (17)',
        },
      ],
      diagnostics: {
        'disp-main': {
          display_id: 'disp-main',
          probed_at: '2026-12-01T10:01:00Z',
          ddc_status: 'error',
          ddc_message: 'DDC bus timeout',
          readable: false,
          protocols: ['vcp'],
        },
      },
    };
    wbRev += 1;
    await act(async () => {
      window.dispatchEvent(
        new CustomEvent('desktop:state', {
          detail: {
            ...makeBootstrap().workbench,
            view: { ...makeBootstrap().workbench.view, revision: wbRev },
          },
        }),
      );
    });
    // 若未通过 desktop:state 事件监听，触发一次 resync 模拟远端变化
    await act(async () => {
      fireEvent.click(screen.getByTestId('probe-nav-workbench'));
    });
    // 脏草稿触发未保存守卫
    expect(await screen.findByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));

    // 触发 resync：在页面中通过点击重新探测更新 liveState（只变运行态）
    fireEvent.click(screen.getAllByRole('button', { name: 'Re-probe' })[0]);
    await waitFor(() => {
      expect(screen.getByTestId('display-ddc-badge').textContent).toBe('DDC Error');
    });
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    expect(portNameInput.value).toBe('My Draft Port');

    // 2. 远端配置变化（generation 变更）-> 弹 RemoteUpdateBanner 且不覆写本地草稿
    serverState = {
      ...serverState,
      generation: 'gen-11',
      input_schemes: [
        ...serverState.input_schemes,
        { id: 'in-remote', protocol: 'vcp', vcp_code: 0x60, value: 18 },
      ],
    };
    fireEvent.click(screen.getAllByRole('button', { name: 'Re-probe' })[0]);
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(portNameInput.value).toBe('My Draft Port');

    // 3. 点击 Reload latest 追平基线并重置表单草稿
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: 'Reload latest',
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
      expect(portNameInput.value).toBe('');
      expect(document.querySelector('[data-scheme-row="in-remote"]')).toBeTruthy();
    });
  });

  it('guards mutationEpoch against stale background probe, isolates in-flight testResult by display_id, refreshes on 409 generation conflict, and shows cross-display delete refs', async () => {
    let resolveAutoProbe: ((resp: Response) => void) | null = null;
    let resolveSlowTest: ((resp: Response) => void) | null = null;
    let getDisplaysCount = 0;
    let saveAttempt = 0;

    const initial = makeDisplaysState({
      can_scan: true,
      can_bind: true,
      targets: [
        {
          id: 'tgt-other',
          name: 'Other Desk PC',
          inputs: [{ display_id: 'disp-ambig', scheme_id: 'in-1' }],
        },
      ],
    });
    const scannedState = makeDisplaysState({
      can_scan: true,
      can_bind: true,
      generation: 'gen-20',
      candidates: [
        {
          backend_id: 'fresh-cand',
          name: 'Scanned Fresh',
          identity: { path: 'p-fresh' },
          claimed: false,
        },
      ],
      targets: initial.targets,
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') {
        getDisplaysCount += 1;
        return jsonResponse(getDisplaysCount === 1 ? initial : scannedState);
      }
      if (url === '/api/v1/displays/probe-all' && method === 'POST') {
        return new Promise<Response>((resolve) => {
          resolveAutoProbe = resolve;
        });
      }
      if (url === '/api/v1/displays/scan' && method === 'POST') {
        return jsonResponse(scannedState);
      }
      if (url === '/api/v1/displays/disp-main/test-input' && method === 'POST') {
        return new Promise<Response>((resolve) => {
          resolveSlowTest = resolve;
        });
      }
      if (url === '/api/v1/displays/disp-ambig/schemes' && method === 'POST') {
        saveAttempt += 1;
        return jsonResponse(
          { code: 'invalid_request', field: 'generation', message: 'Stale generation' },
          409,
        );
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

    // 1. 后台慢 probeAllDisplays 未返回前用户先扫描 -> 之后旧探测返回不得覆盖扫描结果
    fireEvent.click(screen.getByRole('button', { name: 'Scan Displays' }));
    await waitFor(() => {
      expect(screen.getByText('Scanned Fresh')).toBeTruthy();
    });
    await act(async () => {
      resolveAutoProbe?.(jsonResponse(makeProbedState()));
    });
    expect(screen.getByText('Scanned Fresh')).toBeTruthy();

    // 2. 跨屏删除引用提示：在 disp-main 点删除 in-1，弹窗需列明 tgt-other (Dual Identical Monitor)
    fireEvent.click(screen.getByRole('button', { name: 'Delete in-1' }));
    const confirmDialog = await screen.findByRole('dialog');
    expect(confirmDialog.textContent).toContain('Other Desk PC');
    expect(confirmDialog.textContent).toContain('Dual Identical Monitor');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Cancel' }));

    // 3. 在途 test-input 切屏隔离：在 disp-main 发起测试后切到 disp-ambig，响应不串屏
    const savedRow = document.querySelector('[data-scheme-row="in-1"]') as HTMLElement;
    fireEvent.click(within(savedRow).getByRole('button', { name: 'Test Switch' }));
    await waitFor(() => {
      expect(resolveSlowTest).not.toBeNull();
    });
    fireEvent.click(document.querySelector('[data-display-item="disp-ambig"]') as HTMLElement);
    await act(async () => {
      resolveSlowTest?.(
        jsonResponse({
          display_id: 'disp-main',
          state: 'confirmed',
          message: 'Switched disp-main',
        }),
      );
    });
    expect(screen.queryByTestId('test-input-result')).toBeNull();

    // 等待测试状态复位后校验 409 generation 冲突自动触发 GET /api/v1/displays 刷新
    const prevGets = getDisplaysCount;
    const addForm = screen.getByTestId('add-port-form');
    const saveBtn = within(addForm).getByRole('button', {
      name: 'Add & Save',
    }) as HTMLButtonElement;
    await waitFor(() => {
      expect(saveBtn.disabled).toBe(false);
    });
    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(saveAttempt).toBe(1);
      expect(getDisplaysCount).toBeGreaterThan(prevGets);
    });
  });

  it('drops stale online workbench snapshot after offlineEpochRef increments and invalidates VCP cache on reprobe', async () => {
    let resolveWb: ((resp: Response) => void) | null = null;
    let vcpGetCalls = 0;
    const stateWithSchemes = makeProbedState({ can_bind: true });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(stateWithSchemes);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(stateWithSchemes);
      if (url === '/api/v1/displays/disp-main/schemes/in-1' && method === 'DELETE') {
        return jsonResponse(stateWithSchemes);
      }
      if (url.startsWith('/api/v1/displays/disp-main/vcp') && method === 'GET') {
        vcpGetCalls += 1;
        const code = Number(new URL(url, 'http://localhost').searchParams.get('code'));
        return jsonResponse({
          generation: 'gen-10',
          result: {
            display_id: 'disp-main',
            code,
            error: { code: 'unsupported_operation', message: 'Not supported' },
          },
        });
      }
      if (url === '/api/v1/workbench') {
        return new Promise<Response>((resolve) => {
          resolveWb = resolve;
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <NavAndWorkbenchProbe />
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });

    // 先读一次 VCP 建立缓存
    fireEvent.click(screen.getByRole('radio', { name: 'Picture & Volume' }));
    await waitFor(() => {
      expect(vcpGetCalls).toBe(4);
    });

    // 重新探测应触发 clearDisplayVcpCache() 与 workbench 刷新
    fireEvent.click(screen.getAllByRole('button', { name: 'Re-probe' })[0]);
    await waitFor(() => {
      expect(resolveWb).not.toBeNull();
    });

    // 重新探测清空 VCP 缓存后，在线状态下切回 Tab 1 再切回 Tab 2 会重新串行读取
    fireEvent.click(screen.getByRole('radio', { name: 'Input Ports & Test' }));
    await waitFor(() => {
      expect(screen.getByTestId('display-ports-tab')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('radio', { name: 'Picture & Volume' }));
    await waitFor(() => {
      expect(vcpGetCalls).toBe(8);
    });

    // 模拟在途 workbench 返回前发生掉线（daemon.connected true -> false，offlineEpochRef 递增）
    fireEvent.click(screen.getByTestId('probe-go-offline'));
    const lateOnlineWb = makeBootstrap().workbench;
    lateOnlineWb.view.revision = 99;
    lateOnlineWb.view.connected = true;
    await act(async () => {
      resolveWb?.(jsonResponse(lateOnlineWb));
    });
    expect(screen.getByTestId('probe-wb-connected').textContent).toBe('false');
    expect(screen.getByTestId('probe-wb-revision').textContent).not.toBe('99');
  });

  it('keeps batch onboard default name when editing only Display ID, falls back empty cand.name to backend_id on quick-bind, and clears dirty state when reverted', async () => {
    const initial = makeProbedState({
      can_bind: true,
      candidates: [
        {
          backend_id: 'b-new',
          name: 'New Monitor',
          identity: { path: 'p-new' },
          claimed: false,
        },
        {
          backend_id: 'b-empty-name',
          name: '',
          identity: { path: 'p-empty' },
          claimed: false,
        },
      ],
    });
    const batchBodies: Array<{
      bindings: Array<{ display_id: string; name?: string; backend_id: string }>;
    }> = [];
    const quickBindBodies: Array<{ backend_id: string; name?: string }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(initial);
      if (url === '/api/v1/displays/probe-all' && method === 'POST') return jsonResponse(initial);
      if (url === '/api/v1/displays/bind-batch' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          bindings: Array<{ display_id: string; name?: string; backend_id: string }>;
        };
        batchBodies.push(body);
        return jsonResponse({ ...initial, generation: 'gen-11' });
      }
      if (url === '/api/v1/displays/quick-bind' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as { backend_id: string; name?: string };
        quickBindBodies.push(body);
        return jsonResponse({
          ...initial,
          generation: 'gen-12',
          displays: [
            ...initial.displays,
            {
              id: 'disp-empty',
              name: body.name ?? body.backend_id,
              identity: { path: 'p-empty' },
              match_status: 'matched',
              mapped_targets: [],
              calibrations: [],
            },
          ],
          candidates: initial.candidates.map((c) =>
            c.backend_id === body.backend_id ? { ...c, claimed: true } : c,
          ),
        });
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <NavAndWorkbenchProbe />
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('toggle-batch-onboard')).toBeTruthy();
    });

    // ③ 改名后改回默认名并清空 ID，切页不应触发 unsaved-draft-guard-modal
    fireEvent.click(screen.getByTestId('toggle-batch-onboard'));
    const batchPanel = screen.getByTestId('batch-onboard-panel');
    const batchNameInput = within(batchPanel).getByLabelText(
      'Display name b-new',
    ) as HTMLInputElement;
    const batchIdInput = within(batchPanel).getByLabelText('Display ID b-new') as HTMLInputElement;
    expect(batchNameInput.value).toBe('New Monitor');
    fireEvent.change(batchNameInput, { target: { value: 'Temp Name' } });
    fireEvent.change(batchNameInput, { target: { value: 'New Monitor' } });
    fireEvent.change(batchIdInput, { target: { value: '' } });
    fireEvent.click(screen.getByTestId('probe-nav-workbench'));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();

    // ① 仅填 Display ID 不改名直接提交批量绑定（另一台空名候选默认回退 backend_id）
    fireEvent.change(batchIdInput, { target: { value: 'disp-c' } });
    expect(batchNameInput.value).toBe('New Monitor');
    fireEvent.change(within(batchPanel).getByLabelText('Display ID b-empty-name'), {
      target: { value: 'disp-d' },
    });
    fireEvent.click(within(batchPanel).getByRole('button', { name: 'Bind All Listed' }));

    await waitFor(() => {
      expect(batchBodies).toHaveLength(1);
    });
    expect(batchBodies[0].bindings).toEqual([
      { display_id: 'disp-c', name: 'New Monitor', backend_id: 'b-new' },
      { display_id: 'disp-d', name: 'b-empty-name', backend_id: 'b-empty-name' },
    ]);

    // ② cand.name === "" 侧栏一键纳管回退 backend_id 成功
    const emptyCandCard = document.querySelector(
      '[data-candidate-item="b-empty-name"]',
    ) as HTMLElement;
    fireEvent.click(within(emptyCandCard).getByRole('button', { name: 'One-Click Bind' }));
    await waitFor(() => {
      expect(quickBindBodies).toEqual([
        { backend_id: 'b-empty-name', name: 'b-empty-name', generation: 'gen-11' },
      ]);
    });
  });

  it('syncs local mutations into synced.draft while dirty and advances generation on Keep draft to avoid 409 deadlock', async () => {
    const listeners = new Map<string, Set<(ev: { name: string; data: unknown }) => void>>();
    window.wails = {
      Events: {
        On: <T = unknown>(event: string, cb: (ev: { name: string; data: T }) => void) => {
          const set = listeners.get(event) ?? new Set();
          const wrapped = cb as (ev: { name: string; data: unknown }) => void;
          set.add(wrapped);
          listeners.set(event, set);
          return () => {
            set.delete(wrapped);
          };
        },
      },
    };
    const emitResync = () => {
      for (const cb of Array.from(listeners.get('settings:history') ?? [])) {
        cb({ name: 'settings:history', data: { action: 'resync', revision: 99 } });
      }
    };

    let serverState = makeProbedState({
      generation: 'gen-10',
      can_scan: true,
      can_bind: true,
    });
    const scannedState = makeProbedState({
      generation: 'gen-11',
      can_scan: true,
      can_bind: true,
      candidates: [
        {
          backend_id: 'fresh-cand',
          name: 'Fresh Monitor',
          identity: { path: 'p-fresh' },
          claimed: false,
        },
      ],
    });
    const bindBatchBodies: Array<{ generation?: string; bindings: unknown[] }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(serverState);
      if (url === '/api/v1/displays/probe-all' && method === 'POST')
        return jsonResponse(serverState);
      if (url === '/api/v1/displays/scan' && method === 'POST') {
        serverState = scannedState;
        return jsonResponse(scannedState);
      }
      if (url === '/api/v1/displays/bind-batch' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          generation?: string;
          bindings: Array<{ display_id: string; name?: string; backend_id: string }>;
        };
        bindBatchBodies.push(body);
        if (body.generation !== serverState.generation) {
          return jsonResponse(
            { code: 'invalid_request', field: 'generation', message: 'Stale generation' },
            409,
          );
        }
        serverState = {
          ...serverState,
          generation: 'gen-13',
          displays: [
            ...serverState.displays,
            {
              id: body.bindings[0].display_id,
              name: body.bindings[0].name ?? 'Fresh Monitor',
              identity: { path: 'p-fresh' },
              match_status: 'matched',
              mapped_targets: [],
              calibrations: [],
            },
          ],
          candidates: serverState.candidates.map((c) => ({ ...c, claimed: true })),
        };
        return jsonResponse(serverState);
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
      expect(screen.getByTestId('add-port-form')).toBeTruthy();
    });

    // ① portName 脏态点击扫描返回新候选：立即渲染、不弹 remote-update-banner 且 portName 仍在
    const portNameInput = document.getElementById('port-name-input') as HTMLInputElement;
    fireEvent.change(portNameInput, { target: { value: 'Draft Port' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scan Displays' }));

    await waitFor(() => {
      expect(screen.getByText('Fresh Monitor')).toBeTruthy();
    });
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    expect(portNameInput.value).toBe('Draft Port');

    // ② 候选草稿脏态遇后台升代弹出横幅，点 Keep draft 后携带新 generation 一次成功且自定义名称/ID 未丢
    fireEvent.click(screen.getByText('Fresh Monitor'));
    const bindPanel = screen.getByTestId('candidate-bind-panel');
    const nameInput = within(bindPanel).getByLabelText('Display name') as HTMLInputElement;
    const idInput = within(bindPanel).getByLabelText('Display ID (optional)') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Custom Desk Screen' } });
    fireEvent.change(idInput, { target: { value: 'disp-custom' } });

    serverState = {
      ...serverState,
      generation: 'gen-12',
      input_schemes: [
        ...serverState.input_schemes,
        { id: 'in-remote-2', protocol: 'vcp', vcp_code: 0x60, value: 18 },
      ],
    };
    await act(async () => {
      emitResync();
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: 'Keep draft',
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    });
    expect(nameInput.value).toBe('Custom Desk Screen');
    expect(idInput.value).toBe('disp-custom');

    fireEvent.click(within(bindPanel).getByRole('button', { name: 'One-Click Bind' }));
    await waitFor(() => {
      expect(bindBatchBodies).toEqual([
        {
          confirmed: true,
          generation: 'gen-12',
          bindings: [
            { display_id: 'disp-custom', name: 'Custom Desk Screen', backend_id: 'fresh-cand' },
          ],
        },
      ]);
      expect(screen.getByRole('heading', { level: 2, name: 'Custom Desk Screen' })).toBeTruthy();
    });

    window.wails = undefined;
  });

  it('clears port form draft when switching to an unclaimed candidate so navigation is not blocked', async () => {
    const stateWithCandidate = makeProbedState({
      can_bind: true,
      candidates: [
        {
          backend_id: 'cand-1',
          name: 'Side Monitor',
          identity: { path: 'i2c-2' },
          claimed: false,
        },
      ],
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(stateWithCandidate);
      if (url === '/api/v1/displays/probe-all' && method === 'POST') {
        return jsonResponse(stateWithCandidate);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <NavAndWorkbenchProbe />
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('add-port-form')).toBeTruthy();
    });

    const portNameInput = document.getElementById('port-name-input') as HTMLInputElement;
    fireEvent.change(portNameInput, { target: { value: 'Temp Note' } });

    // 切向未纳管候选（不改候选输入），直接切页不得弹出未保存草稿守卫
    fireEvent.click(screen.getByText('Side Monitor'));
    await waitFor(() => {
      expect(screen.getByTestId('candidate-bind-panel')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('probe-nav-workbench'));
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();
  });

  it('prunes stale candidate drafts and falls back selection to configured display after remote claim on both Reload latest and Keep draft', async () => {
    const installResync = () => {
      const listeners = new Map<string, Set<(ev: { name: string; data: unknown }) => void>>();
      window.wails = {
        Events: {
          On: <T = unknown>(event: string, cb: (ev: { name: string; data: T }) => void) => {
            const set = listeners.get(event) ?? new Set();
            const wrapped = cb as (ev: { name: string; data: unknown }) => void;
            set.add(wrapped);
            listeners.set(event, set);
            return () => {
              set.delete(wrapped);
            };
          },
        },
      };
      return () => {
        for (const cb of Array.from(listeners.get('settings:history') ?? [])) {
          cb({ name: 'settings:history', data: { action: 'resync', revision: 77 } });
        }
      };
    };

    const runScenario = async (actionButtonLabel: 'Reload latest' | 'Keep draft') => {
      const emitResync = installResync();
      let serverState = makeProbedState({
        generation: 'gen-10',
        can_bind: true,
        candidates: [
          {
            backend_id: 'cand-1',
            name: 'Pending LG',
            identity: { path: 'i2c-9' },
            claimed: false,
          },
        ],
      });

      globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = typeof input === 'string' ? input : input.toString();
        const method = init?.method || 'GET';
        if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
        if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(serverState);
        if (url === '/api/v1/displays/probe-all' && method === 'POST') {
          return jsonResponse(serverState);
        }
        if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
        return jsonResponse({});
      }) as typeof fetch;

      render(
        <AppProvider initialPage="displays">
          <NavAndWorkbenchProbe />
          <DisplaysPage />
        </AppProvider>,
      );

      await waitFor(() => {
        expect(screen.getByText('Pending LG')).toBeTruthy();
      });

      fireEvent.click(screen.getByText('Pending LG'));
      const bindPanel = await screen.findByTestId('candidate-bind-panel');
      fireEvent.change(within(bindPanel).getByLabelText('Display name'), {
        target: { value: 'Renamed Pending LG' },
      });

      // 远端将 cand-1 纳管为 disp-2（claimed: true）并推送 resync
      serverState = makeProbedState({
        generation: 'gen-11',
        can_bind: true,
        displays: [
          ...serverState.displays,
          {
            id: 'disp-2',
            name: 'Claimed LG',
            identity: { path: 'i2c-9' },
            match_status: 'matched',
            mapped_targets: [],
            calibrations: [],
          },
        ],
        candidates: [
          {
            backend_id: 'cand-1',
            name: 'Pending LG',
            identity: { path: 'i2c-9' },
            claimed: true,
          },
        ],
      });
      await act(async () => {
        emitResync();
        await Promise.resolve();
      });
      await waitFor(() => {
        expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
      });

      fireEvent.click(
        within(screen.getByTestId('remote-update-banner')).getByRole('button', {
          name: actionButtonLabel,
        }),
      );

      await waitFor(() => {
        expect(screen.queryByTestId('remote-update-banner')).toBeNull();
        expect(screen.getByTestId('display-detail-header')).toBeTruthy();
        expect(screen.getByRole('heading', { level: 2, name: 'Dell U2723QE' })).toBeTruthy();
      });
      expect(screen.queryByText('No displays configured')).toBeNull();

      // 切页无幽灵脏态
      fireEvent.click(screen.getByTestId('probe-nav-workbench'));
      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();

      cleanup();
      window.wails = undefined;
    };

    await runScenario('Reload latest');
    await runScenario('Keep draft');
  });

  it('keeps dirty candidate draft and shows RemoteUpdateBanner when retrying from displays-stale-banner returns remote claim changes', async () => {
    const v1 = makeDisplaysState({
      connected: true,
      generation: 'gen-10',
      can_bind: true,
      candidates: [
        {
          backend_id: 'cand-retry',
          name: 'Pending LG',
          identity: { path: 'i2c-9' },
          claimed: false,
        },
      ],
    });
    const v2 = makeDisplaysState({
      connected: true,
      generation: 'gen-11',
      can_bind: true,
      displays: [
        ...v1.displays,
        {
          id: 'disp-remote',
          name: 'Remote Claimed LG',
          identity: { path: 'i2c-9' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
        },
      ],
      candidates: [
        {
          backend_id: 'cand-retry',
          name: 'Pending LG',
          identity: { path: 'i2c-9' },
          claimed: true,
        },
      ],
    });

    let getCount = 0;
    let probeCount = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && method === 'GET') {
        getCount += 1;
        if (getCount === 1) return jsonResponse(v1);
        if (getCount === 2)
          return jsonResponse({ error: 'temporary offline', code: 'transport' }, 503);
        return jsonResponse(v2);
      }
      if (url === '/api/v1/displays/probe-all' && method === 'POST') {
        probeCount += 1;
        return jsonResponse(probeCount === 1 ? v1 : v2);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <NavAndWorkbenchProbe />
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('Pending LG')).toBeTruthy();
    });

    // 选中未纳管候选并修改名称使页面进入脏态
    fireEvent.click(screen.getByText('Pending LG'));
    const bindPanel = await screen.findByTestId('candidate-bind-panel');
    const nameInput = within(bindPanel).getByLabelText('Display name') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Draft LG' } });

    // 断线再重连（initialLoadDoneRef 被置为 false），重连首拉返回 503 -> 真实呈现 displays-stale-banner
    fireEvent.click(screen.getByTestId('probe-go-offline'));
    await waitFor(() => {
      expect(screen.getByTestId('probe-wb-connected').textContent).toBe('false');
    });
    fireEvent.click(screen.getByTestId('probe-go-online'));
    const staleBanner = await screen.findByTestId('displays-stale-banner');

    // 点击 stale 横幅重试返回远端已纳管变更（v2）：不得静默覆写 activeConfigBase/选区，须暴露 RemoteUpdateBanner
    fireEvent.click(within(staleBanner).getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.queryByTestId('displays-stale-banner')).toBeNull();
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    const persistedPanel = screen.getByTestId('candidate-bind-panel');
    expect((within(persistedPanel).getByLabelText('Display name') as HTMLInputElement).value).toBe(
      'Draft LG',
    );
  });

  it('reuses buildRebindLookupContext consistently with getDisplayCandidatePlans', () => {
    const state = makeDisplaysState({
      can_bind: true,
      displays: [
        {
          id: 'disp-a',
          name: 'Display A',
          identity: { path: 'p-1' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
        },
        {
          id: 'disp-b',
          name: 'Display B',
          identity: { path: 'p-2' },
          match_status: 'matched',
          mapped_targets: [],
          calibrations: [],
        },
      ],
      candidates: [
        { backend_id: 'b-1', name: 'Cand 1', identity: { path: 'p-1' }, claimed: true },
        { backend_id: 'b-2', name: 'Cand 2', identity: { path: 'p-2' }, claimed: true },
      ],
    });
    const ctx = buildRebindLookupContext(state);
    expect(ctx.uniqueCandidateByPath.get('p-1')?.backend_id).toBe('b-1');
    expect(ctx.ownerByBackend.get('b-2')).toBe('disp-b');
    expect(getDisplayCandidatePlans(state.displays[0], state, ctx)).toEqual(
      getDisplayCandidatePlans(state.displays[0], state),
    );
  });

  it('binds aria-invalid and aria-describedby on #port-value-input when port validation fails', async () => {
    const serverState = makeDisplaysState();
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays') return jsonResponse(serverState);
      if (url === '/api/v1/displays/probe-all') return jsonResponse(serverState);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    const addForm = await screen.findByTestId('add-port-form');
    const valueInput = within(addForm).getByLabelText('Input Value') as HTMLInputElement;
    expect(valueInput.getAttribute('aria-invalid')).toBe('false');
    expect(valueInput.getAttribute('aria-describedby')).toBeNull();

    fireEvent.change(valueInput, { target: { value: '999999' } });
    fireEvent.click(within(addForm).getByRole('button', { name: 'Add & Save' }));

    await waitFor(() => {
      expect(valueInput.getAttribute('aria-invalid')).toBe('true');
      expect(valueInput.getAttribute('aria-describedby')).toBe('port-value-error');
    });
    const errorEl = document.getElementById('port-value-error');
    expect(errorEl).toBeTruthy();
    expect(errorEl?.getAttribute('role')).toBe('alert');
    expect(errorEl?.textContent).toContain('65535');
  });
});
