import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  RulesStateResponse,
  SchedulesStateResponse,
} from '../../types/api';
import { AutomationPage } from '../AutomationPage';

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

function makeRulesState(): RulesStateResponse {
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
      { kind: 'session_started', available: true, filter_fields: ['source', 'attributes.session_id'] },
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
  };
}

function makeSchedulesState(): SchedulesStateResponse {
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

  it('builds a usb_present persistent state rule visually and completes 2-phase commit', async () => {
    let preparedPayload: unknown = null;
    let appliedPayload: unknown = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/prepare' && init?.method === 'POST') {
        preparedPayload = JSON.parse(String(init.body));
        return jsonResponse({
          generation: 'gen-1',
          commit: {
            id: 'commit-usb-1',
            kind: 'prepare_rules',
            phase: 'accepted',
            prepared_generation: 'gen-1',
            saved: null,
            effective: null,
          },
        });
      }
      if (url === '/api/v1/rules/apply' && init?.method === 'POST') {
        appliedPayload = JSON.parse(String(init.body));
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-usb-1',
            kind: 'prepare_rules',
            phase: 'applied',
            prepared_generation: 'gen-1',
            effective_generation: 'gen-2',
            saved: true,
            effective: true,
          },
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
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'New Rule' }));

    fireEvent.change(screen.getByLabelText('Rule ID'), { target: { value: 'dock-present' } });
    // 切换至持续 USB 状态模式
    fireEvent.click(screen.getByRole('radio', { name: 'USB Persistent State' }));
    fireEvent.change(screen.getByLabelText('Vendor ID (VID)'), { target: { value: '0x1234' } });
    fireEvent.change(screen.getByLabelText('Product ID (PID)'), { target: { value: '0x5678' } });
    fireEvent.change(screen.getByLabelText('Serial'), { target: { value: 'SN-DOCK-1' } });

    fireEvent.click(screen.getByRole('button', { name: 'Prepare & Save' }));

    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
      expect(screen.getByText('commit-usb-1')).toBeTruthy();
    });

    expect(preparedPayload).toMatchObject({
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

    fireEvent.click(screen.getByRole('button', { name: 'Confirm & Apply' }));

    await waitFor(() => {
      expect(appliedPayload).toEqual({
        generation: 'gen-1',
        commit_id: 'commit-usb-1',
        confirmed: true,
      });
    });
  });

  it('creates a direct-action schedule with Use Local Timezone and runs 2-phase commit', async () => {
    vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(
      () =>
        ({
          resolvedOptions: () => ({ timeZone: 'America/Los_Angeles' }),
          format: () => '2026-12-01 09:00:00',
        }) as unknown as Intl.DateTimeFormat,
    );

    let preparedScheduleBody: Record<string, unknown> | null = null;
    let appliedScheduleBody: Record<string, unknown> | null = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/schedules/prepare' && init?.method === 'POST') {
        preparedScheduleBody = JSON.parse(String(init.body));
        return jsonResponse({
          generation: 'gen-1',
          commit: {
            id: 'commit-sched-1',
            kind: 'prepare_schedules',
            phase: 'accepted',
            prepared_generation: 'gen-1',
            saved: null,
            effective: null,
          },
        });
      }
      if (url === '/api/v1/schedules/apply' && init?.method === 'POST') {
        appliedScheduleBody = JSON.parse(String(init.body));
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-sched-1',
            kind: 'prepare_schedules',
            phase: 'applied',
            prepared_generation: 'gen-1',
            effective_generation: 'gen-2',
            saved: true,
            effective: true,
          },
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

    fireEvent.click(screen.getByRole('button', { name: 'Prepare & Save' }));

    await waitFor(() => {
      expect(screen.getByText('commit-sched-1')).toBeTruthy();
    });

    const schedules = (
      preparedScheduleBody as unknown as { schedules: Array<Record<string, unknown>> }
    ).schedules;
    const created = schedules.find((s) => s.id === 'morning-mac');
    expect(created).toEqual({
      id: 'morning-mac',
      enabled: true,
      time: '08:30',
      timezone: 'America/Los_Angeles',
      action: { target_id: 'target-mac' },
    });
    // 严格确保不向 Go 后端发送协议外的未知字段
    expect(created).not.toHaveProperty('weekdays');

    fireEvent.click(screen.getByRole('button', { name: 'Confirm & Apply' }));
    await waitFor(() => {
      expect(appliedScheduleBody).toEqual({
        generation: 'gen-1',
        commit_id: 'commit-sched-1',
        confirmed: true,
      });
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

  it('deletes a rule via ConfirmModal and applies 2-phase commit', async () => {
    let deletedRuleId = '';
    let appliedCommitId = '';

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/wake-work' && init?.method === 'DELETE') {
        deletedRuleId = 'wake-work';
        return jsonResponse({
          generation: 'gen-1',
          commit: {
            id: 'commit-del-1',
            kind: 'prepare_rules',
            phase: 'accepted',
            prepared_generation: 'gen-1',
            saved: null,
            effective: null,
          },
          rules: [],
        });
      }
      if (url === '/api/v1/rules/apply' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { commit_id: string };
        appliedCommitId = body.commit_id;
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-del-1',
            kind: 'prepare_rules',
            phase: 'applied',
            prepared_generation: 'gen-1',
            effective_generation: 'gen-2',
            saved: true,
            effective: true,
          },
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
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Delete wake-work' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));

    await waitFor(() => {
      expect(deletedRuleId).toBe('wake-work');
      expect(screen.getByText('commit-del-1')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Confirm & Apply' }));
    await waitFor(() => {
      expect(appliedCommitId).toBe('commit-del-1');
    });
  });

  it('auto-reconnects and queries rules & schedules commits after phase=applying without replaying apply', async () => {
    let ruleApplyCalls = 0;
    let ruleQueryCalls = 0;
    let schedApplyCalls = 0;
    let schedQueryCalls = 0;
    let reconnectCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules' && method === 'GET') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules' && method === 'GET') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/reconnect' && method === 'POST') {
        reconnectCalls++;
        return jsonResponse(makeBootstrap().workbench);
      }
      if (url === '/api/v1/rules/wake-work/toggle' && method === 'POST') {
        return jsonResponse({
          generation: 'gen-1',
          commit: {
            id: 'commit-rule-applying',
            kind: 'prepare_rules',
            phase: 'accepted',
            prepared_generation: 'gen-1',
            saved: null,
            effective: null,
          },
          rules: makeRulesState().rules,
        });
      }
      if (url === '/api/v1/rules/apply' && method === 'POST') {
        ruleApplyCalls++;
        return jsonResponse({
          generation: 'gen-1',
          commit: {
            id: 'commit-rule-applying',
            kind: 'prepare_rules',
            phase: 'applying',
            prepared_generation: 'gen-1',
            saved: true,
            effective: null,
          },
        });
      }
      if (url === '/api/v1/rules/commit/query' && method === 'POST') {
        ruleQueryCalls++;
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-rule-applying',
            kind: 'prepare_rules',
            phase: 'applied',
            prepared_generation: 'gen-1',
            effective_generation: 'gen-2',
            saved: true,
            effective: true,
          },
        });
      }
      if (url === '/api/v1/schedules/evening-pc/toggle' && method === 'POST') {
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-sched-applying',
            kind: 'prepare_schedules',
            phase: 'accepted',
            prepared_generation: 'gen-2',
            saved: null,
            effective: null,
          },
          schedules: makeSchedulesState().schedules,
        });
      }
      if (url === '/api/v1/schedules/apply' && method === 'POST') {
        schedApplyCalls++;
        return jsonResponse({
          generation: 'gen-2',
          commit: {
            id: 'commit-sched-applying',
            kind: 'prepare_schedules',
            phase: 'applying',
            prepared_generation: 'gen-2',
            saved: true,
            effective: null,
          },
        });
      }
      if (url === '/api/v1/schedules/commit/query' && method === 'POST') {
        schedQueryCalls++;
        return jsonResponse({
          generation: 'gen-3',
          commit: {
            id: 'commit-sched-applying',
            kind: 'prepare_schedules',
            phase: 'applied',
            prepared_generation: 'gen-2',
            effective_generation: 'gen-3',
            saved: true,
            effective: true,
          },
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
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    // 1. RulesTab toggle -> apply returns applying -> auto reconnect + query -> modal closes
    const ruleRow = document.querySelector('[data-rule-id="wake-work"]') as HTMLElement;
    const ruleSwitch = ruleRow.querySelector('button[role="switch"]') as HTMLElement;
    fireEvent.click(ruleSwitch);
    await waitFor(() => {
      expect(screen.getByText('commit-rule-applying')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm & Apply' }));
    await waitFor(
      () => {
        expect(screen.queryByRole('dialog')).toBeNull();
      },
      { timeout: 4000 },
    );
    expect(ruleApplyCalls).toBe(1);
    expect(ruleQueryCalls).toBe(1);

    // 2. SchedulesTab toggle -> apply returns applying -> auto reconnect + query -> modal closes
    fireEvent.click(screen.getByRole('radio', { name: 'Schedules' }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    const schedRow = document.querySelector('[data-schedule-id="evening-pc"]') as HTMLElement;
    const schedSwitch = schedRow.querySelector('button[role="switch"]') as HTMLElement;
    fireEvent.click(schedSwitch);
    await waitFor(() => {
      expect(screen.getByText('commit-sched-applying')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm & Apply' }));
    await waitFor(
      () => {
        expect(screen.queryByRole('dialog')).toBeNull();
      },
      { timeout: 4000 },
    );
    expect(schedApplyCalls).toBe(1);
    expect(schedQueryCalls).toBe(1);
    expect(reconnectCalls).toBe(2);
  });
});
