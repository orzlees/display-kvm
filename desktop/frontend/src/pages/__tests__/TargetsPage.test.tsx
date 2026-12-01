// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type { BootstrapResponse, TargetPreviewView, TargetsStateResponse } from '../../types/api';
import { TargetsPage } from '../TargetsPage';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeBootstrap(): BootstrapResponse {
  return {
    token: 'tgt-token-001',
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
        canSwitch: true,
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

function makeTargetsState(overrides?: Partial<TargetsStateResponse>): TargetsStateResponse {
  return {
    connected: true,
    ready: true,
    generation: 'gen-20',
    revision: 1,
    dirty: false,
    can_reload: true,
    displays: [
      { id: 'disp-1', name: 'Left Monitor', identity: { serial: 'S1' } },
      { id: 'disp-2', name: 'Right Monitor', identity: { serial: 'S2' } },
    ],
    input_schemes: [
      { id: 'dp-15', protocol: 'vcp', vcp_code: 0x60, value: 15 },
      { id: 'hdmi-17', protocol: 'vcp', vcp_code: 0x60, value: 17 },
    ],
    groups: [{ id: 'grp-1', name: 'Desk Pair', display_ids: ['disp-1'] }],
    targets: [
      {
        id: 'tgt-1',
        name: 'MacBook Pro',
        inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
      },
    ],
    presence: {
      'disp-1': { available: true, stale: false, reason: '' },
      'disp-2': { available: true, stale: false, reason: '' },
    },
    preview: {
      active: false,
      unknown: false,
      pending: false,
    },
    ...overrides,
  };
}

describe('TargetsPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('');
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('toggles group member pills, edits target matrix Select, and preserves draft when cancelling commit modal', async () => {
    let currentState = makeTargetsState();
    const confirmSpy = vi.spyOn(window, 'confirm');
    const calls: string[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      calls.push(`${method} ${url}`);

      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets' && method === 'GET') return jsonResponse(currentState);

      if (url === '/api/v1/targets/groups/grp-1' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as { name: string; display_ids: string[] };
        currentState = {
          ...currentState,
          revision: currentState.revision + 1,
          dirty: true,
          groups: [{ id: 'grp-1', name: body.name, display_ids: body.display_ids }],
        };
        return jsonResponse(currentState);
      }

      if (url === '/api/v1/targets/items/tgt-1' && method === 'PUT') {
        const body = JSON.parse(String(init?.body)) as {
          name: string;
          inputs: Array<{ display_id: string; scheme_id: string }>;
        };
        currentState = {
          ...currentState,
          revision: currentState.revision + 1,
          dirty: true,
          targets: [{ id: 'tgt-1', name: body.name, inputs: body.inputs }],
        };
        return jsonResponse(currentState);
      }

      if (url === '/api/v1/targets/validate' && method === 'POST') {
        return jsonResponse({ valid: true, state: currentState });
      }

      if (url === '/api/v1/targets/prepare' && method === 'POST') {
        currentState = {
          ...currentState,
          revision: currentState.revision + 1,
          commit: {
            id: 'commit-tgt-5',
            kind: 'prepare_config',
            phase: 'accepted',
            prepared_generation: 'gen-20',
            saved: null,
            effective: null,
            can_apply: true,
            can_cancel: true,
            can_query: true,
          },
        };
        return jsonResponse(currentState);
      }

      if (url === '/api/v1/targets/commit/cancel' && method === 'POST') {
        // 取消两阶段提交弹窗后，draft 保持 dirty: true 不丢失
        currentState = {
          ...currentState,
          revision: currentState.revision + 1,
          dirty: true,
          commit: undefined,
        };
        return jsonResponse(currentState);
      }

      if (url === '/api/v1/targets/discard' && method === 'POST') {
        currentState = makeTargetsState();
        return jsonResponse(currentState);
      }

      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 初始无未保存草稿条
    expect(screen.queryByTestId('draft-save-bar')).toBeNull();

    // 1. 切换屏组成员胶囊（加入 Right Monitor）
    const groupCard = document.querySelector('[data-group-card="grp-1"]') as HTMLElement;
    const rightPill = within(groupCard).getByRole('button', { name: 'Right Monitor' });
    expect(rightPill.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(rightPill);

    await waitFor(() => {
      expect(rightPill.getAttribute('aria-pressed')).toBe('true');
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
    });

    // 2. 通过矩阵 Select 为 Right Monitor 绑定输入方案 hdmi-17
    const rightSelectTrigger = screen.getByLabelText('Right Monitor');
    fireEvent.click(rightSelectTrigger);
    const option = await screen.findByRole('option', { name: /hdmi-17/ });
    fireEvent.click(option);

    await waitFor(() => {
      expect(calls).toContain('PUT /api/v1/targets/items/tgt-1');
    });

    // 3. 点击 Validate 校验草稿
    const draftBar = screen.getByTestId('draft-save-bar');
    fireEvent.click(within(draftBar).getByRole('button', { name: 'Validate' }));
    await waitFor(() => {
      expect(calls).toContain('POST /api/v1/targets/validate');
    });

    // 4. 点击 Save & Apply 打开两阶段确认弹窗，再点击 Cancel 取消并验证草稿完整保留！
    fireEvent.click(within(draftBar).getByRole('button', { name: 'Save & Apply' }));
    const commitDialog = await screen.findByRole('dialog');
    expect(within(commitDialog).getByText('commit-tgt-5')).toBeTruthy();

    fireEvent.click(within(commitDialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(calls).toContain('POST /api/v1/targets/commit/cancel');
    });

    // 草稿保存条及已编辑的 Right Monitor 胶囊仍 100% 保留
    expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
    expect(rightPill.getAttribute('aria-pressed')).toBe('true');

    // 5. 点击 Discard 使用 ConfirmModal（绝不调用 window.confirm）
    fireEvent.click(within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Discard' }));
    const discardDialog = await screen.findByRole('dialog');
    fireEvent.click(within(discardDialog).getByRole('button', { name: 'Discard Draft' }));
    await waitFor(() => {
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    });
    expect(confirmSpy).not.toHaveBeenCalled();
  });

  it('starts 5-second safe preview with live countdown, polls status, and renders restoration feedback incl. original value 0', async () => {
    const baseState = makeTargetsState();
    const holdUntil = new Date(Date.now() + 4500).toISOString();
    const runningState = makeTargetsState({
      preview: {
        session_id: 'pv-sess-88',
        active: true,
        unknown: false,
        pending: false,
        status: {
          state: 'running',
          phase: 'holding',
          target_id: 'tgt-1',
          started_at: new Date().toISOString(),
          hold_until: holdUntil,
          displays: [
            {
              display_id: 'disp-1',
              original_input: 0,
              target_input: 15,
              observed_input: 15,
              switch_status: 'verified',
              restore_status: 'pending',
            },
          ],
        },
      },
    });
    const completedPreview: TargetPreviewView = {
      session_id: 'pv-sess-88',
      active: false,
      unknown: false,
      pending: false,
      status: {
        state: 'completed',
        phase: 'finished',
        target_id: 'tgt-1',
        started_at: new Date().toISOString(),
        finished_at: new Date().toISOString(),
        displays: [
          {
            display_id: 'disp-1',
            original_input: 0,
            target_input: 15,
            observed_input: 0,
            switch_status: 'verified',
            restore_status: 'restored',
          },
        ],
      },
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(baseState);
      if (url === '/api/v1/targets/preview/start' && init?.method === 'POST') {
        expect(JSON.parse(String(init.body))).toEqual({ target_id: 'tgt-1' });
        return jsonResponse(runningState);
      }
      if (url.startsWith('/api/v1/targets/preview/status')) {
        return jsonResponse(completedPreview);
      }
      return jsonResponse({});
    });
    globalThis.fetch = fetchMock as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Preview 5s' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Preview 5s' }));

    await waitFor(() => {
      expect(screen.getByTestId('targets-preview-card')).toBeTruthy();
      expect(screen.getByTestId('preview-countdown')).toBeTruthy();
      expect(screen.getByText(/Original: 0/)).toBeTruthy();
      expect(screen.getByText('verified')).toBeTruthy();
    });

    // 等待自动轮询拉回恢复完成状态
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 650));
    });

    await waitFor(() => {
      expect(screen.getByText('restored')).toBeTruthy();
      expect(screen.getByText(/Observed: 0/)).toBeTruthy();
    });
  });

  it('auto-reconnects and queries targets commit after phase=applying without replaying apply', async () => {
    let applyCalls = 0;
    let reconnectCalls = 0;
    let queryCalls = 0;
    let reloaded = false;

    const preparedState = makeTargetsState({
      dirty: true,
      commit: {
        id: 'commit-tgt-rot',
        kind: 'prepare_config',
        phase: 'accepted',
        prepared_generation: 'gen-20',
        saved: null,
        effective: null,
        can_apply: true,
        can_cancel: true,
        can_query: true,
      },
    });
    const applyingState = makeTargetsState({
      connected: false,
      dirty: true,
      commit: {
        id: 'commit-tgt-rot',
        kind: 'prepare_config',
        phase: 'applying',
        prepared_generation: 'gen-20',
        saved: true,
        effective: null,
        can_apply: false,
        can_cancel: false,
        can_query: true,
      },
    });
    const appliedState = makeTargetsState({
      connected: true,
      generation: 'gen-21',
      dirty: false,
      commit: {
        id: 'commit-tgt-rot',
        kind: 'prepare_config',
        phase: 'applied',
        prepared_generation: 'gen-20',
        effective_generation: 'gen-21',
        saved: true,
        effective: true,
        can_apply: false,
        can_cancel: false,
        can_query: true,
      },
    });
    const cleanNewGenState = makeTargetsState({
      connected: true,
      generation: 'gen-21',
      dirty: false,
      commit: undefined,
    });

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets' && method === 'GET') {
        return jsonResponse(reloaded ? cleanNewGenState : preparedState);
      }
      if (url === '/api/v1/targets/apply' && method === 'POST') {
        applyCalls++;
        return jsonResponse(applyingState);
      }
      if (url === '/api/v1/reconnect' && method === 'POST') {
        reconnectCalls++;
        return jsonResponse(makeBootstrap().workbench);
      }
      if (url === '/api/v1/targets/commit/query' && method === 'POST') {
        queryCalls++;
        reloaded = true;
        return jsonResponse(appliedState);
      }
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Review Commit' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Review Commit' }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Confirm Save & Apply' }));

    await waitFor(
      () => {
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(screen.queryByTestId('draft-save-bar')).toBeNull();
      },
      { timeout: 4000 },
    );

    expect(applyCalls).toBe(1);
    expect(reconnectCalls).toBe(1);
    expect(queryCalls).toBe(1);
    expect(screen.queryByText('Waiting for Daemon Connection')).toBeNull();
  });
});
