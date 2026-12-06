import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useApp } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  RulesStateResponse,
  SchedulesStateResponse,
} from '../../types/api';
import { AutomationPage } from '../AutomationPage';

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
    token: 'tok-auto',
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

function makeRulesState(overrides?: Partial<RulesStateResponse>): RulesStateResponse {
  return {
    connected: true,
    generation: 'gen-1',
    writable: true,
    engine_available: true,
    rules: [
      {
        id: 'wake-work',
        enabled: true,
        priority: 10,
        debounce_ms: 200,
        cooldown_ms: 1000,
        when: { kind: 'resume', source: 'power' },
        action: { target_id: 'target-mac' },
      },
    ],
    capabilities: [
      {
        kind: 'usb_added',
        available: true,
        filter_fields: ['source', 'usb.vendor_id', 'usb.product_id', 'usb.serial', 'usb.path'],
      },
      {
        kind: 'usb_removed',
        available: true,
        filter_fields: ['source', 'usb.vendor_id', 'usb.product_id', 'usb.serial', 'usb.path'],
      },
      { kind: 'resume', available: true, filter_fields: ['source'] },
      {
        kind: 'session_started',
        available: true,
        filter_fields: ['source', 'attributes.session_id'],
      },
      { kind: 'timer', available: true, filter_fields: ['source', 'name'] },
    ],
    usb_state_available: true,
    usb_state_filter_fields: ['usb.vendor_id', 'usb.product_id', 'usb.serial', 'usb.path'],
    targets: [
      { id: 'target-mac', name: 'MacBook Pro' },
      { id: 'target-pc', name: 'Gaming PC' },
    ],
    groups: [{ id: 'grp-desk', name: 'Main Desk' }],
    displays: [
      { id: 'disp-1', name: 'Left Monitor' },
      { id: 'disp-2', name: 'Right Monitor' },
    ],
    records: [
      {
        at: '2026-12-01T10:00:00Z',
        trigger: 'event',
        event: {
          id: 'evt-1',
          kind: 'usb_added',
          source: 'iokit',
          observed_at: '2026-12-01T10:00:00Z',
        },
        decision: {
          rule_id: 'wake-work',
          event_id: 'evt-1',
          reason: 'submitted',
          request: { target_id: 'target-mac' },
          display_ids: ['disp-1'],
        },
      },
    ],
    ...overrides,
  };
}

function makeSchedulesState(overrides?: Partial<SchedulesStateResponse>): SchedulesStateResponse {
  return {
    connected: true,
    generation: 'gen-1',
    writable: true,
    schedules: [
      {
        id: 'evening-pc',
        enabled: true,
        time: '19:30',
        timezone: 'UTC',
        action: { target_id: 'target-pc' },
      },
    ],
    statuses: [
      {
        schedule: {
          id: 'evening-pc',
          enabled: true,
          time: '19:30',
          timezone: 'UTC',
          action: { target_id: 'target-pc' },
        },
        missed_policy: 'skip',
        next_trigger: '2026-12-01T19:30:00Z',
      },
    ],
    timer: {
      configured: true,
      running: true,
      resume_available: true,
      skip_guaranteed: true,
    },
    targets: [
      { id: 'target-mac', name: 'MacBook Pro' },
      { id: 'target-pc', name: 'Gaming PC' },
    ],
    groups: [{ id: 'grp-desk', name: 'Main Desk' }],
    displays: [{ id: 'disp-1', name: 'Left Monitor' }],
    local_timezone: 'Asia/Shanghai',
    ...overrides,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('AutomationPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-auto');
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('builds a usb_present persistent state rule visually and saves in 1 click without commit modals', async () => {
    let savedPayload: unknown = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as {
          generation: string;
          rules: RulesStateResponse['rules'];
        };
        savedPayload = body;
        return jsonResponse(makeRulesState({ generation: 'gen-2', rules: body.rules }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'New Rule' }));

    fireEvent.change(screen.getByLabelText('Rule ID'), { target: { value: 'dock-present' } });
    fireEvent.click(screen.getByRole('radio', { name: 'USB Persistent State' }));
    fireEvent.change(screen.getByLabelText('Vendor ID (VID)'), { target: { value: '0x1234' } });
    fireEvent.change(screen.getByLabelText('Product ID (PID)'), { target: { value: '0x5678' } });
    fireEvent.change(screen.getByLabelText('Serial'), { target: { value: 'SN-DOCK-1' } });

    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: '保存生效' }));

    await waitFor(() => {
      expect(savedPayload).toMatchObject({
        generation: 'gen-1',
        rules: expect.arrayContaining([
          expect.objectContaining({
            id: 'dock-present',
            enabled: true,
            when: {
              usb_present: true,
              usb: {
                vendor_id: 0x1234,
                product_id: 0x5678,
                serial: 'SN-DOCK-1',
              },
            },
            action: { target_id: 'target-mac' },
          }),
        ]),
      });
      expect(screen.getByText('dock-present')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('creates a direct-action schedule with Use Local Timezone and saves in 1 click without unknown fields', async () => {
    vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(
      () =>
        ({
          resolvedOptions: () => ({ timeZone: 'America/Los_Angeles' }),
          format: () => '2026-12-01 09:00:00',
        }) as unknown as Intl.DateTimeFormat,
    );

    const savedScheduleRef: {
      current: {
        generation: string;
        schedules: Array<Record<string, unknown>>;
      } | null;
    } = { current: null };

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/schedules/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body));
        savedScheduleRef.current = body;
        return jsonResponse(makeSchedulesState({ generation: 'gen-2', schedules: body.schedules }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('radio', { name: 'Schedules' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('radio', { name: 'Schedules' }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Add Schedule' }));
    fireEvent.change(screen.getByLabelText('Schedule ID'), { target: { value: 'morning-mac' } });
    fireEvent.change(screen.getByLabelText('Time (24h)'), { target: { value: '08:30' } });
    fireEvent.click(screen.getByRole('button', { name: 'Use Local Timezone' }));

    fireEvent.click(screen.getByRole('button', { name: '保存生效' }));

    await waitFor(() => {
      expect(savedScheduleRef.current).not.toBeNull();
      expect(screen.getByText('morning-mac')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    const created = savedScheduleRef.current?.schedules.find((s) => s.id === 'morning-mac');
    expect(created).toEqual({
      id: 'morning-mac',
      enabled: true,
      time: '08:30',
      timezone: 'America/Los_Angeles',
      action: { target_id: 'target-mac' },
    });
    // 严格确保不向 Go 后端发送协议外的未知字段
    expect(created).not.toHaveProperty('weekdays');
  });

  it('toggles and deletes rules & schedules via 1-click save with ConfirmModal only on delete', async () => {
    const ruleSaves: Array<{ generation?: string; rules: RulesStateResponse['rules'] }> = [];
    const schedSaves: Array<{
      generation?: string;
      schedules: SchedulesStateResponse['schedules'];
    }> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules' && method === 'GET') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules' && method === 'GET')
        return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/save' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          generation?: string;
          rules: RulesStateResponse['rules'];
        };
        ruleSaves.push(body);
        return jsonResponse(
          makeRulesState({ generation: `gen-r-${ruleSaves.length}`, rules: body.rules }),
        );
      }
      if (url === '/api/v1/schedules/save' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          generation?: string;
          schedules: SchedulesStateResponse['schedules'];
        };
        schedSaves.push(body);
        return jsonResponse(
          makeSchedulesState({
            generation: `gen-s-${schedSaves.length}`,
            schedules: body.schedules,
          }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    // 1. RulesTab 开关直连 POST /api/v1/rules/save（0 弹窗）
    const ruleRow = document.querySelector('[data-rule-id="wake-work"]') as HTMLElement;
    fireEvent.click(ruleRow.querySelector('button[role="switch"]') as HTMLElement);
    await waitFor(() => {
      expect(ruleSaves).toHaveLength(1);
      expect(ruleSaves[0].rules[0].enabled).toBe(false);
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 2. RulesTab 删除经 ConfirmModal -> POST /api/v1/rules/save
    fireEvent.click(screen.getByRole('button', { name: 'Delete wake-work' }));
    const ruleDeleteDialog = await screen.findByRole('dialog');
    fireEvent.click(within(ruleDeleteDialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => {
      expect(ruleSaves).toHaveLength(2);
      expect(ruleSaves[1].rules).toEqual([]);
    });

    // 3. SchedulesTab 开关直连 POST /api/v1/schedules/save（0 弹窗）
    fireEvent.click(screen.getByRole('radio', { name: 'Schedules' }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    const schedRow = document.querySelector('[data-schedule-id="evening-pc"]') as HTMLElement;
    fireEvent.click(schedRow.querySelector('button[role="switch"]') as HTMLElement);
    await waitFor(() => {
      expect(schedSaves).toHaveLength(1);
      expect(schedSaves[0].schedules[0].enabled).toBe(false);
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 4. SchedulesTab 删除经 ConfirmModal -> POST /api/v1/schedules/save
    fireEvent.click(screen.getByRole('button', { name: 'Delete evening-pc' }));
    const schedDeleteDialog = await screen.findByRole('dialog');
    fireEvent.click(within(schedDeleteDialog).getByRole('button', { name: 'Delete' }));
    await waitFor(() => {
      expect(schedSaves).toHaveLength(2);
      expect(schedSaves[1].schedules).toEqual([]);
    });
  });

  it('renders execution records and runs structured event simulation without JSON', async () => {
    let previewBody: unknown = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/preview' && init?.method === 'POST') {
        previewBody = JSON.parse(String(init.body));
        return jsonResponse({
          generation: 'gen-1',
          decisions: [
            {
              rule_id: 'wake-work',
              reason: 'ready',
              request: { target_id: 'target-mac' },
              display_ids: ['disp-1'],
            },
          ],
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('radio', { name: 'Execution Records' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('radio', { name: 'Execution Records' }));
    await waitFor(() => {
      expect(screen.getByText('wake-work')).toBeTruthy();
      expect(screen.getByText('submitted')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('radio', { name: 'Event Simulator' }));
    fireEvent.change(screen.getByLabelText('Vendor ID (VID)'), { target: { value: '0x1234' } });
    fireEvent.change(screen.getByLabelText('Product ID (PID)'), { target: { value: '0x9999' } });
    fireEvent.click(screen.getByRole('button', { name: 'Run Simulation' }));

    await waitFor(() => {
      expect(screen.getByText('Simulated Rule Matches')).toBeTruthy();
      expect(screen.getByText('ready')).toBeTruthy();
    });

    expect(previewBody).toMatchObject({
      generation: 'gen-1',
      event: expect.objectContaining({
        kind: 'usb_added',
        usb: { vendor_id: 0x1234, product_id: 0x9999 },
      }),
    });
  });

  it('renders offline state with one-click start button when daemon disconnects and reloads on reconnect', async () => {
    let daemonOnline = false;
    let rulesFetches = 0;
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
      if (url === '/api/v1/rules') {
        rulesFetches += 1;
        return jsonResponse(makeRulesState());
      }
      if (url === '/api/v1/schedules') {
        return jsonResponse(makeSchedulesState());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <StopTrigger />
        <AutomationPage />
      </AppProvider>,
    );

    // 初始离线：显示离线提示与一键启动按钮，且不拉取规则接口
    await waitFor(() => {
      expect(screen.getByText('Automation backend unavailable')).toBeTruthy();
      expect(screen.getByRole('button', { name: '一键启动后台服务' })).toBeTruthy();
    });
    expect(rulesFetches).toBe(0);

    // 点击一键启动后自动恢复并拉取规则数据
    fireEvent.click(screen.getByRole('button', { name: '一键启动后台服务' }));
    await waitFor(() => {
      expect(startCalls).toBe(1);
      expect(rulesFetches).toBe(1);
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    // 运行中手动停止后台后立即切回离线态，不滞留旧规则列表
    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.queryByText('wake-work')).toBeNull();
      expect(screen.getByRole('button', { name: '一键启动后台服务' })).toBeTruthy();
    });
  });
});
