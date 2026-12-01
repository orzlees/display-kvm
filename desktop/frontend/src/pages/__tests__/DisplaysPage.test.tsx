// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type { BootstrapResponse, DisplaysStateResponse, HardwareDiagnostic } from '../../types/api';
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

function makeDiagnostic(): HardwareDiagnostic {
  return {
    Display: {
      id: 'disp-main',
      name: 'Dell U2723QE',
      identity: { manufacturer: 'DEL', serial: 'SN-1001' },
    },
    Candidates: null,
    BackendIssue: null,
    IdentityIssue: null,
    Capabilities: { protocols: ['vcp', 'lg_input_alt'], can_read_input: true },
    CapabilityIssue: null,
    Observation: { value: 15, observed_at: '2026-12-01T10:00:00Z' },
    ObservationIssue: null,
    InputConfidence: 'readback',
    CanCalibrate: true,
    Note: '',
  };
}

describe('DisplaysPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('');
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('scans candidates, refuses auto-merge on ambiguous display, and completes manual bind with 2-phase commit modal', async () => {
    const initialState = makeDisplaysState();
    const scannedState = makeDisplaysState({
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
    const preparedState = makeDisplaysState({
      ...scannedState,
      commit: {
        id: 'commit-bind-1',
        kind: 'prepare_config',
        phase: 'accepted',
        prepared_generation: 'gen-10',
        saved: null,
        effective: null,
        can_apply: true,
        can_query: true,
      },
    });
    const appliedState = makeDisplaysState({
      ...scannedState,
      commit: {
        id: 'commit-bind-1',
        kind: 'prepare_config',
        phase: 'applied',
        prepared_generation: 'gen-10',
        saved: true,
        effective: true,
        can_apply: false,
        can_query: true,
      },
    });

    const bindBodies: unknown[] = [];
    const applyBodies: unknown[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(initialState);
      }
      if (url === '/api/v1/displays/scan' && init?.method === 'POST') {
        return jsonResponse(scannedState);
      }
      if (url === '/api/v1/displays/bind' && init?.method === 'POST') {
        bindBodies.push(JSON.parse(String(init.body)));
        return jsonResponse(preparedState);
      }
      if (url === '/api/v1/displays/commit/apply' && init?.method === 'POST') {
        applyBodies.push(JSON.parse(String(init.body)));
        return jsonResponse(appliedState);
      }
      if (url === '/api/v1/refresh') {
        return jsonResponse(makeBootstrap().workbench);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 2, name: 'Dell U2723QE' })).toBeTruthy();
    });

    // 验证歧义显示器显示告警，不自动合并
    fireEvent.click(screen.getByText('Dual Identical Monitor'));
    expect(screen.getByText(/Multiple identical monitors matched/)).toBeTruthy();

    // 扫描物理显示器
    fireEvent.click(screen.getByRole('button', { name: 'Scan Displays' }));
    await waitFor(() => {
      expect(screen.getByText('LG UltraFine')).toBeTruthy();
    });

    // 选中候选设备并手动确认绑定
    fireEvent.click(screen.getByText('LG UltraFine'));
    const bindPanel = screen.getByTestId('candidate-bind-panel');
    const nameInput = within(bindPanel).getByLabelText('Display Name') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Side LG 5K' } });
    fireEvent.click(within(bindPanel).getByRole('checkbox'));
    fireEvent.click(within(bindPanel).getByRole('button', { name: 'Prepare Binding' }));

    // 弹出两阶段提交确认 Modal
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('commit-bind-1')).toBeTruthy();

    const applyBtn = within(dialog).getByRole('button', { name: 'Confirm & Apply' }) as HTMLButtonElement;
    expect(applyBtn.disabled).toBe(true);
    fireEvent.click(within(dialog).getByRole('checkbox'));
    expect(applyBtn.disabled).toBe(false);
    fireEvent.click(applyBtn);

    await waitFor(() => {
      expect(bindBodies).toEqual([
        {
          generation: 'gen-10',
          name: 'Side LG 5K',
          backend_id: 'dev-new-99',
          confirmed: true,
        },
      ]);
      expect(applyBodies).toEqual([
        {
          generation: 'gen-10',
          commit_id: 'commit-bind-1',
          confirmed: true,
        },
      ]);
    });
  });

  it('supports presets, custom standard VCP code (non-0x60), LG native protocol, and calibration 2-phase commit', async () => {
    const initialState = makeDisplaysState();
    const inspectedState = makeDisplaysState({ diagnostic: makeDiagnostic() });
    const calSessionState = makeDisplaysState({
      diagnostic: makeDiagnostic(),
      calibration: {
        session: {
          id: 'cal-sess-1',
          kind: 'calibration',
          generation: 'gen-10',
          expires_at: '2026-12-01T11:00:00Z',
        },
        evidence: {
          display_id: 'disp-main',
          target_id: 'tgt-work',
          port_name: 'HDMI 2 Custom',
          scheme: { id: 'in-custom', protocol: 'vcp', vcp_code: 0xf4, value: 18 },
          basis: 'manual',
        },
        can_save: true,
      },
    });
    const preparedCommitState = makeDisplaysState({
      ...calSessionState,
      commit: {
        id: 'commit-cal-7',
        kind: 'prepare_calibration',
        phase: 'accepted',
        prepared_generation: 'gen-10',
        saved: null,
        effective: null,
        can_apply: true,
        can_query: true,
      },
    });

    const beginPayloads: unknown[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(initialState);
      }
      if (url === '/api/v1/displays/disp-main/inspect') {
        return jsonResponse({ diagnostic: makeDiagnostic(), state: inspectedState });
      }
      if (url === '/api/v1/displays/disp-main/calibration/begin') {
        beginPayloads.push(JSON.parse(String(init?.body)));
        return jsonResponse(calSessionState);
      }
      if (url === '/api/v1/displays/calibration/prepare') {
        return jsonResponse(preparedCommitState);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Inspect Display' }).length).toBeGreaterThan(0);
    });

    // 读取诊断解锁校准表单
    fireEvent.click(screen.getAllByRole('button', { name: 'Inspect Display' })[0]);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /HDMI 2/ })).toBeTruthy();
    });

    // 点击快捷输入口预设 HDMI 2，然后修改为自定义非 0x60 VCP 特性码 0xF4
    fireEvent.click(screen.getByRole('button', { name: /HDMI 2/ }));
    const vcpCodeInput = screen.getByLabelText('VCP Feature Code') as HTMLInputElement;
    expect(vcpCodeInput.value).toBe('0x60');
    fireEvent.change(vcpCodeInput, { target: { value: '0xF4' } });

    const portInput = screen.getByLabelText('Port / Input Name') as HTMLInputElement;
    fireEvent.change(portInput, { target: { value: 'HDMI 2 Custom' } });

    fireEvent.click(screen.getByRole('button', { name: 'Preview Calibration' }));

    await waitFor(() => {
      expect(beginPayloads).toHaveLength(1);
      expect(beginPayloads[0]).toEqual({
        generation: 'gen-10',
        port_name: 'HDMI 2 Custom',
        protocol: 'vcp',
        vcp_code: 0xf4,
        value: 18,
      });
      expect(screen.getByTestId('calibration-preview-card')).toBeTruthy();
    });

    // 切换至 LG Native 协议验证不附带 vcp_code
    fireEvent.click(screen.getByRole('radio', { name: 'LG Native Alt' }));
    expect(screen.queryByLabelText('VCP Feature Code')).toBeNull();
    fireEvent.change(screen.getByLabelText('Input Value'), { target: { value: '0xD0' } });
    fireEvent.click(screen.getByRole('button', { name: 'Preview Calibration' }));
    await waitFor(() => {
      expect(beginPayloads).toHaveLength(2);
      expect(beginPayloads[1]).toEqual({
        generation: 'gen-10',
        port_name: 'HDMI 2 Custom',
        protocol: 'lg_input_alt',
        value: 0xd0,
      });
    });

    // 确认校准预览并进入两阶段提交确认弹窗
    const previewCard = screen.getByTestId('calibration-preview-card');
    fireEvent.click(within(previewCard).getByRole('checkbox'));
    fireEvent.click(within(previewCard).getByRole('button', { name: 'Prepare Commit' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('commit-cal-7')).toBeTruthy();
  });

  it('runs safe trial, steps forward, stops in one click, and records manual picture confirmation', async () => {
    const initialState = makeDisplaysState();
    const trialStarted = makeDisplaysState({
      trial: {
        session: {
          id: 'trial-sess-1',
          kind: 'trial',
          generation: 'gen-10',
          expires_at: '2026-12-01T11:00:00Z',
        },
        progress: { Next: 0, Total: 1, Running: false, Stopped: false, Results: [], Warning: '' },
        running: false,
        uncertain: false,
        can_step: true,
        can_stop: true,
        observed: {},
      },
    });
    const trialStepped = makeDisplaysState({
      trial: {
        ...trialStarted.trial!,
        progress: {
          Next: 1,
          Total: 1,
          Running: false,
          Stopped: false,
          Warning: '',
          Results: [
            {
              request_id: 'trial-req-1',
              displays: [
                {
                  display_id: 'disp-main',
                  state: 'sent',
                  desired_value: 15,
                  sent_at: '2026-12-01T10:02:00Z',
                  observation: { value: 0, observed_at: '2026-12-01T10:02:01Z' },
                },
              ],
            },
          ],
        },
        can_step: false,
        can_stop: true,
      },
    });
    const trialStopped = makeDisplaysState({
      trial: {
        ...trialStepped.trial!,
        progress: { ...trialStepped.trial!.progress, Stopped: true },
        can_stop: false,
      },
    });
    const trialConfirmed = makeDisplaysState({
      trial: {
        ...trialStopped.trial!,
        observed: { 'trial-req-1/disp-main': true },
      },
    });

    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays') return jsonResponse(initialState);
      if (url === '/api/v1/displays/disp-main/trial/start') return jsonResponse(trialStarted);
      if (url === '/api/v1/displays/trial/step') return jsonResponse(trialStepped);
      if (url === '/api/v1/displays/trial/stop') return jsonResponse(trialStopped);
      if (url === '/api/v1/displays/trial/confirm') return jsonResponse(trialConfirmed);
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('radio', { name: 'Safe Trial' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('radio', { name: 'Safe Trial' }));
    const trialPanel = screen.getByTestId('trial-panel');
    fireEvent.click(within(trialPanel).getByRole('checkbox'));
    fireEvent.click(within(trialPanel).getByRole('button', { name: 'Prepare Trial' }));

    await waitFor(() => {
      expect(screen.getByTestId('active-trial-card')).toBeTruthy();
    });

    // 发送下一步
    fireEvent.click(screen.getByRole('button', { name: 'Send Next Step' }));
    await waitFor(() => {
      expect(screen.getByText(/read=0/)).toBeTruthy();
    });

    // 一键停止试切
    fireEvent.click(screen.getByRole('button', { name: 'Stop Trial' }));
    await waitFor(() => {
      expect(screen.getByText('Stopped')).toBeTruthy();
    });

    // 确认看到目标画面
    fireEvent.click(screen.getByRole('button', { name: 'I saw the target picture' }));
    await waitFor(() => {
      expect(screen.getByText('Picture Confirmed')).toBeTruthy();
    });
  });

  it('automatically reconnects and queries commit after apply returns phase=applying without replaying apply', async () => {
    const preparedState = makeDisplaysState({
      commit: {
        id: 'commit-rot-1',
        kind: 'prepare_config',
        phase: 'accepted',
        prepared_generation: 'gen-10',
        saved: null,
        effective: null,
        can_apply: true,
        can_query: true,
      },
    });
    const applyingDisconnectedState = makeDisplaysState({
      connected: false,
      commit: {
        id: 'commit-rot-1',
        kind: 'prepare_config',
        phase: 'applying',
        prepared_generation: 'gen-10',
        saved: true,
        effective: null,
        can_apply: false,
        can_query: true,
      },
    });
    const appliedState = makeDisplaysState({
      connected: true,
      generation: 'gen-11',
      commit: {
        id: 'commit-rot-1',
        kind: 'prepare_config',
        phase: 'applied',
        prepared_generation: 'gen-10',
        effective_generation: 'gen-11',
        saved: true,
        effective: true,
        can_apply: false,
        can_query: true,
      },
    });
    const reloadedState = makeDisplaysState({
      connected: true,
      generation: 'gen-11',
      commit: undefined,
    });

    let applyCalls = 0;
    let reconnectCalls = 0;
    let queryCalls = 0;
    let committed = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/displays' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(committed ? reloadedState : preparedState);
      }
      if (url === '/api/v1/displays/commit/apply' && init?.method === 'POST') {
        applyCalls++;
        return jsonResponse(applyingDisconnectedState);
      }
      if (url === '/api/v1/reconnect' && init?.method === 'POST') {
        reconnectCalls++;
        if (reconnectCalls === 1) {
          return jsonResponse({ code: 'daemon_unavailable', error: 'restarting' }, 503);
        }
        return jsonResponse(makeBootstrap().workbench);
      }
      if (url === '/api/v1/displays/commit/query' && init?.method === 'POST') {
        queryCalls++;
        committed = true;
        return jsonResponse(appliedState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="displays">
        <DisplaysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Review & Apply' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply' }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('checkbox'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Confirm & Apply' }));

    await waitFor(
      () => {
        expect(screen.queryByRole('dialog')).toBeNull();
      },
      { timeout: 4000 },
    );

    expect(applyCalls).toBe(1);
    expect(reconnectCalls).toBe(2);
    expect(queryCalls).toBe(1);
    // 重连并刷新后绝不停留在 Service Offline 页面
    expect(screen.queryByText('Service Offline')).toBeNull();
  });
});
