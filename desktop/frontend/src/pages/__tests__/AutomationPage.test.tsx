import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import enMessages from '../../../../i18n/locales/en.json';
import { AppProvider, useApp } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  AutomationRecord,
  BootstrapResponse,
  RuleDecision,
  RulesStateResponse,
  SchedulesStateResponse,
} from '../../types/api';
import { AutomationPage } from '../AutomationPage';

function installFakeWailsEvents() {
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
  return {
    emit(event: string, data: unknown) {
      const set = listeners.get(event);
      if (!set) return;
      for (const cb of Array.from(set)) {
        cb({ name: event, data });
      }
    },
    uninstall() {
      window.wails = undefined;
    },
  };
}

function TestHarness() {
  const { stopDaemon, activePage } = useApp();
  return (
    <div>
      <span data-testid="test-active-page">{activePage}</span>
      <button type="button" data-testid="test-stop-daemon" onClick={() => void stopDaemon()}>
        Stop
      </button>
    </div>
  );
}

function makeBootstrap(overrides?: Partial<BootstrapResponse>): BootstrapResponse {
  return {
    token: 'tok-auto',
    platform: 'darwin',
    theme: 'light',
    language: { preference: 'en', locale: 'en', revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: {
      preference: 'en',
      locale: 'en',
      revision: 1,
      messages: enMessages as Record<string, string>,
    },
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
    ...overrides,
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

function createDeferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe('AutomationPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-auto');
  });

  afterEach(() => {
    cleanup();
    window.wails = undefined;
    globalThis.fetch = originalFetch;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('builds a usb_present persistent state rule visually and saves in 1 click using real en.json strings', async () => {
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

    const mainTabs = screen.getByRole('radiogroup', { name: enMessages['automation.title'] });
    expect(mainTabs.className).toContain('max-w-full');
    expect(mainTabs.className).toContain('overflow-x-auto');

    fireEvent.click(screen.getByRole('button', { name: enMessages['rules.new'] }));
    fireEvent.change(screen.getByLabelText(enMessages['rules.id']), {
      target: { value: 'dock-present' },
    });
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.mode.usb_state'] }));
    fireEvent.change(document.querySelector('#rule-usb-vid') as HTMLInputElement, {
      target: { value: '0x1234' },
    });
    fireEvent.change(document.querySelector('#rule-usb-pid') as HTMLInputElement, {
      target: { value: '0x5678' },
    });
    fireEvent.change(document.querySelector('#rule-usb-serial') as HTMLInputElement, {
      target: { value: 'SN-DOCK-1' },
    });

    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));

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

  it('creates a direct-action schedule with read-only Daily badge and without fake weekday toggles or unknown fields', async () => {
    const RealDateTimeFormat = Intl.DateTimeFormat;
    vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(
      (locales?: Intl.LocalesArgument, options?: Intl.DateTimeFormatOptions) => {
        const real = new RealDateTimeFormat(locales, options);
        return {
          resolvedOptions: () => ({
            ...real.resolvedOptions(),
            timeZone: 'America/Los_Angeles',
          }),
          format: (date?: Date | number) => real.format(date),
        } as unknown as Intl.DateTimeFormat;
      },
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
      expect(
        screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }),
      ).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: enMessages['schedules.add'] }));

    // Fake weekday toggles must be removed; read-only Daily badge must exist
    expect(screen.getByTestId('schedule-daily-badge').textContent).toBe(
      enMessages['schedules.daily_badge'],
    );
    expect(screen.queryByRole('button', { name: enMessages['automation.weekday.mon'] })).toBeNull();
    expect(screen.queryByRole('button', { name: enMessages['automation.weekday.fri'] })).toBeNull();

    fireEvent.change(screen.getByLabelText(enMessages['schedules.id']), {
      target: { value: 'morning-mac' },
    });
    fireEvent.change(screen.getByLabelText(enMessages['schedules.time']), {
      target: { value: '08:30' },
    });
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.use_local_tz'] }));
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));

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
    expect(created).not.toHaveProperty('weekdays');
  });

  it('toggles and deletes rules & schedules via 1-click save with accessible switch labels', async () => {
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

    // Toggle rule switch syncs open editor form.enabled without creating fake dirty state
    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    const ruleSwitch = screen.getByRole('switch', { name: 'Toggle rule wake-work' });
    fireEvent.click(ruleSwitch);
    await waitFor(() => {
      expect(ruleSaves).toHaveLength(1);
      expect(ruleSaves[0].rules[0].enabled).toBe(false);
    });
    const editorSwitch = screen.getByRole('switch', {
      name: enMessages['rules.enable_after_save'],
    });
    expect(editorSwitch.getAttribute('aria-checked')).toBe('false');

    // Switching tabs should NOT show unsaved draft dialog after row toggle synced form snapshot
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // Schedules toggle via accessible aria-label
    fireEvent.click(screen.getByRole('switch', { name: 'Toggle schedule evening-pc' }));
    await waitFor(() => {
      expect(schedSaves).toHaveLength(1);
      expect(schedSaves[0].schedules[0].enabled).toBe(false);
    });

    // Delete schedule via ConfirmModal
    fireEvent.click(
      screen.getByRole('button', { name: `${enMessages['common.delete']} evening-pc` }),
    );
    const schedDeleteDialog = await screen.findByRole('dialog');
    fireEvent.click(
      within(schedDeleteDialog).getByRole('button', { name: enMessages['common.delete'] }),
    );
    await waitFor(() => {
      expect(schedSaves).toHaveLength(2);
      expect(schedSaves[1].schedules).toEqual([]);
    });

    // Switch back to rules and delete rule
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.rules'] }));
    fireEvent.click(
      screen.getByRole('button', { name: `${enMessages['common.delete']} wake-work` }),
    );
    const ruleDeleteDialog = await screen.findByRole('dialog');
    fireEvent.click(
      within(ruleDeleteDialog).getByRole('button', { name: enMessages['common.delete'] }),
    );
    await waitFor(() => {
      expect(ruleSaves).toHaveLength(2);
      expect(ruleSaves[1].rules).toEqual([]);
    });
  });

  it('covers partial load failure (rules 500 covers rules/records/simulator while schedules stays usable)', async () => {
    let rulesShouldFail = true;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') {
        return rulesShouldFail
          ? jsonResponse({ error: { message: 'rules backend down' } }, 500)
          : jsonResponse(makeRulesState());
      }
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText(enMessages['automation.error.load_partial'])).toBeTruthy();
    });

    // records tab also shows ErrorState
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    expect(screen.getByText(enMessages['automation.error.load_partial'])).toBeTruthy();

    // simulator tab also shows ErrorState
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(screen.getByText(enMessages['automation.error.load_partial'])).toBeTruthy();

    // schedules tab remains fully usable
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });

    // Retry on rules tab recovers cleanly
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.rules'] }));
    rulesShouldFail = false;
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.retry'] }));
    await waitFor(() => {
      expect(screen.getByText('wake-work')).toBeTruthy();
    });
  });

  it('covers reverse partial load failure (schedules 500 isolates schedules tab while rules/records/simulator work)', async () => {
    let schedulesShouldFail = true;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') {
        return schedulesShouldFail
          ? jsonResponse({ error: { message: 'schedules backend down' } }, 500)
          : jsonResponse(makeSchedulesState());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    // rules, records, and simulator all work normally
    await waitFor(() => {
      expect(screen.getByText('wake-work')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    expect(screen.getByText(enMessages['rules.reason.submitted'])).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(screen.getByTestId('simulator-keepalive').hasAttribute('hidden')).toBe(false);

    // schedules tab renders ErrorState + Retry and recovers cleanly
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['automation.error.load_partial'])).toBeTruthy();
    });
    schedulesShouldFail = false;
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.retry'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
  });

  it('treats connected=false payload as offline and handles daemon start/stop recovery', async () => {
    let daemonOnline = false;
    let rulesFetches = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        const boot = makeBootstrap();
        boot.daemon.connected = daemonOnline;
        boot.workbench.view.connected = daemonOnline;
        return jsonResponse(boot);
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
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
        return jsonResponse(makeRulesState({ connected: true }));
      }
      if (url === '/api/v1/schedules') {
        return jsonResponse(makeSchedulesState({ connected: true }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <TestHarness />
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText(enMessages['rules.disconnected'])).toBeTruthy();
      expect(
        screen.getByRole('button', { name: enMessages['workbench.start_daemon'] }),
      ).toBeTruthy();
    });
    expect(rulesFetches).toBe(0);

    fireEvent.click(screen.getByRole('button', { name: enMessages['workbench.start_daemon'] }));
    await waitFor(() => {
      expect(rulesFetches).toBe(1);
      expect(screen.getByText('wake-work')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('test-stop-daemon'));
    await waitFor(() => {
      expect(screen.queryByText('wake-work')).toBeNull();
      expect(
        screen.getByRole('button', { name: enMessages['workbench.start_daemon'] }),
      ).toBeTruthy();
    });
  });

  it('shows offline state when API payload reports connected=false even if daemon.connected is true', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState({ connected: false }));
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState({ connected: true }));
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText(enMessages['rules.disconnected'])).toBeTruthy();
    });
  });

  it('keeps blank new form clean, guards dirty tab switch & refresh, and shows stale banner without unmounting dirty draft', async () => {
    const wails = installFakeWailsEvents();
    let failRefresh = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') {
        return failRefresh
          ? jsonResponse({ error: { message: 'Temporary network blip' } }, 502)
          : jsonResponse(makeRulesState());
      }
      if (url === '/api/v1/schedules') {
        return failRefresh
          ? jsonResponse({ error: { message: 'Temporary network blip' } }, 502)
          : jsonResponse(makeSchedulesState());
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

    // Blank New Rule form starts clean (formDirty === false)
    fireEvent.click(screen.getByRole('button', { name: enMessages['rules.new'] }));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // Switch back, create rule, dirty it
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.rules'] }));
    fireEvent.click(screen.getByRole('button', { name: enMessages['rules.new'] }));
    fireEvent.change(screen.getByLabelText(enMessages['rules.id']), {
      target: { value: 'dirty-rule' },
    });

    // Tab switch while dirty MUST trigger unsaved guard modal
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await screen.findByTestId('unsaved-draft-guard-modal');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect((screen.getByLabelText(enMessages['rules.id']) as HTMLInputElement).value).toBe(
      'dirty-rule',
    );

    // Topbar Refresh while dirty also triggers unsaved guard modal
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.refresh'] }));
    await screen.findByTestId('unsaved-draft-guard-modal');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));

    // Clicking New Rule or switching to edit another rule while dirty triggers unsaved guard modal
    fireEvent.click(screen.getByRole('button', { name: enMessages['rules.new'] }));
    await screen.findByTestId('unsaved-draft-guard-modal');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));

    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    await screen.findByTestId('unsaved-draft-guard-modal');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));

    // Background resync failure renders automation-stale-banner WITHOUT unmounting dirty form
    failRefresh = true;
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 10 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('automation-stale-banner')).toBeTruthy();
    });
    expect((screen.getByLabelText(enMessages['rules.id']) as HTMLInputElement).value).toBe(
      'dirty-rule',
    );

    // Cancel discards dirty form cleanly
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.cancel'] }));
    expect(screen.queryByLabelText(enMessages['rules.id'])).toBeNull();
    wails.uninstall();
  });

  it('aborts superseded getRules & getRuleRecords requests without showing stale error banner', async () => {
    const wails = installFakeWailsEvents();
    const firstRules = createDeferred<Response>();
    const secondRules = createDeferred<Response>();
    let rulesCall = 0;
    const rulesSignals: AbortSignal[] = [];

    const firstRecords = createDeferred<Response>();
    const secondRecords = createDeferred<Response>();
    let recordsCall = 0;
    const recordsSignals: AbortSignal[] = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules') {
        rulesCall += 1;
        if (init?.signal) rulesSignals.push(init.signal);
        if (rulesCall === 1) return jsonResponse(makeRulesState());
        if (rulesCall === 2) {
          init?.signal?.addEventListener('abort', () => {
            firstRules.reject(new DOMException('Aborted', 'AbortError'));
          });
          return firstRules.promise;
        }
        return secondRules.promise;
      }
      if (url === '/api/v1/rules/records') {
        recordsCall += 1;
        if (init?.signal) recordsSignals.push(init.signal);
        if (recordsCall === 1) {
          init?.signal?.addEventListener('abort', () => {
            firstRecords.reject(new DOMException('Aborted', 'AbortError'));
          });
          return firstRecords.promise;
        }
        return secondRecords.promise;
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

    // Fire two rapid background resync refreshes (supersedes first in-flight GET via AbortController)
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 11 });
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 12 });
    });

    await waitFor(() => {
      expect(rulesCall).toBeGreaterThanOrEqual(3);
    });
    expect(rulesSignals[1]?.aborted).toBe(true);

    await act(async () => {
      secondRules.resolve(
        jsonResponse(
          makeRulesState({
            generation: 'gen-newest',
            rules: [
              {
                id: 'newest-rule',
                enabled: true,
                when: { kind: 'resume' },
                action: { target_id: 'target-mac' },
              },
            ],
          }),
        ),
      );
    });

    await waitFor(() => {
      expect(screen.getByText('newest-rule')).toBeTruthy();
    });
    expect(screen.queryByTestId('automation-stale-banner')).toBeNull();

    // Test RecordsTab.handleRefresh abort exemption & reqSeqRef
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    const recRefreshButtons = screen.getAllByRole('button', { name: enMessages['common.refresh'] });
    const recordsRefreshBtn = recRefreshButtons[recRefreshButtons.length - 1];
    fireEvent.click(recordsRefreshBtn);
    fireEvent.click(recordsRefreshBtn);

    expect(recordsSignals[0]?.aborted).toBe(true);

    await act(async () => {
      secondRecords.resolve(
        jsonResponse({
          engine_available: true,
          records: [
            {
              at: '2026-12-02T12:00:00Z',
              trigger: 'event',
              decision: { rule_id: 'rec-newest', reason: 'submitted' },
            },
          ],
        }),
      );
    });

    await waitFor(() => {
      expect(screen.getByText('rec-newest')).toBeTruthy();
    });
    expect(screen.queryByTestId('automation-stale-banner')).toBeNull();
    wails.uninstall();
  });

  it('suppresses RemoteUpdateBanner for self-write ackedRulesGenRef and handles Keep draft / remote revert', async () => {
    const wails = installFakeWailsEvents();
    let remoteRules = makeRulesState({ generation: 'gen-1' });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(remoteRules);
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { rules: RulesStateResponse['rules'] };
        remoteRules = makeRulesState({ generation: 'gen-2', rules: body.rules });
        return jsonResponse(remoteRules);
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

    // Self-write toggle produces gen-2 -> ackedRulesGenRef suppresses RemoteUpdateBanner on resync echo
    fireEvent.click(screen.getByRole('switch', { name: 'Toggle rule wake-work' }));
    await waitFor(() => {
      expect(remoteRules.generation).toBe('gen-2');
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 20 });
    });
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    // Now open dirty editor and receive external gen-3 -> RemoteUpdateBanner appears
    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.change(screen.getByLabelText(enMessages['rules.priority']), {
      target: { value: '77' },
    });
    remoteRules = makeRulesState({
      generation: 'gen-3',
      rules: [
        {
          id: 'wake-work',
          enabled: false,
          priority: 55,
          when: { kind: 'resume', source: 'power' },
          action: { target_id: 'target-mac' },
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 21 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // Keep draft dismisses banner
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.keep_draft'],
      }),
    );
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    // Remote revert/change gen-4 re-opens banner
    remoteRules = makeRulesState({
      generation: 'gen-4',
      rules: [
        {
          id: 'wake-work',
          enabled: true,
          priority: 10,
          when: { kind: 'resume', source: 'power' },
          action: { target_id: 'target-mac' },
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 22 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // Reload latest resets in-progress form to remote server copy (priority=10)
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.reload_latest'],
      }),
    );
    await waitFor(() => {
      expect((screen.getByLabelText(enMessages['rules.priority']) as HTMLInputElement).value).toBe(
        '10',
      );
    });
    wails.uninstall();
  });

  it('discards out-of-order slow previewSchedule POST response using reqSeqRef + mountedRef', async () => {
    const firstPreview = createDeferred<Response>();
    const secondPreview = createDeferred<Response>();
    let previewCall = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/schedules/preview' && init?.method === 'POST') {
        previewCall += 1;
        // Verify no AbortSignal is required or breaks previewSchedule
        return previewCall === 1 ? firstPreview.promise : secondPreview.promise;
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }),
      ).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: enMessages['schedules.add'] }));

    const previewBtn = screen.getByRole('button', {
      name: enMessages['schedules.next_trigger_preview'],
    });
    fireEvent.click(previewBtn);
    fireEvent.click(previewBtn);

    await act(async () => {
      secondPreview.resolve(jsonResponse({ next_trigger: '2030-05-05T10:00:00Z' }));
    });
    await waitFor(() => {
      expect(screen.getByTestId('schedule-next-trigger-preview').textContent).toContain('2030');
    });

    // Late first response must NOT overwrite newer preview
    await act(async () => {
      firstPreview.resolve(jsonResponse({ next_trigger: '2025-01-01T00:00:00Z' }));
    });
    expect(screen.getByTestId('schedule-next-trigger-preview').textContent).toContain('2030');
    expect(screen.getByTestId('schedule-next-trigger-preview').textContent).not.toContain('2025');
  });

  it('re-opens RemoteUpdateBanner on 409 conflict even after Keep draft was clicked, and resets editor when reverted back to clean', async () => {
    const wails = installFakeWailsEvents();
    let remoteRules = makeRulesState({ generation: 'gen-1' });
    let remoteSchedules = makeSchedulesState({ generation: 'gen-1' });
    let ruleSaves = 0;
    let schedSaves = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(remoteRules);
      if (url === '/api/v1/schedules') return jsonResponse(remoteSchedules);
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        ruleSaves += 1;
        return jsonResponse({ error: { message: 'generation conflict' } }, 409);
      }
      if (url === '/api/v1/schedules/save' && init?.method === 'POST') {
        schedSaves += 1;
        return jsonResponse({ error: { message: 'generation conflict' } }, 409);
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

    // Dirty rules editor -> remote update gen-2 -> click Keep draft
    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.change(screen.getByLabelText(enMessages['rules.priority']), {
      target: { value: '42' },
    });
    remoteRules = makeRulesState({
      generation: 'gen-2',
      rules: [
        {
          id: 'wake-work',
          enabled: true,
          priority: 25,
          when: { kind: 'resume', source: 'power' },
          action: { target_id: 'target-mac' },
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 30 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.keep_draft'],
      }),
    );
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    // Saving with stale gen-1 triggers 409 -> MUST re-open RemoteUpdateBanner even with identical remote signature
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(ruleSaves).toBe(1);
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // Reverting dirty field back to original value (priority=10) applies pending & bumps reloadToken (syncs to priority=25)
    fireEvent.change(screen.getByLabelText(enMessages['rules.priority']), {
      target: { value: '10' },
    });
    await waitFor(() => {
      expect((screen.getByLabelText(enMessages['rules.priority']) as HTMLInputElement).value).toBe(
        '25',
      );
    });
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    // Same Keep draft + 409 check on SchedulesTab
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    fireEvent.click(
      within(document.querySelector('[data-schedule-id="evening-pc"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.change(screen.getByLabelText(enMessages['schedules.time']), {
      target: { value: '21:00' },
    });
    // Also verify dirty Add Schedule triggers unsaved draft guard modal
    fireEvent.click(screen.getByRole('button', { name: enMessages['schedules.add'] }));
    await screen.findByTestId('unsaved-draft-guard-modal');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));

    remoteSchedules = makeSchedulesState({
      generation: 'gen-2',
      schedules: [
        {
          id: 'evening-pc',
          enabled: true,
          time: '20:15',
          timezone: 'UTC',
          action: { target_id: 'target-pc' },
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 31 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.keep_draft'],
      }),
    );
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(schedSaves).toBe(1);
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    wails.uninstall();
  });

  it('blocks save POST and shows not_found_remote error instead of silent .map success when edited rule or schedule was deleted remotely', async () => {
    const wails = installFakeWailsEvents();
    let ruleSaveCalled = false;
    let schedSaveCalled = false;
    let currentRules = makeRulesState();
    let currentSchedules = makeSchedulesState();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(currentRules);
      if (url === '/api/v1/schedules') return jsonResponse(currentSchedules);
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        ruleSaveCalled = true;
        return jsonResponse(currentRules);
      }
      if (url === '/api/v1/schedules/save' && init?.method === 'POST') {
        schedSaveCalled = true;
        return jsonResponse(currentSchedules);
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

    // Open rule editor (clean), remote deletes wake-work via resync -> list updates without closing form
    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    currentRules = makeRulesState({ generation: 'gen-2', rules: [] });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 40 });
    });
    await waitFor(() => {
      expect(screen.queryByText('wake-work')).toBeNull();
    });

    // Edit & attempt Save -> MUST block save POST and display rules.error.not_found_remote
    fireEvent.change(screen.getByLabelText(enMessages['rules.priority']), {
      target: { value: '99' },
    });
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['rules.error.not_found_remote'])).toBeTruthy();
    });
    expect(ruleSaveCalled).toBe(false);

    // Discard dirty rule draft to switch to SchedulesTab
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.cancel'] }));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });

    // Open schedule editor (clean), remote deletes evening-pc via resync
    fireEvent.click(
      within(document.querySelector('[data-schedule-id="evening-pc"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    currentSchedules = makeSchedulesState({ generation: 'gen-2', schedules: [] });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 41 });
    });
    await waitFor(() => {
      expect(screen.queryByText('evening-pc')).toBeNull();
    });

    // Edit & attempt Save -> MUST block save POST and display schedules.error.not_found_remote
    fireEvent.change(screen.getByLabelText(enMessages['schedules.time']), {
      target: { value: '20:00' },
    });
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['schedules.error.not_found_remote'])).toBeTruthy();
    });
    expect(schedSaveCalled).toBe(false);
    wails.uninstall();
  });

  it('closes edited rule or schedule panel on RemoteUpdateBanner Reload latest after 409 conflict deletes it', async () => {
    let ruleSaveCalled = false;
    let schedSaveCalled = false;
    let currentRules = makeRulesState();
    let currentSchedules = makeSchedulesState();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(currentRules);
      if (url === '/api/v1/schedules') return jsonResponse(currentSchedules);
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        ruleSaveCalled = true;
        return jsonResponse({ error: { message: 'generation conflict' } }, 409);
      }
      if (url === '/api/v1/schedules/save' && init?.method === 'POST') {
        schedSaveCalled = true;
        return jsonResponse({ error: { message: 'generation conflict' } }, 409);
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

    // Open rule editor and dirty it
    fireEvent.click(
      within(document.querySelector('[data-rule-id="wake-work"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.change(screen.getByLabelText(enMessages['rules.priority']), {
      target: { value: '99' },
    });

    // Simulate remote deletion of wake-work via 409 conflict triggering silent reload -> RemoteUpdateBanner
    currentRules = makeRulesState({ generation: 'gen-2', rules: [] });
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));

    await waitFor(() => {
      expect(ruleSaveCalled).toBe(true);
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // Clicking Reload latest MUST close the editor panel because wake-work was deleted remotely
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.reload_latest'],
      }),
    );
    await waitFor(() => {
      expect(screen.queryByLabelText(enMessages['rules.id'])).toBeNull();
    });

    // Same for schedules: 409 conflict -> RemoteUpdateBanner -> Reload latest closes deleted schedule editor
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    await waitFor(() => {
      expect(screen.getByText('evening-pc')).toBeTruthy();
    });
    fireEvent.click(
      within(document.querySelector('[data-schedule-id="evening-pc"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.change(screen.getByLabelText(enMessages['schedules.time']), {
      target: { value: '20:00' },
    });
    currentSchedules = makeSchedulesState({ generation: 'gen-2', schedules: [] });
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(schedSaveCalled).toBe(true);
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: enMessages['common.reload_latest'],
      }),
    );
    await waitFor(() => {
      expect(screen.queryByLabelText(enMessages['schedules.id'])).toBeNull();
    });
  });

  it('prunes hidden condition fields, shows extraAttributes warning in usb_state mode, rejects IME Enter, and links to targets when empty', async () => {
    let savedRules: RulesStateResponse['rules'] = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules')
        return jsonResponse(
          makeRulesState({
            targets: [],
            rules: [
              {
                id: 'usb-with-extra',
                enabled: true,
                when: {
                  kind: 'usb_added',
                  usb: { vendor_id: 0x1234 },
                  attributes: { port: 'left' },
                },
                action: { target_id: 'target-mac' },
              },
            ],
          }),
        );
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState({ targets: [] }));
      if (url === '/api/v1/rules/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { rules: RulesStateResponse['rules'] };
        savedRules = body.rules;
        return jsonResponse(
          makeRulesState({ generation: 'gen-2', targets: [], rules: body.rules }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <TestHarness />
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('rules-list-empty-targets-hint')).toBeTruthy();
    });

    // Edit rule with extraAttributes and switch to usb_state -> warning visible
    fireEvent.click(
      within(document.querySelector('[data-rule-id="usb-with-extra"]') as HTMLElement).getByRole(
        'button',
        { name: enMessages['common.edit'] },
      ),
    );
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.mode.usb_state'] }));
    expect(screen.getByTestId('rules-extra-attrs-usb-warning')).toBeTruthy();

    // IME composition Enter must NOT submit
    const idInput = screen.getByLabelText(enMessages['rules.id']);
    fireEvent.keyDown(idInput, { key: 'Enter', isComposing: true });
    fireEvent.keyDown(idInput, { key: 'Enter', keyCode: 229 });
    expect(savedRules).toHaveLength(0);

    // Save in usb_state mode omits extra attributes
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));
    await waitFor(() => {
      expect(savedRules).toHaveLength(1);
    });
    expect(savedRules[0].when).toEqual({
      usb_present: true,
      usb: { vendor_id: 0x1234 },
    });
    expect(savedRules[0].when).not.toHaveProperty('attributes');

    // Empty targets Go to Targets navigates to 'targets'
    fireEvent.click(
      within(screen.getByTestId('rules-list-empty-targets-hint')).getByRole('button', {
        name: enMessages['automation.go_to_targets'],
      }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('test-active-page').textContent).toBe('targets');
    });
  });

  it('keeps Simulator alive with hidden attr, validates ISO/attr/reserved session_id, omits vendor_id:0, and refreshes observedAt (D-X-2)', async () => {
    const previewBodies: Array<{ event: Record<string, unknown> }> = [];
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-12-01T10:00:00.000Z'));

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/preview' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { event: Record<string, unknown> };
        previewBodies.push(body);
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
      expect(screen.getByTestId('simulator-keepalive')).toBeTruthy();
    });

    // While on rules tab, keep-alive container has native hidden attribute
    expect(screen.getByTestId('simulator-keepalive').hasAttribute('hidden')).toBe(true);

    // Switch to Simulator tab
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(screen.getByTestId('simulator-keepalive').hasAttribute('hidden')).toBe(false);

    const observedInput = screen.getByLabelText(
      enMessages['rules.observed_at'],
    ) as HTMLInputElement;
    expect(observedInput.value).toBe('2026-12-01T10:00:00.000Z');

    // D-X-2: Advance clock, switch away and back -> auto-refreshes observedAt
    vi.setSystemTime(new Date('2026-12-01T10:05:00.000Z'));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.rules'] }));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(observedInput.value).toBe('2026-12-01T10:05:00.000Z');

    // Manual edit pauses auto-overwrite and invalid ISO triggers aria-invalid + focus
    fireEvent.change(observedInput, { target: { value: 'not-an-iso-date' } });
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['simulator.error.observed_at_invalid'])).toBeTruthy();
    });
    expect(observedInput.getAttribute('aria-invalid')).toBe('true');
    expect(document.activeElement).toBe(observedInput);

    // Switch away and back with manual edit -> preserved
    vi.setSystemTime(new Date('2026-12-01T10:10:00.000Z'));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.rules'] }));
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(observedInput.value).toBe('not-an-iso-date');

    // Click Now resumes fresh timestamp
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.set_now'] }));
    expect(observedInput.value).toBe('2026-12-01T10:10:00.000Z');

    // Add half-filled extra attribute -> rejected with aria-invalid + focus
    fireEvent.click(screen.getByRole('button', { name: enMessages['common.add'] }));
    const keyInput = screen.getByRole('textbox', { name: 'Attribute key 1' });
    const valInput = screen.getByRole('textbox', { name: 'Attribute value 1' });
    fireEvent.change(keyInput, { target: { value: 'port' } });
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['simulator.error.attr_incomplete'])).toBeTruthy();
    });
    expect(keyInput.getAttribute('aria-invalid')).toBe('true');

    // Reserved session_id rejected
    fireEvent.change(keyInput, { target: { value: 'session_id' } });
    fireEvent.change(valInput, { target: { value: 'spoofed' } });
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    await waitFor(() => {
      expect(screen.getByText(enMessages['simulator.error.reserved_session_id'])).toBeTruthy();
    });

    // Valid custom attribute + USB serial only -> MUST NOT inject vendor_id:0 or product_id:0
    fireEvent.change(keyInput, { target: { value: 'port' } });
    fireEvent.change(valInput, { target: { value: 'thunderbolt' } });
    fireEvent.change(screen.getByLabelText(enMessages['automation.usb_serial']), {
      target: { value: 'SN-ONLY' },
    });
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));

    await waitFor(() => {
      expect(previewBodies).toHaveLength(1);
    });
    expect(previewBodies[0].event.usb).toEqual({ serial: 'SN-ONLY' });
    expect(previewBodies[0].event.usb).not.toHaveProperty('vendor_id');
    expect(previewBodies[0].event.usb).not.toHaveProperty('product_id');
    expect(previewBodies[0].event.attributes).toEqual({ port: 'thunderbolt' });
  });

  it('filters & sorts before 100-item truncation, expands progressively (+100), and resets limit on filter/resubmit', async () => {
    const manyRecords: AutomationRecord[] = Array.from({ length: 150 }, (_, i) => ({
      at: new Date(Date.UTC(2026, 11, 1, 0, i)).toISOString(),
      trigger: 'event',
      decision: {
        rule_id: `rule-${String(i).padStart(3, '0')}`,
        reason: i === 5 ? 'conflict' : 'submitted',
        request: { target_id: 'target-mac' },
      },
    }));

    const manyDecisions: RuleDecision[] = Array.from({ length: 150 }, (_, i) => ({
      rule_id: `sim-rule-${String(i).padStart(3, '0')}`,
      reason: 'ready',
      request: { target_id: 'target-mac' },
    }));

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState({ records: manyRecords }));
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/preview' && init?.method === 'POST') {
        return jsonResponse({ generation: 'gen-1', decisions: manyDecisions });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByRole('radio', { name: enMessages['automation.tab.records'] }),
      ).toBeTruthy();
    });

    // RecordsTab: 150 items sorted newest-first, truncated at 100
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    const showMoreRecords = await screen.findByTestId('records-show-more');
    expect(showMoreRecords.textContent).toContain('Showing 100 of 150');
    expect(screen.queryByText('rule-005')).toBeNull();

    // Expand progressively
    fireEvent.click(showMoreRecords);
    await waitFor(() => {
      expect(screen.getByText('rule-005')).toBeTruthy();
    });
    expect(screen.queryByTestId('records-show-more')).toBeNull();

    // Filter finds rule-005 (oldest, beyond initial 100) and resets visibleLimit when cleared
    const searchInput = screen.getByRole('searchbox');
    fireEvent.change(searchInput, { target: { value: 'rule-005' } });
    expect(screen.getByText('rule-005')).toBeTruthy();
    fireEvent.change(searchInput, { target: { value: '' } });
    expect(screen.getByTestId('records-show-more').textContent).toContain('Showing 100 of 150');

    // SimulatorTab: 150 decisions truncated at 100, expands, and resets on resubmit
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    const showMoreSim = await screen.findByTestId('simulator-show-more');
    expect(showMoreSim.textContent).toContain('Showing 100 of 150');

    fireEvent.click(showMoreSim);
    expect(screen.getByText('sim-rule-149')).toBeTruthy();
    expect(screen.queryByTestId('simulator-show-more')).toBeNull();

    // Re-submit resets visibleLimit back to 100
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    await waitFor(() => {
      expect(screen.getByTestId('simulator-show-more').textContent).toContain('Showing 100 of 150');
    });
  });

  it('rejects rule save with validation focus and aria-invalid when required fields are invalid', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState());
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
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

    fireEvent.click(screen.getByRole('button', { name: enMessages['rules.new'] }));
    fireEvent.click(screen.getByRole('button', { name: enMessages['targets.ui.save_apply'] }));

    const idInput = screen.getByLabelText(enMessages['rules.id']);
    await waitFor(() => {
      expect(screen.getByText(enMessages['rules.error.id_required'])).toBeTruthy();
    });
    expect(idInput.getAttribute('aria-invalid')).toBe('true');
    expect(idInput.getAttribute('aria-describedby')).toBe('rule-form-error');
    expect(document.activeElement).toBe(idInput);
  });

  it('orders same-timestamp records deterministically across PAGE_STEP=100 and breaks Simulator ties by code-point target_id + order', async () => {
    const sameTs = '2026-12-01T10:00:00Z';
    const tiedRecords: AutomationRecord[] = Array.from({ length: 105 }, (_, i) => ({
      at: sameTs,
      trigger: 'event',
      event: {
        id: `evt-${String(i).padStart(3, '0')}`,
        kind: 'usb_added',
        source: 'iokit',
        observed_at: sameTs,
      },
      decision: {
        rule_id: `rule-${String(i).padStart(3, '0')}`,
        reason: 'submitted',
        request: { target_id: 'target-mac' },
      },
    }));

    const tiedDecisions: RuleDecision[] = [
      {
        rule_id: 'dup-rule',
        reason: 'ready',
        request: { target_id: 'target-z' },
        display_ids: ['disp-1'],
      },
      {
        rule_id: 'dup-rule',
        reason: 'ready',
        request: { target_id: 'target-a' },
        display_ids: ['disp-1'],
      },
      {
        rule_id: 'dup-rule',
        reason: 'ready',
        request: { target_id: 'target-m' },
        display_ids: ['disp-2'],
      },
      {
        rule_id: 'dup-rule',
        reason: 'ready',
        request: { target_id: 'target-a' },
        display_ids: ['disp-2'],
      },
    ];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') return jsonResponse(makeRulesState({ records: tiedRecords }));
      if (url === '/api/v1/schedules') return jsonResponse(makeSchedulesState());
      if (url === '/api/v1/rules/preview' && init?.method === 'POST') {
        return jsonResponse({ generation: 'gen-1', decisions: tiedDecisions });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="automation">
        <AutomationPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByRole('radio', { name: enMessages['automation.tab.records'] }),
      ).toBeTruthy();
    });

    // RecordsTab: 105 条同秒级时间戳，首屏精确为 rule-104..rule-005
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    const showMore = await screen.findByTestId('records-show-more');
    expect(showMore.textContent).toContain('Showing 100 of 105');

    const getRowRuleIds = () =>
      Array.from(document.querySelectorAll('tbody tr')).map(
        (tr) => tr.querySelectorAll('td')[2]?.textContent?.split('→')[0]?.trim() ?? '',
      );

    const expectedAll = Array.from(
      { length: 105 },
      (_, idx) => `rule-${String(104 - idx).padStart(3, '0')}`,
    );
    expect(getRowRuleIds()).toEqual(expectedAll.slice(0, 100));

    // 点击 records-show-more 后出现 rule-004..rule-000，且完整顺序为 rule-104..rule-000
    fireEvent.click(showMore);
    await waitFor(() => {
      expect(getRowRuleIds()).toEqual(expectedAll);
    });

    // SimulatorTab: 同 (rule_id, reason) 按 target_id 码点升序，同 target_id 按原始 order 升序
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    fireEvent.click(screen.getByRole('button', { name: enMessages['automation.run_simulation'] }));
    await waitFor(() => {
      expect(screen.getAllByText('dup-rule')).toHaveLength(4);
    });
    const simRows = screen
      .getAllByText('dup-rule')
      .map((el) => el.parentElement?.textContent ?? '');
    expect(simRows).toEqual([
      'dup-ruletarget-a · Left Monitor',
      'dup-ruletarget-a · Right Monitor',
      'dup-ruletarget-m · Right Monitor',
      'dup-ruletarget-z · Left Monitor',
    ]);
  });

  it('isolates automation-stale-banner to the active tab domain (rules/records/simulator vs schedules)', async () => {
    const wails = installFakeWailsEvents();
    let failRules = false;
    let failSchedules = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules') {
        return failRules
          ? jsonResponse({ error: 'rules refresh boom' }, 502)
          : jsonResponse(makeRulesState());
      }
      if (url === '/api/v1/schedules') {
        return failSchedules
          ? jsonResponse({ error: 'schedules refresh boom' }, 502)
          : jsonResponse(makeSchedulesState());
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

    // 仅 rules 刷新失败：rules/records/simulator 显示横幅，schedules 隔离不显示
    failRules = true;
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 50 });
    });
    await waitFor(() => {
      expect(screen.getByTestId('automation-stale-banner').textContent).toContain(
        'rules refresh boom',
      );
    });
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    expect(screen.queryByTestId('automation-stale-banner')).toBeNull();

    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.records'] }));
    expect(screen.getByTestId('automation-stale-banner').textContent).toContain(
      'rules refresh boom',
    );
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.simulator'] }));
    expect(screen.getByTestId('automation-stale-banner').textContent).toContain(
      'rules refresh boom',
    );

    // 仅 schedules 刷新失败：rules/records/simulator 不显示横幅，schedules 显示
    failRules = false;
    failSchedules = true;
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 51 });
    });
    await waitFor(() => {
      expect(screen.queryByTestId('automation-stale-banner')).toBeNull();
    });
    fireEvent.click(screen.getByRole('radio', { name: enMessages['automation.tab.schedules'] }));
    expect(screen.getByTestId('automation-stale-banner').textContent).toContain(
      'schedules refresh boom',
    );
    wails.uninstall();
  });
});
