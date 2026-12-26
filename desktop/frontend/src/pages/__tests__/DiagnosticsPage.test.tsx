import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import enLocale from '../../../../i18n/locales/en.json';
import { ToastViewport } from '../../components/ui';
import { AppProvider, useApp, useToast } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  DiagnosticsHealth,
  DiagnosticsStateResponse,
  HardwareDiagnostic,
} from '../../types/api';
import { DiagnosticsPage } from '../DiagnosticsPage';
import { deriveDiagnosticsHealth, hasDisplayIssues, healthBadgeTone } from '../diagnostics/health';

const REAL_EN_MESSAGES = enLocale as Record<string, string>;
const VALID_HEALTH_ENUM: DiagnosticsHealth[] = ['healthy', 'degraded', 'disconnected'];

function TestToastHost() {
  const { toasts, dismissToast } = useToast();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} />;
}

function DaemonControls() {
  const { stopDaemon, startDaemon } = useApp();
  return (
    <div>
      <button type="button" data-testid="test-stop-daemon" onClick={() => void stopDaemon()}>
        Stop
      </button>
      <button type="button" data-testid="test-start-daemon" onClick={() => void startDaemon()}>
        Start
      </button>
    </div>
  );
}

function createDeferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function makeBootstrap(connected = true): BootstrapResponse {
  return {
    token: 'tok-diag',
    platform: 'linux',
    theme: 'light',
    language: { preference: 'en', locale: 'en', revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: { preference: 'en', locale: 'en', revision: 1, messages: REAL_EN_MESSAGES },
    daemon: {
      connected,
      connecting: false,
      busy: false,
      message: connected ? 'Connected' : 'Offline',
    },
    workbench: {
      view: {
        generation: 1,
        revision: 1,
        connected,
        connecting: false,
        busy: false,
        connectionMessage: connected ? 'Connected' : 'Offline',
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

function makeDiagnostic(overrides: Partial<HardwareDiagnostic> = {}): HardwareDiagnostic {
  return {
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
    ...overrides,
  };
}

function makeDiagnosticsState(
  overrides: Partial<DiagnosticsStateResponse> = {},
): DiagnosticsStateResponse {
  return {
    platform: 'linux',
    connected: true,
    generation: 'gen-diag-1',
    health: 'healthy',
    can_save_file: true,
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
    ...overrides,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('diagnostics health helpers', () => {
  it('treats ObservationIssue alone as a display issue and keeps health strictly within DTO enum', () => {
    expect(hasDisplayIssues(makeDiagnostic())).toBe(false);
    expect(
      hasDisplayIssues(
        makeDiagnostic({ BackendIssue: { code: 'backend_unavailable', message: 'backend fail' } }),
      ),
    ).toBe(true);
    expect(
      hasDisplayIssues(
        makeDiagnostic({ IdentityIssue: { code: 'identity_ambiguous', message: 'identity fail' } }),
      ),
    ).toBe(true);
    expect(
      hasDisplayIssues(
        makeDiagnostic({
          CapabilityIssue: { code: 'unsupported_operation', message: 'capability fail' },
        }),
      ),
    ).toBe(true);
    expect(
      hasDisplayIssues(
        makeDiagnostic({ ObservationIssue: { code: 'timeout', message: 'readback timeout' } }),
      ),
    ).toBe(true);

    const cases: Array<{
      state: Pick<DiagnosticsStateResponse, 'connected' | 'error' | 'backend' | 'per_display'>;
      expected: DiagnosticsHealth;
    }> = [
      {
        state: { connected: false, per_display: {} },
        expected: 'disconnected',
      },
      {
        state: {
          connected: true,
          error: { code: 'internal', message: 'snapshot failed', detail: 'snapshot detail' },
          per_display: {},
        },
        expected: 'degraded',
      },
      {
        state: {
          connected: true,
          backend: { Available: false, Devices: [], Issue: null, Note: '' },
          per_display: {},
        },
        expected: 'degraded',
      },
      {
        state: {
          connected: true,
          backend: {
            Available: true,
            Devices: [],
            Issue: { code: 'internal', message: 'probe err' },
            Note: '',
          },
          per_display: {},
        },
        expected: 'degraded',
      },
      {
        state: {
          connected: true,
          per_display: {
            'disp-1': makeDiagnostic({
              ObservationIssue: { code: 'timeout', message: 'readback timeout' },
            }),
          },
        },
        expected: 'degraded',
      },
      {
        state: {
          connected: true,
          backend: { Available: true, Devices: [], Issue: null, Note: '' },
          per_display: { 'disp-1': makeDiagnostic() },
        },
        expected: 'healthy',
      },
    ];

    for (const c of cases) {
      const actual = deriveDiagnosticsHealth(c.state);
      expect(VALID_HEALTH_ENUM).toContain(actual);
      expect(actual).toBe(c.expected);
    }

    expect(healthBadgeTone('healthy')).toBe('success');
    expect(healthBadgeTone('degraded', false)).toBe('warning');
    expect(healthBadgeTone('degraded', true)).toBe('danger');
    expect(healthBadgeTone('disconnected')).toBe('danger');
  });
});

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

  it('uses distinct semantic i18n keys, runs backend/display checks, expands raw details, and exports via native Save As', async () => {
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
          diagnostic: makeDiagnostic(),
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
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.service_status'])).toBeTruthy();
      expect(screen.getByText('Linux · ddcutil + i2c + udev + logind')).toBeTruthy();
      expect(screen.getByText('logind D-Bus permission denied')).toBeTruthy();
    });

    // 1. 后台诊断：验证独立键 diagnostics.detected_devices 与 toast 键无碰撞
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.run_backend'] }),
    );
    await waitFor(() => {
      expect(screen.getByText('ddcutil 2.2.7 ready')).toBeTruthy();
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.detected_devices'])).toBeTruthy();
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.toast.backend_done'])).toBeTruthy();
    });

    // 2. 单屏诊断：验证独立 toast 键与独立 raw details 按钮键
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.run_display'] }),
    );
    await waitFor(() => {
      expect(screen.getByText('DDC readback verified')).toBeTruthy();
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.toast.display_done'])).toBeTruthy();
    });

    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.raw_details_display'] }),
    );
    expect(screen.getByText(/"InputConfidence": "readback"/)).toBeTruthy();

    fireEvent.click(
      screen.getByRole('button', {
        name: new RegExp(REAL_EN_MESSAGES['diagnostics.raw_details_backend']),
      }),
    );
    expect(screen.getByText(/"generation": "gen-diag-1"/)).toBeTruthy();

    // 3. 原生另存为导出，不走浏览器 Blob 下载
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.export_bundle'] }),
    );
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

  it('preserves degraded health when backend check succeeds while ObservationIssue or top-level error remains', async () => {
    let phase: 'obs' | 'err' = 'obs';
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/diagnostics') {
        if (phase === 'obs') {
          return jsonResponse(
            makeDiagnosticsState({
              health: 'healthy',
              displays: [
                {
                  id: 'disp-very-long-identifier-0123456789abcdefghijklmnopqrstuvwxyz',
                  name: 'Main Monitor',
                },
              ],
              per_display: {
                'disp-very-long-identifier-0123456789abcdefghijklmnopqrstuvwxyz': makeDiagnostic({
                  ObservationIssue: { code: 'timeout', message: 'VCP 0x60 readback timed out' },
                }),
              },
            }),
          );
        }
        return jsonResponse(
          makeDiagnosticsState({
            health: 'healthy',
            error: {
              code: 'daemon_unavailable',
              message: 'Management snapshot unavailable',
              detail: 'management snapshot timeout',
            },
            per_display: {},
          }),
        );
      }
      if (url === '/api/v1/diagnostics/run' && init?.method === 'POST') {
        return jsonResponse({
          scope: 'backend',
          generation: 'gen-diag-1',
          backend: { Available: true, Devices: [], Issue: null, Note: 'backend ok' },
          capabilities: makeDiagnosticsState().capabilities,
          timer: makeDiagnosticsState().timer,
          ran_at: '2026-12-01T11:05:00Z',
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { unmount } = render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    const longId = 'disp-very-long-identifier-0123456789abcdefghijklmnopqrstuvwxyz';
    await waitFor(() => {
      expect(screen.getByText(/VCP 0x60 readback timed out/)).toBeTruthy();
    });

    // 长屏 ID、Readback tabular-nums 与单屏报错 role="alert"
    const idNode = screen.getByText(longId);
    expect(idNode.className).toContain('min-w-0');
    expect(idNode.className).toContain('break-all');
    const readbackBadge = screen.getByText(/Readback: 15/);
    expect(readbackBadge.className).toContain('tabular-nums');
    const alerts = screen.getAllByRole('alert');
    expect(alerts.some((el) => el.textContent?.includes('VCP 0x60 readback timed out'))).toBe(true);

    // 后端探测成功后，仅存在 ObservationIssue 仍保持 Degraded
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.run_backend'] }),
    );
    await waitFor(() => {
      expect(screen.getByText('backend ok')).toBeTruthy();
    });
    expect(
      screen.getAllByText(REAL_EN_MESSAGES['diagnostics.health.degraded']).length,
    ).toBeGreaterThanOrEqual(2);
    expect(screen.queryByText(REAL_EN_MESSAGES['diagnostics.health.healthy'])).toBeNull();
    unmount();

    // 顶层 state.error 存在时，后端探测成功同样不可覆盖为 Healthy
    phase = 'err';
    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );
    await waitFor(() => {
      expect(screen.getByText('Management snapshot unavailable')).toBeTruthy();
    });
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.run_backend'] }),
    );
    await waitFor(() => {
      expect(screen.getByText('backend ok')).toBeTruthy();
    });
    expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.health.degraded'])).toBeTruthy();
    expect(screen.queryByText(REAL_EN_MESSAGES['diagnostics.health.healthy'])).toBeNull();
  });

  it('disables export with accessible hint when can_save_file is false and surfaces cancel/error cleanly when enabled', async () => {
    let canSave = false;
    let exportCalls = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/diagnostics') {
        return jsonResponse(makeDiagnosticsState({ can_save_file: canSave }));
      }
      if (url === '/api/v1/diagnostics/export' && init?.method === 'POST') {
        exportCalls += 1;
        if (exportCalls === 1) return jsonResponse({ saved: false, canceled: true });
        return jsonResponse({ error: 'Native save dialog unavailable', code: 'unsupported' }, 501);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { unmount } = render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await screen.findByText(REAL_EN_MESSAGES['diagnostics.service_status']);
    const disabledBtn = screen.getByRole('button', {
      name: REAL_EN_MESSAGES['diagnostics.export_bundle'],
    }) as HTMLButtonElement;
    expect(disabledBtn.disabled).toBe(true);
    expect(disabledBtn.getAttribute('title')).toBe(
      REAL_EN_MESSAGES['diagnostics.export_unavailable'],
    );
    const describedBy = disabledBtn.getAttribute('aria-describedby') ?? '';
    expect(describedBy).toBeTruthy();
    expect(document.getElementById(describedBy)?.textContent).toBe(
      REAL_EN_MESSAGES['diagnostics.export_unavailable'],
    );
    fireEvent.click(disabledBtn);
    expect(exportCalls).toBe(0);
    unmount();

    canSave = true;
    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );
    const enabledBtn = await screen.findByRole('button', {
      name: REAL_EN_MESSAGES['diagnostics.export_bundle'],
    });
    await waitFor(() => {
      expect((enabledBtn as HTMLButtonElement).disabled).toBe(false);
    });
    fireEvent.click(enabledBtn);
    await waitFor(() => {
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.export_canceled'])).toBeTruthy();
    });
    fireEvent.click(enabledBtn);
    await waitFor(() => {
      expect(screen.getByText('Native save dialog unavailable')).toBeTruthy();
    });
  });

  it('mutually excludes refresh, export, backend run, and display run while any action is in flight', async () => {
    const backendDeferred = createDeferred<Response>();
    const exportDeferred = createDeferred<Response>();
    const displayDeferred = createDeferred<Response>();
    let runCall = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/diagnostics') return jsonResponse(makeDiagnosticsState());
      if (url === '/api/v1/diagnostics/run' && init?.method === 'POST') {
        runCall += 1;
        return runCall === 1 ? backendDeferred.promise : displayDeferred.promise;
      }
      if (url === '/api/v1/diagnostics/export' && init?.method === 'POST') {
        return exportDeferred.promise;
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    const refreshBtn = (await screen.findByRole('button', {
      name: REAL_EN_MESSAGES['common.refresh'],
    })) as HTMLButtonElement;
    const exportBtn = screen.getByRole('button', {
      name: REAL_EN_MESSAGES['diagnostics.export_bundle'],
    }) as HTMLButtonElement;
    const backendBtn = screen.getByRole('button', {
      name: REAL_EN_MESSAGES['diagnostics.run_backend'],
    }) as HTMLButtonElement;
    const displayBtn = (await screen.findByRole('button', {
      name: REAL_EN_MESSAGES['diagnostics.run_display'],
    })) as HTMLButtonElement;

    const assertAllDisabled = (expected: boolean) => {
      expect(refreshBtn.disabled).toBe(expected);
      expect(exportBtn.disabled).toBe(expected);
      expect(backendBtn.disabled).toBe(expected);
      expect(displayBtn.disabled).toBe(expected);
    };

    fireEvent.click(backendBtn);
    await waitFor(() => assertAllDisabled(true));
    backendDeferred.resolve(
      jsonResponse({
        scope: 'backend',
        generation: 'gen-diag-1',
        backend: { Available: true, Devices: [], Issue: null, Note: 'done-backend' },
        capabilities: [],
        timer: makeDiagnosticsState().timer,
        ran_at: '2026-12-01T11:00:00Z',
      }),
    );
    await waitFor(() => assertAllDisabled(false));

    fireEvent.click(exportBtn);
    await waitFor(() => assertAllDisabled(true));
    exportDeferred.resolve(jsonResponse({ saved: true, canceled: false, path: '/tmp/a.json' }));
    await waitFor(() => assertAllDisabled(false));

    fireEvent.click(displayBtn);
    await waitFor(() => assertAllDisabled(true));
    displayDeferred.resolve(
      jsonResponse({
        scope: 'display',
        generation: 'gen-diag-1',
        display_id: 'disp-1',
        diagnostic: makeDiagnostic({ Note: 'done-display' }),
        ran_at: '2026-12-01T11:00:05Z',
      }),
    );
    await waitFor(() => assertAllDisabled(false));
  });

  it('aborts stale GETs on reconnect without popping stale banner, and shows stale banner on manual refresh error', async () => {
    let diagCalls = 0;
    let firstSignal: AbortSignal | undefined;
    const firstGet = createDeferred<Response>();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/daemon/stop' && init?.method === 'POST') {
        return jsonResponse({
          stopped: true,
          daemon: { connected: false, connecting: false, busy: false, message: 'Offline' },
        });
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        return jsonResponse(makeBootstrap(true).workbench);
      }
      if (url === '/api/v1/diagnostics') {
        diagCalls += 1;
        if (diagCalls === 1) {
          firstSignal = init?.signal ?? undefined;
          return firstGet.promise;
        }
        if (diagCalls === 2) {
          return jsonResponse(
            makeDiagnosticsState({
              displays: [{ id: 'disp-fresh', name: 'Fresh Monitor' }],
            }),
          );
        }
        if (diagCalls === 3) {
          return jsonResponse({ error: 'temporary backend 500' }, 500);
        }
        return jsonResponse(
          makeDiagnosticsState({
            displays: [{ id: 'disp-recovered', name: 'Recovered Monitor' }],
          }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DaemonControls />
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => expect(diagCalls).toBe(1));

    // 断连取消旧 GET，重连拉取最新快照
    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.offline_title'])).toBeTruthy();
    });
    expect(firstSignal?.aborted).toBe(true);

    fireEvent.click(screen.getByTestId('test-start-daemon'));
    await waitFor(() => {
      expect(screen.getByText('Fresh Monitor')).toBeTruthy();
    });

    // 即使旧 GET 忽略 abort 晚到返回 500，也绝不可弹出 diagnostics-stale-banner
    firstGet.reject(new Error('stale 500 after abort'));
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByTestId('diagnostics-stale-banner')).toBeNull();
    expect(screen.getByText('Fresh Monitor')).toBeTruthy();

    // 手动刷新失败：保留旧数据（不闪骨架），显示 diagnostics-stale-banner，重试可恢复
    fireEvent.click(screen.getByRole('button', { name: REAL_EN_MESSAGES['common.refresh'] }));
    const banner = await screen.findByTestId('diagnostics-stale-banner');
    expect(banner.getAttribute('role')).toBe('alert');
    expect(banner.textContent).toContain(REAL_EN_MESSAGES['diagnostics.stale_refresh_error']);
    expect(screen.getByText('Fresh Monitor')).toBeTruthy();

    fireEvent.click(within(banner).getByRole('button', { name: REAL_EN_MESSAGES['common.retry'] }));
    await waitFor(() => {
      expect(screen.queryByTestId('diagnostics-stale-banner')).toBeNull();
      expect(screen.getByText('Recovered Monitor')).toBeTruthy();
    });
  });

  it('discards stale in-flight runDiagnostics after disconnect/reconnect and keeps export alive across refresh abort', async () => {
    const staleRun = createDeferred<Response>();
    const exportDeferred = createDeferred<Response>();
    let diagCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/daemon/stop' && init?.method === 'POST') {
        return jsonResponse({
          stopped: true,
          daemon: { connected: false, connecting: false, busy: false, message: 'Offline' },
        });
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        return jsonResponse(makeBootstrap(true).workbench);
      }
      if (url === '/api/v1/diagnostics') {
        diagCalls += 1;
        return jsonResponse(
          makeDiagnosticsState({
            backend: {
              Available: true,
              Devices: [],
              Issue: null,
              Note: diagCalls === 1 ? 'before-disconnect' : 'after-reconnect',
            },
          }),
        );
      }
      if (url === '/api/v1/diagnostics/run' && init?.method === 'POST') {
        return staleRun.promise;
      }
      if (url === '/api/v1/diagnostics/export' && init?.method === 'POST') {
        return exportDeferred.promise;
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DaemonControls />
        <DiagnosticsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('before-disconnect')).toBeTruthy();
    });

    // 探测在途时发生断连重连：应复位按钮态并忽略旧探测晚到结果
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.run_backend'] }),
    );
    await waitFor(() => {
      expect(
        (
          screen.getByRole('button', {
            name: REAL_EN_MESSAGES['diagnostics.run_backend'],
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
    });

    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.offline_title'])).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('test-start-daemon'));
    await waitFor(() => {
      expect(screen.getByText('after-reconnect')).toBeTruthy();
      expect(
        (
          screen.getByRole('button', {
            name: REAL_EN_MESSAGES['diagnostics.run_backend'],
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(false);
    });

    staleRun.resolve(
      jsonResponse({
        scope: 'backend',
        generation: 'gen-old',
        backend: {
          Available: false,
          Devices: [],
          Issue: { message: 'stale error' },
          Note: 'stale-note',
        },
        capabilities: [],
        timer: makeDiagnosticsState().timer,
        ran_at: '2026-12-01T10:00:00Z',
      }),
    );
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getByText('after-reconnect')).toBeTruthy();
    expect(screen.queryByText('stale-note')).toBeNull();
    expect(screen.queryByText(REAL_EN_MESSAGES['diagnostics.toast.backend_done'])).toBeNull();

    // 导出 POST 独立于后台刷新 abort：在途触发断连重连后仍可正常完成并提示
    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.export_bundle'] }),
    );
    await waitFor(() => {
      expect(
        screen
          .getByRole('button', { name: REAL_EN_MESSAGES['diagnostics.export_bundle'] })
          .getAttribute('aria-busy'),
      ).toBe('true');
    });
    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.offline_title'])).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('test-start-daemon'));
    await waitFor(() => expect(diagCalls).toBeGreaterThanOrEqual(3));

    exportDeferred.resolve(
      jsonResponse({
        saved: true,
        canceled: false,
        path: '/tmp/survived-refresh-abort.json',
      }),
    );
    await waitFor(() => {
      expect(screen.getByText('/tmp/survived-refresh-abort.json')).toBeTruthy();
    });
  });

  it('shows initial ErrorState with Retry and offline EmptyState using real English copy', async () => {
    let daemonOnline = false;
    let failInitialGet = true;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap(daemonOnline));
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        daemonOnline = true;
        return jsonResponse(makeBootstrap(true).workbench);
      }
      if (url === '/api/v1/diagnostics') {
        if (failInitialGet) {
          failInitialGet = false;
          return jsonResponse({ error: 'diagnostics 409 conflict' }, 409);
        }
        return jsonResponse(makeDiagnosticsState());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="diagnostics">
        <DiagnosticsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText(REAL_EN_MESSAGES['diagnostics.offline_title'])).toBeTruthy();
      expect(
        screen.getByRole('button', { name: REAL_EN_MESSAGES['workbench.start_daemon'] }),
      ).toBeTruthy();
    });

    fireEvent.click(
      screen.getByRole('button', { name: REAL_EN_MESSAGES['workbench.start_daemon'] }),
    );
    await waitFor(() => {
      expect(screen.getByText('diagnostics 409 conflict')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: REAL_EN_MESSAGES['common.retry'] }));
    await waitFor(() => {
      expect(screen.getByText('Linux · ddcutil + i2c + udev + logind')).toBeTruthy();
    });
  });
});
