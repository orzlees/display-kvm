// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProvider, useDaemon, useNavigation } from '../../context/AppContext';
import { setToken } from '../../lib/api';
import type {
  BootstrapResponse,
  TargetPreviewView,
  TargetsStateResponse,
  WorkbenchResponse,
} from '../../types/api';
import { TargetsPreviewCard } from '../core/TargetsPreviewCard';
import { TargetsPage } from '../TargetsPage';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeWorkbench(overrides?: Partial<WorkbenchResponse['view']>): WorkbenchResponse {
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
      ...overrides,
    },
    groups: [],
    displays: [],
    unconfigured_count: 0,
    start_commands: [],
  };
}

function makeBootstrap(overrides?: {
  messages?: Record<string, string>;
  locale?: string;
  workbench?: WorkbenchResponse;
}): BootstrapResponse {
  const locale = overrides?.locale ?? 'en';
  return {
    token: 'tgt-token-001',
    platform: 'darwin',
    theme: 'light',
    language: {
      preference: locale,
      locale,
      revision: 1,
      supported: ['system', 'zh-CN', 'en'],
    },
    i18n: {
      preference: locale,
      locale,
      revision: 1,
      messages: overrides?.messages ?? {},
    },
    daemon: { connected: true, connecting: false, busy: false, message: 'Connected' },
    workbench: overrides?.workbench ?? makeWorkbench(),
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

function installFakeWailsEvents() {
  const listeners = new Map<string, Set<(ev: { name: string; data: unknown }) => void>>();
  window.wails = {
    Events: {
      On: <T = unknown>(event: string, cb: (ev: { name: string; data: T }) => void) => {
        const set = listeners.get(event) ?? new Set();
        const wrapped = cb as (ev: { name: string; data: unknown }) => void;
        set.add(wrapped);
        listeners.set(event, set);
        return () => {
          set.delete(wrapped);
        };
      },
    },
  };
  return {
    emit(event: string, data: unknown) {
      const set = listeners.get(event);
      if (!set) return;
      for (const cb of Array.from(set)) {
        cb({ name: event, data });
      }
    },
    uninstall() {
      window.wails = undefined;
    },
  };
}

function TargetsTestHarness() {
  const { activePage, navigate } = useNavigation();
  const { workbench } = useDaemon();
  return (
    <div>
      <button type="button" onClick={() => navigate('workbench')}>
        Go Workbench
      </button>
      <div data-testid="current-page">{activePage}</div>
      <div data-testid="wb-revision">{workbench?.view?.revision ?? -1}</div>
      <div data-testid="wb-connected">{String(workbench?.view?.connected ?? false)}</div>
      <div data-testid="wb-summary">{workbench?.view?.summary ?? ''}</div>
      {activePage === 'targets' ? (
        <TargetsPage />
      ) : (
        <div data-testid="other-page">{activePage}</div>
      )}
    </div>
  );
}

function TargetsPreviewParentProbe({
  onRender,
  ...props
}: Parameters<typeof TargetsPreviewCard>[0] & { onRender: () => void }) {
  onRender();
  return <TargetsPreviewCard {...props} />;
}

describe('TargetsPage', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    setToken('');
    window.localStorage.clear();
    window.wails = undefined;
  });

  afterEach(() => {
    cleanup();
    globalThis.fetch = originalFetch;
    window.wails = undefined;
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
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    expect(targetsGetCount).toBe(1);
    expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0);

    const quickAdd = screen.getByTestId('quick-add-target');
    fireEvent.change(within(quickAdd).getByLabelText('New computer name'), {
      target: { value: 'Windows PC' },
    });
    fireEvent.click(within(quickAdd).getByRole('button', { name: 'Add Target' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);

    const newRow = document.querySelector('[data-target-row="local-target-1"]') as HTMLElement;
    expect(newRow).toBeTruthy();
    fireEvent.click(within(newRow).getByLabelText('Right Monitor'));
    const usbcOption = await screen.findByRole('option', { name: /USB-C \(27\)/ });
    fireEvent.click(usbcOption);

    const groupCard = document.querySelector('[data-group-card="grp-1"]') as HTMLElement;
    const rightPill = within(groupCard).getByRole('button', { name: /Right Monitor/ });
    expect(rightPill.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(rightPill);
    expect(rightPill.getAttribute('aria-pressed')).toBe('true');

    const draftBar = screen.getByTestId('draft-save-bar');
    fireEvent.click(within(draftBar).getByRole('button', { name: 'Save & Apply' }));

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
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    fireEvent.click(screen.getByRole('button', { name: 'Remove Target MacBook Pro' }));
    const deleteDialog = await screen.findByRole('dialog');
    fireEvent.click(within(deleteDialog).getByRole('button', { name: 'Remove' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
      expect(screen.queryByTestId('targets-matrix')).toBeNull();
    });

    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Discard' }),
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

    await act(async () => {
      await Promise.resolve();
    });
    expect(targetsGetCount).toBe(0);

    await act(async () => {
      resolveBootstrap(jsonResponse(makeBootstrap()));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);

    const quickAdd = screen.getByTestId('quick-add-target');
    fireEvent.change(within(quickAdd).getByLabelText('New computer name'), {
      target: { value: 'Linux Workstation' },
    });
    fireEvent.click(within(quickAdd).getByRole('button', { name: 'Add Target' }));

    await waitFor(() => {
      expect(screen.getByTestId('draft-save-bar')).toBeTruthy();
      expect(document.querySelector('[data-target-row="local-target-1"]')).toBeTruthy();
    });
    expect(targetsGetCount).toBe(1);
  });

  it('blocks 5s preview for dirty draft (with K05 English fallback), lg_input_alt, preview.unknown, and in-flight startingPreviewId', async () => {
    const baseState = makeTargetsState({
      input_schemes: [
        { id: 'dp-15', protocol: 'vcp', vcp_code: 0x60, value: 15 },
        { id: 'lg-144', protocol: 'lg_input_alt', vcp_code: 0, value: 144 },
      ],
      targets: [
        {
          id: 'tgt-vcp',
          name: 'Mac VCP',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
        {
          id: 'tgt-lg',
          name: 'PC LG',
          inputs: [{ display_id: 'disp-1', scheme_id: 'lg-144' }],
        },
      ],
    });

    let resolveStart!: (res: Response) => void;
    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/targets') return Promise.resolve(jsonResponse(baseState));
      if (url === '/api/v1/targets/preview/start' && init?.method === 'POST') {
        return new Promise<Response>((resolve) => {
          resolveStart = resolve;
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    const vcpRow = document.querySelector('[data-target-row="tgt-vcp"]') as HTMLElement;
    const lgRow = document.querySelector('[data-target-row="tgt-lg"]') as HTMLElement;
    const vcpPreviewBtn = within(vcpRow).getByRole('button', { name: 'Preview 5s' });
    const lgPreviewBtn = within(lgRow).getByRole('button', { name: 'Preview 5s' });

    expect((vcpPreviewBtn as HTMLButtonElement).disabled).toBe(false);
    expect((lgPreviewBtn as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByTestId('preview-blocked-reason-tgt-lg').textContent).toContain(
      'LG native input schemes',
    );

    // 修改草稿后 dirty === true，严格按 K05 英文 fallback 提示
    fireEvent.change(within(vcpRow).getByLabelText('Target Name tgt-vcp'), {
      target: { value: 'Mac VCP Edited' },
    });
    expect((vcpPreviewBtn as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByTestId('preview-blocked-reason-tgt-vcp').textContent).toBe(
      'Save draft before previewing',
    );

    // 撤销修改恢复干净态后发起预览，期间 startingPreviewId !== null 应阻止重复触发
    fireEvent.change(within(vcpRow).getByLabelText('Target Name tgt-vcp'), {
      target: { value: 'Mac VCP' },
    });
    expect((vcpPreviewBtn as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(vcpPreviewBtn);

    await waitFor(() => {
      expect((vcpPreviewBtn as HTMLButtonElement).disabled).toBe(true);
    });

    // 模拟返回 preview.unknown === true，按钮必须持续禁用并提示查询
    await act(async () => {
      resolveStart(
        jsonResponse(
          makeTargetsState({
            ...baseState,
            preview: { active: false, unknown: true, pending: false, session_id: 'pv-unk' },
          }),
        ),
      );
      await Promise.resolve();
    });

    await waitFor(() => {
      expect((vcpPreviewBtn as HTMLButtonElement).disabled).toBe(true);
      expect(screen.getByTestId('preview-blocked-reason-tgt-vcp').textContent).toContain('unknown');
    });
  });

  it('uses single-flight polling, halts after 3 failures, resets on manual query / reconnect, and drops stale responses', async () => {
    const wails = installFakeWailsEvents();
    const activeState = makeTargetsState({
      preview: {
        session_id: 'pv-1',
        active: true,
        unknown: false,
        pending: false,
        status: {
          state: 'running',
          phase: 'holding',
          target_id: 'tgt-1',
          started_at: '2026-12-26T00:00:00Z',
          hold_until: '2026-12-26T00:00:05Z',
          displays: [],
        },
      },
    });

    let pollCallCount = 0;
    let mode: 'hang' | 'fail' | 'stale-manual' | 'ok' = 'hang';
    const pendingPolls: Array<{
      resolve: (res: Response) => void;
      reject: (err: Error) => void;
    }> = [];

    globalThis.fetch = vi.fn((input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/targets') return Promise.resolve(jsonResponse(activeState));
      if (url.startsWith('/api/v1/targets/preview/status')) {
        pollCallCount += 1;
        if (mode === 'hang') {
          return new Promise<Response>((resolve, reject) => {
            pendingPolls.push({ resolve, reject });
          });
        }
        if (mode === 'fail') {
          return Promise.resolve(jsonResponse({ message: 'poll boom' }, 500));
        }
        if (mode === 'stale-manual') {
          return new Promise<Response>((resolve) => {
            pendingPolls.push({ resolve, reject: () => {} });
          });
        }
        return Promise.resolve(
          jsonResponse({
            ...activeState.preview,
            active: false,
            status: {
              state: 'completed',
              phase: 'finished',
              target_id: 'tgt-1',
              started_at: '2026-12-26T00:00:00Z',
              displays: [
                {
                  display_id: 'disp-1',
                  original_input: 17,
                  target_input: 15,
                  observed_input: 17,
                  switch_status: 'verified',
                  restore_status: 'restored',
                },
              ],
            },
          } satisfies TargetPreviewView),
        );
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    vi.useFakeTimers();

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(screen.getByTestId('targets-preview-card')).toBeTruthy();

    // 1. 单飞门禁：第一次轮询未结束前推进 1500ms，不得堆叠第 2 次并发请求
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });
    expect(pollCallCount).toBe(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1500);
    });
    expect(pollCallCount).toBe(1);

    // 解决第 1 次轮询（保持 active）后切换到 fail，验证连续失败 3 次自动止损停表
    mode = 'fail';
    await act(async () => {
      pendingPolls[0].resolve(jsonResponse(activeState.preview));
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });

    expect(screen.getByTestId('preview-poll-halted-banner')).toBeTruthy();
    const countWhenHalted = pollCallCount;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(pollCallCount).toBe(countWhenHalted);

    // 2. 断连 -> 重连恢复后应自动复位止损计数器并恢复轮询
    mode = 'hang';
    await act(async () => {
      wails.emit('desktop:state', makeWorkbench({ connected: false, revision: 2 }));
      await Promise.resolve();
    });
    await act(async () => {
      wails.emit('desktop:state', makeWorkbench({ connected: true, revision: 3 }));
      await Promise.resolve();
    });
    expect(screen.queryByTestId('preview-poll-halted-banner')).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });
    expect(pollCallCount).toBe(countWhenHalted + 1);

    // 3. 共享序号防慢响应回跳：手动查询发出较晚但轮询响应先返回 -> 丢弃旧响应
    const stalledOld = pendingPolls[pendingPolls.length - 1];
    mode = 'ok';
    const queryBtn = within(screen.getByTestId('targets-preview-card')).getByRole('button', {
      name: /query/i,
    });
    await act(async () => {
      fireEvent.click(queryBtn);
      await Promise.resolve();
    });
    expect(screen.getByText('restored')).toBeTruthy();

    // 让更早发出的慢响应晚到，绝不得把 restored 回跳覆盖为 running
    await act(async () => {
      stalledOld.resolve(jsonResponse(activeState.preview));
      await Promise.resolve();
    });
    expect(screen.getByText('restored')).toBeTruthy();
    wails.uninstall();
  });

  it('prunes dangling display/scheme refs and blocks Save & Leave on invalid names or empty group', async () => {
    const baseState = makeTargetsState({
      targets: [
        {
          id: 'tgt-1',
          name: 'MacBook Pro',
          inputs: [
            { display_id: 'disp-1', scheme_id: 'dp-15' },
            { display_id: 'disp-ghost', scheme_id: 'dp-15' },
            { display_id: 'disp-2', scheme_id: 'scheme-ghost' },
          ],
        },
        {
          id: 'tgt-2',
          name: 'Desktop PC',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
      ],
      groups: [{ id: 'grp-1', name: 'Desk Pair', display_ids: ['disp-1', 'disp-ghost'] }],
    });

    const savePayloads: unknown[] = [];
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(baseState);
      if (url === '/api/v1/targets/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body));
        savePayloads.push(body);
        return jsonResponse({ ...baseState, ...body });
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench({ revision: 9 }));
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsTestHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 1. 制造重名目标，点 Go Workbench -> Save & Leave 必须被阻断（不跳转且 role="alert" 可见）
    fireEvent.change(screen.getByLabelText('Target Name tgt-2'), {
      target: { value: 'macbook pro' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Go Workbench' }));
    const guardDialog = await screen.findByRole('dialog');
    fireEvent.click(within(guardDialog).getByRole('button', { name: /save/i }));

    await waitFor(() => {
      expect(screen.getByTestId('current-page').textContent).toBe('targets');
      expect(within(screen.getByTestId('draft-save-bar')).getByRole('alert').textContent).toContain(
        'Duplicate computer name',
      );
    });
    expect(savePayloads).toHaveLength(0);

    // 2. 改为合法名但清空屏组最后 1 屏，仍必须被拦截
    fireEvent.change(screen.getByLabelText('Target Name tgt-2'), {
      target: { value: 'Desktop PC 2' },
    });
    const grpCard = document.querySelector('[data-group-card="grp-1"]') as HTMLElement;
    fireEvent.click(within(grpCard).getByRole('button', { name: 'Left Monitor' }));
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );

    await waitFor(() => {
      expect(within(screen.getByTestId('draft-save-bar')).getByRole('alert').textContent).toContain(
        'must include at least one display',
      );
    });
    expect(savePayloads).toHaveLength(0);

    // 3. 重新加回 Left Monitor 并通过保存：提交体不得包含悬空 disp-ghost 或 scheme-ghost
    fireEvent.click(within(grpCard).getByRole('button', { name: /Left Monitor/ }));
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );

    await waitFor(() => {
      expect(savePayloads).toHaveLength(1);
    });
    expect(savePayloads[0]).toEqual({
      generation: 'gen-20',
      targets: [
        {
          id: 'tgt-1',
          name: 'MacBook Pro',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
        {
          id: 'tgt-2',
          name: 'Desktop PC 2',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
      ],
      groups: [{ id: 'grp-1', name: 'Desk Pair', display_ids: ['disp-1'] }],
    });
  });

  it('ignores volatile runtime fields in dirty state, shows RemoteUpdateBanner on real config change, and auto-syncs when reverted', async () => {
    const wails = installFakeWailsEvents();
    let remoteState = makeTargetsState();

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(remoteState);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsTestHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // 1. 进入脏态
    const nameInput = screen.getByLabelText('Target Name tgt-1') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'MacBook Local Edit' } });
    expect(screen.getByTestId('draft-save-bar')).toBeTruthy();

    // 2. 远端仅变更 revision / presence / preview / commit（易变运行态字段），绝不得误弹 RemoteUpdateBanner
    remoteState = makeTargetsState({
      revision: 99,
      presence: {
        'disp-1': { available: false, stale: true, reason: 'timeout' },
        'disp-2': { available: true, stale: false, reason: '' },
      },
      preview: { active: false, unknown: false, pending: false, session_id: 'pv-volatile' },
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 99 });
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    });
    expect(nameInput.value).toBe('MacBook Local Edit');

    // 3. 远端真正修改目标配置 -> 弹出 RemoteUpdateBanner 且不覆写本地草稿
    remoteState = makeTargetsState({
      revision: 100,
      targets: [
        {
          id: 'tgt-1',
          name: 'MacBook Remote Rename',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 100 });
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(nameInput.value).toBe('MacBook Local Edit');

    // 4. 不点 Reload latest，直接撤销回原值 -> 横幅消失、自动追平最新远端基线且切页不被拦截
    fireEvent.change(nameInput, { target: { value: 'MacBook Pro' } });
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
      expect(nameInput.value).toBe('MacBook Remote Rename');
    });

    fireEvent.click(screen.getByRole('button', { name: 'Go Workbench' }));
    expect(screen.getByTestId('current-page').textContent).toBe('workbench');
    wails.uninstall();
  });

  it('refreshes workbench after Save & Leave unmount and protects offline state via same-gen guard & offlineEpochRef', async () => {
    const wails = installFakeWailsEvents();
    const baseState = makeTargetsState();
    let resolveWb!: (res: Response) => void;

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/targets') return Promise.resolve(jsonResponse(baseState));
      if (url === '/api/v1/targets/save' && init?.method === 'POST') {
        return Promise.resolve(jsonResponse({ ...baseState, generation: 'gen-21' }));
      }
      if (url === '/api/v1/workbench') {
        return new Promise<Response>((resolve) => {
          resolveWb = resolve;
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsTestHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    // Save & Leave：卸载 TargetsPage 后仍应完成工作台快照刷新
    fireEvent.change(screen.getByLabelText('Target Name tgt-1'), {
      target: { value: 'MacBook Saved' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Go Workbench' }));
    const guardDialog = await screen.findByRole('dialog');
    fireEvent.click(within(guardDialog).getByRole('button', { name: /save/i }));

    await waitFor(() => {
      expect(screen.getByTestId('current-page').textContent).toBe('workbench');
      expect(resolveWb).toBeTruthy();
    });

    await act(async () => {
      resolveWb(jsonResponse(makeWorkbench({ generation: 1, revision: 5, summary: 'updated-wb' })));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(screen.getByTestId('wb-summary').textContent).toBe('updated-wb');
      expect(screen.getByTestId('wb-revision').textContent).toBe('5');
    });
    wails.uninstall();
  });

  it('discards higher-revision in-flight online workbench snapshot when daemon disconnects before it resolves', async () => {
    const wails = installFakeWailsEvents();
    const baseState = makeTargetsState();
    let resolveWb!: (res: Response) => void;

    globalThis.fetch = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/targets') return Promise.resolve(jsonResponse(baseState));
      if (url === '/api/v1/targets/save' && init?.method === 'POST') {
        return Promise.resolve(jsonResponse({ ...baseState, generation: 'gen-21' }));
      }
      if (url === '/api/v1/workbench') {
        return new Promise<Response>((resolve) => {
          resolveWb = resolve;
        });
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsTestHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });

    fireEvent.change(screen.getByLabelText('Target Name tgt-1'), {
      target: { value: 'MacBook Saved' },
    });
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );

    await waitFor(() => {
      expect(resolveWb).toBeTruthy();
    });

    // 掉线触发 offlineEpochRef 递增
    await act(async () => {
      wails.emit('desktop:state', makeWorkbench({ generation: 1, revision: 2, connected: false }));
      await Promise.resolve();
    });
    expect(screen.getByTestId('wb-connected').textContent).toBe('false');

    // 在途更高 revision 的在线快照返回时必须被丢弃
    await act(async () => {
      resolveWb(
        jsonResponse(
          makeWorkbench({ generation: 1, revision: 99, connected: true, summary: 'stale-online' }),
        ),
      );
      await Promise.resolve();
    });
    expect(screen.getByTestId('wb-connected').textContent).toBe('false');
    expect(screen.getByTestId('wb-summary').textContent).toBe('');
    wails.uninstall();
  });

  it('handles 409 generation conflict by keeping draft and refreshing baseline, shows stale warning and aligns stale presence aria-labels', async () => {
    const wails = installFakeWailsEvents();
    let currentState = makeTargetsState({
      presence: {
        'disp-1': { available: true, stale: false, reason: '' },
        'disp-2': { available: false, stale: true, reason: 'expired' },
      },
    });
    let failGet = false;

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') {
        if (failGet) return jsonResponse({ message: 'refresh failed' }, 500);
        return jsonResponse(currentState);
      }
      if (url === '/api/v1/targets/save' && init?.method === 'POST') {
        currentState = makeTargetsState({
          generation: 'gen-25',
          targets: [
            {
              id: 'tgt-1',
              name: 'MacBook Updated Elsewhere',
              inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
            },
          ],
        });
        return jsonResponse(
          {
            code: 'invalid_request',
            field: 'generation',
            message: 'generation mismatch',
          },
          409,
        );
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    // 验证 TargetsMatrixCard 与 GroupsCard 对 online/stale 语义一致
    const matrixRow = document.querySelector('[data-target-row="tgt-1"]') as HTMLElement;
    const grpCard = document.querySelector('[data-group-card="grp-1"]') as HTMLElement;
    expect(within(matrixRow).getByRole('img', { name: 'Online' })).toBeTruthy();
    expect(within(matrixRow).getByRole('img', { name: 'Stale' })).toBeTruthy();
    expect(within(grpCard).getByRole('img', { name: 'Stale' })).toBeTruthy();

    // 409 代际冲突：保留本地草稿并唤起 RemoteUpdateBanner
    const nameInput = screen.getByLabelText('Target Name tgt-1') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'My Conflict Draft' } });
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );

    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(nameInput.value).toBe('My Conflict Draft');

    // 静默刷新失败展示非阻塞 Stale 警示条
    failGet = true;
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 120 });
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.getByTestId('targets-stale-banner')).toBeTruthy();
    });
    expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    wails.uninstall();
  });

  it('renders Copy details on ErrorState when initial load fails', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') {
        return jsonResponse({ code: 'internal_error', message: 'boom' }, 500);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('error-state')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Copy details' })).toBeTruthy();
    });
  });

  it('respects injected zh-CN locale for dirty preview_save_first message', async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') {
        return jsonResponse(
          makeBootstrap({
            locale: 'zh-CN',
            messages: { 'targets.preview_save_first': '请先保存草稿后再预览' },
          }),
        );
      }
      if (url === '/api/v1/targets') return jsonResponse(makeTargetsState());
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    fireEvent.change(screen.getByLabelText('Target Name tgt-1'), {
      target: { value: 'MacBook Dirty' },
    });
    expect(screen.getByTestId('preview-blocked-reason-tgt-1').textContent).toBe(
      '请先保存草稿后再预览',
    );
  });

  it('pins save generation to editBase.generation until Keep draft is clicked after background resync', async () => {
    const wails = installFakeWailsEvents();
    let serverState = makeTargetsState({ generation: 'gen-20' });
    const saveGenerations: Array<string | undefined> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(serverState);
      if (url === '/api/v1/targets/save' && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as {
          generation?: string;
          targets: TargetsStateResponse['targets'];
          groups: TargetsStateResponse['groups'];
        };
        saveGenerations.push(body.generation);
        if (body.generation !== serverState.generation) {
          return jsonResponse(
            { code: 'invalid_request', field: 'generation', message: 'generation mismatch' },
            409,
          );
        }
        serverState = {
          ...serverState,
          generation: 'gen-22',
          targets: body.targets,
          groups: body.groups,
        };
        return jsonResponse(serverState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    const nameInput = screen.getByLabelText('Target Name tgt-1') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'MacBook Edited' } });

    serverState = makeTargetsState({
      generation: 'gen-21',
      targets: [
        ...serverState.targets,
        {
          id: 'tgt-3',
          name: 'Remote Added',
          inputs: [{ display_id: 'disp-1', scheme_id: 'dp-15' }],
        },
      ],
    });
    await act(async () => {
      wails.emit('settings:history', { action: 'resync', revision: 200 });
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });

    // ① 未点 Keep draft 直接保存：必须携带原基线 gen-20 被 409 拦截
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );
    await waitFor(() => {
      expect(saveGenerations).toEqual(['gen-20']);
    });
    expect(screen.getByTestId('draft-save-bar')).toBeTruthy();

    // ② 点 Keep draft 推进 editBase.generation 至 gen-21 后再保存：成功
    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: 'Keep draft',
      }),
    );
    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );
    await waitFor(() => {
      expect(saveGenerations).toEqual(['gen-20', 'gen-21']);
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    });

    wails.uninstall();
  });

  it('re-arms polling after manual query during active preview and keeps pollHalted on failed retry', async () => {
    const activeState = makeTargetsState({
      preview: {
        session_id: 'pv-kick',
        active: true,
        unknown: false,
        pending: false,
        status: {
          state: 'running',
          phase: 'holding',
          target_id: 'tgt-1',
          started_at: '2026-12-26T00:00:00Z',
          hold_until: '2026-12-26T00:00:05Z',
          displays: [],
        },
      },
    });
    let pollCallCount = 0;
    let statusMode: 'restoring' | 'done' | 'fail' = 'restoring';

    globalThis.fetch = vi.fn((input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return Promise.resolve(jsonResponse(makeBootstrap()));
      if (url === '/api/v1/targets') return Promise.resolve(jsonResponse(activeState));
      if (url.startsWith('/api/v1/targets/preview/status')) {
        pollCallCount += 1;
        if (statusMode === 'fail') {
          return Promise.resolve(jsonResponse({ message: 'poll down' }, 500));
        }
        if (statusMode === 'restoring') {
          return Promise.resolve(
            jsonResponse({
              ...activeState.preview,
              active: true,
              status: {
                state: 'running',
                phase: 'restoring',
                target_id: 'tgt-1',
                started_at: '2026-12-26T00:00:00Z',
                hold_until: '2026-12-26T00:00:05Z',
                displays: [],
              },
            } satisfies TargetPreviewView),
          );
        }
        return Promise.resolve(
          jsonResponse({
            ...activeState.preview,
            active: false,
            status: {
              state: 'completed',
              phase: 'finished',
              target_id: 'tgt-1',
              started_at: '2026-12-26T00:00:00Z',
              displays: [
                {
                  display_id: 'disp-1',
                  original_input: 15,
                  target_input: 17,
                  observed_input: 15,
                  switch_status: 'verified',
                  restore_status: 'restored',
                },
              ],
            },
          } satisfies TargetPreviewView),
        );
      }
      return Promise.resolve(jsonResponse({}));
    }) as typeof fetch;

    vi.useFakeTimers();

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(screen.getByTestId('targets-preview-card')).toBeTruthy();

    // ① holding 态点 Query Status 返回仍活跃（restoring），推进 600ms 自动轮询继续并收敛
    const queryBtn = within(screen.getByTestId('targets-preview-card')).getByRole('button', {
      name: /query/i,
    });
    await act(async () => {
      fireEvent.click(queryBtn);
      await Promise.resolve();
    });
    const afterManualCount = pollCallCount;
    expect(afterManualCount).toBe(1);

    statusMode = 'done';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(600);
    });
    expect(pollCallCount).toBe(afterManualCount + 1);
    expect(screen.getByText('restored')).toBeTruthy();

    // 单独渲染一轮验证 ② pollHalted === true 点 Retry 返回 500，推进 2000ms 仅发出本次 1 次请求
    cleanup();
    pollCallCount = 0;
    statusMode = 'fail';
    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(screen.getByTestId('preview-poll-halted-banner')).toBeTruthy();
    const beforeRetryCount = pollCallCount;

    const retryBtn = within(screen.getByTestId('preview-poll-halted-banner')).getByRole('button', {
      name: 'Retry',
    });
    await act(async () => {
      fireEvent.click(retryBtn);
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(pollCallCount).toBe(beforeRetryCount + 1);
    expect(screen.getByTestId('preview-poll-halted-banner')).toBeTruthy();
  });

  it('recovers from 409 when only backend generation advances without config array changes', async () => {
    let serverState = makeTargetsState({ generation: 'gen-20' });
    const saveGenerations: Array<string | undefined> = [];

    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method || 'GET';
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets' && method === 'GET') {
        return jsonResponse(serverState);
      }
      if (url === '/api/v1/targets/save' && method === 'POST') {
        const body = JSON.parse(String(init?.body)) as {
          generation?: string;
          targets: TargetsStateResponse['targets'];
          groups: TargetsStateResponse['groups'];
        };
        saveGenerations.push(body.generation);
        if (body.generation !== serverState.generation) {
          return jsonResponse(
            { code: 'invalid_request', field: 'generation', message: 'Stale generation' },
            409,
          );
        }
        serverState = {
          ...serverState,
          generation: 'gen-22',
          targets: body.targets,
          groups: body.groups,
        };
        return jsonResponse(serverState);
      }
      if (url === '/api/v1/workbench') return jsonResponse(makeWorkbench());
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

    const nameInput = screen.getByLabelText('Target Name tgt-1') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'MacBook Gen Recovery' } });

    // 后端仅推进 generation（displays/input_schemes/targets/groups 数组完全不变）
    serverState = makeTargetsState({ generation: 'gen-21' });

    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );

    await waitFor(() => {
      expect(saveGenerations).toEqual(['gen-20']);
      expect(screen.getByTestId('remote-update-banner')).toBeTruthy();
    });
    expect(nameInput.value).toBe('MacBook Gen Recovery');

    fireEvent.click(
      within(screen.getByTestId('remote-update-banner')).getByRole('button', {
        name: 'Keep draft',
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId('remote-update-banner')).toBeNull();
    });
    expect(nameInput.value).toBe('MacBook Gen Recovery');

    fireEvent.click(
      within(screen.getByTestId('draft-save-bar')).getByRole('button', { name: 'Save & Apply' }),
    );
    await waitFor(() => {
      expect(saveGenerations).toEqual(['gen-20', 'gen-21']);
      expect(screen.queryByTestId('draft-save-bar')).toBeNull();
    });
  });

  it('blocks IME composing Enter in TargetsMatrixCard and GroupsCard while allowing normal Enter', async () => {
    const serverState = makeTargetsState({
      targets: [],
      groups: [],
    });
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets') return jsonResponse(serverState);
      return jsonResponse({});
    }) as typeof fetch;

    render(
      <AppProvider initialPage="targets">
        <TargetsPage />
      </AppProvider>,
    );

    const targetInput = (await screen.findByLabelText('New computer name')) as HTMLInputElement;
    const groupInput = screen.getByLabelText('New group name') as HTMLInputElement;

    // 1. IME 组合态（isComposing: true 或 keyCode: 229）按 Enter 严禁误提交
    fireEvent.change(targetInput, { target: { value: '中文电脑' } });
    const composingTargetEv = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true,
      isComposing: true,
    });
    fireEvent(targetInput, composingTargetEv);
    fireEvent.keyDown(targetInput, { key: 'Enter', keyCode: 229 });
    expect(targetInput.value).toBe('中文电脑');
    expect(screen.queryByTestId('targets-matrix')).toBeNull();

    // 非组合态 Enter 正常添加电脑目标
    fireEvent.keyDown(targetInput, { key: 'Enter' });
    await waitFor(() => {
      expect(screen.getByTestId('targets-matrix')).toBeTruthy();
    });
    expect(targetInput.value).toBe('');

    // 2. GroupsCard 同样守卫 IME 组合态 Enter
    fireEvent.change(groupInput, { target: { value: '双屏组' } });
    const composingGroupEv = new KeyboardEvent('keydown', {
      key: 'Enter',
      bubbles: true,
      cancelable: true,
      isComposing: true,
    });
    fireEvent(groupInput, composingGroupEv);
    fireEvent.keyDown(groupInput, { key: 'Enter', keyCode: 229 });
    expect(groupInput.value).toBe('双屏组');

    fireEvent.keyDown(groupInput, { key: 'Enter' });
    await waitFor(() => {
      expect(groupInput.value).toBe('');
      expect(screen.getByDisplayValue('双屏组')).toBeTruthy();
    });
  });

  it('uses targets.unready_hint when !state.ready and renders role=alert break-words stale banner', async () => {
    const wails = installFakeWailsEvents();
    let failSilentGet = false;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/bootstrap') return jsonResponse(makeBootstrap());
      if (url === '/api/v1/targets/reload' && init?.method === 'POST') {
        return jsonResponse(makeTargetsState({ ready: true }));
      }
      if (url === '/api/v1/targets') {
        if (failSilentGet) {
          return jsonResponse(
            { error: 'very_long_unbroken_error_token_without_spaces_1234567890' },
            503,
          );
        }
        return jsonResponse(makeTargetsState({ ready: false }));
      }
      return jsonResponse({});
    }) as typeof fetch;

    try {
      render(
        <AppProvider initialPage="targets">
          <TargetsPage />
        </AppProvider>,
      );

      // !state.ready 展示 targets.unready_hint 英文回退而非 targets.connection_hint
      await waitFor(() => {
        expect(screen.getByText('Reload the backend configuration to start editing.')).toBeTruthy();
      });

      // Reload 成功后再次触发静默刷新失败，核验 RefreshErrorBanner 的 role="alert" 与 break-words
      fireEvent.click(screen.getAllByRole('button', { name: 'Reload' })[0]);
      await waitFor(() => {
        expect(screen.getByTestId('targets-matrix')).toBeTruthy();
      });

      failSilentGet = true;
      await act(async () => {
        wails.emit('settings:history', { action: 'resync', revision: 120 });
        await Promise.resolve();
      });
      const staleBanner = await screen.findByTestId('targets-stale-banner');
      expect(staleBanner.getAttribute('role')).toBe('alert');
      expect(staleBanner.innerHTML).toContain('break-words');
      expect(staleBanner.innerHTML).not.toContain('truncate');
      expect(within(staleBanner).getByRole('button', { name: 'Copy details' })).toBeTruthy();
    } finally {
      wails.uninstall();
    }
  });

  it('isolates 5Hz countdown ticks inside PreviewCountdownBar without re-rendering TargetsPreviewCard parent', () => {
    vi.useFakeTimers();
    try {
      const baseNow = new Date('2026-01-01T00:00:00.000Z').getTime();
      vi.setSystemTime(baseNow);

      const preview = {
        active: true,
        pending: false,
        unknown: false,
        session_id: 'pv-1',
        status: {
          session_id: 'pv-1',
          target_id: 'tgt-1',
          state: 'running' as const,
          phase: 'holding' as const,
          started_at: new Date(baseNow).toISOString(),
          hold_until: new Date(baseNow + 5000).toISOString(),
          displays: [],
        },
      };
      const displayNames = new Map<string, string>();
      const targetNames = new Map<string, string>([['tgt-1', 'MacBook']]);
      const onQuery = vi.fn();

      let parentRenders = 0;

      render(
        <AppProvider initialPage="targets">
          <TargetsPreviewParentProbe
            onRender={() => {
              parentRenders += 1;
            }}
            preview={preview}
            displayNames={displayNames}
            targetNames={targetNames}
            querying={false}
            onQuery={onQuery}
          />
        </AppProvider>,
      );

      const beforeTicks = parentRenders;
      const countdown = screen.getByTestId('preview-countdown');
      expect(countdown.textContent).toContain('5s');

      // 推进 10 次 200ms（2 秒）：倒计时叶组件更新，父卡绝不随之 5Hz 重绘
      act(() => {
        vi.advanceTimersByTime(2000);
      });
      expect(countdown.textContent).toContain('3s');
      expect(parentRenders).toBe(beforeTicks);
    } finally {
      vi.useRealTimers();
    }
  });
});
