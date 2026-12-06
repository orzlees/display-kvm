import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../lib/api';
import type { BootstrapResponse } from '../../types/api';
import {
  AppProvider,
  useApp,
  useDaemon,
  useI18n,
  useNavigation,
  useTheme,
  useToastActions,
  useToastState,
} from '../AppContext';

function createMockBootstrap(): BootstrapResponse {
  return {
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

describe('AppContext 职责拆分与 Toast 重渲染隔离', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
    vi.spyOn(api, 'bootstrap').mockResolvedValue(createMockBootstrap());
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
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
});
