import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../../App';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  HistoryListResponse,
  HotkeysResponse,
  LoggingResponse,
  RulesStateResponse,
  SchedulesStateResponse,
  SettingsResponse,
  TargetsStateResponse,
} from '../../types/api';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'tok-guard',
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

function makeTargetsState(): TargetsStateResponse {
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
  };
}

function makeHotkeysResponse(): HotkeysResponse {
  return {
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
      expect(screen.getByRole('button', { name: 'Discard' })).toBeTruthy();
    });

    // 1. 快捷键 Cmd+1 拦截 -> 取消留在 Hotkeys
    fireEvent.keyDown(window, { key: '1', metaKey: true });
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect(container.querySelector('[data-page="hotkeys"]')).not.toBeNull();
    expect(screen.getByRole('button', { name: 'Discard' })).toBeTruthy();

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
      expect(screen.getByRole('button', { name: 'Discard' })).toBeTruthy();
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

    // Part A: Rules 子标签未保存草稿拦截（新建规则后切换子标签 -> 取消，再切换 -> 放弃并进入 Schedules）
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'New Rule' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'New Rule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '保存生效' })).toBeTruthy();
    });

    // 切到 Schedules 子标签应弹出防误丢弹窗
    fireEvent.click(screen.getByRole('radio', { name: /Schedules/i }));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    // 取消 -> 留在 Rules 且编辑器仍存在
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect(screen.getByRole('button', { name: '保存生效' })).toBeTruthy();

    // 再次点击 Schedules -> 放弃并进入 Schedules
    fireEvent.click(screen.getByRole('radio', { name: /Schedules/i }));
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Add Schedule' })).toBeTruthy();
    });

    // Part B: Schedules 子标签未保存草稿拦截（新建日程 -> Cmd+1 快捷键切页 -> 保存并离开）
    fireEvent.click(screen.getByRole('button', { name: 'Add Schedule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '保存生效' })).toBeTruthy();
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
      expect(screen.getByRole('button', { name: 'New Rule' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'New Rule' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: '保存生效' })).toBeTruthy();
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
});
