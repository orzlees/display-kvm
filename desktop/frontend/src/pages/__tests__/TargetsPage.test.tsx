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

  it('quick-adds a target, picks a built-in port preset passing auto_schemes, toggles group member, and saves in 1 click', async () => {
    let currentState = makeTargetsState();
    const savePayloads: unknown[] = [];
    let targetsGetCount = 0;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets' && method === 'GET') {
        targetsGetCount += 1;
        return jsonResponse(currentState);
      }
      if (url === '/api/v1/targets/save' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          generation?: string;
          targets: TargetsStateResponse['targets'];
          groups: TargetsStateResponse['groups'];
          auto_schemes?: TargetsStateResponse['input_schemes'];
        };
        savePayloads.push(body);
        currentState = {
          ...currentState,
          generation: 'gen-21',
          input_schemes: [...currentState.input_schemes, ...(body.auto_schemes ?? [])],
          targets: body.targets.map((t, i) => ({ ...t, id: t.id || `tgt-new-${i + 1}` })),
          groups: body.groups,
        };
        return jsonResponse(currentState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeBootstrap().workbench);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 初始化挂载期间仅发起 1 次 GET /api/v1/targets（等待 bootstrap 完成且后台在线）
    expect(targetsGetCount).toBe(1);

    // 初始无未保存草稿条、零勾选框
    expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);

    // 1. 快捷添加新电脑目标
    const quickAdd = screen.getByTestId('quick-add-target');
    fireEvent.change(within(quickAdd).getByLabelText('新电脑名称'), {
      target: { value: 'Windows PC' },
    });
    fireEvent.click(within(quickAdd).getByRole('button', { name: '添加电脑目标' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);

    // 2. 为新电脑目标的 Right Monitor 选用内置快速预设 USB-C (27)
    const newRow = document.querySelector('[data-target-row="local-target-1"]') as HTMLElement;
    expect(newRow).toBeTruthy();
    fireEvent.click(within(newRow).getByLabelText('Right Monitor'));
    const usbcOption = await screen.findByRole('option', { name: /USB-C \(27\)/ });
    fireEvent.click(usbcOption);

    // 3. 切换屏组成员胶囊（加入 Right Monitor）
    const groupCard = document.querySelector('[data-group-card="grp-1"]') as HTMLElement;
    const rightPill = within(groupCard).getByRole('button', { name: 'Right Monitor' });
    expect(rightPill.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(rightPill);
    expect(rightPill.getAttribute('aria-pressed')).toBe('true');

    // 4. 一键「保存生效」：直接 POST /api/v1/targets/save 携带 auto_schemes，零提交弹窗、零勾选框
    const draftBar = screen.getByTestId('draft-save-bar');
    fireEvent.click(within(draftBar).getByRole('button', { name: '保存生效' }));

    await waitFor(() => {
      expect(savePayloads).toHaveLength(1);
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(savePayloads[0]).toEqual({
      generation: 'gen-20',
      targets: [
        {
          id: 'tgt-1',
          name: 'MacBook Pro',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
        {
          id: '',
          name: 'Windows PC',
          inputs: [{ display_id: 'disp-2', scheme_id: 'preset-usbc' }],
        },
      ],
      groups: [
        {
          id: 'grp-1',
          name: 'Desk Pair',
          display_ids: ['disp-1', 'disp-2'],
        },
      ],
      auto_schemes: [
        {
          id: 'preset-usbc',
          protocol: 'vcp',
          vcp_code: 0x60,
          value: 27,
        },
      ],
    });
  });

  it('deletes target via ConfirmModal (without window.confirm) and supports discarding unsaved draft', async () => {
    const baseState = makeTargetsState();
    const confirmSpy = vi.spyOn(window, 'confirm');

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(baseState);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 删除目标弹出 ConfirmModal
    fireEvent.click(screen.getByRole('button', { name: 'Remove Target MacBook Pro' }));
    const deleteDialog = await screen.findByRole('dialog');
    fireEvent.click(within(deleteDialog).getByRole('button', { name: 'Remove' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
      expect(screen.queryByTestId('targets-matrix')).toBeNull();
    });

    // 放弃更改恢复服务器快照（不调用 window.confirm）
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: '放弃更改' }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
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

  it('waits for bootstrap before fetching targets once so a newly added draft is not overwritten', async () => {
    const baseState = makeTargetsState();
    let targetsGetCount = 0;
    let resolveBootstrap!: (res: Response) => void;
    const bootstrapPromise = new Promise<Response>((resolve) => {
      resolveBootstrap = resolve;
    });

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return bootstrapPromise;
      if (url === '/api/v1/targets' && method === 'GET') {
        targetsGetCount += 1;
        return Promise.resolve(jsonResponse(baseState));
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    // bootstrap 尚未完成时不得提前请求 GET /api/v1/targets
    await act(async () => {
      await Promise.resolve();
    });
    expect(targetsGetCount).toBe(0);

    // bootstrap 完成并标记在线后，仅拉取 1 次目标配置
    await act(async () => {
      resolveBootstrap(jsonResponse(makeBootstrap()));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);

    // 添加本地目标草稿后不会触发重复拉取覆盖草稿
    const quickAdd = screen.getByTestId('quick-add-target');
    fireEvent.change(within(quickAdd).getByLabelText('新电脑名称'), {
      target: { value: 'Linux Workstation' },
    });
    fireEvent.click(within(quickAdd).getByRole('button', { name: '添加电脑目标' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
      expect(document.querySelector('[data-target-row="local-target-1"]')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);
  });
});
