import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ToastViewport } from '../../components/ui';
import { AppProvider, useToast } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  HistoryListResponse,
  LoggingResponse,
  RuntimeSettingsResponse,
  SettingsResponse,
} from '../../types/api';
import { SettingsPage } from '../SettingsPage';

function TestToastHost() {
  const { toasts, dismissToast } = useToast();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} />;
}

function makeBootstrap(platform: BootstrapResponse['platform'] = 'darwin'): BootstrapResponse {
  return {
    token: 'tok-set',
    platform,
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

function makeSettingsResponse(overrides?: Partial<SettingsResponse>): SettingsResponse {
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
    desktop: { supported: false, known: false, enabled: false, error: 'Unsupported on sandbox' },
    can_pick: true,
    can_save_file: true,
    can_save: true,
    ...overrides,
  };
}

function makeRuntimeSettings(
  overrides?: Partial<RuntimeSettingsResponse>,
): RuntimeSettingsResponse {
  return {
    revision: 2,
    platform: 'darwin',
    path: '/Users/test/DisplayKVM/settings.json',
    document_available: true,
    unsaved_document: false,
    file_unknown: false,
    can_pick: true,
    runtime: {
      tool_path: '/opt/homebrew/bin/m1ddc',
      busctl_path: '',
      udevadm_path: '',
    },
    ...overrides,
  };
}

function makeLoggingResponse(overrides?: Partial<LoggingResponse>): LoggingResponse {
  return {
    revision: 3,
    default_dir: '/Users/test/Library/Logs/DisplayKVM',
    effective_dir: '/Users/test/Library/Logs/DisplayKVM',
    desktop_active_path: '/Users/test/Library/Logs/DisplayKVM/desktop.log',
    daemon_active_path: '/Users/test/Library/Logs/DisplayKVM/daemon.log',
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
    ...overrides,
  };
}

function makeHistoryResponse(overrides?: Partial<HistoryListResponse>): HistoryListResponse {
  return {
    revision: 5,
    max_steps: 10,
    min_steps: 0,
    max_allowed_steps: 50,
    enabled: true,
    can_undo: true,
    daemon_connected: true,
    config_path: '/Users/test/DisplayKVM/settings.json',
    file_unknown: false,
    source: 'daemon',
    items: [
      {
        id: 'snap-2',
        created_at: '2026-12-06T12:30:00Z',
        source: 'logging',
        summary: 'Updated log level to debug',
        revision: 'r-2',
      },
      {
        id: 'snap-1',
        created_at: '2026-12-06T12:00:00Z',
        source: 'targets',
        summary: 'Added MacBook Pro target',
        revision: 'r-1',
      },
    ],
    ...overrides,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('SettingsPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-set');
    window.localStorage.clear();
    document.documentElement.dataset.theme = 'light';
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('switches theme, toggles autostart without exposing runtime paths, handles overwrite modal, and lazily edits runtime paths', async () => {
    const settingsPutPayloads: Array<Record<string, unknown>> = [];
    let runtimeGetCount = 0;
    let runtimePutPayload: Record<string, unknown> | null = null;
    let overwriteConfirmed = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/settings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/settings' && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        settingsPutPayloads.push(body);
        return jsonResponse(
          makeSettingsResponse({
            revision: 2,
            theme: (body.theme as string) || 'light',
            service: {
              supported: true,
              known: true,
              enabled: body.service_enabled !== undefined ? Boolean(body.service_enabled) : false,
              ready: true,
            },
          }),
        );
      }
      if (url === '/api/v1/settings/profile/save-as' && init?.method === 'POST') {
        return jsonResponse(
          makeSettingsResponse({
            revision: 2,
            overwrite_required: true,
            pending_overwrite: { path: '/Users/test/DisplayKVM/existing.json' },
          }),
        );
      }
      if (url === '/api/v1/settings/profile/confirm-overwrite' && init?.method === 'POST') {
        overwriteConfirmed = true;
        return jsonResponse(
          makeSettingsResponse({
            revision: 3,
            config_path: '/Users/test/DisplayKVM/existing.json',
            overwrite_required: false,
            pending_overwrite: undefined,
          }),
        );
      }
      if (url === '/api/v1/settings/runtime' && (!init?.method || init.method === 'GET')) {
        runtimeGetCount += 1;
        return jsonResponse(makeRuntimeSettings());
      }
      if (url === '/api/v1/settings/runtime' && init?.method === 'PUT') {
        runtimePutPayload = JSON.parse(String(init.body)) as Record<string, unknown>;
        return jsonResponse({
          ...makeRuntimeSettings(),
          revision: 4,
          runtime: {
            tool_path: String(runtimePutPayload.tool_path ?? ''),
            busctl_path: String(runtimePutPayload.busctl_path ?? ''),
            udevadm_path: String(runtimePutPayload.udevadm_path ?? ''),
          },
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );

    // 1. 立即支持外观主题切换
    fireEvent.click(screen.getByRole('radio', { name: 'Dark' }));
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('dark');
    });

    // 2. 校验独立自启开关状态（Service 可用，Desktop 不可用禁用）
    await waitFor(() => {
      const serviceSwitch = document.getElementById(
        'settings-service-autostart',
      ) as HTMLButtonElement;
      const desktopSwitch = document.getElementById(
        'settings-desktop-autostart',
      ) as HTMLButtonElement;
      expect(serviceSwitch.disabled).toBe(false);
      expect(desktopSwitch.disabled).toBe(true);
    });
    const serviceSwitchBtn = document.getElementById('settings-service-autostart');
    expect(serviceSwitchBtn).not.toBeNull();
    if (serviceSwitchBtn) fireEvent.click(serviceSwitchBtn);
    await waitFor(() => {
      expect(settingsPutPayloads.some((p) => p.service_enabled === true)).toBe(true);
    });

    // 确认所有普通设置写入绝不携带 runtime 路径字段
    for (const payload of settingsPutPayloads) {
      expect(payload).not.toHaveProperty('tool_path');
      expect(payload).not.toHaveProperty('busctl_path');
      expect(payload).not.toHaveProperty('udevadm_path');
    }

    // 3. 另存为触发覆盖确认 Modal -> 点击确认覆盖
    fireEvent.click(screen.getByRole('button', { name: 'Save As…' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
      expect(screen.getByText('/Users/test/DisplayKVM/existing.json')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Overwrite' }));
    await waitFor(() => {
      expect(overwriteConfirmed).toBe(true);
    });

    // 4. 高级运行时路径默认折叠且未提前拉取 /api/v1/settings/runtime
    expect(runtimeGetCount).toBe(0);
    expect(screen.queryByLabelText('Display Control Tool Path')).toBeNull();

    // 展开后才经独立端点加载与保存
    fireEvent.click(screen.getByRole('button', { name: /Advanced: Runtime Tool Paths/i }));
    await waitFor(() => {
      expect(runtimeGetCount).toBe(1);
      expect((screen.getByLabelText('Display Control Tool Path') as HTMLInputElement).value).toBe(
        '/opt/homebrew/bin/m1ddc',
      );
    });

    fireEvent.change(screen.getByLabelText('Display Control Tool Path'), {
      target: { value: '/usr/local/bin/m1ddc' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save Runtime Paths' }));

    await waitFor(() => {
      expect(runtimePutPayload).toEqual({
        revision: 2,
        tool_path: '/usr/local/bin/m1ddc',
        busctl_path: '',
        udevadm_path: '',
      });
    });
  });

  it('cancels overwrite confirmation cleanly and switches language live', async () => {
    let cancelCalled = false;
    let languagePayload: Record<string, unknown> | null = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/settings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/settings' && init?.method === 'PUT') {
        languagePayload = JSON.parse(String(init.body)) as Record<string, unknown>;
        return jsonResponse(makeSettingsResponse({ revision: 2, language: 'zh-CN' }));
      }
      if (url === '/api/v1/settings/profile/new' && init?.method === 'POST') {
        return jsonResponse(
          makeSettingsResponse({
            revision: 2,
            overwrite_required: true,
            pending_overwrite: { path: '/Users/test/DisplayKVM/new.json' },
          }),
        );
      }
      if (url === '/api/v1/settings/profile/cancel-overwrite' && init?.method === 'POST') {
        cancelCalled = true;
        return jsonResponse(makeSettingsResponse({ revision: 3, overwrite_required: false }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'New' })).toBeTruthy();
    });

    // 切换语言
    const langSelectBtn = document.getElementById('settings-language-select');
    expect(langSelectBtn).not.toBeNull();
    if (langSelectBtn) fireEvent.click(langSelectBtn);
    fireEvent.click(screen.getByRole('option', { name: '简体中文 (zh-CN)' }));
    await waitFor(() => {
      expect(languagePayload).toEqual({ language: 'zh-CN' });
    });

    // 触发覆盖确认弹窗后点击取消
    fireEvent.click(screen.getByRole('button', { name: 'New' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => {
      expect(cancelCalled).toBe(true);
    });
  });

  it('toggles background service running state via settings-daemon-toggle switch without confirmation modal', async () => {
    let daemonOnline = true;
    let stopCalls = 0;
    let startCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        const boot = makeBootstrap();
        boot.daemon.connected = daemonOnline;
        boot.workbench.view.connected = daemonOnline;
        return jsonResponse(boot);
      }
      if (url === '/api/v1/settings' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/daemon/stop' && init?.method === 'POST') {
        stopCalls += 1;
        daemonOnline = false;
        return jsonResponse({
          stopped: true,
          daemon: { connected: false, connecting: false, busy: false, message: 'Offline' },
        });
      }
      if (url === '/api/v1/daemon/start' && init?.method === 'POST') {
        startCalls += 1;
        daemonOnline = true;
        return jsonResponse(makeBootstrap().workbench);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      const toggle = screen.getByTestId('settings-daemon-toggle');
      expect(toggle.getAttribute('aria-checked')).toBe('true');
      expect(screen.getByText('运行中')).toBeTruthy();
    });

    // 开 -> 关：直接调用 POST /api/v1/daemon/stop，不弹确认窗
    fireEvent.click(screen.getByTestId('settings-daemon-toggle'));
    await waitFor(() => {
      expect(stopCalls).toBe(1);
      expect(screen.getByTestId('settings-daemon-toggle').getAttribute('aria-checked')).toBe(
        'false',
      );
      expect(screen.getByText('已停止')).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // 关 -> 开：直接调用 POST /api/v1/daemon/start
    fireEvent.click(screen.getByTestId('settings-daemon-toggle'));
    await waitFor(() => {
      expect(startCalls).toBe(1);
      expect(screen.getByTestId('settings-daemon-toggle').getAttribute('aria-checked')).toBe(
        'true',
      );
      expect(screen.getByText('运行中')).toBeTruthy();
    });
  });

  it('renders five distinct sections without an in-app live log viewer and supports full logging validation, save, reset, pick/open/clean/restore defaults', async () => {
    let loggingState = makeLoggingResponse();
    let putLoggingPayload: Record<string, unknown> | null = null;
    let pickDirCalled = 0;
    let openDirCalled = 0;
    let cleanPayload: Record<string, unknown> | null = null;
    let resetDefaultsCalled = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging/pick-dir' && method === 'POST') {
        pickDirCalled += 1;
        return jsonResponse({ path: '/var/log/displaykvm', canceled: false });
      }
      if (url === '/api/v1/logging' && method === 'PUT') {
        putLoggingPayload = JSON.parse(String(init?.body)) as Record<string, unknown>;
        loggingState = makeLoggingResponse({
          revision: 4,
          effective_dir: String(putLoggingPayload.dir || loggingState.default_dir),
          config: {
            dir: String(putLoggingPayload.dir ?? ''),
            level: (putLoggingPayload.level as LoggingResponse['config']['level']) || 'info',
            max_size_mb: Number(putLoggingPayload.max_size_mb ?? 20),
            auto_clean: Boolean(putLoggingPayload.auto_clean),
            retention_days: Number(putLoggingPayload.retention_days ?? 14),
          },
        });
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging/open-dir' && method === 'POST') {
        openDirCalled += 1;
        return jsonResponse({ opened: true, dir: loggingState.effective_dir });
      }
      if (url === '/api/v1/logging/clean' && method === 'POST') {
        cleanPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({
          dir: loggingState.effective_dir,
          removed_files: 3,
          freed_bytes: 2048,
        });
      }
      if (url === '/api/v1/logging/reset' && method === 'POST') {
        resetDefaultsCalled += 1;
        loggingState = makeLoggingResponse({ revision: 5 });
        return jsonResponse(loggingState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    // 1. 断言五分区按序渲染
    const sectionIds = Array.from(container.querySelectorAll('[data-settings-section]')).map((el) =>
      el.getAttribute('data-settings-section'),
    );
    expect(sectionIds).toEqual([
      'general',
      'logging',
      'daemon-autostart',
      'profile-history',
      'advanced',
    ]);

    // 2. 等待日志区加载，并确认仅展示本地路径而无应用内实时日志查看器
    const loggingSection = container.querySelector(
      '[data-settings-section="logging"]',
    ) as HTMLElement;
    await waitFor(() => {
      expect(within(loggingSection).getByText('Dual-process synced')).toBeTruthy();
      expect(
        within(loggingSection).getByText('/Users/test/Library/Logs/DisplayKVM/desktop.log'),
      ).toBeTruthy();
      expect(
        within(loggingSection).getByText('/Users/test/Library/Logs/DisplayKVM/daemon.log'),
      ).toBeTruthy();
    });
    expect(loggingSection.querySelector('pre')).toBeNull();
    expect(loggingSection.querySelector('[role="log"]')).toBeNull();

    // 3. 参数即时校验：max_size_mb 越界（0 / 501）、相对路径 dir、retention_days 越界
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    const dirInput = document.getElementById('logging-dir-input') as HTMLInputElement;
    const retentionInput = document.getElementById('logging-retention-days') as HTMLInputElement;
    const saveLoggingBtn = screen.getByTestId('logging-save') as HTMLButtonElement;

    fireEvent.change(maxSizeInput, { target: { value: '0' } });
    expect(within(loggingSection).getByText(/1 and 500 MB/i)).toBeTruthy();
    expect(saveLoggingBtn.disabled).toBe(true);

    fireEvent.change(maxSizeInput, { target: { value: '501' } });
    expect(within(loggingSection).getByText(/1 and 500 MB/i)).toBeTruthy();
    expect(saveLoggingBtn.disabled).toBe(true);

    fireEvent.change(dirInput, { target: { value: 'relative/logs' } });
    expect(within(loggingSection).getByText(/valid absolute path/i)).toBeTruthy();
    expect(saveLoggingBtn.disabled).toBe(true);

    fireEvent.change(retentionInput, { target: { value: '3651' } });
    expect(within(loggingSection).getByText(/0 and 3650/i)).toBeTruthy();
    expect(saveLoggingBtn.disabled).toBe(true);

    // 4. 点击重置按钮丢弃草稿并恢复原值
    fireEvent.click(screen.getByTestId('logging-discard'));
    expect(maxSizeInput.value).toBe('20');
    expect(dirInput.value).toBe('');
    expect(retentionInput.value).toBe('14');
    expect(screen.queryByTestId('logging-discard')).toBeNull();

    // 5. 选目录 + 调整参数并保存
    fireEvent.click(screen.getByTestId('logging-pick-dir'));
    await waitFor(() => {
      expect(pickDirCalled).toBe(1);
      expect(dirInput.value).toBe('/var/log/displaykvm');
    });

    const levelSelect = document.getElementById('logging-level-select') as HTMLButtonElement;
    fireEvent.click(levelSelect);
    fireEvent.click(screen.getByRole('option', { name: 'Debug (Verbose)' }));
    fireEvent.change(maxSizeInput, { target: { value: '50' } });
    const autoCleanSwitch = document.getElementById(
      'logging-auto-clean-switch',
    ) as HTMLButtonElement;
    fireEvent.click(autoCleanSwitch);
    fireEvent.change(retentionInput, { target: { value: '30' } });

    expect(saveLoggingBtn.disabled).toBe(false);
    fireEvent.click(saveLoggingBtn);
    await waitFor(() => {
      expect(putLoggingPayload).toEqual({
        revision: 3,
        dir: '/var/log/displaykvm',
        level: 'debug',
        max_size_mb: 50,
        auto_clean: false,
        retention_days: 30,
      });
      expect(screen.getByText('Logging policy saved and applied.')).toBeTruthy();
    });

    // 6. 打开日志目录、立即清理、恢复默认
    fireEvent.click(screen.getByTestId('logging-open-dir'));
    await waitFor(() => {
      expect(openDirCalled).toBe(1);
      expect(screen.getByText('Opened log folder in file manager.')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(cleanPayload).toEqual({ retention_days: 30 });
      expect(screen.getByText(/Removed 3 archived log file\(s\)/i)).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('logging-reset-defaults'));
    await waitFor(() => {
      expect(resetDefaultsCalled).toBe(1);
      expect(screen.getByText('Logging policy restored to defaults.')).toBeTruthy();
      expect(dirInput.value).toBe('');
      expect(maxSizeInput.value).toBe('20');
    });
  });

  it('supports change history list display, 0-50 retention steps validation/save/reset, one-click undo, and per-item restore', async () => {
    let historyState = makeHistoryResponse();
    const stepsPayloads: Array<Record<string, unknown>> = [];
    let undoPayload: Record<string, unknown> | null = null;
    let restorePayload: Record<string, unknown> | null = null;
    let bootstrapLoads = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        bootstrapLoads += 1;
        return jsonResponse(makeBootstrap('darwin'));
      }
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(historyState);
      }
      if (url === '/api/v1/settings/history/config' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as { max_steps: number };
        stepsPayloads.push(body);
        historyState = {
          ...historyState,
          revision: historyState.revision + 1,
          max_steps: body.max_steps,
          enabled: body.max_steps > 0,
          can_undo: body.max_steps > 0 && historyState.items.length > 0,
          items: body.max_steps === 0 ? [] : historyState.items,
        };
        return jsonResponse(historyState);
      }
      if (url === '/api/v1/settings/history/undo' && method === 'POST') {
        undoPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        historyState = {
          ...historyState,
          revision: historyState.revision + 1,
          items: [historyState.items[1]],
        };
        return jsonResponse({
          revision: historyState.revision,
          changed: true,
          max_steps: historyState.max_steps,
          min_steps: 0,
          max_allowed_steps: 50,
          enabled: true,
          can_undo: true,
          daemon_connected: true,
          restored_snapshot: {
            id: 'snap-2',
            created_at: '2026-12-06T12:30:00Z',
            source: 'logging',
            summary: 'Updated log level to debug',
            revision: 'r-2',
          },
          items: historyState.items,
        });
      }
      if (url === '/api/v1/settings/history/restore' && method === 'POST') {
        restorePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        historyState = {
          ...historyState,
          revision: historyState.revision + 1,
        };
        return jsonResponse({
          revision: historyState.revision,
          changed: true,
          max_steps: historyState.max_steps,
          min_steps: 0,
          max_allowed_steps: 50,
          enabled: true,
          can_undo: true,
          daemon_connected: true,
          restored_snapshot: {
            id: 'snap-1',
            created_at: '2026-12-06T12:00:00Z',
            source: 'targets',
            summary: 'Added MacBook Pro target',
            revision: 'r-1',
          },
          items: historyState.items,
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    // 1. 历史列表展示时间、来源与摘要
    await waitFor(() => {
      const list = screen.getByTestId('history-items-list');
      expect(within(list).getByText('Updated log level to debug')).toBeTruthy();
      expect(within(list).getByText('Added MacBook Pro target')).toBeTruthy();
      expect(within(list).getByText('Logging')).toBeTruthy();
      expect(within(list).getByText('Targets')).toBeTruthy();
    });

    // 2. 步数配置 0–50 即时校验、重置与保存
    const stepsInput = document.getElementById('history-max-steps-input') as HTMLInputElement;
    const saveStepsBtn = screen.getByTestId('history-steps-save') as HTMLButtonElement;

    fireEvent.change(stepsInput, { target: { value: '51' } });
    expect(screen.getByText(/between 0 and 50/i)).toBeTruthy();
    expect(saveStepsBtn.disabled).toBe(true);

    fireEvent.change(stepsInput, { target: { value: '-1' } });
    expect(screen.getByText(/between 0 and 50/i)).toBeTruthy();
    expect(saveStepsBtn.disabled).toBe(true);

    fireEvent.click(screen.getByTestId('history-steps-reset'));
    expect(stepsInput.value).toBe('10');

    fireEvent.change(stepsInput, { target: { value: '25' } });
    expect(saveStepsBtn.disabled).toBe(false);
    fireEvent.click(saveStepsBtn);
    await waitFor(() => {
      expect(stepsPayloads[0]).toEqual({ revision: 5, max_steps: 25 });
      expect(screen.getByText('History retention steps saved.')).toBeTruthy();
    });

    // 3. 一键撤销上一步
    const bootBeforeUndo = bootstrapLoads;
    fireEvent.click(screen.getByTestId('history-undo-last'));
    await waitFor(() => {
      expect(undoPayload).toEqual({ revision: 6 });
      expect(screen.getByText('Undid last configuration change and hot-applied.')).toBeTruthy();
      expect(bootstrapLoads).toBeGreaterThan(bootBeforeUndo);
    });

    // 4. 列表按项回退
    fireEvent.click(screen.getByTestId('history-restore-snap-1'));
    await waitFor(() => {
      expect(restorePayload).toEqual({ snapshot_id: 'snap-1', revision: 7 });
      expect(screen.getByText('Configuration restored and hot-applied.')).toBeTruthy();
    });

    // 5. 步数设为 0 关闭历史记录
    fireEvent.change(stepsInput, { target: { value: '0' } });
    fireEvent.click(saveStepsBtn);
    await waitFor(() => {
      expect(screen.getByText(/Change history recording is disabled \(0 steps\)/i)).toBeTruthy();
    });
  });

  it('hides busctl/udevadm on non-Linux and shows all 3 runtime tool pickers on Linux with validation and save', async () => {
    // Part A: Windows（非 Linux）应隐藏 busctl/udevadm 且工具路径具备原生浏览按钮
    const winPickCalls: string[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('windows'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        return jsonResponse(
          makeRuntimeSettings({
            platform: 'windows',
            runtime: {
              tool_path: 'C:\\Tools\\ControlMyMonitor.exe',
              busctl_path: '',
              udevadm_path: '',
            },
          }),
        );
      }
      if (url === '/api/v1/settings/runtime/pick-tool' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as { field: string };
        winPickCalls.push(body.field);
        return jsonResponse({
          field: body.field,
          path: 'C:\\Program Files\\ControlMyMonitor\\ControlMyMonitor.exe',
          canceled: false,
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );

    fireEvent.click(screen.getByRole('button', { name: /Advanced: Runtime Tool Paths/i }));
    await waitFor(() => {
      expect(screen.getByLabelText('Display Control Tool Path')).toBeTruthy();
    });
    const winToolInput = screen.getByLabelText('Display Control Tool Path') as HTMLInputElement;
    expect(winToolInput.placeholder).not.toContain('ControlMyMonitor');
    expect(winToolInput.placeholder).toContain('DXVA2');
    expect(screen.getByTestId('pick-runtime-tool_path')).toBeTruthy();
    expect(screen.queryByLabelText(/busctl Path/i)).toBeNull();
    expect(screen.queryByLabelText(/udevadm Path/i)).toBeNull();
    expect(screen.queryByTestId('pick-runtime-busctl_path')).toBeNull();
    expect(screen.queryByTestId('pick-runtime-udevadm_path')).toBeNull();

    fireEvent.click(screen.getByTestId('pick-runtime-tool_path'));
    await waitFor(() => {
      expect(winPickCalls).toEqual(['tool_path']);
      expect((screen.getByLabelText('Display Control Tool Path') as HTMLInputElement).value).toBe(
        'C:\\Program Files\\ControlMyMonitor\\ControlMyMonitor.exe',
      );
    });

    cleanup();

    // Part B: Linux 展示全部 3 个工具路径与 3 个原生浏览按钮，支持即时校验与保存
    const linuxPickFields: string[] = [];
    let linuxPutPayload: Record<string, unknown> | null = null;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('linux'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        return jsonResponse(
          makeRuntimeSettings({
            revision: 9,
            platform: 'linux',
            runtime: {
              tool_path: '/usr/bin/ddcutil',
              busctl_path: '/usr/bin/busctl',
              udevadm_path: '/usr/bin/udevadm',
            },
          }),
        );
      }
      if (url === '/api/v1/settings/runtime/pick-tool' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as { field: string };
        linuxPickFields.push(body.field);
        const map: Record<string, string> = {
          tool_path: '/usr/local/bin/ddcutil',
          busctl_path: '/bin/busctl',
          udevadm_path: '/sbin/udevadm',
        };
        return jsonResponse({ field: body.field, path: map[body.field], canceled: false });
      }
      if (url === '/api/v1/settings/runtime' && method === 'PUT') {
        linuxPutPayload = JSON.parse(String(init?.body)) as Record<string, unknown>;
        return jsonResponse(
          makeRuntimeSettings({
            revision: 10,
            platform: 'linux',
            runtime: {
              tool_path: String(linuxPutPayload.tool_path ?? ''),
              busctl_path: String(linuxPutPayload.busctl_path ?? ''),
              udevadm_path: String(linuxPutPayload.udevadm_path ?? ''),
            },
          }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    fireEvent.click(screen.getByRole('button', { name: /Advanced: Runtime Tool Paths/i }));
    await waitFor(() => {
      expect(screen.getByLabelText('Display Control Tool Path')).toBeTruthy();
      expect(screen.getByLabelText('busctl Path (Linux)')).toBeTruthy();
      expect(screen.getByLabelText('udevadm Path (Linux)')).toBeTruthy();
    });

    // 相对路径触发即时校验并禁用保存
    fireEvent.change(screen.getByLabelText('busctl Path (Linux)'), {
      target: { value: 'relative/busctl' },
    });
    expect(screen.getByText(/valid absolute path/i)).toBeTruthy();
    expect(
      (screen.getByRole('button', { name: 'Save Runtime Paths' }) as HTMLButtonElement).disabled,
    ).toBe(true);

    // 点击全部 3 个原生浏览按钮
    fireEvent.click(screen.getByTestId('pick-runtime-tool_path'));
    await waitFor(() => {
      expect((screen.getByLabelText('Display Control Tool Path') as HTMLInputElement).value).toBe(
        '/usr/local/bin/ddcutil',
      );
    });
    fireEvent.click(screen.getByTestId('pick-runtime-busctl_path'));
    await waitFor(() => {
      expect((screen.getByLabelText('busctl Path (Linux)') as HTMLInputElement).value).toBe(
        '/bin/busctl',
      );
    });
    fireEvent.click(screen.getByTestId('pick-runtime-udevadm_path'));
    await waitFor(() => {
      expect((screen.getByLabelText('udevadm Path (Linux)') as HTMLInputElement).value).toBe(
        '/sbin/udevadm',
      );
    });
    expect(linuxPickFields).toEqual(['tool_path', 'busctl_path', 'udevadm_path']);

    fireEvent.click(screen.getByRole('button', { name: 'Save Runtime Paths' }));
    await waitFor(() => {
      expect(linuxPutPayload).toEqual({
        revision: 9,
        tool_path: '/usr/local/bin/ddcutil',
        busctl_path: '/bin/busctl',
        udevadm_path: '/sbin/udevadm',
      });
      expect(screen.getByText('Runtime tool paths saved.')).toBeTruthy();
    });
  });

  it('surfaces explicit ErrorState with retry recovery and danger Toasts on load/submit failures (zero silent catch)', async () => {
    let failSettings = true;
    let failLogging = true;
    let failHistory = true;
    let failRuntime = true;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        if (failSettings) {
          return jsonResponse({ error: 'settings endpoint unavailable' }, 500);
        }
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        if (failLogging) {
          return jsonResponse({ error: 'logging endpoint unavailable' }, 500);
        }
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        if (failHistory) {
          return jsonResponse({ error: 'history endpoint unavailable' }, 500);
        }
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        if (failRuntime) {
          return jsonResponse({ error: 'runtime endpoint unavailable' }, 500);
        }
        return jsonResponse(makeRuntimeSettings());
      }
      if (url === '/api/v1/logging/clean' && method === 'POST') {
        return jsonResponse({ error: 'disk read-only during clean' }, 500);
      }
      if (url === '/api/v1/settings/history/undo' && method === 'POST') {
        return jsonResponse({ error: 'snapshot checksum mismatch' }, 500);
      }
      if (url === '/api/v1/settings/runtime/pick-tool' && method === 'POST') {
        return jsonResponse({ error: 'native picker busy' }, 503);
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    // 1. 三个首屏端点失败均展示明确 ErrorState
    await waitFor(() => {
      expect(screen.getByText('settings endpoint unavailable')).toBeTruthy();
      expect(screen.getByText('logging endpoint unavailable')).toBeTruthy();
      expect(screen.getByText('history endpoint unavailable')).toBeTruthy();
    });

    // 2. 展开高级区时加载失败也展示 ErrorState + Toast
    fireEvent.click(screen.getByRole('button', { name: /Advanced: Runtime Tool Paths/i }));
    await waitFor(() => {
      expect(screen.getAllByText('runtime endpoint unavailable').length).toBeGreaterThanOrEqual(1);
    });

    // 3. 恢复后端并逐区点击 Retry 恢复正常数据
    failSettings = false;
    failLogging = false;
    failHistory = false;
    failRuntime = false;

    const retryButtons = screen.getAllByRole('button', { name: 'Retry' });
    expect(retryButtons.length).toBe(4);
    for (const btn of retryButtons) {
      fireEvent.click(btn);
    }

    await waitFor(() => {
      expect(screen.queryByText('settings endpoint unavailable')).toBeNull();
      expect(screen.queryByText('logging endpoint unavailable')).toBeNull();
      expect(screen.queryByText('history endpoint unavailable')).toBeNull();
      expect(screen.getByTestId('logging-clean-now')).toBeTruthy();
      expect(screen.getByTestId('history-undo-last')).toBeTruthy();
      expect(screen.getByTestId('pick-runtime-tool_path')).toBeTruthy();
    });

    // 4. 提交/操作报错均弹出明确 Toast（非静默失败）
    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(screen.getByText('disk read-only during clean')).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('history-undo-last'));
    await waitFor(() => {
      expect(screen.getByText('snapshot checksum mismatch')).toBeTruthy();
    });

    const advSection = container.querySelector('[data-settings-section="advanced"]') as HTMLElement;
    fireEvent.click(within(advSection).getByTestId('pick-runtime-tool_path'));
    await waitFor(() => {
      expect(screen.getByText('native picker busy')).toBeTruthy();
    });
  });
});
