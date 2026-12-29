import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import enLocale from '../../../../../i18n/locales/en.json';
import { AppShell } from '../../../components/layout/AppShell';
import { ToastViewport } from '../../../components/ui';
import { AppProvider, useToast } from '../../../context/AppContext';
import { setToken } from '../../../lib/api';
import type { DesktopEventHandlers } from '../../../lib/events';
import type { BootstrapResponse } from '../../../types/api';
import {
  canStageUpdate,
  isUpdateActiveStatus,
  isUpdateBusyStatus,
  isUpdateViewResponse,
  shouldShowUpdateBadge,
  UPDATE_KNOWN_BUSY_REASONS,
  UPDATE_KNOWN_DIAGS,
  UPDATE_KNOWN_REASONS,
  type UpdateStatus,
  type UpdateViewResponse,
} from '../../../types/update';
import { UpdateSection } from '../UpdateSection';

const EN_MESSAGES = enLocale as Record<string, string>;

let capturedEventHandlers: DesktopEventHandlers | null = null;

vi.mock('../../../lib/events', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../../lib/events')>();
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

function ToastSpyHost() {
  const { toasts, dismissToast } = useToast();
  return (
    <>
      <span data-testid="toast-count-spy">{toasts.length}</span>
      <ToastViewport toasts={toasts} onDismiss={dismissToast} exitDurationMs={0} />
    </>
  );
}

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'tok-update-test',
    platform: 'darwin',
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

function makeUpdateView(overrides?: Partial<UpdateViewResponse>): UpdateViewResponse {
  const base: UpdateViewResponse = {
    desktop_version: 'v1.2.0',
    daemon_version: 'v1.2.0',
    daemon_connected: true,
    manager_source: 'daemon',
    topology: 'macos-app',
    trusted_key_ids: ['release-2026'],
    busy_for_restart: false,
    busy_reason: '',
    config: {
      auto_check: true,
      auto_install: true,
      include_prerelease: false,
      check_interval_days: 7,
    },
    state: {
      schema_version: 1,
      status: 'idle',
      last_checked_at: '2026-12-20T10:00:00Z',
    },
    effective_auto_install: true,
    can_apply_restart: false,
  };
  return {
    ...base,
    ...overrides,
    config: { ...base.config, ...(overrides?.config ?? {}) },
    state: { ...base.state, ...(overrides?.state ?? {}) },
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

function assertZeroPopups() {
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.getByTestId('toast-count-spy').textContent).toBe('0');
}

describe('update pure status helpers', () => {
  const ALL_STATUSES: UpdateStatus[] = [
    'idle',
    'checking',
    'up_to_date',
    'available',
    'available_manual_only',
    'downloading',
    'staging',
    'staged_pending_restart',
    'applying',
    'applied_relaunching',
    'failed',
  ];

  it('lights sidebar badge strictly for available, available_manual_only, and staged_pending_restart only', () => {
    const expectedLit = new Set<UpdateStatus>([
      'available',
      'available_manual_only',
      'staged_pending_restart',
    ]);
    for (const status of ALL_STATUSES) {
      expect(shouldShowUpdateBadge(status)).toBe(expectedLit.has(status));
    }
    expect(shouldShowUpdateBadge(undefined)).toBe(false);
    expect(shouldShowUpdateBadge(null)).toBe(false);
    expect(shouldShowUpdateBadge('unknown')).toBe(false);
  });

  it('classifies active and busy statuses accurately', () => {
    expect(isUpdateActiveStatus('checking')).toBe(true);
    expect(isUpdateActiveStatus('downloading')).toBe(true);
    expect(isUpdateActiveStatus('staging')).toBe(true);
    expect(isUpdateActiveStatus('applying')).toBe(true);
    expect(isUpdateActiveStatus('applied_relaunching')).toBe(false);
    expect(isUpdateBusyStatus('applied_relaunching')).toBe(true);
    expect(isUpdateBusyStatus('available')).toBe(false);
  });

  it('validates UpdateViewResponse strictly against arrays, illegal statuses, and invalid config fields', () => {
    expect(isUpdateViewResponse(makeUpdateView())).toBe(true);
    expect(isUpdateViewResponse(null)).toBe(false);
    expect(isUpdateViewResponse([])).toBe(false);
    expect(isUpdateViewResponse({ ...makeUpdateView(), state: [] })).toBe(false);
    expect(isUpdateViewResponse({ ...makeUpdateView(), config: [] })).toBe(false);
    expect(
      isUpdateViewResponse({
        ...makeUpdateView(),
        state: { schema_version: 1, status: 'bogus_status' as UpdateStatus },
      }),
    ).toBe(false);
    expect(
      isUpdateViewResponse({
        ...makeUpdateView(),
        config: {
          auto_check: 'true' as unknown as boolean,
          auto_install: true,
          include_prerelease: false,
          check_interval_days: 7,
        },
      }),
    ).toBe(false);
    expect(
      isUpdateViewResponse({
        ...makeUpdateView(),
        config: {
          auto_check: true,
          auto_install: true,
          include_prerelease: false,
          check_interval_days: '7' as unknown as number,
        },
      }),
    ).toBe(false);
    for (const nonFinite of [Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY]) {
      expect(
        isUpdateViewResponse({
          ...makeUpdateView(),
          config: {
            auto_check: true,
            auto_install: true,
            include_prerelease: false,
            check_interval_days: nonFinite,
          },
        }),
      ).toBe(false);
    }
    for (const r of [
      'desktop_busy',
      'apply_restart_in_progress',
      'shutting_down',
      'applying_commit',
      'active_preview',
      'active_trial',
    ]) {
      expect(UPDATE_KNOWN_BUSY_REASONS.has(r)).toBe(true);
    }
    for (const d of [
      'linux_split_install_layout',
      'split_install_layout',
      'macos_darwin_amd64_unsupported',
      'insufficient_disk_space',
      'macos_readonly_dmg',
      'macos_app_translocation',
      'macos_root_applications_perm',
      'install_dir_not_writable',
      'windows_unsupported_drive',
      'macos_quarantine_clear_failed',
      'macos_codesign_invalid',
    ]) {
      expect(UPDATE_KNOWN_DIAGS.has(d)).toBe(true);
    }
    expect(UPDATE_KNOWN_REASONS.has('recovered_from_stale_lease')).toBe(true);
  });

  it('restricts canStageUpdate in failed status when manual-only or missing trusted keys', () => {
    const retryableFailed = makeUpdateView({
      trusted_key_ids: ['release-2026'],
      topology: 'macos-app',
      effective_auto_install: false,
      config: {
        auto_check: true,
        auto_install: false,
        include_prerelease: false,
        check_interval_days: 7,
      },
      state: {
        schema_version: 1,
        status: 'failed',
        target_version: 'v1.5.0',
        reason: 'stage_failed',
        last_error_code: 'stage_failed',
      },
    });
    expect(canStageUpdate(retryableFailed, 'failed')).toBe(true);
    expect(canStageUpdate({ ...retryableFailed, trusted_key_ids: [] }, 'failed')).toBe(false);
    expect(
      canStageUpdate(
        {
          ...retryableFailed,
          config: { ...retryableFailed.config, auto_check: true, auto_install: true },
          effective_auto_install: false,
        },
        'failed',
      ),
    ).toBe(false);
    expect(
      canStageUpdate(
        {
          ...retryableFailed,
          state: { ...retryableFailed.state, reason: 'dev_build_manual_only' },
        },
        'failed',
      ),
    ).toBe(false);
    expect(
      canStageUpdate(
        {
          ...retryableFailed,
          state: { ...retryableFailed.state, diagnostic_code: 'windows_unsupported_drive' },
        },
        'failed',
      ),
    ).toBe(false);
  });
});

describe('UpdateSection', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-update-test');
    capturedEventHandlers = null;
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('renders all 11 update statuses accurately with zero popups or toasts', async () => {
    const statuses: UpdateStatus[] = [
      'idle',
      'checking',
      'up_to_date',
      'available',
      'available_manual_only',
      'downloading',
      'staging',
      'staged_pending_restart',
      'applying',
      'applied_relaunching',
      'failed',
    ];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update') return jsonResponse(makeUpdateView());
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-desktop-version').textContent).toBe('v1.2.0');
    });

    for (const status of statuses) {
      act(() => {
        capturedEventHandlers?.onUpdate?.(
          makeUpdateView({
            can_apply_restart: status === 'staged_pending_restart',
            state: {
              schema_version: 1,
              status,
              target_version: status === 'idle' || status === 'up_to_date' ? '' : 'v1.3.0',
              last_error_message: status === 'failed' ? 'Signature verification failed' : undefined,
              last_error_code: status === 'failed' ? 'signature_invalid' : undefined,
            },
          }),
        );
      });
      const badge = screen.getByTestId('update-status-badge');
      expect(badge.getAttribute('data-update-status')).toBe(status);
      expect(badge.textContent).toBe(EN_MESSAGES[`settings.update.status.${status}`]);
      assertZeroPopups();
    }
  });

  it('updates config (1/7/15 intervals & switches) and handles 409 conflict and 503 unknown inline without toast', async () => {
    const putPayloads: Array<Record<string, unknown>> = [];
    let putMode: 'ok' | '409' | '503' = 'ok';
    let currentView = makeUpdateView({
      effective_auto_install: false,
      trusted_key_ids: [],
      config: {
        auto_check: true,
        auto_install: true,
        include_prerelease: false,
        check_interval_days: 1,
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') return jsonResponse(currentView);
      if (url === '/api/v1/update/config' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        putPayloads.push(body);
        if (putMode === '409') {
          return jsonResponse({ error: 'revision conflict', code: 'invalid_request' }, 409);
        }
        if (putMode === '503') {
          return jsonResponse({ error: 'disk write unknown', code: 'io' }, 503);
        }
        currentView = makeUpdateView({
          ...currentView,
          config: { ...currentView.config, ...body },
        });
        return jsonResponse(currentView);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-effective-auto-install-notice')).toBeTruthy();
    });

    // 切换 7 天、15 天周期与预发布开关
    fireEvent.click(
      screen.getByRole('radio', { name: EN_MESSAGES['settings.update.interval_7d'] }),
    );
    await waitFor(() => {
      expect(putPayloads.at(-1)).toEqual({ check_interval_days: 7 });
    });

    fireEvent.click(
      screen.getByRole('radio', { name: EN_MESSAGES['settings.update.interval_15d'] }),
    );
    await waitFor(() => {
      expect(putPayloads.at(-1)).toEqual({ check_interval_days: 15 });
    });

    fireEvent.click(screen.getByTestId('update-include-prerelease'));
    await waitFor(() => {
      expect(putPayloads.at(-1)).toEqual({ include_prerelease: true });
    });

    // 409 冲突内联告警
    putMode = '409';
    fireEvent.click(screen.getByTestId('update-auto-check'));
    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.getAttribute('role')).toBe('alert');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.error.config_conflict']);
    });

    // 503 写入结果未知内联告警
    putMode = '503';
    fireEvent.click(screen.getByTestId('update-auto-install'));
    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.getAttribute('data-notice-tone')).toBe('danger');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.error.config_unknown']);
    });
    assertZeroPopups();
  });

  it('handles check (429/409/available), stage, release notes plain-text safety, and backend open-release without window.open', async () => {
    let checkMode: '429' | '409' | 'available' = '429';
    let openReleaseMode: 'ok' | '501' = 'ok';
    const openReleaseURLs: string[] = [];
    const windowOpenSpy = vi.spyOn(window, 'open').mockImplementation(() => null);

    let currentView = makeUpdateView({
      state: {
        schema_version: 1,
        status: 'idle',
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') return jsonResponse(currentView);
      if (url === '/api/v1/update/check' && method === 'POST') {
        if (checkMode === '429') {
          return jsonResponse(
            { error: 'too many requests', code: 'timeout', retryable: true },
            429,
          );
        }
        if (checkMode === '409') {
          return jsonResponse(
            { error: 'lock busy', code: 'backend_unavailable', retryable: true },
            409,
          );
        }
        currentView = makeUpdateView({
          state: {
            schema_version: 1,
            status: 'available',
            target_version: 'v1.4.0',
            target_prerelease: true,
            release_url: 'https://github.com/orzlee/displayKvm/releases/tag/v1.4.0',
            release_notes: '## Highlights\n<script>alert("xss")</script>\n- Faster switching',
            reason: 'dev_build_manual_only',
            diagnostic_code: 'linux_split_install_layout',
          },
        });
        return jsonResponse(currentView);
      }
      if (url === '/api/v1/update/stage' && method === 'POST') {
        currentView = makeUpdateView({
          ...currentView,
          can_apply_restart: false,
          state: { ...currentView.state, status: 'staging' },
        });
        return jsonResponse(currentView);
      }
      if (url === '/api/v1/update/open-release' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as { url: string };
        openReleaseURLs.push(body.url);
        if (openReleaseMode === '501') {
          return jsonResponse(
            { error: 'host cannot open browser', code: 'unsupported_operation' },
            501,
          );
        }
        return jsonResponse({ opened: true, url: body.url });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { container } = render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-check-btn')).toBeTruthy();
    });

    // 429 限流
    fireEvent.click(screen.getByTestId('update-check-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-inline-notice').textContent).toContain(
        EN_MESSAGES['settings.update.error.rate_limited'],
      );
    });

    // 409 锁忙
    checkMode = '409';
    fireEvent.click(screen.getByTestId('update-check-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-inline-notice').textContent).toContain(
        EN_MESSAGES['settings.update.error.lock_busy'],
      );
    });

    // 发现新版本，展示 reason/diagnostic_code、发行说明纯文本防 XSS 与安全发布页按钮
    checkMode = 'available';
    fireEvent.click(screen.getByTestId('update-check-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-target-version').textContent).toBe('v1.4.0');
      expect(screen.getByTestId('update-reason-text').textContent).toContain(
        EN_MESSAGES['settings.update.reason.dev_build_manual_only'],
      );
      expect(screen.getByTestId('update-diagnostic-text').textContent).toContain(
        EN_MESSAGES['settings.update.diag.linux_split_install_layout'],
      );
    });

    // 禁止 <a target="_blank"> 与 window.open
    expect(container.querySelector('a[target="_blank"]')).toBeNull();
    fireEvent.click(screen.getByTestId('update-open-release-btn'));
    await waitFor(() => {
      expect(openReleaseURLs).toEqual(['https://github.com/orzlee/displayKvm/releases/tag/v1.4.0']);
    });
    expect(windowOpenSpy).not.toHaveBeenCalled();

    // open-release 501 失败内联提示
    openReleaseMode = '501';
    fireEvent.click(screen.getByTestId('update-open-release-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-inline-notice').textContent).toContain(
        'host cannot open browser',
      );
    });

    // 展开发行说明：纯文本渲染，不得生成 <script> DOM 元素
    fireEvent.click(screen.getByTestId('update-release-notes-toggle'));
    const notesBody = screen.getByTestId('update-release-notes-body');
    expect(notesBody.textContent).toContain('<script>alert("xss")</script>');
    expect(notesBody.querySelector('script')).toBeNull();

    // 两段式异步暂存流转：先返 staging 显示 stage_started 蓝框，收敛至 staged_pending_restart 后蓝框自动清除
    fireEvent.click(screen.getByTestId('update-stage-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'staging',
      );
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.getAttribute('data-notice-tone')).toBe('info');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.notice.stage_started']);
    });

    currentView = makeUpdateView({
      ...currentView,
      can_apply_restart: true,
      state: { ...currentView.state, status: 'staged_pending_restart' },
    });
    act(() => {
      capturedEventHandlers?.onUpdate?.(currentView);
    });
    await waitFor(() => {
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'staged_pending_restart',
      );
      expect(screen.getByTestId('update-apply-restart-btn')).toBeTruthy();
      expect(screen.queryByTestId('update-inline-notice')).toBeNull();
    });

    // 第二段：再次触发异步暂存返 staging 显示 stage_started，随后收敛至 failed，蓝框自动清除且不与错误框并存
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: { schema_version: 1, status: 'available', target_version: 'v1.4.0' },
        }),
      );
    });
    fireEvent.click(screen.getByTestId('update-stage-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-inline-notice').textContent).toContain(
        EN_MESSAGES['settings.update.notice.stage_started'],
      );
    });
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v1.4.0',
            reason: 'stage_failed',
            last_error_code: 'stage_failed',
            last_error_message: 'network connection reset during download',
          },
        }),
      );
    });
    await waitFor(() => {
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'failed',
      );
      expect(screen.queryByTestId('update-inline-notice')).toBeNull();
      expect(screen.getByTestId('update-state-error').textContent).toContain(
        'network connection reset during download',
      );
    });
    assertZeroPopups();
  });

  it('disables apply-restart when busy_for_restart=true, handles 409 busy_reason, and enters inline restarting state on 202', async () => {
    let applyMode: '409_busy' | '202' = '409_busy';
    const currentView = makeUpdateView({
      busy_for_restart: true,
      busy_reason: 'desktop_busy',
      can_apply_restart: false,
      state: {
        schema_version: 1,
        status: 'staged_pending_restart',
        target_version: 'v1.5.0',
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') return jsonResponse(currentView);
      if (url === '/api/v1/update/apply-restart' && method === 'POST') {
        if (applyMode === '409_busy') {
          return jsonResponse(
            {
              error: 'daemon switch active',
              code: 'backend_unavailable',
              retryable: true,
              busy_reason: 'desktop_busy',
            },
            409,
          );
        }
        return jsonResponse({ accepted: true, target_version: 'v1.5.0', quit_delay_ms: 120 }, 202);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      const btn = screen.getByTestId('update-apply-restart-btn') as HTMLButtonElement;
      expect(btn.disabled).toBe(true);
      expect(screen.getByTestId('update-busy-restart-notice').textContent).toContain(
        EN_MESSAGES['settings.update.busy_reason.desktop_busy'],
      );
    });

    // 通过 SSE 解除 busy_for_restart
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          busy_for_restart: false,
          busy_reason: '',
          can_apply_restart: true,
          state: {
            schema_version: 1,
            status: 'staged_pending_restart',
            target_version: 'v1.5.0',
          },
        }),
      );
    });
    expect((screen.getByTestId('update-apply-restart-btn') as HTMLButtonElement).disabled).toBe(
      false,
    );

    // 409 busy_reason 内联告警
    fireEvent.click(screen.getByTestId('update-apply-restart-btn'));
    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.error.restart_busy']);
      expect(notice.textContent).toContain('daemon switch active');
    });

    // 202 Accepted -> 进入内联重启态并禁止误报
    applyMode = '202';
    fireEvent.click(screen.getByTestId('update-apply-restart-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('update-restarting-banner')).toBeTruthy();
      expect(screen.getByTestId('update-restarting-banner').textContent).toContain('v1.5.0');
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'applied_relaunching',
      );
    });
    assertZeroPopups();
  });

  it('polls GET /api/v1/update during active status, stops on convergence and unmount, and refreshes on subscribeResync', async () => {
    let updateGets = 0;
    let pollStage: 'idle' | 'downloading' | 'staged_pending_restart' = 'idle';

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        updateGets += 1;
        return jsonResponse(
          makeUpdateView({
            can_apply_restart: pollStage === 'staged_pending_restart',
            state: {
              schema_version: 1,
              status: pollStage,
              target_version: 'v1.6.0',
            },
          }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    const { unmount } = render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-desktop-version').textContent).toBe('v1.2.0');
    });

    vi.useFakeTimers();
    // 切换至活跃态 downloading，在 fake timers 下注册受控轮询 timer
    pollStage = 'downloading';
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: { schema_version: 1, status: 'downloading', target_version: 'v1.6.0' },
        }),
      );
    });
    expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
      'downloading',
    );
    const getsBeforePoll = updateGets;

    // 第一次轮询仍为 downloading
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1550);
    });
    expect(updateGets).toBeGreaterThan(getsBeforePoll);

    // 下一次轮询收敛为 staged_pending_restart，之后停止轮询
    pollStage = 'staged_pending_restart';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1550);
    });
    expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
      'staged_pending_restart',
    );
    const getsAfterConverge = updateGets;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(4500);
    });
    expect(updateGets).toBe(getsAfterConverge);

    // subscribeResync（如撤销历史后）自动刷新 GET /api/v1/update
    await act(async () => {
      capturedEventHandlers?.onResync?.('history', 9);
      await Promise.resolve();
    });
    expect(updateGets).toBeGreaterThan(getsAfterConverge);

    // 切回活跃态并卸载，确认 timer 被彻底清理
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({ state: { schema_version: 1, status: 'staging' } }),
      );
    });
    const getsBeforeUnmount = updateGets;
    unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(updateGets).toBe(getsBeforeUnmount);
  });

  it('auto-refreshes GET /api/v1/update on 409 without busy_reason and replaces cold offline placeholder on ready resync', async () => {
    let updateGets = 0;
    let currentView = makeUpdateView({
      manager_source: 'desktop_offline',
      state: { schema_version: 1, status: 'idle' },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        updateGets += 1;
        return jsonResponse(currentView);
      }
      if (url === '/api/v1/update/apply-restart' && method === 'POST') {
        currentView = makeUpdateView({
          can_apply_restart: false,
          state: { schema_version: 1, status: 'available', target_version: 'v1.7.0' },
        });
        return jsonResponse(
          { error: 'staged metadata mismatch', code: 'invalid_request', retryable: false },
          409,
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-manager-source').textContent).toBe(
        EN_MESSAGES['settings.update.source.desktop_offline'],
      );
    });

    // 冷占位 (desktop_offline/idle) 收到 ready 事件时自动拉取权威 GET /api/v1/update
    currentView = makeUpdateView({
      manager_source: 'daemon',
      can_apply_restart: true,
      state: { schema_version: 1, status: 'staged_pending_restart', target_version: 'v1.7.0' },
    });
    const getsBeforeReady = updateGets;
    act(() => {
      capturedEventHandlers?.onResync?.('ready');
    });
    await waitFor(() => {
      expect(updateGets).toBeGreaterThan(getsBeforeReady);
      expect(screen.getByTestId('update-manager-source').textContent).toBe(
        EN_MESSAGES['settings.update.source.daemon'],
      );
      expect(screen.getByTestId('update-apply-restart-btn')).toBeTruthy();
    });

    // apply-restart 409 无 busy_reason -> 展示失效暂存告警并自动静默刷新 GET /api/v1/update
    const getsBeforeApply = updateGets;
    fireEvent.click(screen.getByTestId('update-apply-restart-btn'));
    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.getAttribute('data-notice-tone')).toBe('danger');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.error.staged_invalid']);
      expect(updateGets).toBeGreaterThan(getsBeforeApply);
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'available',
      );
    });
    assertZeroPopups();
  });

  it('shows inline role=alert load error on initial GET 500 with zero toasts and recovers on retry', async () => {
    let failInitial = true;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        if (failInitial) {
          return jsonResponse({ error: 'update store unavailable', code: 'internal' }, 500);
        }
        return jsonResponse(makeUpdateView({ desktop_version: 'v1.8.0' }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.getAttribute('role')).toBe('alert');
      expect(notice.textContent).toContain(EN_MESSAGES['settings.update.error.load_failed']);
      expect(notice.textContent).toContain('update store unavailable');
    });
    expect((screen.getByTestId('update-auto-check') as HTMLButtonElement).disabled).toBe(true);
    assertZeroPopups();

    // 恢复接口并点击重试，断言告警清除、版本加载且开关可用
    failInitial = false;
    fireEvent.click(screen.getByTestId('update-notice-refresh'));
    await waitFor(() => {
      expect(screen.queryByTestId('update-inline-notice')).toBeNull();
      expect(screen.getByTestId('update-desktop-version').textContent).toBe('v1.8.0');
      expect((screen.getByTestId('update-auto-check') as HTMLButtonElement).disabled).toBe(false);
    });
    assertZeroPopups();
  });

  it('prevents stale in-flight GET /api/v1/update from overwriting newer PUT /api/v1/update/config across paths', async () => {
    const staleContextGet = createDeferred<Response>();
    const staleRefreshGet = createDeferred<Response>();
    let getCount = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        getCount += 1;
        // #1 为 DaemonProvider 首屏 syncUpdateView，故意挂起不立即返回
        if (getCount === 1) return staleContextGet.promise;
        // #2 为 UpdateSection 首屏加载，立即可用（auto_check: true）
        if (getCount === 2) {
          return jsonResponse(
            makeUpdateView({
              config: {
                auto_check: true,
                auto_install: true,
                include_prerelease: false,
                check_interval_days: 7,
              },
            }),
          );
        }
        // #3 为后续在途刷新 GET，故意挂起
        return staleRefreshGet.promise;
      }
      if (url === '/api/v1/update/config' && method === 'PUT') {
        return jsonResponse(
          makeUpdateView({
            config: {
              auto_check: false,
              auto_install: true,
              include_prerelease: false,
              check_interval_days: 7,
            },
          }),
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('update-auto-check').getAttribute('aria-checked')).toBe('true');
    });

    // 再触发一次在途 GET（useUpdateRefresh 路径）使其挂起
    fireEvent.click(screen.getByTestId('update-refresh-btn'));
    await waitFor(() => {
      expect(getCount).toBeGreaterThanOrEqual(3);
    });

    // 期间完成 PUT auto_check: false
    fireEvent.click(screen.getByTestId('update-auto-check'));
    await waitFor(() => {
      expect(screen.getByTestId('update-auto-check').getAttribute('aria-checked')).toBe('false');
    });

    // 两条在途旧 GET（DaemonContext 与 useUpdateRefresh）随后迟到 resolve，均不得覆写开关状态
    const stalePayload = makeUpdateView({
      config: {
        auto_check: true,
        auto_install: true,
        include_prerelease: false,
        check_interval_days: 7,
      },
    });
    await act(async () => {
      staleContextGet.resolve(jsonResponse(stalePayload));
      staleRefreshGet.resolve(jsonResponse(stalePayload));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.getByTestId('update-auto-check').getAttribute('aria-checked')).toBe('false');
    assertZeroPopups();
  });

  it('suppresses badge relight and disconnect flicker across in-flight apply-restart and stale GET resolution', async () => {
    const staleGetDuringRestart = createDeferred<Response>();
    const pendingApply = createDeferred<Response>();
    let getCount = 0;

    const stagedView = makeUpdateView({
      can_apply_restart: true,
      state: {
        schema_version: 1,
        status: 'staged_pending_restart',
        target_version: 'v1.9.0',
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') {
        getCount += 1;
        if (getCount <= 2) return jsonResponse(stagedView);
        return staleGetDuringRestart.promise;
      }
      if (url === '/api/v1/update/apply-restart' && method === 'POST') {
        return pendingApply.promise;
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <AppShell>
          <UpdateSection />
        </AppShell>
        <ToastSpyHost />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('nav-settings-update-badge')).toBeTruthy();
      expect(screen.getByTestId('update-apply-restart-btn')).toBeTruthy();
    });

    // 触发一次挂起中的旧 GET（将返回 staged_pending_restart）
    fireEvent.click(screen.getByTestId('update-refresh-btn'));
    await waitFor(() => {
      expect(getCount).toBeGreaterThanOrEqual(3);
    });

    // 点击重启应用：发请求前即进入重启抑制态，侧边栏徽标熄灭且停服断连不触发离线闪烁
    fireEvent.click(screen.getByTestId('update-apply-restart-btn'));
    await waitFor(() => {
      expect(screen.queryByTestId('nav-settings-update-badge')).toBeNull();
      expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
        'applied_relaunching',
      );
    });

    // 模拟后端 prepareApplyRestart 中 StopDaemon 瞬间推送断连状态，被重启抑制态拦截
    act(() => {
      capturedEventHandlers?.onState?.({
        ...makeBootstrap().workbench,
        view: {
          ...makeBootstrap().workbench.view,
          revision: 2,
          connected: false,
          connectionMessage: 'Disconnected',
        },
      });
    });

    // apply-restart 返回 202，随后旧 GET 迟到 resolve（返回 staged_pending_restart）
    await act(async () => {
      pendingApply.resolve(
        jsonResponse({ accepted: true, target_version: 'v1.9.0', quit_delay_ms: 120 }, 202),
      );
      await Promise.resolve();
      await Promise.resolve();
    });
    await act(async () => {
      staleGetDuringRestart.resolve(jsonResponse(stagedView));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.queryByTestId('nav-settings-update-badge')).toBeNull();
    expect(screen.getByTestId('update-status-badge').getAttribute('data-update-status')).toBe(
      'applied_relaunching',
    );
    expect(screen.getByTestId('update-restarting-banner')).toBeTruthy();
    assertZeroPopups();
  });

  it('localizes busy_reason active_preview (view and 409) and reason recovered_from_stale_lease without leaking raw snake_case', async () => {
    const initialView = makeUpdateView({
      busy_for_restart: true,
      busy_reason: 'active_preview',
      can_apply_restart: false,
      state: {
        schema_version: 1,
        status: 'staged_pending_restart',
        target_version: 'v2.0.0',
        reason: 'recovered_from_stale_lease',
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update' && method === 'GET') return jsonResponse(initialView);
      if (url === '/api/v1/update/apply-restart' && method === 'POST') {
        return jsonResponse(
          {
            error: 'active_preview',
            code: 'backend_unavailable',
            retryable: true,
            busy_reason: 'active_preview',
          },
          409,
        );
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    // view 态：active_preview 与 recovered_from_stale_lease 均渲染本地化文本且不裸露原始蛇形串
    await waitFor(() => {
      const busyNotice = screen.getByTestId('update-busy-restart-notice');
      expect(busyNotice.textContent).toContain(
        EN_MESSAGES['settings.update.busy_reason.active_preview'],
      );
      expect(busyNotice.textContent).not.toContain('active_preview');

      const reasonText = screen.getByTestId('update-reason-text');
      expect(reasonText.textContent).toContain(
        EN_MESSAGES['settings.update.reason.recovered_from_stale_lease'],
      );
      expect(reasonText.textContent).not.toContain('recovered_from_stale_lease');
    });

    // SSE 解除 view 态 busy 后触发 apply-restart 返回 409 busy_reason: active_preview
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          busy_for_restart: false,
          busy_reason: '',
          can_apply_restart: true,
          state: {
            schema_version: 1,
            status: 'staged_pending_restart',
            target_version: 'v2.0.0',
          },
        }),
      );
    });

    fireEvent.click(screen.getByTestId('update-apply-restart-btn'));
    await waitFor(() => {
      const notice = screen.getByTestId('update-inline-notice');
      expect(notice.textContent).toContain(
        EN_MESSAGES['settings.update.busy_reason.active_preview'],
      );
      expect(notice.textContent).not.toContain('active_preview');
    });
    // 409 失败后抑制态立即复位，重启按钮重新可用不阻塞后续重试
    expect((screen.getByTestId('update-apply-restart-btn') as HTMLButtonElement).disabled).toBe(
      false,
    );
    assertZeroPopups();
  });

  it('localizes new Diag* codes, hides raw unknown snake_case, deduplicates same-code failed alerts, and gates failed canStage', async () => {
    const initialView = makeUpdateView({
      state: {
        schema_version: 1,
        status: 'available_manual_only',
        target_version: 'v2.1.0',
        diagnostic_code: 'windows_unsupported_drive',
      },
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/update') return jsonResponse(initialView);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="settings">
        <UpdateSection />
        <ToastSpyHost />
      </AppProvider>,
    );

    // 1. 新增 Diag*（windows_unsupported_drive / macos_quarantine_clear_failed / macos_codesign_invalid）均本地化不裸露原码
    for (const diag of [
      'windows_unsupported_drive',
      'macos_quarantine_clear_failed',
      'macos_codesign_invalid',
    ] as const) {
      act(() => {
        capturedEventHandlers?.onUpdate?.(
          makeUpdateView({
            state: {
              schema_version: 1,
              status: 'available_manual_only',
              target_version: 'v2.1.0',
              diagnostic_code: diag,
            },
          }),
        );
      });
      await waitFor(() => {
        const el = screen.getByTestId('update-diagnostic-text');
        expect(el.textContent).toBe(EN_MESSAGES[`settings.update.diag.${diag}`]);
        expect(el.textContent).not.toContain(diag);
      });
    }

    // 2. 未知 reason 与未知 diagnostic_code 回退友好翻译文案，严禁裸露 snake_case
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: {
            schema_version: 1,
            status: 'available_manual_only',
            target_version: 'v2.1.0',
            reason: 'future_unknown_reason_code',
          },
        }),
      );
    });
    expect(screen.getByTestId('update-reason-text').textContent).toBe(
      EN_MESSAGES['settings.update.reason.unknown'],
    );
    expect(screen.getByTestId('update-reason-text').textContent).not.toContain(
      'future_unknown_reason_code',
    );

    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: {
            schema_version: 1,
            status: 'available_manual_only',
            target_version: 'v2.1.0',
            diagnostic_code: 'future_unknown_diag_code',
          },
        }),
      );
    });
    expect(screen.getByTestId('update-diagnostic-text').textContent).toBe(
      EN_MESSAGES['settings.update.diag.unknown'],
    );
    expect(screen.getByTestId('update-diagnostic-text').textContent).not.toContain(
      'future_unknown_diag_code',
    );

    // 3. failed 态 last_error_code 与 reason 或 diagnostic_code 同码时只渲染红框，不渲染重复黄框
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v2.1.0',
            reason: 'signature_invalid',
            last_error_code: 'signature_invalid',
            last_error_message: 'Ed25519 signature invalid',
          },
        }),
      );
    });
    expect(screen.queryByTestId('update-reason-box')).toBeNull();
    expect(screen.getByTestId('update-state-error').textContent).toContain(
      'Ed25519 signature invalid',
    );

    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v2.1.0',
            diagnostic_code: 'macos_codesign_invalid',
            last_error_code: 'macos_codesign_invalid',
            last_error_message: 'codesign verification failed',
          },
        }),
      );
    });
    expect(screen.queryByTestId('update-reason-box')).toBeNull();
    expect(screen.getByTestId('update-state-error').textContent).toContain(
      'codesign verification failed',
    );

    // 4. failed 态缺少信任公钥或命中手动诊断码时隐藏暂存按钮；可重试临时失败仍保留暂存按钮
    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          trusted_key_ids: [],
          effective_auto_install: false,
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v2.1.0',
            last_error_code: 'stage_failed',
            last_error_message: 'temporary error',
          },
        }),
      );
    });
    expect(screen.queryByTestId('update-stage-btn')).toBeNull();

    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          trusted_key_ids: ['release-2026'],
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v2.1.0',
            diagnostic_code: 'macos_readonly_dmg',
            last_error_code: 'macos_readonly_dmg',
            last_error_message: 'read-only DMG',
          },
        }),
      );
    });
    expect(screen.queryByTestId('update-stage-btn')).toBeNull();

    act(() => {
      capturedEventHandlers?.onUpdate?.(
        makeUpdateView({
          trusted_key_ids: ['release-2026'],
          state: {
            schema_version: 1,
            status: 'failed',
            target_version: 'v2.1.0',
            reason: 'stage_failed',
            last_error_code: 'stage_failed',
            last_error_message: 'temporary download timeout',
          },
        }),
      );
    });
    expect(screen.getByTestId('update-stage-btn')).toBeTruthy();
    assertZeroPopups();
  });
});
