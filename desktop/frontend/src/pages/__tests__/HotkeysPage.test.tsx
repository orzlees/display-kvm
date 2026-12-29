import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ToastViewport } from '../../components/ui';
import { AppProvider, useNavigation, useToast } from '../../context/AppContext';
import { ApiError, api, setToken } from '../../lib/api';
import type { DesktopEventHandlers } from '../../lib/events';
import type { BootstrapResponse, HotkeysResponse } from '../../types/api';
import { HotkeysPage } from '../HotkeysPage';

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

function ToastSink() {
  const { toasts, dismissToast } = useToast();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} exitDurationMs={0} />;
}

function NavProbe() {
  const { activePage, navigate } = useNavigation();
  return (
    <div>
      <span data-testid="current-page">{activePage}</span>
      <button type="button" onClick={() => navigate('workbench')}>
        Go Workbench
      </button>
    </div>
  );
}

function makeBootstrap(overrides?: Partial<BootstrapResponse>): BootstrapResponse {
  return {
    token: 'tok-hk',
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
    ...overrides,
  };
}

function makeHotkeysResponse(overrides?: Partial<HotkeysResponse>): HotkeysResponse {
  return {
    revision: 1,
    bindings: [
      {
        id: 'hk-work',
        enabled: true,
        accelerator: 'Cmd+Shift+1',
        action: { target_id: 'target-mac', group_id: 'grp-desk' },
      },
      {
        id: 'hk-conflict',
        enabled: true,
        accelerator: 'Cmd+Q',
        action: { target_id: 'target-pc', display_ids: ['disp-1'] },
      },
    ],
    statuses: [
      {
        id: 'hk-work',
        accelerator: 'Cmd+Shift+1',
        enabled: true,
        state: 'active',
      },
      {
        id: 'hk-conflict',
        accelerator: 'Cmd+Q',
        enabled: true,
        state: 'conflict',
        reason: 'System quit shortcut conflict (Cmd+Q)',
      },
    ],
    paused: false,
    supported: true,
    persisted: true,
    targets: [
      { id: 'target-mac', name: 'MacBook Pro' },
      { id: 'target-pc', name: 'Gaming PC' },
    ],
    groups: [{ id: 'grp-desk', name: 'Main Desk' }],
    displays: [{ id: 'disp-1', name: 'Left Monitor' }],
    ...overrides,
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe('HotkeysPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-hk');
    capturedEventHandlers = null;
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('displays conflict badge with reason, pauses on record, captures shortcut, resumes, and saves', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;
    let savedPayload: unknown = null;
    let getCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
        getCalls += 1;
        return jsonResponse(makeHotkeysResponse());
      }
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({
          paused: false,
          supported: true,
          statuses: makeHotkeysResponse().statuses,
        });
      }
      if (url === '/api/v1/hotkeys' && init?.method === 'PUT') {
        savedPayload = JSON.parse(String(init.body));
        const next = makeHotkeysResponse();
        return jsonResponse({
          ...next,
          bindings: (savedPayload as { hotkeys: HotkeysResponse['bindings'] }).hotkeys,
        });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(screen.getByText('hk-conflict')).toBeTruthy();
    });

    // 校验冲突徽标与明确冲突原因
    expect(screen.getByText('conflict')).toBeTruthy();
    expect(screen.getByText('System quit shortcut conflict (Cmd+Q)')).toBeTruthy();

    // 进入录制模式 -> 自动调用 pauseHotkeys 并程序化聚焦
    const recorder = screen.getByRole('button', { name: 'Record shortcut hk-conflict' });
    fireEvent.click(recorder);
    await waitFor(() => {
      expect(pauseCalls).toBe(1);
    });
    expect(document.activeElement).toBe(recorder);
    expect(screen.getByRole('status')).toBeTruthy();

    // 按下无修饰键裸键应拒绝录制并保留录制态
    fireEvent.keyDown(recorder, { key: 'a', code: 'KeyA' });
    expect(resumeCalls).toBe(0);

    // 按下 Cmd+Shift+2 -> 归一化捕获并自动调用 resumeHotkeys
    fireEvent.keyDown(recorder, { key: '2', code: 'Digit2', metaKey: true, shiftKey: true });
    await waitFor(() => {
      expect(resumeCalls).toBe(1);
    });

    // 保存更新，且保存成功写入 setHotkeys 不引发冗余 GET
    const getCallsBeforeSave = getCalls;
    fireEvent.click(screen.getAllByRole('button', { name: 'Save Changes' })[0]);
    await waitFor(() => {
      expect(savedPayload).toMatchObject({
        hotkeys: expect.arrayContaining([
          expect.objectContaining({
            id: 'hk-conflict',
            accelerator: 'Cmd+Shift+2',
          }),
        ]),
      });
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(getCalls).toBe(getCallsBeforeSave);
  });

  it('always calls resumeHotkeys on Escape cancel and on unmount while recording', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const view = render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
    });

    // 1. Esc 取消录制立即触发 resume
    const recorder = screen.getByRole('button', { name: 'Record shortcut hk-work' });
    fireEvent.click(recorder);
    await waitFor(() => expect(pauseCalls).toBe(1));

    fireEvent.keyDown(recorder, { key: 'Escape' });
    await waitFor(() => expect(resumeCalls).toBe(1));

    // 2. 录制中直接卸载页面也必须触发 resume
    fireEvent.click(screen.getByRole('button', { name: 'Record shortcut hk-work' }));
    await waitFor(() => expect(pauseCalls).toBe(2));

    view.unmount();
    await waitFor(() => expect(resumeCalls).toBe(2));
  });

  it('keeps displays scope when unchecking last display, blocks save and Save & Leave, and checks duplicate enabled shortcuts', async () => {
    let putCalls = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
        return jsonResponse(makeHotkeysResponse());
      }
      if (url === '/api/v1/hotkeys' && init?.method === 'PUT') {
        putCalls += 1;
        return jsonResponse(makeHotkeysResponse());
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <NavProbe />
        <HotkeysPage />
        <ToastSink />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-conflict')).toBeTruthy();
    });

    // 取消指定显示器模式下最后 1 屏 -> 不得坍缩回 'all'
    const displayChip = screen.getByRole('button', { name: 'Left Monitor' });
    expect(displayChip.getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(displayChip);

    await waitFor(() => {
      expect(displayChip.getAttribute('aria-pressed')).toBe('false');
      expect(screen.getByText('Select at least one display before saving.')).toBeTruthy();
    });

    // 点击保存被前置校验拦截
    fireEvent.click(screen.getAllByRole('button', { name: 'Save Changes' })[0]);
    await waitFor(() => {
      expect(screen.getByText('Select at least one display for hk-conflict.')).toBeTruthy();
    });
    expect(putCalls).toBe(0);

    // 触发未保存草稿守卫 Save & Leave -> 校验失败返回 false，阻断跳转留在 hotkeys
    fireEvent.click(screen.getByRole('button', { name: 'Go Workbench' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Save & Leave' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save & Leave' }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(putCalls).toBe(0);
    expect(screen.getByTestId('current-page').textContent).toBe('hotkeys');

    // 重新勾选显示器，再把 hk-conflict 录制成与 hk-work 相同的 Cmd+Shift+1 -> 拦截重复启用快捷键
    fireEvent.click(screen.getAllByRole('button', { name: 'Discard' })[0]);
    await waitFor(() => {
      expect(
        screen.getByRole('button', { name: 'Left Monitor' }).getAttribute('aria-pressed'),
      ).toBe('true');
    });
    const conflictRecorder = screen.getByRole('button', { name: 'Record shortcut hk-conflict' });
    fireEvent.click(conflictRecorder);
    fireEvent.keyDown(conflictRecorder, {
      key: '1',
      code: 'Digit1',
      metaKey: true,
      shiftKey: true,
    });

    await waitFor(() => {
      expect(
        screen.getAllByRole('button', { name: 'Save Changes' })[0].hasAttribute('disabled'),
      ).toBe(false);
    });
    fireEvent.click(screen.getAllByRole('button', { name: 'Save Changes' })[0]);
    await waitFor(() => {
      expect(
        screen.getByText('Duplicate shortcut Cmd+Shift+1 used by hk-work and hk-conflict.'),
      ).toBeTruthy();
    });
    expect(putCalls).toBe(0);
  });

  it('exposes explicit aria-labels on Switch and group Select, focuses recorder, and uses hotkeys.delete_title', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause') return jsonResponse({ paused: true, supported: true });
      if (url === '/api/v1/hotkeys/resume') return jsonResponse({ paused: false, supported: true });
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
    });

    // Switch 与屏组 Select 具备可访问名称
    expect(screen.getByRole('switch', { name: 'Enabled hk-work' })).toBeTruthy();
    expect(screen.getByRole('combobox', { name: 'Display group hk-work' })).toBeTruthy();

    // 录制态程序化 focus
    const recorder = screen.getByRole('button', { name: 'Record shortcut hk-work' });
    fireEvent.click(recorder);
    await waitFor(() => {
      expect(document.activeElement).toBe(recorder);
    });
    fireEvent.keyDown(recorder, { key: 'Escape' });

    // 删除确认弹窗使用独立键 hotkeys.delete_title（英文 fallback 'Delete hotkey'）
    fireEvent.click(screen.getByRole('button', { name: 'Delete hk-work' }));
    await waitFor(() => {
      expect(screen.getByText('Delete hotkey')).toBeTruthy();
    });
  });

  it('drains in-flight pauseHotkeys on unmount and follows with exactly 1 resumeHotkeys', async () => {
    const pauseDef = deferred<{ paused: boolean; supported: boolean }>();
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        await pauseDef.promise;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    const view = render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Record shortcut hk-work' }));
    await waitFor(() => expect(pauseCalls).toBe(1));
    expect(resumeCalls).toBe(0);

    // 在途 pause 尚未返回时卸载组件，再 resolve pause
    view.unmount();
    expect(resumeCalls).toBe(0);

    await act(async () => {
      pauseDef.resolve({ paused: true, supported: true });
      await Promise.resolve();
    });

    await waitFor(() => expect(resumeCalls).toBe(1));
    expect(pauseCalls).toBe(1);
  });

  it('coalesces same-turn A onBlur + B onClick with zero resume and renews 120s pause TTL', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
    });

    const recA = screen.getByRole('button', { name: 'Record shortcut hk-work' });
    const recB = screen.getByRole('button', { name: 'Record shortcut hk-conflict' });

    fireEvent.click(recA);
    await waitFor(() => expect(pauseCalls).toBe(1));

    // 同事件轮次 A onBlur + B onClick -> 微任务合并跳过 resume，同时向后端重入 pause 续期 120s TTL
    act(() => {
      fireEvent.blur(recA);
      fireEvent.click(recB);
    });
    await waitFor(() => expect(pauseCalls).toBe(2));

    expect(resumeCalls).toBe(0);
    expect(recB.getAttribute('data-hotkey-recording')).toBe('true');
  });

  it('exits recording and warns when pauseHotkeys rejects', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        return jsonResponse({ error: 'pause boom', code: 'internal' }, 500);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
        <ToastSink />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Record shortcut hk-work' }));

    await waitFor(() => {
      expect(screen.getByText('pause boom')).toBeTruthy();
    });
    const section = document.querySelector('section[data-page="hotkeys"]');
    expect(section?.getAttribute('data-hotkey-recording')).toBeNull();
  });

  it('exits recording without calling resumeHotkeys when daemon disconnects while paused', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
      expect(capturedEventHandlers?.onState).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Record shortcut hk-work' }));
    await waitFor(() => expect(pauseCalls).toBe(1));

    // 守护进程断连 -> 自动退出录制态，不发必败的离线 resumeHotkeys
    act(() => {
      capturedEventHandlers?.onState?.({
        ...makeBootstrap().workbench.view,
        generation: 1,
        revision: 2,
        connected: false,
      });
    });

    await waitFor(() => {
      const section = document.querySelector('section[data-page="hotkeys"]');
      expect(section?.getAttribute('data-hotkey-recording')).toBeNull();
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(resumeCalls).toBe(0);
  });

  it('calls resumeHotkeys only once when resumeHotkeys rejects (no retry storm)', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ error: 'resume failed once', code: 'internal' }, 500);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
        <ToastSink />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Record shortcut hk-work' })).toBeTruthy();
    });

    const rec = screen.getByRole('button', { name: 'Record shortcut hk-work' });
    fireEvent.click(rec);
    await waitFor(() => expect(pauseCalls).toBe(1));

    fireEvent.keyDown(rec, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.getByText('resume failed once')).toBeTruthy();
    });
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(resumeCalls).toBe(1);
  });

  it('skips redundant GET hotkeys caused by DaemonContext.hotkeys changes during recording', async () => {
    let getCalls = 0;
    let pauseCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') {
        getCalls += 1;
        return jsonResponse(makeHotkeysResponse());
      }
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(capturedEventHandlers?.onHotkeys).toBeTruthy();
    });
    const baselineCalls = getCalls;

    fireEvent.click(screen.getByRole('button', { name: 'Record shortcut hk-work' }));
    await waitFor(() => expect(pauseCalls).toBe(1));

    // 录制期间广播新的 hotkeys 引用 -> 必须跳过回拉
    act(() => {
      capturedEventHandlers?.onHotkeys?.([
        { id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' },
      ]);
    });
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(getCalls).toBe(baselineCalls);
  });

  it('renders ErrorState with copyText on empty-message ApiError and shows stale banner on refresh failure', async () => {
    const getSpy = vi.spyOn(api, 'getHotkeys');
    const emptyMsgErr = new ApiError(500, { code: 'internal' }, '');
    Object.defineProperty(emptyMsgErr, 'message', { value: '' });
    getSpy.mockRejectedValueOnce(emptyMsgErr);

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('error-state')).toBeTruthy();
    });
    expect(screen.queryByText('No global hotkeys configured')).toBeNull();
    expect(screen.getByRole('button', { name: 'Copy details' })).toBeTruthy();

    // 重试加载成功后再刷新失败 -> 保留既有卡片并展示非阻塞 Stale 警示条
    getSpy.mockResolvedValueOnce(makeHotkeysResponse());
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
    });

    getSpy.mockRejectedValueOnce(new ApiError(503, { error: 'daemon busy', code: 'transport' }));
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    await waitFor(() => {
      expect(screen.getByTestId('hotkeys-stale-banner')).toBeTruthy();
      expect(screen.getByText('daemon busy')).toBeTruthy();
    });
    // 既有卡片未被销毁
    expect(screen.getByText('hk-work')).toBeTruthy();
  });

  it('syncs scopeById on clean silent reload and auto-converges when dirty draft is reverted to editBase', async () => {
    let version = 1;
    const v1 = makeHotkeysResponse({
      bindings: [
        {
          id: 'hk-work',
          enabled: true,
          accelerator: 'Cmd+Shift+1',
          action: { target_id: 'target-mac' },
        },
      ],
      statuses: [{ id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' }],
    });
    const v2 = makeHotkeysResponse({
      bindings: [
        {
          id: 'hk-work',
          enabled: true,
          accelerator: 'Cmd+Shift+1',
          action: { target_id: 'target-mac', group_id: 'grp-desk' },
        },
      ],
      statuses: [{ id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' }],
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') {
        return jsonResponse(version === 1 ? v1 : version === 2 ? v2 : v2);
      }
      if (url === '/api/v1/hotkeys/pause') return jsonResponse({ paused: true, supported: true });
      if (url === '/api/v1/hotkeys/resume') return jsonResponse({ paused: false, supported: true });
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <NavProbe />
        <HotkeysPage />
        <ToastSink />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(capturedEventHandlers?.onResync).toBeTruthy();
    });
    expect(screen.queryByRole('combobox', { name: 'Display group hk-work' })).toBeNull();

    // 1. 干净态静默回拉：'all' -> 'group'，scopeById 同步更新
    version = 2;
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(screen.getByRole('combobox', { name: 'Display group hk-work' })).toBeTruthy();
    });

    // 2. 脏态遇远端更新：出现 RemoteUpdateBanner；撤销回原值后自动追平并解除守卫
    const v3 = makeHotkeysResponse({
      bindings: [
        {
          id: 'hk-work',
          enabled: true,
          accelerator: 'Cmd+Shift+1',
          action: { target_id: 'target-mac' },
        },
      ],
      statuses: [{ id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' }],
    });
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(v3);
      if (url === '/api/v1/hotkeys/pause') return jsonResponse({ paused: true, supported: true });
      if (url === '/api/v1/hotkeys/resume') return jsonResponse({ paused: false, supported: true });
      return jsonResponse({});
    }) as typeof fetch;

    // 切换启用状态使表单变脏
    const enabledSwitch = screen.getByRole('switch', { name: 'Enabled hk-work' });
    fireEvent.click(enabledSwitch);
    await waitFor(() => {
      expect(enabledSwitch.getAttribute('aria-checked')).toBe('false');
    });

    // 触发远端更新 v3（group -> all）
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    // 脏态下仍保留原 'group' 草稿视图
    expect(screen.getByRole('combobox', { name: 'Display group hk-work' })).toBeTruthy();

    // 手动撤销开关回原值（不点击 Reload）-> 横幅消失、scopeById 自动追平到 v3('all')、导航不被守卫拦截
    fireEvent.click(enabledSwitch);
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
      expect(screen.queryByRole('combobox', { name: 'Display group hk-work' })).toBeNull();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Go Workbench' }));
    await waitFor(() => {
      expect(screen.getByTestId('current-page').textContent).toBe('workbench');
    });
  });

  it('advances baseline on Keep draft so a subsequent remote revert v2 -> v1 re-opens RemoteUpdateBanner', async () => {
    const v1 = makeHotkeysResponse({
      bindings: [
        {
          id: 'hk-work',
          enabled: true,
          accelerator: 'Cmd+Shift+1',
          action: { target_id: 'target-mac' },
        },
      ],
      statuses: [{ id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' }],
    });
    const v2 = makeHotkeysResponse({
      bindings: [
        {
          id: 'hk-work',
          enabled: true,
          accelerator: 'Cmd+Shift+1',
          action: { target_id: 'target-mac', group_id: 'grp-desk' },
        },
      ],
      statuses: [{ id: 'hk-work', accelerator: 'Cmd+Shift+1', enabled: true, state: 'active' }],
    });
    let currentRemote = v1;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(currentRemote);
      if (url === '/api/v1/hotkeys/pause') return jsonResponse({ paused: true, supported: true });
      if (url === '/api/v1/hotkeys/resume') return jsonResponse({ paused: false, supported: true });
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(capturedEventHandlers?.onResync).toBeTruthy();
    });

    // 用户切换开关进入脏草稿态
    const enabledSwitch = screen.getByRole('switch', { name: 'Enabled hk-work' });
    fireEvent.click(enabledSwitch);
    await waitFor(() => {
      expect(enabledSwitch.getAttribute('aria-checked')).toBe('false');
    });

    // 远端 v1 -> v2，弹出 RemoteUpdateBanner
    currentRemote = v2;
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    const banner = await screen.findByTestId('remote-update-banner');

    // 点击 Keep draft：保留本地草稿且收起横幅
    fireEvent.click(screen.getByRole('button', { name: 'Keep draft' }));
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    });
    expect(banner.isConnected).toBe(false);
    expect(enabledSwitch.getAttribute('aria-checked')).toBe('false');
    expect(screen.queryByRole('combobox', { name: 'Display group hk-work' })).toBeNull();

    // 远端再回退 v2 -> v1：若旧逻辑仅 dismissRemoteUpdate 未推进 synced 基线，此处不会重新弹出
    currentRemote = v1;
    act(() => {
      capturedEventHandlers?.onResync?.('reconnect');
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(enabledSwitch.getAttribute('aria-checked')).toBe('false');
  });

  it('suppresses self-triggered settings:history SSE during and after saveHotkeys, and renders sticky unsaved bar', async () => {
    let getCount = 0;
    let resolveSave!: (resp: Response) => void;
    const base = makeHotkeysResponse({ revision: 4 });

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
        getCount += 1;
        return Promise.resolve(jsonResponse(base));
      }
      if (url === '/api/v1/hotkeys' && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as { hotkeys: HotkeysResponse['bindings'] };
        return new Promise<Response>((resolve) => {
          resolveSave = () =>
            resolve(
              jsonResponse(
                makeHotkeysResponse({
                  revision: 5,
                  bindings: body.hotkeys,
                }),
              ),
            );
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(getCount).toBe(1);
    });

    // 修改草稿触发吸底未保存操作条
    fireEvent.click(screen.getByRole('switch', { name: 'Enabled hk-work' }));
    const unsavedBar = await screen.findByTestId('hotkeys-unsaved-bar');
    fireEvent.click(within(unsavedBar).getByRole('button', { name: 'Save Changes' }));

    // 模拟微秒级 SSE 抢跑：HTTP PUT 尚未 resolve 时 settings:history(rev=5) 先到达 -> 被 isSavingRef 拦截
    await waitFor(() => {
      expect(typeof resolveSave).toBe('function');
    });
    act(() => {
      capturedEventHandlers?.onResync?.('history', 5);
    });
    expect(getCount).toBe(1);

    // PUT 返回 rev=5 -> 记录自保存 revision，随后迟到的同 revision SSE 也被去重
    await act(async () => {
      resolveSave(jsonResponse({}));
    });
    await waitFor(() => {
      expect(screen.queryByTestId('hotkeys-unsaved-bar')).toBeNull();
    });
    act(() => {
      capturedEventHandlers?.onResync?.('history', 5);
    });
    expect(getCount).toBe(1);
    expect(screen.queryByTestId('remote-update-banner')).toBeNull();

    // 外部真正变更（rev=6）正常触发静默回拉
    act(() => {
      capturedEventHandlers?.onResync?.('history', 6);
    });
    await waitFor(() => {
      expect(getCount).toBe(2);
    });
  });

  it('converges recording state on desktop:hotkeys:paused event and 115s local fallback timer', async () => {
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    const recBtn = await screen.findByRole('button', { name: 'Record shortcut hk-work' });

    // 1. 收到后端 desktop:hotkeys:paused {paused:false} 广播立即退出录制，不再冗余发 resumeHotkeys
    fireEvent.click(recBtn);
    await waitFor(() => expect(pauseCalls).toBe(1));
    expect(recBtn.getAttribute('data-hotkey-recording')).toBe('true');

    act(() => {
      capturedEventHandlers?.onHotkeysPaused?.({ paused: false, reason: 'ttl_expired' });
    });
    await waitFor(() => {
      expect(recBtn.getAttribute('data-hotkey-recording')).toBeNull();
    });
    expect(resumeCalls).toBe(0);

    // 2. 再次进入录制后触发本地 115s 兜底定时器 -> 自动退出录制并发出 resumeHotkeys
    vi.useFakeTimers();
    try {
      fireEvent.click(recBtn);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(pauseCalls).toBe(2);
      expect(recBtn.getAttribute('data-hotkey-recording')).toBe('true');

      await act(async () => {
        vi.advanceTimersByTime(115_000);
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(recBtn.getAttribute('data-hotkey-recording')).toBeNull();
      expect(resumeCalls).toBe(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('skips redundant GET hotkeys when onHotkeys pushes cloned status arrays during and after save', async () => {
    let getCount = 0;
    let resolveSave!: () => void;
    const base = makeHotkeysResponse({ revision: 10 });
    const nextStatuses = base.statuses.map((st) =>
      st.id === 'hk-work' ? { ...st, enabled: false, state: 'disabled' as const } : { ...st },
    );

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
        getCount += 1;
        return Promise.resolve(jsonResponse(base));
      }
      if (url === '/api/v1/hotkeys' && init?.method === 'PUT') {
        const body = JSON.parse(String(init.body)) as { hotkeys: HotkeysResponse['bindings'] };
        return new Promise<Response>((resolve) => {
          resolveSave = () =>
            resolve(
              jsonResponse(
                makeHotkeysResponse({
                  revision: 11,
                  bindings: body.hotkeys,
                  statuses: nextStatuses,
                }),
              ),
            );
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(getCount).toBe(1);
    });

    fireEvent.click(screen.getByRole('switch', { name: 'Enabled hk-work' }));
    const unsavedBar = await screen.findByTestId('hotkeys-unsaved-bar');
    fireEvent.click(within(unsavedBar).getByRole('button', { name: 'Save Changes' }));

    await waitFor(() => {
      expect(typeof resolveSave).toBe('function');
    });

    // 保存尚未 resolve 时收到 desktop:hotkeys 新数组引用推送 -> 被 isSavingRef 拦截，零冗余 GET
    act(() => {
      capturedEventHandlers?.onHotkeys?.(nextStatuses.map((st) => ({ ...st })));
    });
    expect(getCount).toBe(1);

    // PUT resolve 后再次收到与响应等价的全新数组引用推送 -> 被 sameHotkeyStatuses 拦截，零冗余 GET
    await act(async () => {
      resolveSave();
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.queryByTestId('hotkeys-unsaved-bar')).toBeNull();
    });

    act(() => {
      capturedEventHandlers?.onHotkeys?.(nextStatuses.map((st) => ({ ...st })));
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(getCount).toBe(1);

    // 外部真正状态变化（字段不等）仍正常触发静默回拉
    act(() => {
      capturedEventHandlers?.onHotkeys?.([
        ...nextStatuses.map((st) =>
          st.id === 'hk-work'
            ? { ...st, state: 'conflict' as const, reason: 'External conflict' }
            : { ...st },
        ),
      ]);
    });
    await waitFor(() => {
      expect(getCount).toBe(2);
    });
  });

  it('sends only one follow-up pause when switching recording cards while resumeHotkeys is in flight', async () => {
    const resumeDef = deferred<{ paused: boolean; supported: boolean }>();
    let pauseCalls = 0;
    let resumeCalls = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys') return jsonResponse(makeHotkeysResponse());
      if (url === '/api/v1/hotkeys/pause' && init?.method === 'POST') {
        pauseCalls += 1;
        return jsonResponse({ paused: true, supported: true });
      }
      if (url === '/api/v1/hotkeys/resume' && init?.method === 'POST') {
        resumeCalls += 1;
        await resumeDef.promise;
        return jsonResponse({ paused: false, supported: true });
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    const recA = await screen.findByRole('button', { name: 'Record shortcut hk-work' });
    const recB = screen.getByRole('button', { name: 'Record shortcut hk-conflict' });

    // 进入 A 卡录制 -> 第 1 次 pause
    fireEvent.click(recA);
    await waitFor(() => expect(pauseCalls).toBe(1));

    // Esc 退出 A 卡录制 -> resume 进入在途态
    fireEvent.keyDown(recA, { key: 'Escape' });
    await waitFor(() => expect(resumeCalls).toBe(1));

    // 在 resume 尚未返回期间点击 B 卡进入录制（此时 pausedRef 仍为 true 会置 needsPauseRenewRef）
    fireEvent.click(recB);
    expect(recB.getAttribute('data-hotkey-recording')).toBe('true');

    // 放行在途 resume -> 随后仅应补发 1 次 pause（累计 2 次，严禁因残留续期标记连发 2 次变为 3 次）
    await act(async () => {
      resumeDef.resolve({ paused: false, supported: true });
      await Promise.resolve();
    });

    await waitFor(() => expect(pauseCalls).toBe(2));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(pauseCalls).toBe(2);
    expect(resumeCalls).toBe(1);
    expect(recB.getAttribute('data-hotkey-recording')).toBe('true');
  });

  it('replays external history/hotkeys updates received during save once save settles', async () => {
    let getCount = 0;
    let rejectSave!: () => void;
    let resolveSecondSave!: () => void;
    let putCount = 0;
    const base = makeHotkeysResponse({ revision: 20 });

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
        getCount += 1;
        return Promise.resolve(jsonResponse(base));
      }
      if (url === '/api/v1/hotkeys' && init?.method === 'PUT') {
        putCount += 1;
        if (putCount === 1) {
          return new Promise<Response>((resolve) => {
            rejectSave = () =>
              resolve(jsonResponse({ error: 'save conflict', code: 'conflict' }, 409));
          });
        }
        const body = JSON.parse(String(init.body)) as { hotkeys: HotkeysResponse['bindings'] };
        return new Promise<Response>((resolve) => {
          resolveSecondSave = () =>
            resolve(
              jsonResponse(
                makeHotkeysResponse({
                  revision: 22,
                  bindings: body.hotkeys,
                }),
              ),
            );
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="hotkeys">
        <HotkeysPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText('hk-work')).toBeTruthy();
      expect(getCount).toBe(1);
    });

    // 1. 首次保存失败期间收到外部 desktop:hotkeys 变化 -> 保存期间跳过，失败释放后自动补拉
    fireEvent.click(screen.getByRole('switch', { name: 'Enabled hk-work' }));
    const unsavedBar = await screen.findByTestId('hotkeys-unsaved-bar');
    fireEvent.click(within(unsavedBar).getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => expect(typeof rejectSave).toBe('function'));

    act(() => {
      capturedEventHandlers?.onHotkeys?.([
        ...base.statuses.map((st) =>
          st.id === 'hk-work'
            ? { ...st, state: 'conflict' as const, reason: 'Other app' }
            : { ...st },
        ),
      ]);
    });
    expect(getCount).toBe(1);

    await act(async () => {
      rejectSave();
      await Promise.resolve();
    });
    await waitFor(() => expect(getCount).toBe(2));

    // 2. 第二次保存成功期间收到外部 history(rev=21 != resp.revision 22) -> 保存完成后自动补拉一次
    fireEvent.click(
      within(screen.getByTestId('hotkeys-unsaved-bar')).getByRole('button', {
        name: 'Save Changes',
      }),
    );
    await waitFor(() => expect(typeof resolveSecondSave).toBe('function'));

    act(() => {
      capturedEventHandlers?.onResync?.('history', 21);
    });
    expect(getCount).toBe(2);

    await act(async () => {
      resolveSecondSave();
      await Promise.resolve();
    });
    await waitFor(() => expect(getCount).toBe(3));
  });
});
