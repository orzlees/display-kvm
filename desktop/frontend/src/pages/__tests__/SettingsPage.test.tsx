import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import enLocale from '../../../../i18n/locales/en.json';
import { ToastViewport } from '../../components/ui';
import { AppProvider, useNavigation, useToast } from '../../context/AppContext';
import { useAppShortcuts } from '../../hooks/useAppShortcuts';
import { setToken } from '../../lib/api';
import type { DesktopEventHandlers } from '../../lib/events';
import type {
  BootstrapResponse,
  HistoryListResponse,
  LoggingResponse,
  RuntimeSettingsResponse,
  SettingsResponse,
} from '../../types/api';
import { SettingsPage } from '../SettingsPage';
import { validateOptionalAbsolutePath } from '../settings/validation';

const EN_MESSAGES = enLocale as Record<string, string>;

function tEn(key: string, values?: Record<string, string | number>): string {
  const tpl = EN_MESSAGES[key] ?? key;
  if (!values) return tpl;
  return tpl.replace(/\{([^{}]+)\}/g, (token, name: string) =>
    Object.hasOwn(values, name) ? String(values[name]) : token,
  );
}

let capturedEventHandlers: DesktopEventHandlers | null = null;

vi.mock('../../lib/events', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/events')>();
  return {
    ...actual,
    subscribeDesktopEvents: (handlers: DesktopEventHandlers) => {
      capturedEventHandlers = handlers;
      return () => {
        if (capturedEventHandlers === handlers) {
          capturedEventHandlers = null;
        }
      };
    },
  };
});

function TestToastHost() {
  const { toasts, dismissToast } = useToast();
  const { navigate } = useNavigation();
  useAppShortcuts({ navigate, platform: 'darwin' });
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} exitDurationMs={0} />;
}

function makeBootstrap(platform: BootstrapResponse['platform'] = 'darwin'): BootstrapResponse {
  return {
    token: 'tok-set',
    platform,
    theme: 'light',
    language: { preference: 'en', locale: 'en', revision: 1, supported: ['system', 'zh-CN', 'en'] },
    i18n: { preference: 'en', locale: 'en', revision: 1, messages: EN_MESSAGES },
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

function fireCmdKey(key: string) {
  fireEvent.keyDown(window, { key, metaKey: true });
}

describe('validateOptionalAbsolutePath (cross-platform matrix)', () => {
  const t = (key: string, valuesOrFallback?: Record<string, string | number> | string) => {
    if (typeof valuesOrFallback === 'object') return tEn(key, valuesOrFallback);
    return EN_MESSAGES[key] ?? valuesOrFallback ?? key;
  };

  it('validates POSIX paths with segment-level traversal and dir/exe rules', () => {
    // 允许文件名包含 ..（如 app..v2），严禁误杀
    expect(
      validateOptionalAbsolutePath('/opt/app..v2/tool', { platform: 'darwin', kind: 'exe', t }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('/var/log/displaykvm', { platform: 'linux', kind: 'dir', t }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('/run/user/1000/doc/abc/ddcutil', {
        platform: 'linux',
        kind: 'exe',
        t,
      }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('   ', { platform: 'darwin', kind: 'exe', t }),
    ).toBeUndefined();

    // 拒绝段级 '..'
    expect(
      validateOptionalAbsolutePath('/opt/../bin/tool', { platform: 'darwin', kind: 'exe', t }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_traversal']);
    expect(validateOptionalAbsolutePath('/var/log/..', { platform: 'linux', kind: 'dir', t })).toBe(
      EN_MESSAGES['settings.runtime.invalid_path_traversal'],
    );

    // 拒绝跨平台 Windows 路径混用
    expect(
      validateOptionalAbsolutePath('C:\\Tools\\ControlMyMonitor.exe', {
        platform: 'darwin',
        kind: 'exe',
        t,
      }),
    ).toBe(EN_MESSAGES['settings.error.absolute_path']);
    expect(
      validateOptionalAbsolutePath('\\\\server\\share\\logs', {
        platform: 'linux',
        kind: 'dir',
        t,
      }),
    ).toBe(EN_MESSAGES['settings.logging.error.invalid_dir']);

    // dir 拒裸根 '/'；exe 拒尾斜杠；拒超长 (>4096)
    expect(validateOptionalAbsolutePath('/', { platform: 'darwin', kind: 'dir', t })).toBe(
      EN_MESSAGES['settings.logging.error.invalid_dir'],
    );
    expect(validateOptionalAbsolutePath('///', { platform: 'linux', kind: 'dir', t })).toBe(
      EN_MESSAGES['settings.logging.error.invalid_dir'],
    );
    expect(
      validateOptionalAbsolutePath('/opt/homebrew/bin/', { platform: 'darwin', kind: 'exe', t }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_trailing_sep']);
    expect(
      validateOptionalAbsolutePath(`/${'a'.repeat(4096)}`, { platform: 'linux', kind: 'exe', t }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_too_long']);
  });

  it('validates Windows drive/UNC paths and rejects bare roots, POSIX mismatch, traversal, trailing sep', () => {
    expect(
      validateOptionalAbsolutePath('C:\\Tools\\ControlMyMonitor.exe', {
        platform: 'windows',
        kind: 'exe',
        t,
      }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('D:\\Logs\\app..v2', { platform: 'windows', kind: 'dir', t }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('\\\\fileserver\\logs\\displaykvm', {
        platform: 'windows',
        kind: 'dir',
        t,
      }),
    ).toBeUndefined();
    expect(
      validateOptionalAbsolutePath('\\\\server\\share\\logs', {
        platform: 'windows',
        kind: 'dir',
        t,
      }),
    ).toBeUndefined();

    // 拒裸盘符根 C: / C:\ / C://
    for (const bare of ['C:', 'C:\\', 'C:/', 'C://', 'D:\\\\']) {
      expect(validateOptionalAbsolutePath(bare, { platform: 'windows', kind: 'dir', t })).toBe(
        EN_MESSAGES['settings.logging.error.invalid_dir'],
      );
    }

    // 拒 POSIX 混用
    expect(
      validateOptionalAbsolutePath('/usr/bin/ddcutil', { platform: 'windows', kind: 'exe', t }),
    ).toBe(EN_MESSAGES['settings.error.absolute_path']);

    // 拒段级 '..' 与尾斜杠与超长
    expect(
      validateOptionalAbsolutePath('C:\\Tools\\..\\foo.exe', {
        platform: 'windows',
        kind: 'exe',
        t,
      }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_traversal']);
    expect(
      validateOptionalAbsolutePath('C:\\Tools\\', { platform: 'windows', kind: 'exe', t }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_trailing_sep']);
    expect(
      validateOptionalAbsolutePath(`C:\\${'x'.repeat(4096)}`, {
        platform: 'windows',
        kind: 'dir',
        t,
      }),
    ).toBe(EN_MESSAGES['settings.runtime.invalid_path_too_long']);
  });
});

describe('SettingsPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-set');
    window.localStorage.clear();
    document.documentElement.dataset.theme = 'light';
    capturedEventHandlers = null;
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('switches theme, toggles autostart without exposing runtime paths, handles overwrite modal, and lazily edits runtime paths with shared latestRevisionRef', async () => {
    const settingsPutPayloads: Array<Record<string, unknown>> = [];
    let runtimeGetCount = 0;
    let runtimePutPayload: Record<string, unknown> | null = null;
    let overwriteConfirmed = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse({ revision: 1 }));
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse({ revision: 1 }));
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse({ revision: 1 }));
      }
      if (url === '/api/v1/settings' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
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
      if (url === '/api/v1/settings/profile/save-as' && method === 'POST') {
        return jsonResponse(
          makeSettingsResponse({
            revision: 2,
            overwrite_required: true,
            pending_overwrite: { path: '/Users/test/DisplayKVM/existing.json' },
          }),
        );
      }
      if (url === '/api/v1/settings/profile/confirm-overwrite' && method === 'POST') {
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
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        runtimeGetCount += 1;
        return jsonResponse(makeRuntimeSettings({ revision: 2 }));
      }
      if (url === '/api/v1/settings/runtime' && method === 'PUT') {
        runtimePutPayload = JSON.parse(String(init?.body)) as Record<string, unknown>;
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

    const { container } = render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    // 1. 立即支持外观主题切换
    fireEvent.click(screen.getByRole('radio', { name: EN_MESSAGES['theme.dark'] }));
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('dark');
    });

    // 2. 校验独立自启开关状态（Service 可用，Desktop 不可用禁用）并具备 aria-label
    await waitFor(() => {
      const serviceSwitch = document.getElementById(
        'settings-service-autostart',
      ) as HTMLButtonElement;
      const desktopSwitch = document.getElementById(
        'settings-desktop-autostart',
      ) as HTMLButtonElement;
      expect(serviceSwitch.disabled).toBe(false);
      expect(desktopSwitch.disabled).toBe(true);
      expect(serviceSwitch.getAttribute('aria-label')).toBe(
        EN_MESSAGES['settings.autostart.service'],
      );
      expect(desktopSwitch.getAttribute('aria-label')).toBe(
        EN_MESSAGES['settings.autostart.desktop'],
      );
    });
    fireEvent.click(document.getElementById('settings-service-autostart') as HTMLButtonElement);
    await waitFor(() => {
      expect(settingsPutPayloads.some((p) => p.service_enabled === true)).toBe(true);
    });

    for (const payload of settingsPutPayloads) {
      expect(payload).not.toHaveProperty('tool_path');
      expect(payload).not.toHaveProperty('busctl_path');
      expect(payload).not.toHaveProperty('udevadm_path');
    }

    // 3. 另存为触发覆盖确认 Modal -> 确认覆盖
    fireEvent.click(
      screen.getByRole('button', { name: EN_MESSAGES['settings.ui.profile_save_as'] }),
    );
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
      expect(screen.getByText('/Users/test/DisplayKVM/existing.json')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['common.confirm'],
      }),
    );
    await waitFor(() => {
      expect(overwriteConfirmed).toBe(true);
    });

    // 4. 高级运行时路径默认折叠且未提前拉取 /api/v1/settings/runtime
    expect(runtimeGetCount).toBe(0);
    expect(screen.queryByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeNull();

    // 展开后才加载，且保存使用最新共享 revision=3（即使 runtime GET 返回旧 revision=2）
    fireEvent.click(
      screen.getByRole('button', { name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']) }),
    );
    await waitFor(() => {
      expect(runtimeGetCount).toBe(1);
      expect(
        (screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path']) as HTMLInputElement).value,
      ).toBe('/opt/homebrew/bin/m1ddc');
    });

    // 页脚提示已清除 common.optional 碰撞
    const advSection = container.querySelector('[data-settings-section="advanced"]') as HTMLElement;
    expect(within(advSection).queryByText(EN_MESSAGES['common.optional'])).toBeNull();

    fireEvent.change(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path']), {
      target: { value: '/usr/local/bin/m1ddc' },
    });
    fireEvent.click(within(advSection).getByRole('button', { name: EN_MESSAGES['common.save'] }));

    await waitFor(() => {
      expect(runtimePutPayload).toEqual({
        revision: 3,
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
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/settings' && method === 'PUT') {
        languagePayload = JSON.parse(String(init?.body)) as Record<string, unknown>;
        return jsonResponse(makeSettingsResponse({ revision: 2, language: 'zh-CN' }));
      }
      if (url === '/api/v1/settings/profile/new' && method === 'POST') {
        return jsonResponse(
          makeSettingsResponse({
            revision: 2,
            overwrite_required: true,
            pending_overwrite: { path: '/Users/test/DisplayKVM/new.json' },
          }),
        );
      }
      if (url === '/api/v1/settings/profile/cancel-overwrite' && method === 'POST') {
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
      expect(
        screen.getByRole('button', { name: EN_MESSAGES['settings.ui.profile_new'] }),
      ).toBeTruthy();
    });

    // 窄窗响应类名 + Select 具 label
    const langSelectBtn = document.getElementById('settings-language-select') as HTMLButtonElement;
    expect(langSelectBtn.parentElement?.parentElement?.className).toContain('w-full sm:w-[210px]');
    expect(screen.getByLabelText(EN_MESSAGES['settings.ui.language_title'])).toBe(langSelectBtn);

    fireEvent.click(langSelectBtn);
    fireEvent.click(screen.getByRole('option', { name: '简体中文 (zh-CN)' }));
    await waitFor(() => {
      expect(languagePayload).toEqual({ language: 'zh-CN' });
    });

    fireEvent.click(screen.getByRole('button', { name: EN_MESSAGES['settings.ui.profile_new'] }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['common.cancel'],
      }),
    );
    await waitFor(() => {
      expect(cancelCalled).toBe(true);
    });
  });

  it('toggles background service running state using real en.json labels without modal', async () => {
    let daemonOnline = true;
    let stopCalls = 0;
    let startCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        const boot = makeBootstrap();
        boot.daemon.connected = daemonOnline;
        boot.workbench.view.connected = daemonOnline;
        return jsonResponse(boot);
      }
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/daemon/stop' && method === 'POST') {
        stopCalls += 1;
        daemonOnline = false;
        return jsonResponse({
          stopped: true,
          daemon: { connected: false, connecting: false, busy: false, message: 'Offline' },
        });
      }
      if (url === '/api/v1/daemon/start' && method === 'POST') {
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
      expect(screen.getByText(EN_MESSAGES['settings.daemon.status_running'])).toBeTruthy();
    });

    fireEvent.click(screen.getByTestId('settings-daemon-toggle'));
    await waitFor(() => {
      expect(stopCalls).toBe(1);
      expect(screen.getByTestId('settings-daemon-toggle').getAttribute('aria-checked')).toBe(
        'false',
      );
      expect(screen.getByText(EN_MESSAGES['settings.daemon.status_stopped'])).toBeTruthy();
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    fireEvent.click(screen.getByTestId('settings-daemon-toggle'));
    await waitFor(() => {
      expect(startCalls).toBe(1);
      expect(screen.getByTestId('settings-daemon-toggle').getAttribute('aria-checked')).toBe(
        'true',
      );
      expect(screen.getByText(EN_MESSAGES['settings.daemon.status_running'])).toBeTruthy();
    });
  });

  it('enforces logging validation [1,500], blocks clean while dirty, confirms clean when retention=0 & reset defaults, and dedupes history refresh without redundant settings GET', async () => {
    let loggingState = makeLoggingResponse({ revision: 3 });
    let historyState = makeHistoryResponse({ revision: 3 });
    let settingsGets = 0;
    let historyGets = 0;
    let cleanCalls = 0;
    let cleanPayload: Record<string, unknown> | null = null;
    let resetCalls = 0;
    let putLoggingPayload: Record<string, unknown> | null = null;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        settingsGets += 1;
        return jsonResponse(makeSettingsResponse({ revision: 3 }));
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        historyGets += 1;
        return jsonResponse(historyState);
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(loggingState);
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
        historyState = makeHistoryResponse({
          revision: 4,
          items: [
            {
              id: 'snap-new',
              created_at: '2026-12-06T12:40:00Z',
              source: 'logging',
              summary: 'Saved logging policy',
              revision: 'r-4',
            },
            ...historyState.items,
          ],
        });
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging/clean' && method === 'POST') {
        cleanCalls += 1;
        cleanPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({
          dir: loggingState.effective_dir,
          removed_files: 2,
          freed_bytes: 2048,
        });
      }
      if (url === '/api/v1/logging/reset' && method === 'POST') {
        resetCalls += 1;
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

    const loggingSection = container.querySelector(
      '[data-settings-section="logging"]',
    ) as HTMLElement;

    await waitFor(() => {
      expect(
        within(loggingSection).getByText(EN_MESSAGES['settings.logging.synced_daemon']),
      ).toBeTruthy();
    });

    // 路径具 title 与 break-all sm:truncate，且 Switch 具 aria-label
    const desktopPath = within(loggingSection).getByText(
      '/Users/test/Library/Logs/DisplayKVM/desktop.log',
    );
    expect(desktopPath.getAttribute('title')).toBe(
      '/Users/test/Library/Logs/DisplayKVM/desktop.log',
    );
    expect(desktopPath.className).toContain('break-all sm:truncate');
    expect(document.getElementById('logging-auto-clean-switch')?.getAttribute('aria-label')).toBe(
      EN_MESSAGES['settings.logging.auto_clean_label'],
    );

    // 即时校验 [1,500] 与 aria-invalid/aria-describedby 关联
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    const retentionInput = document.getElementById('logging-retention-days') as HTMLInputElement;
    const saveLoggingBtn = screen.getByTestId('logging-save') as HTMLButtonElement;

    fireEvent.change(maxSizeInput, { target: { value: '501' } });
    expect(maxSizeInput.getAttribute('aria-invalid')).toBe('true');
    expect(maxSizeInput.getAttribute('aria-describedby')).toBe('logging-max-size-error');
    expect(screen.getByTestId('settings-nav-dot-logging').getAttribute('data-dot-tone')).toBe(
      'danger',
    );
    expect(saveLoggingBtn.disabled).toBe(true);

    // 脏/错态点 Clean Now 必须硬阻断并提示先保存/修复
    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(screen.getByText(EN_MESSAGES['settings.logging.clean_save_first'])).toBeTruthy();
    });
    expect(cleanCalls).toBe(0);

    // 改为合法 retention=0 脏草稿，仍阻断 Clean Now
    fireEvent.change(maxSizeInput, { target: { value: '50' } });
    fireEvent.change(retentionInput, { target: { value: '0' } });
    expect(screen.getByTestId('settings-nav-dot-logging').getAttribute('data-dot-tone')).toBe(
      'warning',
    );
    fireEvent.click(screen.getByTestId('logging-clean-now'));
    expect(cleanCalls).toBe(0);

    // 保存后：仅发 1 次 history GET，0 次冗余 settings GET，且历史列表即时 +1
    const settingsGetsBefore = settingsGets;
    const historyGetsBefore = historyGets;
    fireEvent.click(saveLoggingBtn);
    await waitFor(() => {
      expect(putLoggingPayload).toEqual({
        revision: 3,
        dir: '',
        level: 'info',
        max_size_mb: 50,
        auto_clean: true,
        retention_days: 0,
      });
      expect(screen.getByText('Saved logging policy')).toBeTruthy();
    });
    expect(historyGets - historyGetsBefore).toBe(1);
    expect(settingsGets - settingsGetsBefore).toBe(0);

    // 已保存 retention_days === 0 时点 Clean Now 必须弹 ConfirmModal（取消=0 请求；确认=发送）
    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
      expect(screen.getByText(EN_MESSAGES['settings.logging.clean_confirm_title'])).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['common.cancel'],
      }),
    );
    expect(cleanCalls).toBe(0);

    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['settings.logging.clean_now'],
      }),
    );
    await waitFor(() => {
      expect(cleanCalls).toBe(1);
      expect(cleanPayload).toEqual({ retention_days: 0 });
    });

    // 恢复默认先弹 ConfirmModal（取消=0 请求；确认=重置并清草稿）
    fireEvent.change(maxSizeInput, { target: { value: '88' } });
    fireEvent.click(screen.getByTestId('logging-reset-defaults'));
    await waitFor(() => {
      expect(screen.getByText(EN_MESSAGES['settings.logging.reset_confirm_title'])).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['common.cancel'],
      }),
    );
    expect(resetCalls).toBe(0);

    fireEvent.click(screen.getByTestId('logging-reset-defaults'));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['settings.logging.reset_defaults'],
      }),
    );
    await waitFor(() => {
      expect(resetCalls).toBe(1);
      expect(maxSizeInput.value).toBe('20');
      expect(screen.queryByTestId('logging-discard')).toBeNull();
    });
  });

  it('uses dynamic history min_steps/max_allowed_steps, scrollable list, and confirms Restore with forceHydrateDrafts', async () => {
    let historyState = makeHistoryResponse({
      revision: 5,
      min_steps: 2,
      max_allowed_steps: 20,
      max_steps: 8,
    });
    let loggingState = makeLoggingResponse({ revision: 5 });
    let restoreCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse({ revision: 5 }));
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(historyState);
      }
      if (url === '/api/v1/settings/history/restore' && method === 'POST') {
        restoreCalls += 1;
        loggingState = makeLoggingResponse({
          revision: 6,
          config: { dir: '', level: 'warn', max_size_mb: 15, auto_clean: true, retention_days: 7 },
        });
        historyState = { ...historyState, revision: 6, max_steps: 6 };
        return jsonResponse({
          revision: 6,
          changed: true,
          max_steps: 6,
          min_steps: 2,
          max_allowed_steps: 20,
          enabled: true,
          can_undo: true,
          daemon_connected: true,
          restored_snapshot: historyState.items[1],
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

    await waitFor(() => {
      const list = screen.getByTestId('history-items-list');
      expect(list.className).toContain('max-h-[360px] overflow-y-auto');
    });

    // 动态上下界 2..20 校验
    const stepsInput = document.getElementById('history-max-steps-input') as HTMLInputElement;
    expect(stepsInput.min).toBe('2');
    expect(stepsInput.max).toBe('20');
    fireEvent.change(stepsInput, { target: { value: '1' } });
    expect(
      screen.getByText(tEn('settings.history.invalid_max_steps_range', { min: 2, max: 20 })),
    ).toBeTruthy();
    fireEvent.change(stepsInput, { target: { value: '21' } });
    expect(
      screen.getByText(tEn('settings.history.invalid_max_steps_range', { min: 2, max: 20 })),
    ).toBeTruthy();

    // 制造 logging 脏草稿，然后触发 Restore（取消=0 请求；确认=forceHydrateDrafts 重置所有草稿）
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    fireEvent.change(maxSizeInput, { target: { value: '99' } });

    fireEvent.click(screen.getByTestId('history-restore-snap-1'));
    await waitFor(() => {
      expect(screen.getByText(EN_MESSAGES['settings.history.restore_confirm_title'])).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['common.cancel'],
      }),
    );
    expect(restoreCalls).toBe(0);

    fireEvent.click(screen.getByTestId('history-restore-snap-1'));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeTruthy();
    });
    fireEvent.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: EN_MESSAGES['settings.history.restore_item'],
      }),
    );
    await waitFor(() => {
      expect(restoreCalls).toBe(1);
      expect(maxSizeInput.value).toBe('15');
      expect(stepsInput.value).toBe('6');
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    });

    // enabled: false (max_steps: 0) 渲染 disabled_hint 文案
    cleanup();
    historyState = makeHistoryResponse({
      revision: 7,
      enabled: false,
      max_steps: 0,
      can_undo: false,
      items: [],
    });
    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );
    await waitFor(() => {
      expect((document.getElementById('history-max-steps-input') as HTMLInputElement).value).toBe(
        '0',
      );
      expect(screen.getByText(EN_MESSAGES['settings.history.disabled_hint'])).toBeTruthy();
    });
  });

  it('serializes Cmd+S across dirty partitions advancing latestRevisionRef and retains k..n drafts on step-k failure', async () => {
    const sentRevisions: Array<{ endpoint: string; revision: unknown }> = [];
    let failHistorySave = false;
    let runtimePutCalled = false;
    let historyGetsAfterBoot = 0;
    let countingGets = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse({ revision: 10 }));
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse({ revision: 10 }));
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        if (countingGets) historyGetsAfterBoot += 1;
        return jsonResponse(makeHistoryResponse({ revision: 10 }));
      }
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        return jsonResponse(makeRuntimeSettings({ revision: 10 }));
      }
      if (url === '/api/v1/logging' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        sentRevisions.push({ endpoint: 'logging', revision: body.revision });
        return jsonResponse(
          makeLoggingResponse({
            revision: 11,
            config: {
              dir: String(body.dir ?? ''),
              level: 'info',
              max_size_mb: Number(body.max_size_mb),
              auto_clean: true,
              retention_days: 14,
            },
          }),
        );
      }
      if (url === '/api/v1/settings/history/config' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        sentRevisions.push({ endpoint: 'history', revision: body.revision });
        if (failHistorySave) {
          return jsonResponse({ error: 'history write failed' }, 500);
        }
        return jsonResponse(
          makeHistoryResponse({ revision: 12, max_steps: Number(body.max_steps) }),
        );
      }
      if (url === '/api/v1/settings/runtime' && method === 'PUT') {
        runtimePutCalled = true;
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        sentRevisions.push({ endpoint: 'runtime', revision: body.revision });
        return jsonResponse(
          makeRuntimeSettings({
            revision: 13,
            runtime: { tool_path: String(body.tool_path ?? ''), busctl_path: '', udevadm_path: '' },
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

    fireEvent.click(
      screen.getByRole('button', { name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']) }),
    );
    await waitFor(() => {
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeTruthy();
      expect(screen.getByTestId('logging-save')).toBeTruthy();
    });

    // 场景 A：第 2 步 (history) 失败 -> 第 1 步已清脏，第 2/3 步保留脏草稿
    failHistorySave = true;
    countingGets = true;
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    const stepsInput = document.getElementById('history-max-steps-input') as HTMLInputElement;
    const toolInput = screen.getByLabelText(
      EN_MESSAGES['settings.ui.tool_path'],
    ) as HTMLInputElement;

    fireEvent.change(maxSizeInput, { target: { value: '30' } });
    fireEvent.change(stepsInput, { target: { value: '15' } });
    fireEvent.change(toolInput, { target: { value: '/usr/local/bin/m1ddc' } });

    fireCmdKey('s');
    await waitFor(() => {
      expect(screen.getByText('history write failed')).toBeTruthy();
    });
    expect(sentRevisions).toEqual([
      { endpoint: 'logging', revision: 10 },
      { endpoint: 'history', revision: 11 },
    ]);
    expect(runtimePutCalled).toBe(false);
    expect(screen.queryByTestId('logging-discard')).toBeNull();
    expect(screen.getByTestId('history-steps-reset')).toBeTruthy();
    expect(screen.getByTestId('runtime-discard')).toBeTruthy();
    // 第 1 步 logging 已成功保存，即使第 2 步失败，try/finally 仍合并回拉 1 次历史
    await waitFor(() => {
      expect(historyGetsAfterBoot).toBe(1);
    });

    // 场景 B：恢复后再次 Cmd+S -> 串行推进 revision 11 -> 12 -> 13，零 409，末尾合并回拉 1 次 history
    failHistorySave = false;
    sentRevisions.length = 0;
    historyGetsAfterBoot = 0;
    fireCmdKey('s');
    await waitFor(() => {
      expect(runtimePutCalled).toBe(true);
      expect(screen.queryByTestId('history-steps-reset')).toBeNull();
      expect(screen.queryByTestId('runtime-discard')).toBeNull();
    });
    expect(sentRevisions).toEqual([
      { endpoint: 'history', revision: 11 },
      { endpoint: 'runtime', revision: 12 },
    ]);
    await waitFor(() => {
      expect(historyGetsAfterBoot).toBe(1);
    });
  });

  it('auto-expands collapsed RuntimePathsCard with error on Cmd+S and focuses first invalid control', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET')
        return jsonResponse(makeSettingsResponse());
      if (url === '/api/v1/logging' && method === 'GET') return jsonResponse(makeLoggingResponse());
      if (url === '/api/v1/settings/history' && method === 'GET')
        return jsonResponse(makeHistoryResponse());
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        return jsonResponse(makeRuntimeSettings());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    const toggleBtn = screen.getByRole('button', {
      name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']),
    });
    fireEvent.click(toggleBtn);
    await waitFor(() => {
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeTruthy();
    });

    // 输入非法相对路径并折叠卡片
    fireEvent.change(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path']), {
      target: { value: 'relative/tool' },
    });
    fireEvent.click(toggleBtn);
    expect(screen.queryByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeNull();

    // 按 Cmd+S：自动展开并下一帧聚焦首个 [aria-invalid="true"] 控件
    fireCmdKey('s');
    await waitFor(() => {
      const toolInput = screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path']);
      expect(toolInput.getAttribute('aria-invalid')).toBe('true');
      expect(document.activeElement).toBe(toolInput);
    });
  });

  it('isolates semantic baseline to avoid false RemoteUpdateBanner on cross-domain revision bumps, handles Keep/Reload, and guards Cmd+R & Profile actions', async () => {
    let loggingState = makeLoggingResponse({ revision: 1 });
    let settingsState = makeSettingsResponse({ revision: 1 });
    let historyState = makeHistoryResponse({ revision: 1 });
    let loggingGets = 0;
    let lastLoggingRevReturned = 0;
    let themePutCalled = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') return jsonResponse(settingsState);
      if (url === '/api/v1/settings' && method === 'PUT') {
        themePutCalled = true;
        settingsState = makeSettingsResponse({ revision: 2, theme: 'dark' });
        loggingState = { ...loggingState, revision: 2 };
        historyState = { ...historyState, revision: 2 };
        queueMicrotask(() => {
          capturedEventHandlers?.onResync?.('history', 2);
        });
        return jsonResponse(settingsState);
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        loggingGets += 1;
        lastLoggingRevReturned = loggingState.revision;
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/settings/history' && method === 'GET') return jsonResponse(historyState);
      if (url === '/api/v1/settings/profile/reload' && method === 'POST') {
        loggingState = makeLoggingResponse({
          revision: 9,
          config: { dir: '', level: 'error', max_size_mb: 33, auto_clean: true, retention_days: 7 },
        });
        return jsonResponse(makeSettingsResponse({ revision: 9 }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(document.getElementById('logging-max-size')).toBeTruthy();
      expect(capturedEventHandlers?.onResync).toBeTruthy();
    });

    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    fireEvent.change(maxSizeInput, { target: { value: '40' } });

    // 1. 脏草稿态真实点击切换主题，推进共享 revision 1 -> 2 且等待 rev-2 GET /logging 完全落定后再断言零误报
    const loggingGetsBeforeTheme = loggingGets;
    fireEvent.click(screen.getByRole('radio', { name: EN_MESSAGES['theme.dark'] }));
    await waitFor(() => {
      expect(themePutCalled).toBe(true);
      expect(loggingGets).toBeGreaterThan(loggingGetsBeforeTheme);
      expect(lastLoggingRevReturned).toBe(2);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    expect(maxSizeInput.value).toBe('40');

    // 2. 远端真正修改 logging 配置（info -> warn, rev 3）-> 弹出 RemoteUpdateBanner 且保留草稿
    loggingState = makeLoggingResponse({
      revision: 3,
      config: { dir: '', level: 'warn', max_size_mb: 25, auto_clean: true, retention_days: 14 },
    });
    act(() => {
      capturedEventHandlers?.onResync?.('history', 3);
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(maxSizeInput.value).toBe('40');

    // 3. Keep draft 推进基线后横幅消失；若远端再回退 warn -> info (rev 4)，重新弹横幅
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: EN_MESSAGES['common.keep_draft'],
      }),
    );
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    loggingState = makeLoggingResponse({
      revision: 4,
      config: { dir: '', level: 'info', max_size_mb: 20, auto_clean: true, retention_days: 14 },
    });
    act(() => {
      capturedEventHandlers?.onResync?.('history', 4);
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // 4. Reload latest 重置草稿并清零横幅
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: EN_MESSAGES['common.reload_latest'],
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
      expect(maxSizeInput.value).toBe('20');
    });

    // 5. 脏草稿态按 Cmd+R 走 UnsavedDraftGuardModal
    fireEvent.change(maxSizeInput, { target: { value: '77' } });
    fireCmdKey('r');
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-cancel'));
    expect(maxSizeInput.value).toBe('77');

    // 6. 脏草稿态点击 Profile Reload 走守卫，确认丢弃后重载并以 forceHydrateDrafts 重置草稿
    fireEvent.click(
      screen.getByRole('button', { name: EN_MESSAGES['settings.ui.profile_reload'] }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('unsaved-draft-guard-modal')).toBeTruthy();
    });
    fireEvent.click(screen.getByTestId('draft-guard-discard'));
    await waitFor(() => {
      expect(maxSizeInput.value).toBe('33');
    });
  });

  it('normalizes items:null, surfaces malformed responses into ErrorState, exempts AbortError from stale banner, and shows stale banner on real refresh failure', async () => {
    let historyMode: 'null-items' | 'malformed' | 'ok' | 'fail' = 'null-items';
    let loggingMode: 'ok' | 'malformed' | 'hang-abort' | 'reject-abort' = 'ok';
    let loggingHangStarted = false;
    let abortedSeen = false;
    let secondLoggingDone = false;
    let directAbortRejected = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET')
        return jsonResponse(makeSettingsResponse());
      if (url === '/api/v1/logging' && method === 'GET') {
        if (loggingMode === 'malformed') return jsonResponse({ revision: 1, config: null });
        if (loggingMode === 'hang-abort') {
          loggingHangStarted = true;
          return new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              abortedSeen = true;
              reject(new DOMException('Aborted', 'AbortError'));
            });
          });
        }
        if (loggingMode === 'reject-abort') {
          directAbortRejected = true;
          throw new DOMException('Aborted', 'AbortError');
        }
        if (abortedSeen) {
          secondLoggingDone = true;
        }
        return jsonResponse(makeLoggingResponse());
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        if (historyMode === 'null-items') {
          return jsonResponse({ ...makeHistoryResponse(), items: null });
        }
        if (historyMode === 'malformed') {
          return jsonResponse({ revision: 1, items: 'not-an-array' });
        }
        if (historyMode === 'fail') {
          return jsonResponse({ error: 'history refresh timeout' }, 503);
        }
        return jsonResponse(makeHistoryResponse());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    // 1. items: null 归一化为 []，不崩溃不锁死
    await waitFor(() => {
      expect(screen.getByText(EN_MESSAGES['settings.history.empty_hint'])).toBeTruthy();
    });

    // 2. 刷新失败保留旧数据并弹出 settings-stale-banner（RefreshErrorBanner）
    historyMode = 'fail';
    fireCmdKey('r');
    await waitFor(() => {
      expect(screen.getByTestId('settings-stale-banner')).toBeTruthy();
      expect(screen.getByTestId('settings-stale-banner').textContent).toContain(
        'history refresh timeout',
      );
    });

    // 3. 在已有缓存态下并发刷新 abort 旧 GET 请求 & 单次外部 AbortError，均绝不误弹 stale banner
    cleanup();
    abortedSeen = false;
    loggingHangStarted = false;
    secondLoggingDone = false;
    directAbortRejected = false;
    loggingMode = 'ok';
    historyMode = 'ok';
    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );
    await waitFor(() => {
      expect(document.getElementById('logging-max-size')).toBeTruthy();
      expect(capturedEventHandlers?.onResync).toBeTruthy();
    });

    // 3a. 已有缓存 -> 第 1 次刷新挂起 -> 第 2 次刷新 abort 第 1 次并成功落定
    loggingMode = 'hang-abort';
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(loggingHangStarted).toBe(true);
    });
    loggingMode = 'ok';
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(abortedSeen).toBe(true);
      expect(secondLoggingDone).toBe(true);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(screen.queryByTestId('settings-stale-banner')).toBeNull();

    // 3b. 已有缓存 -> 单次刷新直接 reject AbortError（seq === seqRef.current），直接命中 isAbortLike 豁免
    loggingMode = 'reject-abort';
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(directAbortRejected).toBe(true);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(screen.queryByTestId('settings-stale-banner')).toBeNull();

    // 4. 畸形响应（config: null / items: 'not-an-array'）显式进分区 ErrorState
    cleanup();
    loggingMode = 'malformed';
    historyMode = 'malformed';
    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );
    await waitFor(() => {
      const errs = screen.getAllByText(EN_MESSAGES['settings.error.invalid_response']);
      expect(errs.length).toBeGreaterThanOrEqual(2);
    });
  });

  it('gates ProfileSettingsCard actions on can_pick/can_save_file with role=alert and checks sticky quick-jump reduced-motion', async () => {
    const scrollSpy = vi.fn();
    HTMLElement.prototype.scrollIntoView = scrollSpy;
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: query === '(prefers-reduced-motion: reduce)',
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(
          makeSettingsResponse({
            can_pick: false,
            can_save_file: false,
            document_error: 'profile file read failed',
          }),
        );
      }
      if (url === '/api/v1/logging' && method === 'GET') return jsonResponse(makeLoggingResponse());
      if (url === '/api/v1/settings/history' && method === 'GET')
        return jsonResponse(makeHistoryResponse());
      if (url === '/api/v1/update' && method === 'GET') {
        return jsonResponse({
          desktop_version: 'v1.0.0',
          daemon_connected: true,
          manager_source: 'daemon',
          topology: 'macos-app',
          trusted_key_ids: ['k1'],
          busy_for_restart: false,
          config: {
            auto_check: true,
            auto_install: true,
            include_prerelease: false,
            check_interval_days: 1,
          },
          state: { schema_version: 1, status: 'idle' },
          effective_auto_install: true,
          can_apply_restart: false,
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(
      <AppProvider initialPage="settings">
        <SettingsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('profile-picker-unavailable').getAttribute('role')).toBe('alert');
      expect(screen.getByText('profile file read failed').getAttribute('role')).toBe('alert');
    });

    expect(
      (
        screen.getByRole('button', {
          name: EN_MESSAGES['settings.ui.profile_open'],
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    expect(
      (
        screen.getByRole('button', {
          name: EN_MESSAGES['settings.ui.profile_new'],
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    expect(
      (
        screen.getByRole('button', {
          name: EN_MESSAGES['settings.ui.profile_save_as'],
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);

    // 6 分区速跳胶囊、scroll-mt-16 与 prefers-reduced-motion
    const nav = screen.getByTestId('settings-quick-jump');
    expect(within(nav).getAllByRole('button').length).toBe(6);
    const sections = Array.from(container.querySelectorAll('[data-settings-section]'));
    expect(sections.length).toBe(6);
    for (const sec of sections) {
      expect(sec.className).toContain('scroll-mt-16');
    }
    expect(screen.getByTestId('settings-nav-update')).toBeTruthy();
    fireEvent.click(screen.getByTestId('settings-nav-logging'));
    expect(scrollSpy).toHaveBeenCalledWith({ behavior: 'auto', block: 'start' });
  });

  it('triggers silent sync refresh when daemon.connected transitions via state events, clears synced badge, guards IME enter, and surfaces initial ErrorState + action error Toasts', async () => {
    let loggingGets = 0;
    let failInitial = true;
    let daemonConnected = true;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return failInitial
          ? jsonResponse({ error: 'settings endpoint unavailable' }, 500)
          : jsonResponse(makeSettingsResponse());
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        loggingGets += 1;
        return failInitial
          ? jsonResponse({ error: 'logging endpoint unavailable' }, 500)
          : jsonResponse(makeLoggingResponse({ daemon_connected: daemonConnected }));
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return failInitial
          ? jsonResponse({ error: 'history endpoint unavailable' }, 500)
          : jsonResponse(makeHistoryResponse());
      }
      if (url === '/api/v1/logging/clean' && method === 'POST') {
        return jsonResponse({ error: 'disk read-only during clean' }, 500);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('settings endpoint unavailable')).toBeTruthy();
      expect(screen.getByText('logging endpoint unavailable')).toBeTruthy();
      expect(screen.getByText('history endpoint unavailable')).toBeTruthy();
    });

    failInitial = false;
    for (const btn of screen.getAllByRole('button', { name: EN_MESSAGES['common.retry'] })) {
      fireEvent.click(btn);
    }
    await waitFor(() => {
      expect(screen.getByTestId('logging-clean-now')).toBeTruthy();
      expect(screen.getByText(EN_MESSAGES['settings.logging.synced_daemon'])).toBeTruthy();
    });

    // IME 组合态回车（isComposing / keyCode 229）阻断冒泡至 window 快捷键监听
    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    const windowKeySpy = vi.fn();
    window.addEventListener('keydown', windowKeySpy);
    fireEvent.keyDown(maxSizeInput, { key: 'Enter', isComposing: true });
    fireEvent.keyDown(maxSizeInput, { key: 'Enter', keyCode: 229 });
    expect(windowKeySpy).not.toHaveBeenCalled();
    fireEvent.keyDown(maxSizeInput, { key: 'Enter', isComposing: false });
    expect(windowKeySpy).toHaveBeenCalledTimes(1);
    window.removeEventListener('keydown', windowKeySpy);

    const getsBefore = loggingGets;
    daemonConnected = false;
    act(() => {
      capturedEventHandlers?.onState?.({
        ...makeBootstrap('darwin').workbench,
        view: { ...makeBootstrap('darwin').workbench.view, connected: false, revision: 2 },
      });
    });
    await waitFor(() => {
      expect(loggingGets).toBeGreaterThan(getsBefore);
      expect(screen.queryByText(EN_MESSAGES['settings.logging.synced_daemon'])).toBeNull();
    });

    fireEvent.click(screen.getByTestId('logging-clean-now'));
    await waitFor(() => {
      expect(screen.getByText('disk read-only during clean')).toBeTruthy();
    });
  });

  it('hides busctl/udevadm on Windows and shows all 3 runtime tool pickers on Linux with validation and save', async () => {
    const winPickCalls: string[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('windows'));
      if (url === '/api/v1/settings' && method === 'GET')
        return jsonResponse(makeSettingsResponse());
      if (url === '/api/v1/logging' && method === 'GET') return jsonResponse(makeLoggingResponse());
      if (url === '/api/v1/settings/history' && method === 'GET')
        return jsonResponse(makeHistoryResponse());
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

    fireEvent.click(
      screen.getByRole('button', { name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']) }),
    );
    await waitFor(() => {
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeTruthy();
    });
    expect(screen.queryByLabelText(EN_MESSAGES['settings.ui.busctl_path'])).toBeNull();
    expect(screen.queryByLabelText(EN_MESSAGES['settings.ui.udevadm_path'])).toBeNull();

    fireEvent.click(screen.getByTestId('pick-runtime-tool_path'));
    await waitFor(() => {
      expect(winPickCalls).toEqual(['tool_path']);
    });

    cleanup();

    let linuxPutPayload: Record<string, unknown> | null = null;
    const linuxPickCalls: string[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('linux'));
      if (url === '/api/v1/settings' && method === 'GET')
        return jsonResponse(makeSettingsResponse({ revision: 9 }));
      if (url === '/api/v1/logging' && method === 'GET')
        return jsonResponse(makeLoggingResponse({ revision: 9 }));
      if (url === '/api/v1/settings/history' && method === 'GET')
        return jsonResponse(makeHistoryResponse({ revision: 9 }));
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
        linuxPickCalls.push(body.field);
        const pickedPath =
          body.field === 'busctl_path' ? '/usr/local/bin/busctl' : '/usr/local/bin/udevadm';
        return jsonResponse({
          field: body.field,
          path: pickedPath,
          canceled: false,
        });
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

    const { container } = render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    fireEvent.click(
      screen.getByRole('button', { name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']) }),
    );
    await waitFor(() => {
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.busctl_path'])).toBeTruthy();
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.udevadm_path'])).toBeTruthy();
    });

    const busctlInput = screen.getByLabelText(
      EN_MESSAGES['settings.ui.busctl_path'],
    ) as HTMLInputElement;
    const udevadmInput = screen.getByLabelText(
      EN_MESSAGES['settings.ui.udevadm_path'],
    ) as HTMLInputElement;

    fireEvent.click(screen.getByTestId('pick-runtime-busctl_path'));
    await waitFor(() => {
      expect(busctlInput.value).toBe('/usr/local/bin/busctl');
    });
    fireEvent.click(screen.getByTestId('pick-runtime-udevadm_path'));
    await waitFor(() => {
      expect(udevadmInput.value).toBe('/usr/local/bin/udevadm');
      expect(linuxPickCalls).toEqual(['busctl_path', 'udevadm_path']);
    });

    fireEvent.change(busctlInput, { target: { value: 'relative/busctl' } });
    expect(busctlInput.getAttribute('aria-invalid')).toBe('true');
    expect(busctlInput.getAttribute('aria-describedby')).toBe('runtime-busctl-path-error');

    fireEvent.change(busctlInput, { target: { value: '/bin/busctl' } });
    const advSection = container.querySelector('[data-settings-section="advanced"]') as HTMLElement;
    fireEvent.click(within(advSection).getByRole('button', { name: EN_MESSAGES['common.save'] }));
    await waitFor(() => {
      expect(linuxPutPayload).toEqual({
        revision: 9,
        tool_path: '/usr/bin/ddcutil',
        busctl_path: '/bin/busctl',
        udevadm_path: '/usr/local/bin/udevadm',
      });
      expect(screen.getByText(EN_MESSAGES['settings.ui.runtime_saved'])).toBeTruthy();
    });
  });

  it('covers history-undo-last with latestRevisionRef, reloadBootstrap, and success/500 toasts', async () => {
    let bootstrapCalls = 0;
    const undoPayloads: Array<Record<string, unknown>> = [];
    let undoShouldFail = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') {
        bootstrapCalls += 1;
        return jsonResponse(makeBootstrap('darwin'));
      }
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse({ revision: 5 }));
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(makeLoggingResponse({ revision: 5 }));
      }
      if (url === '/api/v1/logging' && method === 'PUT') {
        // 推进共享 latestRevisionRef 至 7（高于 historyState.revision=6）
        return jsonResponse(
          makeLoggingResponse({
            revision: 7,
            config: {
              dir: '',
              level: 'info',
              max_size_mb: 32,
              auto_clean: true,
              retention_days: 14,
            },
          }),
        );
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse({ revision: 6 }));
      }
      if (url === '/api/v1/settings/history/undo' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        undoPayloads.push(body);
        if (undoShouldFail) {
          return jsonResponse({ error: 'undo backend failed' }, 500);
        }
        return jsonResponse({
          revision: 8,
          changed: true,
          max_steps: 10,
          min_steps: 0,
          max_allowed_steps: 50,
          enabled: true,
          can_undo: true,
          daemon_connected: true,
          restored_snapshot: {
            id: 'snap-2',
            created_at: '2026-12-06T12:30:00Z',
            source: 'logging',
            summary: 'Reverted logging change',
            revision: 'r-2',
          },
          items: makeHistoryResponse({ revision: 8 }).items,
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

    await waitFor(() => {
      expect(screen.getByTestId('history-undo-last')).toBeTruthy();
      expect(document.getElementById('logging-max-size')).toBeTruthy();
    });

    // 保存 logging 将 latestRevisionRef 推至 7，高于 historyState.revision(6)
    fireEvent.change(document.getElementById('logging-max-size') as HTMLInputElement, {
      target: { value: '32' },
    });
    fireEvent.click(screen.getByTestId('logging-save'));
    await waitFor(() => {
      expect(screen.queryByTestId('logging-discard')).toBeNull();
    });

    const bootstrapBeforeUndo = bootstrapCalls;
    fireEvent.click(screen.getByTestId('history-undo-last'));
    await waitFor(() => {
      expect(undoPayloads).toEqual([{ revision: 7 }]);
      expect(bootstrapCalls).toBeGreaterThan(bootstrapBeforeUndo);
      expect(screen.getByText(EN_MESSAGES['settings.history.undone'])).toBeTruthy();
    });

    // 500 失败弹出错误 Toast 且携带新 revision=8
    undoShouldFail = true;
    fireEvent.click(screen.getByTestId('history-undo-last'));
    await waitFor(() => {
      expect(undoPayloads).toEqual([{ revision: 7 }, { revision: 8 }]);
      expect(screen.getByText('undo backend failed')).toBeTruthy();
    });
  });

  it('covers logging-pick-dir, logging-open-dir dirty/invalid/clean gating, and all three draft reset buttons', async () => {
    let pickCanceled = false;
    const openPayloads: Array<Record<string, unknown>> = [];
    const loggingState = makeLoggingResponse({
      revision: 4,
      config: {
        dir: '/var/log/custom',
        level: 'info',
        max_size_mb: 20,
        auto_clean: true,
        retention_days: 14,
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') {
        return jsonResponse(makeSettingsResponse({ revision: 4 }));
      }
      if (url === '/api/v1/logging' && method === 'GET') {
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging/pick-dir' && method === 'POST') {
        return jsonResponse(
          pickCanceled
            ? { canceled: true, path: '' }
            : { canceled: false, path: '/Users/test/PickedLogs' },
        );
      }
      if (url === '/api/v1/logging/open-dir' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        openPayloads.push(body);
        return jsonResponse({ dir: String(body.dir || loggingState.effective_dir) });
      }
      if (url === '/api/v1/settings/history' && method === 'GET') {
        return jsonResponse(makeHistoryResponse({ revision: 4, max_steps: 10 }));
      }
      if (url === '/api/v1/settings/runtime' && method === 'GET') {
        return jsonResponse(makeRuntimeSettings({ revision: 4 }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect((document.getElementById('logging-dir-input') as HTMLInputElement)?.value).toBe(
        '/var/log/custom',
      );
    });

    const dirInput = document.getElementById('logging-dir-input') as HTMLInputElement;

    // 1. 干净合法态 open-dir 发送 { dir: '/var/log/custom' }
    fireEvent.click(screen.getByTestId('logging-open-dir'));
    await waitFor(() => {
      expect(openPayloads).toEqual([{ dir: '/var/log/custom' }]);
    });

    // 2. pick-dir 选中回填（变成脏草稿）
    fireEvent.click(screen.getByTestId('logging-pick-dir'));
    await waitFor(() => {
      expect(dirInput.value).toBe('/Users/test/PickedLogs');
    });

    // 3. pick-dir 取消零污染
    pickCanceled = true;
    fireEvent.click(screen.getByTestId('logging-pick-dir'));
    await waitFor(() => {
      expect(screen.getByText(EN_MESSAGES['settings.notice.cancel_choose'])).toBeTruthy();
    });
    expect(dirInput.value).toBe('/Users/test/PickedLogs');

    // 4. 脏草稿态 open-dir 仅发 {}
    fireEvent.click(screen.getByTestId('logging-open-dir'));
    await waitFor(() => {
      expect(openPayloads).toEqual([{ dir: '/var/log/custom' }, {}]);
    });

    // 5. 非法路径态 open-dir 仅发 {}
    fireEvent.change(dirInput, { target: { value: 'relative/logs' } });
    fireEvent.click(screen.getByTestId('logging-open-dir'));
    await waitFor(() => {
      expect(openPayloads).toEqual([{ dir: '/var/log/custom' }, {}, {}]);
    });

    // 6. logging-discard 点击回退并清除脏标记
    expect(screen.getByTestId('logging-discard')).toBeTruthy();
    fireEvent.click(screen.getByTestId('logging-discard'));
    await waitFor(() => {
      expect(dirInput.value).toBe('/var/log/custom');
      expect(screen.queryByTestId('logging-discard')).toBeNull();
    });

    // 7. history-steps-reset 点击回退并清除脏标记
    const stepsInput = document.getElementById('history-max-steps-input') as HTMLInputElement;
    fireEvent.change(stepsInput, { target: { value: '25' } });
    expect(screen.getByTestId('history-steps-reset')).toBeTruthy();
    fireEvent.click(screen.getByTestId('history-steps-reset'));
    await waitFor(() => {
      expect(stepsInput.value).toBe('10');
      expect(screen.queryByTestId('history-steps-reset')).toBeNull();
    });

    // 8. runtime-discard 点击回退并清除脏标记
    fireEvent.click(
      screen.getByRole('button', { name: new RegExp(EN_MESSAGES['settings.ui.runtime_title']) }),
    );
    await waitFor(() => {
      expect(screen.getByLabelText(EN_MESSAGES['settings.ui.tool_path'])).toBeTruthy();
    });
    const toolInput = screen.getByLabelText(
      EN_MESSAGES['settings.ui.tool_path'],
    ) as HTMLInputElement;
    fireEvent.change(toolInput, { target: { value: '/usr/local/bin/custom-m1ddc' } });
    expect(screen.getByTestId('runtime-discard')).toBeTruthy();
    fireEvent.click(screen.getByTestId('runtime-discard'));
    await waitFor(() => {
      expect(toolInput.value).toBe('/opt/homebrew/bin/m1ddc');
      expect(screen.queryByTestId('runtime-discard')).toBeNull();
    });
  });

  it('preserves unsaved logging draft without false RemoteUpdateBanner when toggling update switch broadcasts settings:history', async () => {
    let loggingState = makeLoggingResponse({ revision: 1 });
    let settingsState = makeSettingsResponse({ revision: 1 });
    let historyState = makeHistoryResponse({ revision: 1 });
    let updateState = {
      desktop_version: 'v1.0.0',
      daemon_connected: true,
      manager_source: 'daemon',
      topology: 'macos-app',
      trusted_key_ids: ['k1'],
      busy_for_restart: false,
      config: {
        auto_check: true,
        auto_install: true,
        include_prerelease: false,
        check_interval_days: 7,
      },
      state: { schema_version: 1, status: 'idle' },
      effective_auto_install: true,
      can_apply_restart: false,
    };
    let savedLoggingRevision: number | undefined;
    let loggingGets = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap('darwin'));
      if (url === '/api/v1/settings' && method === 'GET') return jsonResponse(settingsState);
      if (url === '/api/v1/logging' && method === 'GET') {
        loggingGets += 1;
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/logging' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as { revision?: number; max_size_mb: number };
        savedLoggingRevision = body.revision;
        loggingState = makeLoggingResponse({
          revision: 3,
          config: { ...loggingState.config, max_size_mb: body.max_size_mb },
        });
        return jsonResponse(loggingState);
      }
      if (url === '/api/v1/settings/history' && method === 'GET') return jsonResponse(historyState);
      if (url === '/api/v1/update' && method === 'GET') return jsonResponse(updateState);
      if (url === '/api/v1/update/config' && method === 'PUT') {
        const patch = JSON.parse(String(init?.body)) as Partial<typeof updateState.config>;
        updateState = { ...updateState, config: { ...updateState.config, ...patch } };
        settingsState = makeSettingsResponse({ revision: 2 });
        loggingState = { ...loggingState, revision: 2 };
        historyState = makeHistoryResponse({ revision: 2 });
        queueMicrotask(() => {
          capturedEventHandlers?.onResync?.('history', 2);
        });
        return jsonResponse(updateState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <SettingsPage />
        <TestToastHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(document.getElementById('logging-max-size')).toBeTruthy();
      expect(screen.getByTestId('update-auto-check')).toBeTruthy();
    });

    const maxSizeInput = document.getElementById('logging-max-size') as HTMLInputElement;
    fireEvent.change(maxSizeInput, { target: { value: '40' } });
    expect(maxSizeInput.value).toBe('40');

    const getsBeforeUpdateToggle = loggingGets;
    fireEvent.click(screen.getByTestId('update-auto-check'));
    await waitFor(() => {
      expect(screen.getByTestId('update-auto-check').getAttribute('aria-checked')).toBe('false');
      expect(loggingGets).toBeGreaterThan(getsBeforeUpdateToggle);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    // 不得误弹远端冲突横幅，也不得丢失未保存草稿
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    expect(maxSizeInput.value).toBe('40');

    // 随后保存日志草稿应自动携带已推进的 revision=2 且不报冲突
    fireEvent.click(screen.getByTestId('logging-save'));
    await waitFor(() => {
      expect(savedLoggingRevision).toBe(2);
    });
  });
});
