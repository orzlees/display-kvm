import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ToastViewport } from '../../components/ui';
import { AppProvider, useApp, useToast } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type { BootstrapResponse, DiagnosticsStateResponse } from '../../types/api';
import { DiagnosticsPage } from '../DiagnosticsPage';

function TestToastHost() {
  const { toasts, dismissToast } = useToast();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} />;
}

function StopTrigger() {
  const { stopDaemon } = useApp();
  return (
    <button type="button" data-testid="test-stop-daemon" onClick={() => void stopDaemon()}>
      Stop
    </button>
  );
}

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'tok-diag',
    platform: 'linux',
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
  };
}

function makeDiagnosticsState(): DiagnosticsStateResponse {
  return {
    platform: 'linux',
    connected: true,
    generation: 'gen-diag-1',
    health: 'healthy',
    capabilities: [
      { kind: 'usb_added', available: true, filter_fields: ['source', 'usb.vendor_id'] },
      {
        kind: 'resume',
        available: false,
        reason: 'logind D-Bus permission denied',
        filter_fields: ['source'],
      },
    ],
    timer: {
      configured: true,
      running: true,
      resume_available: false,
      skip_guaranteed: false,
      reason: 'resume unavailable',
    },
    displays: [{ id: 'disp-1', name: 'Studio Display' }],
    per_display: {},
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('DiagnosticsPage', () => {
  const originalFetch = globalThis.fetch;
  const originalCreateObjectURL = URL.createObjectURL;
  const originalRevokeObjectURL = URL.revokeObjectURL;

  beforeEach(() => {
    setToken('tok-diag');
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    URL.createObjectURL = originalCreateObjectURL;
    URL.revokeObjectURL = originalRevokeObjectURL;
    vi.restoreAllMocks();
  });

  it('runs backend and per-display diagnostics, expands raw details, and exports sanitized report via native Save As dialog', async () => {
    const runBodies: unknown[] = [];
    const exportBodies: Array<Record<string, unknown>> = [];

    const createObjectUrlSpy = vi.fn(() => 'blob:mock-diag');
    const revokeObjectUrlSpy = vi.fn();
    URL.createObjectURL = createObjectUrlSpy;
    URL.revokeObjectURL = revokeObjectUrlSpy;
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click');

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/diagnostics') return jsonResponse(makeDiagnosticsState());
      if (url === '/api/v1/diagnostics/run' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { display_id?: string };
        runBodies.push(body);
        if (!body.display_id) {
          return jsonResponse({
            scope: 'backend',
            generation: 'gen-diag-1',
            backend: {
              Available: true,
              Devices: [{ backend_id: 'i2c-1', name: 'Studio Display', identity: {} }],
              Issue: null,
              Note: 'ddcutil 2.2.7 ready',
            },
            capabilities: makeDiagnosticsState().capabilities,
            timer: makeDiagnosticsState().timer,
            ran_at: '2026-12-01T11:00:00Z',
          });
        }
        return jsonResponse({
          scope: 'display',
          generation: 'gen-diag-1',
          display_id: 'disp-1',
          diagnostic: {
            Display: { id: 'disp-1', name: 'Studio Display', identity: {} },
            Candidates: [],
            BackendIssue: null,
            IdentityIssue: null,
            Capabilities: { protocols: ['vcp'], can_read_input: true },
            CapabilityIssue: null,
            Observation: { value: 15, observed_at: '2026-12-01T11:00:05Z' },
            ObservationIssue: null,
            InputConfidence: 'readback',
            CanCalibrate: true,
            Note: 'DDC readback verified',
          },
          ran_at: '2026-12-01T11:00:05Z',
        });
      }
      if (url === '/api/v1/diagnostics/export' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body || '{}')) as Record<string, unknown>;
        exportBodies.push(body);
        return jsonResponse({
          saved: true,
          canceled: false,
          path: '/Users/test/Desktop/displaykvm-diagnostics-20261206-120000.json',
          bytes: 1024,
          filename: 'displaykvm-diagnostics-20261206-120000.json',
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('Linux · ddcutil + i2c + udev + logind')).toBeTruthy();
      expect(screen.getByText('logind D-Bus permission denied')).toBeTruthy();
    });

    // 1. 触发后台整体诊断
    fireEvent.click(screen.getByRole('button', { name: 'Run Backend Diagnostics' }));
    await waitFor(() => {
      expect(screen.getByText('ddcutil 2.2.7 ready')).toBeTruthy();
    });

    // 2. 触发单屏诊断并展开结构化原始详情
    fireEvent.click(screen.getByRole('button', { name: 'Diagnose Display' }));
    await waitFor(() => {
      expect(screen.getByText('DDC readback verified')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Raw Details' }));
    expect(screen.getByText(/"InputConfidence": "readback"/)).toBeTruthy();

    // 3. 调用原生另存为接口导出脱敏 JSON 报告，严禁走浏览器 Blob 下载
    fireEvent.click(screen.getByRole('button', { name: 'Export Sanitized Report' }));
    await waitFor(() => {
      expect(exportBodies).toHaveLength(1);
      expect(
        screen.getByText('/Users/test/Desktop/displaykvm-diagnostics-20261206-120000.json'),
      ).toBeTruthy();
    });
    expect(String(exportBodies[0].filename)).toMatch(/^displaykvm-diagnostics-\d{8}-\d{6}\.json$/);
    expect(anchorClickSpy).not.toHaveBeenCalled();
    expect(createObjectUrlSpy).not.toHaveBeenCalled();
    expect(revokeObjectUrlSpy).not.toHaveBeenCalled();
    expect(runBodies).toEqual([
      { generation: 'gen-diag-1' },
      { generation: 'gen-diag-1', display_id: 'disp-1' },
    ]);
  });

  it('surfaces canceled and error feedback cleanly when native diagnostics Save As cancels or fails', async () => {
    let callNum = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/diagnostics') return jsonResponse(makeDiagnosticsState());
      if (url === '/api/v1/diagnostics/export' && init?.method === 'POST') {
        callNum += 1;
        if (callNum === 1) {
          return jsonResponse({ saved: false, canceled: true });
        }
        return jsonResponse({ error: 'Native save dialog unavailable', code: 'unsupported' }, 501);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Export Sanitized Report' })).toBeTruthy();
    });

    // 用户取消另存为对话框
    fireEvent.click(screen.getByRole('button', { name: 'Export Sanitized Report' }));
    await waitFor(() => {
      expect(screen.getByText('Diagnostics export canceled.')).toBeTruthy();
    });

    // 原生对话框报错时展示明确错误提示
    fireEvent.click(screen.getByRole('button', { name: 'Export Sanitized Report' }));
    await waitFor(() => {
      expect(screen.getByText('Native save dialog unavailable')).toBeTruthy();
    });
  });

  it('shows offline state with start daemon action when disconnected and reloads diagnostics when daemon starts', async () => {
    let daemonOnline = false;
    let diagFetches = 0;
    let startCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        const boot = makeBootstrap();
        boot.daemon.connected = daemonOnline;
        boot.workbench.view.connected = daemonOnline;
        return jsonResponse(boot);
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        startCalls += 1;
        daemonOnline = true;
        return jsonResponse(makeBootstrap().workbench);
      }
      if (url === '/api/v1/daemon/stop' && init?.method === 'POST') {
        daemonOnline = false;
        return jsonResponse({
          stopped: true,
          daemon: { connected: false, connecting: false, busy: false, message: 'Offline' },
        });
      }
      if (url === '/api/v1/diagnostics') {
        diagFetches += 1;
        return jsonResponse(makeDiagnosticsState());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <StopTrigger />
        <DiagnosticsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('后台服务已停止')).toBeTruthy();
      expect(screen.getByRole('button', { name: '一键启动后台服务' })).toBeTruthy();
    });
    expect(diagFetches).toBe(0);

    fireEvent.click(screen.getByRole('button', { name: '一键启动后台服务' }));
    await waitFor(() => {
      expect(startCalls).toBe(1);
      expect(diagFetches).toBe(1);
      expect(screen.getByText('Linux · ddcutil + i2c + udev + logind')).toBeTruthy();
    });

    // 在线期间手动停止后台后立即切换为离线视图，不残留旧在线诊断卡片
    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.queryByText('Linux · ddcutil + i2c + udev + logind')).toBeNull();
      expect(screen.getByRole('button', { name: '一键启动后台服务' })).toBeTruthy();
    });
  });
});
