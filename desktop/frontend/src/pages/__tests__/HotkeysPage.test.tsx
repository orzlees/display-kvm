import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type { BootstrapResponse, HotkeysResponse } from '../../types/api';
import { HotkeysPage } from '../HotkeysPage';

function makeBootstrap(): BootstrapResponse {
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
  };
}

function makeHotkeysResponse(): HotkeysResponse {
  return {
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
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('HotkeysPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('tok-hk');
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

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/hotkeys' && (!init?.method || init.method === 'GET')) {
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

    // 进入录制模式 -> 自动调用 pauseHotkeys
    const recorder = screen.getByRole('button', { name: 'Record shortcut hk-conflict' });
    fireEvent.click(recorder);
    await waitFor(() => {
      expect(pauseCalls).toBe(1);
    });
    expect(screen.getByRole('status')).toBeTruthy();

    // 按下无修饰键裸键应拒绝录制并保留录制态
    fireEvent.keyDown(recorder, { key: 'a', code: 'KeyA' });
    expect(resumeCalls).toBe(0);

    // 按下 Cmd+Shift+2 -> 归一化捕获并自动调用 resumeHotkeys
    fireEvent.keyDown(recorder, { key: '2', code: 'Digit2', metaKey: true, shiftKey: true });
    await waitFor(() => {
      expect(resumeCalls).toBe(1);
    });

    // 保存更新
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));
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
});
