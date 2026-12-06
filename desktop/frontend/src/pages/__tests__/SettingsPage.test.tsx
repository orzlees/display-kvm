import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type { BootstrapResponse, RuntimeSettingsResponse, SettingsResponse } from '../../types/api';
import { SettingsPage } from '../SettingsPage';

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'tok-set',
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

function makeRuntimeSettings(): RuntimeSettingsResponse {
  return {
    revision: 2,
    platform: 'darwin',
    path: '/Users/test/DisplayKVM/settings.json',
    document_available: true,
    unsaved_document: false,
    file_unknown: false,
    runtime: {
      tool_path: '/opt/homebrew/bin/m1ddc',
      busctl_path: '',
      udevadm_path: '',
    },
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
});
