import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../../App';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  DisplaysStateResponse,
  HistoryListResponse,
  HotkeysResponse,
  LoggingResponse,
  RulesStateResponse,
  SchedulesStateResponse,
  SettingsResponse,
  TargetsStateResponse,
  WorkbenchResponse,
} from '../../types/api';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeWorkbench(
  overrides?: Partial<WorkbenchResponse['view']>,
  extra?: Pick<Partial<WorkbenchResponse>, 'groups' | 'displays'>,
): WorkbenchResponse {
  return {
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
      ...overrides,
    },
    groups: extra?.groups ?? [],
    displays: extra?.displays ?? [],
    unconfigured_count: 0,
    start_commands: [],
  };
}

function makeBootstrap(options?: {
  platform?: string;
  locale?: string;
  messages?: Record<string, string>;
  workbench?: WorkbenchResponse;
}): BootstrapResponse {
  const locale = options?.locale ?? 'en';
  return {
    token: 'tok-guard',
    platform: options?.platform ?? 'darwin',
    theme: 'light',
    language: { preference: locale, locale, revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: { preference: locale, locale, revision: 1, messages: options?.messages ?? {} },
    daemon: { connected: true, connecting: false, busy: false, message: 'Connected' },
    workbench: options?.workbench ?? makeWorkbench(),
    hotkeys: [],
  };
}

function makeDisplaysState(overrides?: Partial<DisplaysStateResponse>): DisplaysStateResponse {
  return {
    connected: true,
    busy: false,
    generation: 'gen-disp-1',
    displays: [
      {
        id: 'disp-main',
        name: 'Dell U2723QE',
        identity: { manufacturer: 'DEL', serial: 'SN-1001', path: 'i2c-1' },
        binding: { path: 'i2c-1' },
        match_status: 'matched',
        ddc_status: 'ok',
        mapped_targets: ['tgt-1'],
        calibrations: [],
      },
    ],
    candidates: [
      {
        backend_id: 'cand-new',
        name: 'Extra Display',
        identity: { manufacturer: 'LG', serial: 'SN-2002', path: 'i2c-2' },
        claimed: false,
      },
    ],
    targets: [
      {
        id: 'tgt-1',
        name: 'MacBook Pro',
        inputs: [{ display_id: 'disp-main', scheme_id: 'in-1' }],
      },
    ],
    input_schemes: [{ id: 'in-1', protocol: 'vcp', vcp_code: 0x60, value: 15 }],
    input_presets: [],
    can_scan: true,
    can_bind: true,
    ...overrides,
  };
}

function makeTargetsState(overrides?: Partial<TargetsStateResponse>): TargetsStateResponse {
  return {
    connected: true,
    ready: true,
    generation: 'gen-tgt-1',
    revision: 1,
    dirty: false,
    can_reload: true,
    displays: [{ id: 'disp-1', name: 'Left Monitor', identity: { serial: 'S1' } }],
    input_schemes: [{ id: 'dp-15', protocol: 'vcp', vcp_code: 0x60, value: 15 }],
    groups: [{ id: 'grp-1', name: 'Desk Pair', display_ids: ['disp-1'] }],
    targets: [
      {
        id: 'tgt-1',
        name: 'MacBook Pro',
        inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
      },
    ],
    presence: { 'disp-1': { available: true, stale: false, reason: '' } },
    preview: { active: false, unknown: false, pending: false },
    ...overrides,
  };
}

function makeHotkeysResponse(): HotkeysResponse {
  return {
    revision: 1,
    bindings: [
      {
        id: 'hk-work',
        enabled: true,
        accelerator: 'Cmd+Shift+1',
        action: { target_id: 'tgt-1', group_id: 'grp-1' },
      },
    ],
    statuses: [
      {
        id: 'hk-work',
        accelerator: 'Cmd+Shift+1',
        enabled: true,
        state: 'active',
      },
    ],
    paused: false,
    supported: true,
    persisted: true,
    targets: [{ id: 'tgt-1', name: 'MacBook Pro' }],
    groups: [{ id: 'grp-1', name: 'Desk Pair' }],
    displays: [{ id: 'disp-1', name: 'Left Monitor' }],
  };
}

function makeRulesState(): RulesStateResponse {
  return {
    connected: true,
    generation: 'gen-rule-1',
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
        action: { target_id: 'tgt-1' },
      },
    ],
    capabilities: [
      { kind: 'resume', available: true, filter_fields: ['source'] },
      { kind: 'usb_added', available: true, filter_fields: ['source', 'usb.vendor_id'] },
    ],
    usb_state_available: true,
    usb_state_filter_fields: ['usb.vendor_id'],
    targets: [{ id: 'tgt-1', name: 'MacBook Pro' }],
    groups: [{ id: 'grp-1', name: 'Desk Pair' }],
    displays: [{ id: 'disp-1', name: 'Left Monitor' }],
    records: [],
  };
}

function makeSchedulesState(): SchedulesStateResponse {
  return {
    connected: true,
    generation: 'gen-sched-1',
    writable: true,
    local_timezone: 'Asia/Shanghai',
    timer: {
      configured: true,
      running: true,
      resume_available: true,
      skip_guaranteed: true,
    },
    schedules: [
      {
        id: 'morning-work',
        enabled: true,
        time: '09:00',
        timezone: 'Asia/Shanghai',
        action: { target_id: 'tgt-1' },
      },
    ],
    statuses: [],
    targets: [{ id: 'tgt-1', name: 'MacBook Pro' }],
    groups: [{ id: 'grp-1', name: 'Desk Pair' }],
    displays: [{ id: 'disp-1', name: 'Left Monitor' }],
  };
}

function makeSettingsResponse(): SettingsResponse {
  return {
    revision: 1,
    version: '1',
    loaded: true,
    uncertain: false,
    file_unknown: false,
    language: 'en',
    theme: 'light',
    config_path: '/Users/test/DisplayKVM/settings.json',
    active_config_path: '/Users/test/DisplayKVM/settings.json',
    config_known: true,
    profile_exists: true,
    unsaved_document: false,
    document_available: true,
    service: { supported: true, known: true, enabled: false, ready: true },
    desktop: { supported: false, known: false, enabled: false },
    can_pick: true,
    can_save_file: true,
    can_save: true,
  };
}

function makeLoggingResponse(): LoggingResponse {
  return {
    revision: 2,
    default_dir: '/Users/test/Library/Logs/DisplayKVM',
    effective_dir: '/Users/test/Library/Logs/DisplayKVM',
    can_pick_dir: true,
    can_open_dir: true,
    daemon_connected: true,
    persisted: true,
    file_unknown: false,
    config: {
      dir: '',
      level: 'info',
      max_size_mb: 20,
      auto_clean: true,
      retention_days: 14,
    },
  };
}

function makeHistoryResponse(): HistoryListResponse {
  return {
    revision: 3,
    max_steps: 10,
    min_steps: 0,
    max_allowed_steps: 50,
    enabled: true,
    can_undo: false,
    daemon_connected: true,
    file_unknown: false,
    source: 'daemon',
    items: [],
  };
}

function blurActiveElement() {
  if (document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
}

function navButton(pageId: string): HTMLButtonElement {
  const el = document.querySelector(`[data-nav-id="${pageId}"]`);
  if (!(el instanceof HTMLButtonElement)) {
    throw new Error(`Sidebar nav button not found for ${pageId}`);
  }
  return el;
}

describe('Unsaved Draft Navigation Guard across all four draft pages', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-guard');
    window.localStorage.clear();
    window.history.replaceState({}, '', '/');
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('guards Targets page on sidebar click and shortcut navigation with Cancel, Discard & Leave, and Save & Leave', async () => {
    let targetsState = makeTargetsState();
    let saveCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets' && method === 'GET') return jsonResponse(targetsState);
      if (url === '/api/v1/targets/save' && method === 'POST') {
        saveCalls += 1;
        const body = JSON.parse(String(init?.body)) as { targets: TargetsStateResponse['targets'] };
        targetsState = {
          ...targetsState,
          revision: targetsState.revision + 1,
          targets: body.targets,
        };
        return jsonResponse(targetsState);
      }
      if (url === '/api/v1/settings') return jsonResponse(makeSettingsResponse());
      if (url === '/api/v1/logging') return jsonResponse(makeLoggingResponse());
      if (url === '/api/v1/settings/history') return jsonResponse(makeHistoryResponse());
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="targets" />);

    const nameInput = (await screen.findByDisplayValue('MacBook Pro')) as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'MacBook Pro M4' } });
    blurActiveElement();

    // 1. 侧边栏点击切换触发弹窗 -> 留在当前页且草稿完整
    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    expect(screen.getByTestId('draft-guard-cancel').textContent).toBe('Stay on Page');
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    await waitFor(() => {
      expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();
    });
    expect(container.querySelector('[data-page="targets"]')).not.toBeNull();
    expect((screen.getByDisplayValue('MacBook Pro M4') as HTMLInputElement).value).toBe(
      'MacBook Pro M4',
    );

    // 2. 快捷键 Cmd+, 切到设置页触发弹窗 -> 放弃修改并离开，状态重置并成功切页
    fireEvent.keyDown(window, { key: ',', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(container.querySelector('[data-page="settings"]')).not.toBeNull();
    });

    // 3. 切回目标页确认草稿已被丢弃，再次修改后通过「保存并离开」提交并跳转
    fireEvent.click(navButton('targets'));
    const reloadedInput = (await screen.findByDisplayValue('MacBook Pro')) as HTMLInputElement;
    fireEvent.change(reloadedInput, { target: { value: 'Workstation' } });
    blurActiveElement();

    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));
    await waitFor(() => {
      expect(saveCalls).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });
  });

  it('guards Hotkeys page on sidebar click and shortcut navigation with Cancel, Discard & Leave, and Save & Leave', async () => {
    let hotkeysState = makeHotkeysResponse();
    let saveCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys' && method === 'GET') return jsonResponse(hotkeysState);
      if (url === '/api/v1/hotkeys' && method === 'PUT') {
        saveCalls += 1;
        const body = JSON.parse(String(init?.body)) as { bindings: HotkeysResponse['bindings'] };
        hotkeysState = { ...hotkeysState, bindings: body.bindings };
        return jsonResponse(hotkeysState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="hotkeys" />);

    // 懒加载首帧挂载时 Add Hotkey 按钮处于 disabled，需等待加载完成后再点击
    await waitFor(() => {
      const addBtn = screen.getByRole('button', { name: 'Add Hotkey' }) as HTMLButtonElement;
      expect(addBtn.disabled).toBe(false);
      expect(screen.getAllByRole('switch').length).toBeGreaterThan(0);
    });

    // 新增一条未保存热键，使草稿变脏
    fireEvent.click(screen.getByRole('button', { name: 'Add Hotkey' }));
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Discard' }).length).toBeGreaterThan(0);
    });

    // 1. 快捷键 Cmd+1 拦截 -> 取消留在 Hotkeys
    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect(container.querySelector('[data-page="hotkeys"]')).not.toBeNull();
    expect(screen.getAllByRole('button', { name: 'Discard' }).length).toBeGreaterThan(0);

    // 2. 侧边栏点击切换 -> 放弃修改并离开
    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });

    // 3. 切回 Hotkeys，修改现有热键（切换启用开关），通过「保存并离开」提交并跳转
    fireEvent.click(navButton('hotkeys'));
    // 切回 Hotkeys 时同样需等待热键列表加载完成且按钮解除禁用
    await waitFor(() => {
      const addBtn = screen.getByRole('button', { name: 'Add Hotkey' }) as HTMLButtonElement;
      expect(addBtn.disabled).toBe(false);
      expect(screen.getAllByRole('switch').length).toBeGreaterThan(0);
    });
    const switches = screen.getAllByRole('switch');
    fireEvent.click(switches[0]);
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Discard' }).length).toBeGreaterThan(0);
    });

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));
    await waitFor(() => {
      expect(saveCalls).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });
  });

  it('guards Automation page (Rules and Schedules tabs) on sub-tab switch, sidebar click, and shortcut navigation', async () => {
    let rulesState = makeRulesState();
    let schedulesState = makeSchedulesState();
    let ruleSaves = 0;
    let scheduleSaves = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/rules' && method === 'GET') return jsonResponse(rulesState);
      if (url === '/api/v1/rules/save' && method === 'POST') {
        ruleSaves += 1;
        const body = JSON.parse(String(init?.body)) as { rules: RulesStateResponse['rules'] };
        rulesState = { ...rulesState, rules: body.rules };
        return jsonResponse(rulesState);
      }
      if (url === '/api/v1/schedules' && method === 'GET') return jsonResponse(schedulesState);
      if (url === '/api/v1/schedules/save' && method === 'POST') {
        scheduleSaves += 1;
        const body = JSON.parse(String(init?.body)) as {
          schedules: SchedulesStateResponse['schedules'];
        };
        schedulesState = { ...schedulesState, schedules: body.schedules };
        return jsonResponse(schedulesState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="automation" />);

    // Part A: Rules 子标签未保存草稿拦截（新建规则并键入改动后切换子标签 -> 取消，再切换 -> 放弃并进入 Schedules）
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'New rule' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'New rule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Save & Apply' })).toBeTruthy();
    });
    fireEvent.change(document.getElementById('rule-id-input') as HTMLInputElement, {
      target: { value: 'draft-rule-1' },
    });
    blurActiveElement();

    // 切到 Schedules 子标签应弹出防误丢弹窗
    fireEvent.click(screen.getByRole('radio', { name: /Schedules/i }));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    // 取消 -> 留在 Rules 且编辑器仍存在
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect(screen.getByRole('button', { name: 'Save & Apply' })).toBeTruthy();

    // 再次点击 Schedules -> 放弃并进入 Schedules
    fireEvent.click(screen.getByRole('radio', { name: /Schedules/i }));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Add schedule' })).toBeTruthy();
    });

    // Part B: Schedules 子标签未保存草稿拦截（新建日程 -> Cmd+1 快捷键切页 -> 保存并离开）
    fireEvent.click(screen.getByRole('button', { name: 'Add schedule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Save & Apply' })).toBeTruthy();
    });
    fireEvent.change(document.getElementById('schedule-id-input') as HTMLInputElement, {
      target: { value: 'evening-pc' },
    });
    blurActiveElement();

    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));
    await waitFor(() => {
      expect(scheduleSaves).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });

    // Part C: 返回 Automation 验证 Rules 草稿的「保存并离开」
    fireEvent.click(navButton('automation'));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'New rule' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'New rule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Save & Apply' })).toBeTruthy();
    });
    fireEvent.change(document.getElementById('rule-id-input') as HTMLInputElement, {
      target: { value: 'dock-connect' },
    });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));
    await waitFor(() => {
      expect(ruleSaves).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });
  });

  it('guards Settings page, disables Save & Leave when validation fails, and supports Discard & Leave and Save & Leave', async () => {
    let loggingState = makeLoggingResponse();
    let loggingSaves = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging' && method === 'PUT') {
        loggingSaves += 1;
        const body = JSON.parse(String(init?.body)) as { max_size_mb: number };
        loggingState = {
          ...loggingState,
          revision: loggingState.revision + 1,
          config: { ...loggingState.config, max_size_mb: body.max_size_mb },
        };
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="settings" />);

    await waitFor(() => {
      expect(document.getElementById('logging-max-size')).not.toBeNull();
    });
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;

    // 1. 输入非法值（999 MB）触发校验错误 -> 切页弹窗应禁用「保存并离开」并展示修复提示
    fireEvent.change(maxSizeInput, { target: { value: '999' } });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    const saveAndLeaveBtn = screen.getByTestId('draft-guard-save') as HTMLButtonElement;
    expect(saveAndLeaveBtn.disabled).toBe(true);
    expect(screen.getByText(/validation errors/i)).toBeTruthy();

    // 点击取消回到设置页，修正为合法值 42
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    await waitFor(() => {
      expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();
    });
    expect(container.querySelector('[data-page="settings"]')).not.toBeNull();

    // 2. 快捷键 Cmd+1 切页 -> 放弃修改并离开，状态重置
    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });

    // 3. 切回设置页，输入合法值 42，通过「保存并离开」提交并跳转
    fireEvent.keyDown(window, { key: ',', metaKey: true });
    await waitFor(() => {
      expect(container.querySelector('[data-page="settings"]')).not.toBeNull();
      expect((document.getElementById('logging-max-size') as HTMLInputElement).value).toBe('20');
    });

    fireEvent.change(document.getElementById('logging-max-size') as HTMLInputElement, {
      target: { value: '42' },
    });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    expect((screen.getByTestId('draft-guard-save') as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByTestId('draft-guard-save'));
    await waitFor(() => {
      expect(loggingSaves).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });
  });

  it('guards Displays page for port form and candidate drafts and refreshes workbench after Save & Leave', async () => {
    let displaysState = makeDisplaysState();
    let schemeSaves = 0;
    let workbenchFetches = 0;
    let latestWorkbench = makeWorkbench(
      {
        revision: 1,
        targets: [{ id: 'tgt-1', name: 'Old Target' }],
      },
      {
        groups: [
          {
            id: 'grp-1',
            name: 'Desk Pair',
            display_ids: ['disp-main'],
            targets: [
              {
                target_id: 'tgt-1',
                target_name: 'Old Target',
                ready: true,
                display_count: 1,
              },
            ],
          },
        ],
        displays: [
          {
            id: 'disp-main',
            name: 'Dell U2723QE',
            available: true,
            reason: '',
            selected: false,
            targets: [],
          },
        ],
      },
    );

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ workbench: latestWorkbench }));
      }
      if (url === '/api/v1/displays' && method === 'GET') {
        return jsonResponse(displaysState);
      }
      if (url === '/api/v1/displays/probe-all' && method === 'POST') {
        return jsonResponse(displaysState);
      }
      if (url === '/api/v1/displays/disp-main/schemes' && method === 'POST') {
        schemeSaves += 1;
        displaysState = {
          ...displaysState,
          input_schemes: [
            ...displaysState.input_schemes,
            { id: 'in-2', protocol: 'vcp', vcp_code: 0x60, value: 18 },
          ],
        };
        latestWorkbench = makeWorkbench(
          {
            revision: 5,
            canSwitch: true,
            targets: [{ id: 'tgt-1', name: 'Refreshed Display Target v5' }],
            displays: [
              {
                id: 'disp-main',
                name: 'Dell U2723QE',
                available: true,
                reason: '',
                selected: false,
              },
            ],
          },
          {
            groups: [
              {
                id: 'grp-1',
                name: 'Desk Pair',
                display_ids: ['disp-main'],
                targets: [
                  {
                    target_id: 'tgt-1',
                    target_name: 'Refreshed Display Target v5',
                    ready: true,
                    display_count: 1,
                  },
                ],
              },
            ],
            displays: [
              {
                id: 'disp-main',
                name: 'Dell U2723QE',
                available: true,
                reason: '',
                selected: false,
                targets: [],
              },
            ],
          },
        );
        return jsonResponse(displaysState);
      }
      if (url === '/api/v1/workbench' && method === 'GET') {
        workbenchFetches += 1;
        return jsonResponse(latestWorkbench);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="displays" />);

    const portNameInput = (await waitFor(() => {
      const el = document.getElementById('port-name-input');
      if (!(el instanceof HTMLInputElement)) throw new Error('port-name-input not mounted');
      return el;
    })) as HTMLInputElement;

    // 1. 端口表单脏态：侧栏点击拦截 -> 取消留原页并保留草稿
    fireEvent.change(portNameInput, { target: { value: 'HDMI Draft' } });
    blurActiveElement();
    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    expect((screen.getByTestId('draft-guard-save') as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    await waitFor(() => {
      expect(screen.queryByTestId('unsaved-draft-guard-modal')).toBeNull();
    });
    expect(container.querySelector('[data-page="displays"]')).not.toBeNull();
    expect((document.getElementById('port-name-input') as HTMLInputElement).value).toBe(
      'HDMI Draft',
    );

    // 2. 候选纳管草稿脏态：Save & Leave 应禁用，放弃修改后可切页
    fireEvent.click(container.querySelector('[data-candidate-item="cand-new"] button') as Element);
    const candNameInput = (await waitFor(() => {
      const el = document.getElementById('candidate-display-name');
      if (!(el instanceof HTMLInputElement)) throw new Error('candidate-display-name not mounted');
      return el;
    })) as HTMLInputElement;
    fireEvent.change(candNameInput, { target: { value: 'Side Display Draft' } });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    expect((screen.getByTestId('draft-guard-save') as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
    });

    // 3. 切回显示器页并编辑端口表单 -> Save & Leave 保存并卸载后触发顶层工作台刷新
    fireEvent.click(navButton('displays'));
    const reloadedPortInput = (await waitFor(() => {
      const el = document.getElementById('port-name-input');
      if (!(el instanceof HTMLInputElement)) throw new Error('port-name-input not reloaded');
      return el;
    })) as HTMLInputElement;
    expect(reloadedPortInput.value).toBe('');
    fireEvent.change(reloadedPortInput, { target: { value: 'USB-C Work' } });
    blurActiveElement();

    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));

    await waitFor(() => {
      expect(schemeSaves).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
      expect(workbenchFetches).toBeGreaterThanOrEqual(1);
      expect(screen.getByText('Refreshed Display Target v5')).toBeTruthy();
      expect(screen.queryByText('Old Target')).toBeNull();
    });
  });

  it('refreshes top-level workbench after Targets Save & Leave and blocks Save & Leave on validation failure', async () => {
    let targetsState = makeTargetsState({
      targets: [
        {
          id: 'tgt-1',
          name: 'MacBook Pro',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
        {
          id: 'tgt-2',
          name: 'Windows PC',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
      ],
    });
    let saveCalls = 0;
    let workbenchFetches = 0;
    let latestWorkbench = makeWorkbench(
      {
        revision: 1,
        targets: [{ id: 'tgt-1', name: 'Old Targets Snapshot' }],
      },
      {
        groups: [
          {
            id: 'grp-1',
            name: 'Desk Pair',
            display_ids: ['disp-1'],
            targets: [
              {
                target_id: 'tgt-1',
                target_name: 'Old Targets Snapshot',
                ready: true,
                display_count: 1,
              },
            ],
          },
        ],
        displays: [
          {
            id: 'disp-1',
            name: 'Left Monitor',
            available: true,
            reason: '',
            selected: false,
            targets: [],
          },
        ],
      },
    );

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(makeBootstrap({ workbench: latestWorkbench }));
      }
      if (url === '/api/v1/targets' && method === 'GET') {
        return jsonResponse(targetsState);
      }
      if (url === '/api/v1/targets/save' && method === 'POST') {
        saveCalls += 1;
        const body = JSON.parse(String(init?.body)) as { targets: TargetsStateResponse['targets'] };
        targetsState = {
          ...targetsState,
          revision: targetsState.revision + 1,
          targets: body.targets,
        };
        latestWorkbench = makeWorkbench(
          {
            revision: 9,
            canSwitch: true,
            targets: body.targets.map((item) => ({ id: item.id, name: item.name })),
          },
          {
            groups: [
              {
                id: 'grp-1',
                name: 'Desk Pair',
                display_ids: ['disp-1'],
                targets: body.targets.map((item) => ({
                  target_id: item.id,
                  target_name: item.name,
                  ready: true,
                  display_count: 1,
                })),
              },
            ],
            displays: [
              {
                id: 'disp-1',
                name: 'Left Monitor',
                available: true,
                reason: '',
                selected: false,
                targets: [],
              },
            ],
          },
        );
        return jsonResponse(targetsState);
      }
      if (url === '/api/v1/workbench' && method === 'GET') {
        workbenchFetches += 1;
        return jsonResponse(latestWorkbench);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="targets" />);

    const secondInput = (await screen.findByDisplayValue('Windows PC')) as HTMLInputElement;

    // 1. 重名校验失败 -> 点击 Save & Leave 阻断切页、留在原页并保留脏草稿与内联告警
    fireEvent.change(secondInput, { target: { value: 'MacBook Pro' } });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));

    await waitFor(() => {
      expect(screen.getAllByRole('alert').length).toBeGreaterThan(0);
    });
    expect(saveCalls).toBe(0);
    expect(container.querySelector('[data-page="targets"]')).not.toBeNull();
    expect(screen.getAllByDisplayValue('MacBook Pro').length).toBe(2);

    // 2. 修正为唯一名称后再次 Save & Leave -> 成功切页且卸载后刷新顶层工作台
    const inputs = screen.getAllByDisplayValue('MacBook Pro') as HTMLInputElement[];
    fireEvent.change(inputs[1], { target: { value: 'Linux Workstation' } });
    blurActiveElement();

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));

    await waitFor(() => {
      expect(saveCalls).toBe(1);
      expect(container.querySelector('[data-page="workbench"]')).not.toBeNull();
      expect(workbenchFetches).toBeGreaterThanOrEqual(1);
      expect(screen.getByText('Linux Workstation')).toBeTruthy();
      expect(screen.queryByText('Old Targets Snapshot')).toBeNull();
    });
  });

  it('blocks Hotkeys Save & Leave when displays scope has zero selected displays', async () => {
    const hotkeysState = makeHotkeysResponse();
    let saveCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys' && method === 'GET') return jsonResponse(hotkeysState);
      if (url === '/api/v1/hotkeys' && method === 'PUT') {
        saveCalls += 1;
        return jsonResponse(hotkeysState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(<App initialPage="hotkeys" />);

    await waitFor(() => {
      const addBtn = screen.getByRole('button', { name: 'Add Hotkey' }) as HTMLButtonElement;
      expect(addBtn.disabled).toBe(false);
    });

    // 切换作用域至 displays，再取消唯一自动选中的显示器，形成 0 屏脏草稿
    fireEvent.click(screen.getByRole('radio', { name: 'Displays' }));
    const dispChip = await screen.findByRole('button', { name: 'Left Monitor' });
    expect(dispChip.getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(dispChip);
    await waitFor(() => {
      expect(screen.getByText('Select at least one display before saving.')).toBeTruthy();
    });

    fireEvent.click(navButton('workbench'));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-save'));

    await waitFor(() => {
      expect(screen.getByText('Select at least one display for hk-work.')).toBeTruthy();
    });
    expect(saveCalls).toBe(0);
    expect(container.querySelector('[data-page="hotkeys"]')).not.toBeNull();
    expect(screen.getByText('Select at least one display before saving.')).toBeTruthy();
  });

  describe('Cross-platform 800px narrow window bilingual layout matrix', () => {
    const longHardwarePath = `dev-${'pci0000:00-i2c-14-edid-0x50-'.repeat(5)}`.slice(0, 120);
    const originalInnerWidth = window.innerWidth;

    const matrix = [
      { platform: 'darwin', locale: 'en', ddcLabel: 'DDC Error' },
      { platform: 'darwin', locale: 'zh-CN', ddcLabel: 'DDC 错误' },
      { platform: 'windows', locale: 'en', ddcLabel: 'DDC Error' },
      { platform: 'windows', locale: 'zh-CN', ddcLabel: 'DDC 错误' },
      { platform: 'linux', locale: 'en', ddcLabel: 'DDC Error' },
      { platform: 'linux', locale: 'zh-CN', ddcLabel: 'DDC 错误' },
    ] as const;

    afterEach(() => {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        writable: true,
        value: originalInnerWidth,
      });
    });

    it.each(matrix)(
      'renders responsive wrap and break-all classes for $platform / $locale at 800px with unsupported hotkeys and DDC error',
      async ({ platform, locale, ddcLabel }) => {
        Object.defineProperty(window, 'innerWidth', {
          configurable: true,
          writable: true,
          value: 800,
        });
        expect(longHardwarePath.length).toBe(120);
        expect(longHardwarePath.includes(' ')).toBe(false);

        const messages: Record<string, string> =
          locale === 'zh-CN'
            ? {
                'displays.ddc.error': 'DDC 错误',
                'displays.configured': '已配置显示器',
                'hotkeys.status.unsupported': '不支持',
              }
            : {
                'displays.ddc.error': 'DDC Error',
                'displays.configured': 'Configured Displays',
                'hotkeys.status.unsupported': 'Unsupported',
              };

        const displaysState = makeDisplaysState({
          displays: [
            {
              id: 'disp-err',
              name: 'Studio Monitor',
              identity: { manufacturer: 'DEL', serial: 'SN-ERR', path: longHardwarePath },
              binding: { path: longHardwarePath },
              match_status: 'matched',
              ddc_status: 'error',
              ddc_message: 'I2C timeout',
              mapped_targets: ['tgt-1'],
              calibrations: [],
            },
          ],
          candidates: [],
        });

        const targetsState = makeTargetsState();
        const hotkeysState: HotkeysResponse = {
          ...makeHotkeysResponse(),
          supported: false,
          statuses: [
            {
              id: 'hk-work',
              accelerator: 'Cmd+Shift+1',
              enabled: true,
              state: 'unsupported',
              reason: 'Global hotkeys unavailable on this session',
            },
          ],
        };

        globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
          const url = typeof input === 'string' ? input : input.toString();
          const method = init?.method || 'GET';
          if (url === '/api/v1/bootstrap') {
            return jsonResponse(makeBootstrap({ platform, locale, messages }));
          }
          if (url === '/api/v1/displays' && method === 'GET') return jsonResponse(displaysState);
          if (url === '/api/v1/displays/probe-all' && method === 'POST') {
            return jsonResponse(displaysState);
          }
          if (url === '/api/v1/targets' && method === 'GET') return jsonResponse(targetsState);
          if (url === '/api/v1/hotkeys' && method === 'GET') return jsonResponse(hotkeysState);
          return jsonResponse({});
        }) as typeof fetch;

        const { container } = render(<App initialPage="displays" />);

        // DisplaysPage: DDC error 徽标 + 120 字符硬件路径胶囊 max-w-full break-all + 顶部操作组 flex-wrap
        const badge = await screen.findByTestId('display-ddc-badge');
        expect(document.documentElement.dataset.platform).toBe(platform);
        expect(container.querySelector('[data-platform]')?.getAttribute('data-platform')).toBe(
          platform,
        );
        expect(badge.textContent).toContain(ddcLabel);
        const pathChip = await screen.findByText(longHardwarePath);
        expect(pathChip.className).toContain('max-w-full');
        expect(pathChip.className).toContain('break-all');
        const displaysPage = container.querySelector('[data-page="displays"]');
        expect(displaysPage?.querySelector('h1')?.closest('.flex-wrap')).not.toBeNull();
        expect(displaysPage?.querySelector('.flex-wrap.items-center.gap-2')).not.toBeNull();

        // TargetsPage: 顶部操作组与 GroupsCard 操作区 flex-wrap
        fireEvent.click(navButton('targets'));
        await waitFor(() => {
          expect(container.querySelector('[data-page="targets"]')).not.toBeNull();
        });
        const targetsPage = container.querySelector('[data-page="targets"]');
        expect(targetsPage?.querySelector('h1')?.closest('.flex-wrap')).not.toBeNull();
        expect(targetsPage?.querySelector('.flex-wrap.items-center.gap-2')).not.toBeNull();

        // HotkeysPage: supported: false 状态正常展示并保留告警与 flex-wrap 布局
        fireEvent.click(navButton('hotkeys'));
        await waitFor(() => {
          expect(container.querySelector('[data-page="hotkeys"]')).not.toBeNull();
          expect(screen.getByText('Global hotkeys unavailable on this session')).toBeTruthy();
        });
        const hotkeysPage = container.querySelector('[data-page="hotkeys"]');
        expect(hotkeysPage?.querySelector('h1')?.closest('.flex-wrap')).not.toBeNull();
        expect(hotkeysPage?.querySelector('.flex-wrap')).not.toBeNull();
      },
    );
  });
});
