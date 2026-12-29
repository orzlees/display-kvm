import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { ApiError, api } from '../../lib/api';
import { DESKTOP_EVENTS, ensureWailsRuntime, type ResyncReason } from '../../lib/events';
import type { BootstrapResponse, WorkbenchResponse } from '../../types/api';
import {
  AppProvider,
  useApp,
  useDaemon,
  useI18n,
  useNavigation,
  useNavigationGuardUI,
  useTheme,
  useToastActions,
  useToastState,
  useUnsavedDraftGuard,
} from '../AppContext';
import { useDaemonActions } from '../DaemonContext';

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  private listeners = new Map<string, Set<(ev: MessageEvent) => void>>();
  onerror: ((ev: Event) => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (ev: MessageEvent) => void) {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: (ev: MessageEvent) => void) {
    this.listeners.get(type)?.delete(listener);
  }

  emit(type: string, data: unknown) {
    const event = { data: typeof data === 'string' ? data : JSON.stringify(data) } as MessageEvent;
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event);
    }
  }

  triggerError() {
    this.onerror?.(new Event('error'));
  }

  close() {
    this.closed = true;
  }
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

function createMockBootstrap(overrides?: Partial<BootstrapResponse>): BootstrapResponse {
  const base: BootstrapResponse = {
    token: 'tok-isolation',
    platform: 'darwin',
    theme: 'light',
    language: {
      preference: 'zh-CN',
      locale: 'zh-CN',
      revision: 1,
      supported: ['zh-CN', 'en'],
    },
    i18n: {
      preference: 'zh-CN',
      locale: 'zh-CN',
      revision: 1,
      messages: {
        'nav.workbench': '工作台',
      },
    },
    daemon: {
      connected: true,
      connecting: false,
      busy: false,
      message: 'Service Online',
    },
    workbench: {
      view: {
        generation: 1,
        revision: 1,
        connected: true,
        connecting: false,
        busy: false,
        connectionMessage: 'Service Online',
        message: '',
        selection: {
          kind: 'display',
          displayID: 'd1',
          groupID: '',
          targetID: 't1',
          generation: 1,
        },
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
  return { ...base, ...overrides };
}

interface CounterProp {
  onRender: () => void;
}

function DaemonConsumer({ onRender }: CounterProp) {
  onRender();
  const { loading, daemon, platform } = useDaemon();
  return (
    <div data-testid="daemon-box">
      {loading ? 'loading' : `${platform}:${daemon.connected ? 'online' : 'offline'}`}
    </div>
  );
}

function I18nConsumer({ onRender }: CounterProp) {
  onRender();
  const { locale, t } = useI18n();
  return (
    <div data-testid="i18n-box">
      {locale}:{t('nav.workbench')}
    </div>
  );
}

function ThemeConsumer({ onRender }: CounterProp) {
  onRender();
  const { theme, resolvedTheme } = useTheme();
  return (
    <div data-testid="theme-box">
      {theme}:{resolvedTheme}
    </div>
  );
}

function NavigationConsumer({ onRender }: CounterProp) {
  onRender();
  const { activePage } = useNavigation();
  return <div data-testid="nav-box">{activePage}</div>;
}

function ToastTriggerConsumer({
  onRender,
  lastIdRef,
}: CounterProp & { lastIdRef: { current: string } }) {
  onRender();
  const { toast, dismissToast } = useToastActions();
  return (
    <div>
      <button
        type="button"
        data-testid="btn-add-toast"
        onClick={() => {
          lastIdRef.current = toast({ title: '保存成功', tone: 'success', duration: 0 });
        }}
      >
        Add
      </button>
      <button
        type="button"
        data-testid="btn-dismiss-toast"
        onClick={() => {
          dismissToast(lastIdRef.current);
        }}
      >
        Dismiss
      </button>
    </div>
  );
}

function ToastListConsumer({ onRender }: CounterProp) {
  onRender();
  const { toasts } = useToastState();
  return <div data-testid="toast-count">{toasts.length}</div>;
}

function TimedToastPanel({ onRender }: CounterProp) {
  onRender();
  const { toasts } = useToastState();
  const { toast } = useToastActions();
  return (
    <div>
      <span data-testid="auto-toast-count">{toasts.length}</span>
      <button
        type="button"
        data-testid="btn-timed-toast"
        onClick={() => toast({ title: '自动消失提示', duration: 1500 })}
      >
        Timed
      </button>
    </div>
  );
}

function NavControls() {
  const { activePage, navigate } = useNavigation();
  return (
    <div>
      <span data-testid="active-page">{activePage}</span>
      <button type="button" data-testid="go-settings" onClick={() => navigate('settings')}>
        Settings
      </button>
    </div>
  );
}

function LegacyAppConsumer() {
  const app = useApp();
  return (
    <div data-testid="legacy-summary">
      {app.activePage}|{app.locale}|{app.theme}|{app.daemon.connected ? 'on' : 'off'}
    </div>
  );
}

function DirtyGuardHarness() {
  const { activePage } = useNavigation();
  const { pendingGuard, cancelPendingGuard, discardAndProceed } = useNavigationGuardUI();
  useUnsavedDraftGuard({
    id: 'test-draft',
    dirty: true,
    label: '草稿设置',
    onSave: async () => true,
    onDiscard: () => {},
  });
  return (
    <div>
      <span data-testid="guard-active-page">{activePage}</span>
      <span data-testid="guard-pending">
        {pendingGuard
          ? `${pendingGuard.kind}:${pendingGuard.kind === 'page' ? pendingGuard.targetPage : 'action'}`
          : 'none'}
      </span>
      <button type="button" data-testid="guard-cancel" onClick={cancelPendingGuard}>
        Cancel
      </button>
      <button type="button" data-testid="guard-discard" onClick={discardAndProceed}>
        Discard
      </button>
    </div>
  );
}

function ActionsOnlyHarness({
  onRender,
  onResyncA,
  onResyncB,
}: {
  onRender: () => void;
  onResyncA: (reason: ResyncReason, revision?: number) => void;
  onResyncB: (reason: ResyncReason, revision?: number) => void;
}) {
  onRender();
  const { subscribeResync, setWorkbench } = useDaemonActions();
  return (
    <button
      type="button"
      data-testid="btn-bump-wb"
      onClick={() => {
        setWorkbench((prev) =>
          prev ? { ...prev, view: { ...prev.view, revision: prev.view.revision + 1 } } : prev,
        );
      }}
      ref={(el) => {
        if (!el || el.dataset.bound) return;
        el.dataset.bound = '1';
        subscribeResync(onResyncA);
        subscribeResync(onResyncB);
      }}
    >
      Bump
    </button>
  );
}

function RevReaderHarness() {
  const { workbench } = useDaemon();
  return <span data-testid="wb-rev">{workbench?.view.revision ?? 0}</span>;
}

function StartHarness({
  startRef,
}: {
  startRef: { current: (() => Promise<WorkbenchResponse | null>) | null };
}) {
  const { startDaemon } = useDaemonActions();
  const { toasts } = useToastState();
  startRef.current = () => startDaemon();
  return <div data-testid="toast-titles">{toasts.map((t) => t.title).join('|')}</div>;
}

function FocusHarness({ stopRef }: { stopRef: { current: (() => Promise<boolean>) | null } }) {
  const { daemon, workbench } = useDaemon();
  const { stopDaemon } = useDaemonActions();
  stopRef.current = () => stopDaemon({ silent: true });
  return (
    <div data-testid="focus-state">
      {daemon.connected ? 'online' : 'offline'}:{workbench?.view.revision ?? 0}
    </div>
  );
}

function LangHarness({
  switchRef,
}: {
  switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null };
}) {
  const { locale, t, setLanguage } = useI18n();
  const { hotkeys, workbench } = useDaemon();
  switchRef.current = setLanguage;
  return (
    <div data-testid="lang-sync">
      {locale}|{t('nav.workbench')}|{workbench?.view.summary}|{hotkeys.length}
    </div>
  );
}

function RetryHarness({ refreshRef }: { refreshRef: { current: (() => Promise<void>) | null } }) {
  const { refresh } = useDaemonActions();
  const { toasts } = useToastState();
  refreshRef.current = refresh;
  return (
    <div>
      {toasts.map((item) => (
        <div key={item.id}>
          <span>{item.title}</span>
          {item.action ? (
            <button type="button" data-testid="toast-retry" onClick={item.action.onClick}>
              {item.action.label}
            </button>
          ) : null}
        </div>
      ))}
    </div>
  );
}

function GuardProbe({
  navRef,
  guardRef,
}: {
  navRef: { current: ReturnType<typeof useNavigation> | null };
  guardRef: { current: ReturnType<typeof useNavigationGuardUI> | null };
}) {
  const nav = useNavigation();
  const guard = useNavigationGuardUI();
  navRef.current = nav;
  guardRef.current = guard;
  useUnsavedDraftGuard({
    id: 'settings-dirty',
    dirty: true,
    label: 'Settings',
    onSave: async () => true,
    onDiscard: () => {},
  });
  return <div data-testid="active-page">{nav.activePage}</div>;
}

function DaemonProbe({
  reloadRef,
  switchRef,
}: {
  reloadRef: { current: (() => Promise<void>) | null };
  switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null };
}) {
  const daemon = useDaemon();
  const { setLanguage } = useI18n();
  reloadRef.current = () => daemon.reloadBootstrap();
  switchRef.current = (lang) => setLanguage(lang);
  return (
    <div data-testid="daemon-probe">
      {String(daemon.loading)}|{String(daemon.reloading)}|{daemon.platform}
    </div>
  );
}

function ErrorProbe({
  switchRef,
}: {
  switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null };
}) {
  const { loading, error } = useDaemon();
  const { setLanguage } = useI18n();
  switchRef.current = (lang) => setLanguage(lang);
  return (
    <div data-testid="error-probe">
      {String(loading)}|{error ? error.message : 'none'}
    </div>
  );
}

function ThemeRaceProbe({
  setThemeRef,
}: {
  setThemeRef: { current: ((t: 'light' | 'dark' | 'system') => Promise<void>) | null };
}) {
  const { theme, setTheme } = useTheme();
  const { toasts } = useToastState();
  setThemeRef.current = setTheme;
  return (
    <div>
      <div data-testid="theme-race-val">{theme}</div>
      <div data-testid="theme-race-toasts">{toasts.length}</div>
      <div data-testid="theme-race-toast-tones">
        {toasts.map((item) => `${item.tone}:${item.title}`).join('|')}
      </div>
    </div>
  );
}

function UpdateEventProbe({ onStatus }: { onStatus: (status: string) => void }) {
  const { updateView, subscribeUpdate } = useDaemon();
  return (
    <div
      data-testid="update-probe"
      ref={(el) => {
        if (!el || el.dataset.bound) return;
        el.dataset.bound = '1';
        subscribeUpdate((payload) => {
          onStatus(payload.state.status);
        });
      }}
    >
      {updateView ? `${updateView.state.status}:${updateView.state.target_version ?? ''}` : 'none'}
    </div>
  );
}

function UpdateSyncProbe({
  onRestartSetter,
}: {
  onRestartSetter: (setter: (restarting: boolean) => void) => void;
}) {
  const { updateView, setApplyingUpdateRestart } = useDaemon();
  onRestartSetter(setApplyingUpdateRestart);
  return (
    <div data-testid="sync-probe">
      {updateView ? `${updateView.state.status}:${updateView.state.target_version ?? ''}` : 'none'}
    </div>
  );
}

describe('AppContext 职责拆分与 Toast 重渲染隔离', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
    window.history.replaceState({}, '', '/');
    FakeEventSource.instances = [];
    vi.stubGlobal('EventSource', FakeEventSource as unknown as typeof EventSource);
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap());
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    delete window._wails;
    delete window.wails;
  });

  it('触发与关闭 Toast 时，仅订阅其他状态或仅订阅 Toast 动作的组件额外渲染次数严格为 0', async () => {
    const counts = {
      daemon: 0,
      i18n: 0,
      theme: 0,
      navigation: 0,
      toastActions: 0,
      toastState: 0,
    };
    const lastIdRef = { current: '' };

    render(
      <AppProvider initialPage="workbench">
        <DaemonConsumer
          onRender={() => {
            counts.daemon += 1;
          }}
        />
        <I18nConsumer
          onRender={() => {
            counts.i18n += 1;
          }}
        />
        <ThemeConsumer
          onRender={() => {
            counts.theme += 1;
          }}
        />
        <NavigationConsumer
          onRender={() => {
            counts.navigation += 1;
          }}
        />
        <ToastTriggerConsumer
          lastIdRef={lastIdRef}
          onRender={() => {
            counts.toastActions += 1;
          }}
        />
        <ToastListConsumer
          onRender={() => {
            counts.toastState += 1;
          }}
        />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('daemon-box').textContent).toBe('darwin:online');
      expect(screen.getByTestId('i18n-box').textContent).toBe('zh-CN:工作台');
      expect(screen.getByTestId('theme-box').textContent).toBe('light:light');
    });

    const baseline = { ...counts };

    // 连续触发 2 次 Toast 并关闭 1 次
    fireEvent.click(screen.getByTestId('btn-add-toast'));
    expect(screen.getByTestId('toast-count').textContent).toBe('1');

    fireEvent.click(screen.getByTestId('btn-add-toast'));
    expect(screen.getByTestId('toast-count').textContent).toBe('2');

    fireEvent.click(screen.getByTestId('btn-dismiss-toast'));
    expect(screen.getByTestId('toast-count').textContent).toBe('1');

    // 只有 ToastState 消费者发生重渲染，其余 5 个消费者额外渲染次数严格为 0
    expect(counts.toastState - baseline.toastState).toBe(3);
    expect(counts.daemon - baseline.daemon).toBe(0);
    expect(counts.i18n - baseline.i18n).toBe(0);
    expect(counts.theme - baseline.theme).toBe(0);
    expect(counts.navigation - baseline.navigation).toBe(0);
    expect(counts.toastActions - baseline.toastActions).toBe(0);
  });

  it('Toast 定时自动消失时，其他状态消费者额外渲染次数仍为 0', async () => {
    let daemonRenders = 0;
    let i18nRenders = 0;
    let toastStateRenders = 0;

    render(
      <AppProvider initialPage="workbench">
        <DaemonConsumer
          onRender={() => {
            daemonRenders += 1;
          }}
        />
        <I18nConsumer
          onRender={() => {
            i18nRenders += 1;
          }}
        />
        <TimedToastPanel
          onRender={() => {
            toastStateRenders += 1;
          }}
        />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('daemon-box').textContent).toBe('darwin:online');
    });

    vi.useFakeTimers();

    const baseDaemon = daemonRenders;
    const baseI18n = i18nRenders;
    const baseToast = toastStateRenders;

    fireEvent.click(screen.getByTestId('btn-timed-toast'));
    expect(screen.getByTestId('auto-toast-count').textContent).toBe('1');

    act(() => {
      vi.advanceTimersByTime(1600);
    });
    expect(screen.getByTestId('auto-toast-count').textContent).toBe('0');

    expect(toastStateRenders - baseToast).toBe(2);
    expect(daemonRenders - baseDaemon).toBe(0);
    expect(i18nRenders - baseI18n).toBe(0);
  });

  it('导航切换与兼容聚合 Hook useApp 保持正确隔离与向后兼容', async () => {
    let daemonRenders = 0;
    let themeRenders = 0;

    render(
      <AppProvider initialPage="workbench">
        <DaemonConsumer
          onRender={() => {
            daemonRenders += 1;
          }}
        />
        <ThemeConsumer
          onRender={() => {
            themeRenders += 1;
          }}
        />
        <NavControls />
        <LegacyAppConsumer />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('daemon-box').textContent).toBe('darwin:online');
      expect(screen.getByTestId('legacy-summary').textContent).toBe('workbench|zh-CN|light|on');
    });

    const baseDaemon = daemonRenders;
    const baseTheme = themeRenders;

    fireEvent.click(screen.getByTestId('go-settings'));

    expect(screen.getByTestId('active-page').textContent).toBe('settings');
    expect(screen.getByTestId('legacy-summary').textContent).toBe('settings|zh-CN|light|on');
    expect(daemonRenders - baseDaemon).toBe(0);
    expect(themeRenders - baseTheme).toBe(0);
  });

  it('NavigationProvider 与 DaemonProvider 同时挂载回退 SSE 时全局 EventSource 构造次数严格为 1', async () => {
    render(
      <AppProvider initialPage="workbench">
        <NavControls />
        <DaemonConsumer onRender={() => {}} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
    });
    expect(FakeEventSource.instances[0].url).toBe('/api/v1/events');
  });

  it('desktop:navigate 负载 {"route":"/startup/"} 无脏草稿时切换至 settings', async () => {
    render(
      <AppProvider initialPage="workbench">
        <NavControls />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('active-page').textContent).toBe('workbench');
    });

    act(() => {
      window.dispatchEvent(
        new CustomEvent(DESKTOP_EVENTS.NAVIGATE, { detail: { route: '/startup/' } }),
      );
    });

    expect(screen.getByTestId('active-page').textContent).toBe('settings');
  });

  it('有脏草稿时 desktop:navigate 与 popstate 均弹出守卫拦截不直跳，取消后回滚原路径', async () => {
    render(
      <AppProvider initialPage="workbench">
        <DirtyGuardHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('guard-active-page').textContent).toBe('workbench');
    });

    // desktop:navigate 被脏草稿拦截
    act(() => {
      window.dispatchEvent(
        new CustomEvent(DESKTOP_EVENTS.NAVIGATE, { detail: { route: '/startup/' } }),
      );
    });
    expect(screen.getByTestId('guard-active-page').textContent).toBe('workbench');
    expect(screen.getByTestId('guard-pending').textContent).toBe('page:settings');

    fireEvent.click(screen.getByTestId('guard-cancel'));
    expect(screen.getByTestId('guard-pending').textContent).toBe('none');
    expect(screen.getByTestId('guard-active-page').textContent).toBe('workbench');

    // popstate 被脏草稿拦截，取消后 URL 回滚为 '/'
    act(() => {
      window.history.pushState({}, '', '/settings');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(screen.getByTestId('guard-active-page').textContent).toBe('workbench');
    expect(screen.getByTestId('guard-pending').textContent).toBe('page:settings');

    fireEvent.click(screen.getByTestId('guard-cancel'));
    expect(window.location.pathname).toBe('/');
    expect(screen.getByTestId('guard-active-page').textContent).toBe('workbench');

    // 再次触发并放弃草稿后允许跳转
    act(() => {
      window.dispatchEvent(
        new CustomEvent(DESKTOP_EVENTS.NAVIGATE, { detail: { route: '/startup/' } }),
      );
    });
    fireEvent.click(screen.getByTestId('guard-discard'));
    expect(screen.getByTestId('guard-active-page').textContent).toBe('settings');
  });

  it('settings:history 与 ready 经单连接 subscribeResync 多播通知多个订阅者，且 DaemonActionsContext 不随 workbench 更新重渲染', async () => {
    const receivedA: Array<{ reason: ResyncReason; revision?: number }> = [];
    const receivedB: Array<{ reason: ResyncReason; revision?: number }> = [];
    let actionRenders = 0;

    render(
      <AppProvider initialPage="workbench">
        <ActionsOnlyHarness
          onRender={() => {
            actionRenders += 1;
          }}
          onResyncA={(reason, revision) => receivedA.push({ reason, revision })}
          onResyncB={(reason, revision) => receivedB.push({ reason, revision })}
        />
        <RevReaderHarness />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('wb-rev').textContent).toBe('1');
      expect(FakeEventSource.instances).toHaveLength(1);
    });

    const baseActionRenders = actionRenders;
    fireEvent.click(screen.getByTestId('btn-bump-wb'));
    expect(screen.getByTestId('wb-rev').textContent).toBe('2');
    expect(actionRenders - baseActionRenders).toBe(0);

    const es = FakeEventSource.instances[0];
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(createMockBootstrap().workbench);

    act(() => {
      es.emit(DESKTOP_EVENTS.READY, { revision: 2 });
      es.emit(DESKTOP_EVENTS.SETTINGS_HISTORY, { action: 'save', revision: 3 });
      es.emit(DESKTOP_EVENTS.SETTINGS_HISTORY, { action: 'resync' });
    });

    const expected = [
      { reason: 'ready', revision: 2 },
      { reason: 'history', revision: 3 },
      { reason: 'overflow', revision: undefined },
    ];
    expect(receivedA).toEqual(expected);
    expect(receivedB).toEqual(expected);
  });

  it('SSE desktop:theme 缺少 systemDark 时不覆写既有主题解析值', async () => {
    const mq = {
      matches: true,
      media: '(prefers-color-scheme: dark)',
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(() => true),
    };
    vi.stubGlobal(
      'matchMedia',
      vi.fn(() => mq),
    );
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap({ theme: 'system' }));

    render(
      <AppProvider initialPage="workbench">
        <ThemeConsumer onRender={() => {}} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
      expect(screen.getByTestId('theme-box').textContent).toBe('system:dark');
    });

    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, { theme: 'system' });
    });
    expect(screen.getByTestId('theme-box').textContent).toBe('system:dark');

    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, {
        theme: 'system',
        effective: 'dark',
      });
    });
    expect(screen.getByTestId('theme-box').textContent).toBe('system:dark');

    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, {
        theme: 'system',
        systemDark: false,
      });
    });
    expect(screen.getByTestId('theme-box').textContent).toBe('system:light');
  });

  it('startDaemon 重入不返回强转伪对象且不弹成功提示', async () => {
    const pendingStart = createDeferred<WorkbenchResponse>();
    const startSpy = vi.spyOn(api, 'startDaemon').mockReturnValue(pendingStart.promise);
    const startRef: { current: (() => Promise<WorkbenchResponse | null>) | null } = {
      current: null,
    };
    let reentrantResult: WorkbenchResponse | null | undefined;

    render(
      <AppProvider initialPage="workbench">
        <StartHarness startRef={startRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
    });

    let firstPromise!: Promise<WorkbenchResponse | null>;
    await act(async () => {
      firstPromise = startRef.current?.() ?? Promise.resolve(null);
      reentrantResult = await (startRef.current?.() ?? Promise.resolve(null));
    });

    expect(reentrantResult).toBeNull();
    expect(startSpy).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('toast-titles').textContent).toBe('');

    // 返回未连接快照时亦不得弹出成功提示
    const offlineWb = createMockBootstrap().workbench;
    offlineWb.view.connected = false;
    await act(async () => {
      pendingStart.resolve(offlineWb);
      await firstPromise;
    });
    expect(screen.getByTestId('toast-titles').textContent).toBe('');
  });

  it('慢 focus 响应在 stopDaemon() 后返回或 view.revision 倒退时被丢弃', async () => {
    const slowFocus = createDeferred<WorkbenchResponse>();
    vi.spyOn(api, 'getWorkbench').mockReturnValue(slowFocus.promise);
    vi.spyOn(api, 'stopDaemon').mockResolvedValue({
      stopped: true,
      message: 'Service Offline',
      daemon: { connected: false, connecting: false, busy: false, message: 'Service Offline' },
    });

    const initialBoot = createMockBootstrap();
    initialBoot.workbench.view.revision = 5;
    vi.spyOn(api, 'bootstrap').mockResolvedValue(initialBoot);

    const stopRef: { current: (() => Promise<boolean>) | null } = { current: null };

    render(
      <AppProvider initialPage="workbench">
        <FocusHarness stopRef={stopRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('focus-state').textContent).toBe('online:5');
      expect(FakeEventSource.instances).toHaveLength(1);
    });

    // SSE 推送 revision 倒退快照应被丢弃
    const staleWb = createMockBootstrap().workbench;
    staleWb.view.revision = 2;
    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.STATE, staleWb);
    });
    expect(screen.getByTestId('focus-state').textContent).toBe('online:5');

    // 先触发慢 focus 请求，再执行 stopDaemon 切离线，最后返回慢 focus 在线响应应被丢弃
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await act(async () => {
      await stopRef.current?.();
    });
    expect(screen.getByTestId('focus-state').textContent).toBe('offline:5');

    const staleOnlineWb = createMockBootstrap().workbench;
    staleOnlineWb.view.connected = true;
    staleOnlineWb.view.revision = 9;
    await act(async () => {
      slowFocus.resolve(staleOnlineWb);
      await Promise.resolve();
    });
    expect(screen.getByTestId('focus-state').textContent).toBe('offline:5');
  });

  it('语言切换强制拉取 bootstrap 并同步 workbench 与 hotkeys，乱序旧响应被丢弃', async () => {
    const firstBoot = createDeferred<BootstrapResponse>();
    const secondBoot = createDeferred<BootstrapResponse>();
    const updateSpy = vi.spyOn(api, 'updateSettings').mockResolvedValue({
      revision: 2,
      version: '1',
      loaded: true,
      uncertain: false,
      file_unknown: false,
      theme: 'light',
      language: 'en',
      config_path: '',
      active_config_path: '',
      config_known: true,
      profile_exists: true,
      unsaved_document: false,
      document_available: true,
      service: { supported: false, known: true, enabled: false },
      desktop: { supported: false, known: true, enabled: false },
      can_pick: false,
      can_save_file: true,
      can_save: true,
    });
    const bootstrapSpy = vi
      .spyOn(api, 'bootstrap')
      .mockResolvedValueOnce(createMockBootstrap())
      .mockImplementationOnce(() => firstBoot.promise)
      .mockImplementationOnce(() => secondBoot.promise);

    const switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <LangHarness switchRef={switchRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('lang-sync').textContent).toBe('zh-CN|工作台||0');
    });

    let p1!: Promise<void>;
    let p2!: Promise<void>;
    await act(async () => {
      p1 = switchRef.current?.('zh-CN') ?? Promise.resolve();
      await Promise.resolve();
    });
    expect(bootstrapSpy).toHaveBeenCalledTimes(2);
    expect(bootstrapSpy).toHaveBeenNthCalledWith(2, { force: true });

    await act(async () => {
      p2 = switchRef.current?.('en') ?? Promise.resolve();
      await Promise.resolve();
    });
    expect(updateSpy).toHaveBeenCalledTimes(2);
    expect(bootstrapSpy).toHaveBeenCalledTimes(3);
    expect(bootstrapSpy).toHaveBeenNthCalledWith(3, { force: true });

    const newBoot = createMockBootstrap({
      language: { preference: 'en', locale: 'en', revision: 3, supported: ['zh-CN', 'en'] },
      i18n: {
        preference: 'en',
        locale: 'en',
        revision: 3,
        messages: { 'nav.workbench': 'Workbench' },
      },
      hotkeys: [{ id: 'hk1', accelerator: 'Cmd+1', enabled: true, state: 'active' }],
    });
    newBoot.workbench.view.summary = 'English Ready';

    await act(async () => {
      secondBoot.resolve(newBoot);
      await p2;
    });
    expect(screen.getByTestId('lang-sync').textContent).toBe('en|Workbench|English Ready|1');
    expect(document.documentElement.lang).toBe('en');
    expect(window.localStorage.getItem('displaykvm-locale')).toBe('en');

    // 旧请求后返回不得覆写新语言与工作台
    const oldBoot = createMockBootstrap({
      language: { preference: 'zh-CN', locale: 'zh-CN', revision: 2, supported: ['zh-CN', 'en'] },
      i18n: {
        preference: 'zh-CN',
        locale: 'zh-CN',
        revision: 2,
        messages: { 'nav.workbench': '旧工作台' },
      },
    });
    oldBoot.workbench.view.summary = 'Stale';

    await act(async () => {
      firstBoot.resolve(oldBoot);
      await p1;
    });
    expect(screen.getByTestId('lang-sync').textContent).toBe('en|Workbench|English Ready|1');
  });

  it('409 retryable:true 错误在 Toast 中附带重试动作按钮', async () => {
    vi.spyOn(api, 'refresh')
      .mockRejectedValueOnce(
        new ApiError(409, { code: 'invalid_request', error: 'Device busy', retryable: true }),
      )
      .mockResolvedValueOnce(createMockBootstrap().workbench);

    const refreshRef: { current: (() => Promise<void>) | null } = { current: null };

    render(
      <AppProvider initialPage="workbench">
        <RetryHarness refreshRef={refreshRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
    });

    await act(async () => {
      await expect(refreshRef.current?.()).rejects.toThrow('Device busy');
    });

    expect(screen.getByTestId('toast-retry').textContent).toBe('Retry');
    await act(async () => {
      fireEvent.click(screen.getByTestId('toast-retry'));
    });
    expect(api.refresh).toHaveBeenCalledTimes(2);
  });

  it('ensureWailsRuntime 探测失败后清缓存允许后续重试', async () => {
    window._wails = { environment: { OS: 'darwin' } };
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockRejectedValueOnce(new Error('transient'))
      .mockResolvedValueOnce(
        new Response('', { status: 404, headers: { 'content-type': 'text/plain' } }),
      );
    vi.stubGlobal('fetch', fetchMock);

    const first = await ensureWailsRuntime();
    const second = await ensureWailsRuntime();
    expect(first).toBe(false);
    expect(second).toBe(false);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('Wails 原生通道订阅 settings:history 并经 subscribeResync 透传，且过期词典不污染 localStorage', async () => {
    const wailsListeners = new Map<string, (ev: { name: string; data: unknown }) => void>();
    window.wails = {
      Events: {
        On: vi.fn((name, cb) => {
          wailsListeners.set(name, cb as (ev: { name: string; data: unknown }) => void);
          return () => {
            wailsListeners.delete(name);
          };
        }),
      },
    };

    const resyncEvents: Array<{ reason: ResyncReason; revision?: number }> = [];
    render(
      <AppProvider initialPage="workbench">
        <ActionsOnlyHarness
          onRender={() => {}}
          onResyncA={(reason, revision) => resyncEvents.push({ reason, revision })}
          onResyncB={() => {}}
        />
        <I18nConsumer onRender={() => {}} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('i18n-box').textContent).toBe('zh-CN:工作台');
    });
    expect(FakeEventSource.instances).toHaveLength(0);
    expect(window.localStorage.getItem('displaykvm-locale')).toBe('zh-CN');

    act(() => {
      wailsListeners.get(DESKTOP_EVENTS.SETTINGS_HISTORY)?.({
        name: DESKTOP_EVENTS.SETTINGS_HISTORY,
        data: { action: 'save', revision: 7 },
      });
      wailsListeners.get(DESKTOP_EVENTS.SETTINGS_HISTORY)?.({
        name: DESKTOP_EVENTS.SETTINGS_HISTORY,
        data: { action: 'resync' },
      });
    });
    expect(resyncEvents).toEqual([
      { reason: 'history', revision: 7 },
      { reason: 'overflow', revision: undefined },
    ]);

    // 先接收 revision=3 的 en 词典，再收到过期 revision=2 的 zh-CN 词典时不得污染 localStorage
    act(() => {
      wailsListeners.get(DESKTOP_EVENTS.LANGUAGE)?.({
        name: DESKTOP_EVENTS.LANGUAGE,
        data: {
          preference: 'en',
          locale: 'en',
          revision: 3,
          messages: { 'nav.workbench': 'Workbench' },
        },
      });
    });
    expect(window.localStorage.getItem('displaykvm-locale')).toBe('en');

    act(() => {
      wailsListeners.get(DESKTOP_EVENTS.LANGUAGE)?.({
        name: DESKTOP_EVENTS.LANGUAGE,
        data: {
          preference: 'zh-CN',
          locale: 'zh-CN',
          revision: 2,
          messages: { 'nav.workbench': '旧工作台' },
        },
      });
    });
    expect(screen.getByTestId('i18n-box').textContent).toBe('en:Workbench');
    expect(window.localStorage.getItem('displaykvm-locale')).toBe('en');
  });

  it('useSyncedBaseline 在 dirty=true 时静默更新基线而不覆写本地草稿，并覆盖保存回流、dismissRemoteUpdate 与编辑回等于基线消警', () => {
    const { result, rerender } = renderHook(
      ({ remote, dirty }: { remote: { name: string }; dirty?: boolean }) =>
        useSyncedBaseline({ remote, dirty }),
      {
        initialProps: {
          remote: { name: 'A' },
          dirty: false,
        } as { remote: { name: string }; dirty?: boolean },
      },
    );

    act(() => {
      result.current.setDraft({ name: 'Local Edit' });
    });

    rerender({ remote: { name: 'Remote B' }, dirty: true });
    expect(result.current.baseline).toEqual({ name: 'Remote B' });
    expect(result.current.draft).toEqual({ name: 'Local Edit' });
    expect(result.current.remoteUpdated).toBe(true);
    expect(result.current.isDirty).toBe(true);

    // 1. 异值冲突后调用 dismissRemoteUpdate()：仅消除提示，保留本地草稿
    act(() => {
      result.current.dismissRemoteUpdate();
    });
    expect(result.current.remoteUpdated).toBe(false);
    expect(result.current.draft).toEqual({ name: 'Local Edit' });
    expect(result.current.baseline).toEqual({ name: 'Remote B' });

    act(() => {
      result.current.acceptRemote();
    });
    expect(result.current.draft).toEqual({ name: 'Remote B' });
    expect(result.current.remoteUpdated).toBe(false);

    // 2. 本地保存回流收敛：remote 更新为与草稿相等值时同步基线并自动消警（isDirty === false）
    rerender({ remote: { name: 'Remote B' }, dirty: undefined });
    act(() => {
      result.current.setDraft({ name: 'Saved C' });
    });
    expect(result.current.isDirty).toBe(true);
    rerender({ remote: { name: 'Saved C' }, dirty: undefined });
    expect(result.current.baseline).toEqual({ name: 'Saved C' });
    expect(result.current.draft).toEqual({ name: 'Saved C' });
    expect(result.current.remoteUpdated).toBe(false);
    expect(result.current.isDirty).toBe(false);

    // 3. 远端更新产生冲突后，本地草稿编辑回等于基线时自动消警
    act(() => {
      result.current.setDraft({ name: 'Draft D' });
    });
    rerender({ remote: { name: 'Remote E' }, dirty: undefined });
    expect(result.current.remoteUpdated).toBe(true);
    expect(result.current.isDirty).toBe(true);
    act(() => {
      result.current.setDraft({ name: 'Remote E' });
    });
    expect(result.current.isDirty).toBe(false);
    expect(result.current.remoteUpdated).toBe(false);

    // 4. 非受控干净状态下 remote 变化必须自动同步 draft 且不误报冲突
    rerender({ remote: { name: 'Remote F' }, dirty: undefined });
    expect(result.current.baseline).toEqual({ name: 'Remote F' });
    expect(result.current.draft).toEqual({ name: 'Remote F' });
    expect(result.current.isDirty).toBe(false);
    expect(result.current.remoteUpdated).toBe(false);

    // 5. 受控模式 dirty=true 触发 remoteUpdated=true 后，仅将 dirty 切回 false 自动消警
    rerender({ remote: { name: 'Remote F' }, dirty: true });
    rerender({ remote: { name: 'Remote G' }, dirty: true });
    expect(result.current.remoteUpdated).toBe(true);
    rerender({ remote: { name: 'Remote G' }, dirty: false });
    expect(result.current.isDirty).toBe(false);
    expect(result.current.remoteUpdated).toBe(false);
  });

  it('popstate 守卫弹窗挂起期间触发二次非 popstate 导航仍保留回滚路径，前进回原页则撤销守卫', async () => {
    window.history.replaceState({ page: 'settings' }, '', '/settings');
    const navRef: { current: ReturnType<typeof useNavigation> | null } = { current: null };
    const guardRef: { current: ReturnType<typeof useNavigationGuardUI> | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="settings">
        <GuardProbe navRef={navRef} guardRef={guardRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('active-page').textContent).toBe('settings');
    });

    // 浏览器后退至 /workbench，触发 popstate 守卫并记录 rollbackPath = /settings
    act(() => {
      window.history.pushState({ page: 'workbench' }, '', '/workbench');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(guardRef.current?.pendingGuard).toMatchObject({
      kind: 'page',
      targetPage: 'workbench',
    });

    // 弹窗挂起期间触发二次非 popstate 导航（displays），不得清空 rollbackPath
    act(() => {
      navRef.current?.navigate('displays');
    });
    expect(guardRef.current?.pendingGuard).toMatchObject({
      kind: 'page',
      targetPage: 'displays',
    });

    // 触发 requestGuardedAction 亦不得丢失 rollbackPath
    const action = vi.fn();
    act(() => {
      navRef.current?.requestGuardedAction(action);
    });
    expect(guardRef.current?.pendingGuard?.kind).toBe('action');

    // 点击取消后地址栏必须回滚至 /settings
    act(() => {
      guardRef.current?.cancelPendingGuard();
    });
    expect(window.location.pathname).toBe('/settings');
    expect(guardRef.current?.pendingGuard).toBeNull();
    expect(action).not.toHaveBeenCalled();

    // 再次后退挂起页面守卫后，浏览器前进回到当前活动页（/settings）应自动撤销守卫
    act(() => {
      window.history.pushState({ page: 'workbench' }, '', '/workbench');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(guardRef.current?.pendingGuard).toMatchObject({
      kind: 'page',
      targetPage: 'workbench',
    });
    act(() => {
      window.history.pushState({ page: 'settings' }, '', '/settings');
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(guardRef.current?.pendingGuard).toBeNull();
  });

  it('registerBootstrapListener 作废在途 bootstrap 时同步清除 loading/reloading，且 unknown 平台不覆盖既有推断平台', async () => {
    const initialBoot = createMockBootstrap({ platform: 'darwin' });
    const stalledReload = createDeferred<BootstrapResponse>();
    const langBoot = createMockBootstrap({
      platform: 'unknown',
      language: { preference: 'en', locale: 'en', revision: 2, supported: ['zh-CN', 'en'] },
      i18n: {
        preference: 'en',
        locale: 'en',
        revision: 2,
        messages: { 'nav.workbench': 'Workbench' },
      },
    });

    vi.spyOn(api, 'bootstrap')
      .mockResolvedValueOnce(initialBoot)
      .mockImplementationOnce(() => stalledReload.promise)
      .mockResolvedValueOnce(langBoot);
    vi.spyOn(api, 'updateSettings').mockResolvedValue({
      revision: 2,
      version: '1',
      loaded: true,
      uncertain: false,
      file_unknown: false,
      theme: 'light',
      language: 'en',
      config_path: '',
      active_config_path: '',
      config_known: true,
      profile_exists: true,
      unsaved_document: false,
      document_available: true,
      service: { supported: false, known: true, enabled: false },
      desktop: { supported: false, known: true, enabled: false },
      can_pick: false,
      can_save_file: true,
      can_save: true,
    });

    const reloadRef: { current: (() => Promise<void>) | null } = { current: null };
    const switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <DaemonProbe reloadRef={reloadRef} switchRef={switchRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('daemon-probe').textContent).toBe('false|false|darwin');
    });

    // 发起卡住的 reloadBootstrap 进入 reloading=true
    let pendingReload!: Promise<void>;
    act(() => {
      pendingReload = reloadRef.current?.() ?? Promise.resolve();
    });
    expect(screen.getByTestId('daemon-probe').textContent).toBe('false|true|darwin');

    // 语言切换完成并触发 registerBootstrapListener：作废旧 reload，同步清零 reloading，且 unknown 不覆写 darwin
    await act(async () => {
      await switchRef.current?.('en');
    });
    expect(screen.getByTestId('daemon-probe').textContent).toBe('false|false|darwin');

    // 旧 reload 即使晚到结束也不得造成异常或覆盖状态
    await act(async () => {
      stalledReload.resolve(createMockBootstrap({ platform: 'linux' }));
      await pendingReload;
    });
    expect(screen.getByTestId('daemon-probe').textContent).toBe('false|false|darwin');
  });

  it('首屏 reloadBootstrap 失败后经语言强刷恢复时同步清零 error', async () => {
    const recoveredBoot = createMockBootstrap({
      language: { preference: 'en', locale: 'en', revision: 2, supported: ['zh-CN', 'en'] },
      i18n: {
        preference: 'en',
        locale: 'en',
        revision: 2,
        messages: { 'nav.workbench': 'Workbench' },
      },
    });
    vi.spyOn(api, 'bootstrap')
      .mockRejectedValueOnce(new Error('Initial boot failed'))
      .mockResolvedValueOnce(recoveredBoot);
    vi.spyOn(api, 'updateSettings').mockResolvedValue({
      revision: 2,
      version: '1',
      loaded: true,
      uncertain: false,
      file_unknown: false,
      theme: 'light',
      language: 'en',
      config_path: '',
      active_config_path: '',
      config_known: true,
      profile_exists: true,
      unsaved_document: false,
      document_available: true,
      service: { supported: false, known: true, enabled: false },
      desktop: { supported: false, known: true, enabled: false },
      can_pick: false,
      can_save_file: true,
      can_save: true,
    });

    const switchRef: { current: ((lang: 'zh-CN' | 'en') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <ErrorProbe switchRef={switchRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('error-probe').textContent).toBe('false|Initial boot failed');
    });

    await act(async () => {
      await switchRef.current?.('en');
    });

    expect(screen.getByTestId('error-probe').textContent).toBe('false|none');
  });

  it('ThemeContext 并发快切主题时旧慢请求失败不得回滚覆盖最新主题', async () => {
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap());

    let rejectFirst!: (err: Error) => void;
    let resolveSecond!: () => void;
    let callCount = 0;
    vi.spyOn(api, 'updateSettings').mockImplementation(() => {
      callCount += 1;
      if (callCount === 1) {
        return new Promise((_, reject) => {
          rejectFirst = reject;
        });
      }
      return new Promise((resolve) => {
        resolveSecond = () =>
          resolve({
            revision: 2,
            version: '1',
            loaded: true,
            uncertain: false,
            file_unknown: false,
            theme: 'light',
            language: 'zh-CN',
            config_path: '',
            active_config_path: '',
            config_known: true,
            profile_exists: true,
            unsaved_document: false,
            document_available: true,
            service: { supported: false, known: true, enabled: false },
            desktop: { supported: false, known: true, enabled: false },
            can_pick: false,
            can_save_file: true,
            can_save: true,
          });
      });
    });

    const setThemeRef: { current: ((t: 'light' | 'dark' | 'system') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <ThemeRaceProbe setThemeRef={setThemeRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
    });

    // 连续快切 dark（慢失败）-> light（快成功）
    let firstPromise!: Promise<void>;
    let secondPromise!: Promise<void>;
    act(() => {
      firstPromise = setThemeRef.current?.('dark').catch(() => {}) ?? Promise.resolve();
      secondPromise = setThemeRef.current?.('light') ?? Promise.resolve();
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    await act(async () => {
      resolveSecond();
      await secondPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    // 旧的 dark 请求晚到失败：序号过期，严禁回滚覆盖已生效的 light，且严禁弹出误导性红色 Toast
    await act(async () => {
      rejectFirst(new Error('stale dark save failed'));
      await firstPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(screen.getByTestId('theme-race-toasts').textContent).toBe('0');
  });

  it('ThemeContext 快切主题伴随 desktop:theme 广播时不闪烁，且最新请求失败回滚到已提交基线并弹红色 Toast', async () => {
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap({ theme: 'system' }));

    const firstSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    const secondSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    let callCount = 0;
    vi.spyOn(api, 'updateSettings').mockImplementation(() => {
      callCount += 1;
      return callCount === 1 ? firstSave.promise : secondSave.promise;
    });

    const setThemeRef: { current: ((t: 'light' | 'dark' | 'system') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <ThemeRaceProbe setThemeRef={setThemeRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
      expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
    });

    // 连续快切 #1 dark -> #2 light
    let firstPromise!: Promise<void>;
    let secondPromise!: Promise<void>;
    act(() => {
      firstPromise = setThemeRef.current?.('dark') ?? Promise.resolve();
      secondPromise = setThemeRef.current?.('light') ?? Promise.resolve();
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');
    expect(document.documentElement.dataset.theme).toBe('light');

    // #1 落盘成功并伴随服务端广播 desktop:theme('dark')，此时 #2 仍在途：不得闪烁回 dark
    await act(async () => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, { theme: 'dark' });
      firstSave.resolve({
        revision: 2,
        version: '1',
        loaded: true,
        uncertain: false,
        file_unknown: false,
        theme: 'dark',
        language: 'zh-CN',
        config_path: '',
        active_config_path: '',
        config_known: true,
        profile_exists: true,
        unsaved_document: false,
        document_available: true,
        service: { supported: false, known: true, enabled: false },
        desktop: { supported: false, known: true, enabled: false },
        can_pick: false,
        can_save_file: true,
        can_save: true,
      });
      await firstPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(screen.getByTestId('theme-race-toasts').textContent).toBe('0');

    // #2 失败：必须回滚到服务端已提交的 'dark'（而非初始 'system'），且弹出红色错误 Toast
    let secondErr: unknown;
    await act(async () => {
      secondSave.reject(new Error('light save failed'));
      try {
        await secondPromise;
      } catch (err) {
        secondErr = err;
      }
    });
    expect(secondErr).toBeInstanceOf(ApiError);
    expect(screen.getByTestId('theme-race-val').textContent).toBe('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(screen.getByTestId('theme-race-toasts').textContent).toBe('1');
    expect(screen.getByTestId('theme-race-toast-tones').textContent).toBe(
      'danger:light save failed',
    );

    // 全部在途请求结算后，外部 desktop:theme 广播恢复常规同步
    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, { theme: 'system' });
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
  });

  it('ThemeContext 乱序场景 A：#1 挂起、#2 先成功后收到外部 desktop:theme，#1 晚到失败归零后收敛至外部主题且不弹 Toast', async () => {
    const mq = {
      matches: true,
      media: '(prefers-color-scheme: dark)',
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(() => true),
    };
    vi.stubGlobal(
      'matchMedia',
      vi.fn(() => mq),
    );
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap({ theme: 'light' }));

    const firstSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    const secondSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    let callCount = 0;
    vi.spyOn(api, 'updateSettings').mockImplementation(() => {
      callCount += 1;
      return callCount === 1 ? firstSave.promise : secondSave.promise;
    });

    const setThemeRef: { current: ((t: 'light' | 'dark' | 'system') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <ThemeRaceProbe setThemeRef={setThemeRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
      expect(screen.getByTestId('theme-race-val').textContent).toBe('light');
    });

    // #1 dark（慢失败）与 #2 light（快成功）并发在途
    let firstPromise!: Promise<void>;
    let secondPromise!: Promise<void>;
    act(() => {
      firstPromise = setThemeRef.current?.('dark').catch(() => {}) ?? Promise.resolve();
      secondPromise = setThemeRef.current?.('light') ?? Promise.resolve();
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    // #2 先成功，但 #1 仍在途（inFlightCount === 1）
    await act(async () => {
      secondSave.resolve({
        revision: 2,
        version: '1',
        loaded: true,
        uncertain: false,
        file_unknown: false,
        theme: 'light',
        language: 'zh-CN',
        config_path: '',
        active_config_path: '',
        config_known: true,
        profile_exists: true,
        unsaved_document: false,
        document_available: true,
        service: { supported: false, known: true, enabled: false },
        desktop: { supported: false, known: true, enabled: false },
        can_pick: false,
        can_save_file: true,
        can_save: true,
      });
      await secondPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    // 期间收到外部 desktop:theme('system') 广播：因 #1 仍在途仅刷新 committed 基线
    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, { theme: 'system' });
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    // #1 晚到失败，inFlightCount 归零 -> 稳态收敛到外部主题 'system'（matchMedia dark => dataset.theme='dark'），且无误导性红色 Toast
    await act(async () => {
      firstSave.reject(new Error('stale dark save failed'));
      await firstPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(window.localStorage.getItem('displaykvm-theme')).toBe('system');
    expect(screen.getByTestId('theme-race-toasts').textContent).toBe('0');
  });

  it('ThemeContext 乱序场景 B：#1 挂起、#2 先失败回滚后，#1 成功伴随 desktop:theme 广播归零后收敛至 #1 主题', async () => {
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap({ theme: 'system' }));

    const firstSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    const secondSave = createDeferred<Awaited<ReturnType<typeof api.updateSettings>>>();
    let callCount = 0;
    vi.spyOn(api, 'updateSettings').mockImplementation(() => {
      callCount += 1;
      return callCount === 1 ? firstSave.promise : secondSave.promise;
    });

    const setThemeRef: { current: ((t: 'light' | 'dark' | 'system') => Promise<void>) | null } = {
      current: null,
    };

    render(
      <AppProvider initialPage="workbench">
        <ThemeRaceProbe setThemeRef={setThemeRef} />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
      expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
    });

    // #1 dark（慢成功）与 #2 light（快失败）并发在途
    let firstPromise!: Promise<void>;
    let secondPromise!: Promise<void>;
    act(() => {
      firstPromise = setThemeRef.current?.('dark') ?? Promise.resolve();
      secondPromise = setThemeRef.current?.('light') ?? Promise.resolve();
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('light');

    // #2 先失败：回滚至旧 committed('system') 并弹出红色 Toast（此时 #1 仍在途）
    let secondErr: unknown;
    await act(async () => {
      secondSave.reject(new Error('light rejected'));
      try {
        await secondPromise;
      } catch (err) {
        secondErr = err;
      }
    });
    expect(secondErr).toBeInstanceOf(ApiError);
    expect(screen.getByTestId('theme-race-val').textContent).toBe('system');
    expect(screen.getByTestId('theme-race-toasts').textContent).toBe('1');
    expect(screen.getByTestId('theme-race-toast-tones').textContent).toBe('danger:light rejected');

    // 随后 #1 在服务端成功落盘并伴随 desktop:theme('dark') 广播 -> inFlightCount 归零后稳态收敛至 'dark'
    await act(async () => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.THEME, { theme: 'dark' });
      firstSave.resolve({
        revision: 2,
        version: '1',
        loaded: true,
        uncertain: false,
        file_unknown: false,
        theme: 'dark',
        language: 'zh-CN',
        config_path: '',
        active_config_path: '',
        config_known: true,
        profile_exists: true,
        unsaved_document: false,
        document_available: true,
        service: { supported: false, known: true, enabled: false },
        desktop: { supported: false, known: true, enabled: false },
        can_pick: false,
        can_save_file: true,
        can_save: true,
      });
      await firstPromise;
    });
    expect(screen.getByTestId('theme-race-val').textContent).toBe('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(window.localStorage.getItem('displaykvm-theme')).toBe('dark');
  });

  it('desktop:update 经全局唯一 EventSource 透传至 DaemonContext 且 EventSource 构造次数严格为 1', async () => {
    const receivedStatuses: string[] = [];

    render(
      <AppProvider initialPage="workbench">
        <UpdateEventProbe
          onStatus={(status) => {
            receivedStatuses.push(status);
          }}
        />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
    });

    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.UPDATE, {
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
        state: {
          schema_version: 1,
          status: 'available',
          target_version: 'v1.2.0',
        },
        effective_auto_install: true,
        can_apply_restart: false,
      });
    });

    expect(screen.getByTestId('update-probe').textContent).toBe('available:v1.2.0');
    expect(receivedStatuses).toEqual(['available']);
    expect(FakeEventSource.instances).toHaveLength(1);
  });

  it('DaemonProvider 全局托管 daemon.connected 恢复补拉、focus/visibilitychange 节流补拉与重启态立即停轮询', async () => {
    let nextStatus: 'idle' | 'staging' | 'available' | 'staged_pending_restart' = 'idle';
    let capturedRestartSetter: ((restarting: boolean) => void) | null = null;
    const abortedSignals: boolean[] = [];

    const makeView = (status: typeof nextStatus, targetVersion = '') => ({
      desktop_version: 'v1.0.0',
      daemon_connected: true,
      manager_source: 'daemon' as const,
      topology: 'macos-app' as const,
      trusted_key_ids: ['k1'],
      busy_for_restart: false,
      config: {
        auto_check: true,
        auto_install: true,
        include_prerelease: false,
        check_interval_days: 1,
      },
      state: { schema_version: 1, status, target_version: targetVersion },
      effective_auto_install: true,
      can_apply_restart: status === 'staged_pending_restart',
    });

    // 首次 bootstrap 以离线态启动，随后经 SSE 恢复连接
    const offlineBoot = createMockBootstrap();
    offlineBoot.daemon.connected = false;
    offlineBoot.workbench.view.connected = false;
    vi.spyOn(api, 'bootstrap').mockResolvedValue(offlineBoot);

    let pendingPollDeferred: ReturnType<typeof createDeferred<ReturnType<typeof makeView>>> | null =
      null;
    const getUpdateSpy = vi.spyOn(api, 'getUpdate').mockImplementation((signal?: AbortSignal) => {
      if (signal) {
        signal.addEventListener('abort', () => {
          abortedSignals.push(true);
        });
      }
      if (pendingPollDeferred) {
        return pendingPollDeferred.promise;
      }
      return Promise.resolve(makeView(nextStatus, nextStatus === 'idle' ? '' : 'v1.5.0'));
    });

    render(
      <AppProvider initialPage="workbench">
        <UpdateSyncProbe
          onRestartSetter={(setter) => {
            capturedRestartSetter = setter;
          }}
        />
      </AppProvider>,
    );

    await waitFor(() => {
      expect(FakeEventSource.instances).toHaveLength(1);
      expect(screen.getByTestId('sync-probe').textContent).toBe('idle:');
    });
    const callsAfterMount = getUpdateSpy.mock.calls.length;

    // 1. daemon.connected 由 false -> true 时自动补拉 GET /api/v1/update
    nextStatus = 'available';
    const onlineWb = createMockBootstrap().workbench;
    onlineWb.view.revision = 2;
    onlineWb.view.connected = true;
    await act(async () => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.STATE, onlineWb);
      await Promise.resolve();
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(getUpdateSpy.mock.calls.length).toBeGreaterThan(callsAfterMount);
      expect(screen.getByTestId('sync-probe').textContent).toBe('available:v1.5.0');
    });

    // 2. window focus 与 visibilitychange(visible) 节流补拉：5s 内连续触发只发 1 次，超 5s 后可再次触发
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-30T00:00:10Z'));
    const callsBeforeFocus = getUpdateSpy.mock.calls.length;
    nextStatus = 'staged_pending_restart';

    await act(async () => {
      window.dispatchEvent(new Event('focus'));
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        value: 'visible',
      });
      document.dispatchEvent(new Event('visibilitychange'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(getUpdateSpy.mock.calls.length).toBe(callsBeforeFocus + 1);
    expect(screen.getByTestId('sync-probe').textContent).toBe('staged_pending_restart:v1.5.0');

    // 5s 节流窗口内再次 focus 不触发
    vi.setSystemTime(new Date('2026-12-30T00:00:12Z'));
    await act(async () => {
      window.dispatchEvent(new Event('focus'));
      await Promise.resolve();
    });
    expect(getUpdateSpy.mock.calls.length).toBe(callsBeforeFocus + 1);

    // 超过 5s 后 visibilitychange(visible) 允许再次补拉
    vi.setSystemTime(new Date('2026-12-30T00:00:16Z'));
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(getUpdateSpy.mock.calls.length).toBe(callsBeforeFocus + 2);

    // 3. 活跃态轮询中进入 applyingUpdateRestart：立即 clearInterval 且 abort 在途请求
    act(() => {
      FakeEventSource.instances[0].emit(DESKTOP_EVENTS.UPDATE, makeView('staging', 'v1.5.0'));
    });
    pendingPollDeferred = createDeferred<ReturnType<typeof makeView>>();
    const callsBeforePoll = getUpdateSpy.mock.calls.length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1550);
    });
    expect(getUpdateSpy.mock.calls.length).toBe(callsBeforePoll + 1);

    act(() => {
      capturedRestartSetter?.(true);
    });
    expect(abortedSignals.length).toBeGreaterThanOrEqual(1);

    const callsAfterRestart = getUpdateSpy.mock.calls.length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(4500);
    });
    expect(getUpdateSpy.mock.calls.length).toBe(callsAfterRestart);
    expect(FakeEventSource.instances).toHaveLength(1);
  });
});
