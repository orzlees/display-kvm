import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../lib/api';
import { ThemeProvider, useTheme, useThemeSync } from '../ThemeContext';
import { ToastProvider, useToastState } from '../ToastContext';

interface MockMediaQuery {
  matches: boolean;
  addEventListener: ReturnType<typeof vi.fn>;
  removeEventListener: ReturnType<typeof vi.fn>;
  emit: (matches: boolean) => void;
}

function createMatchMediaMock(initialDark: boolean): MockMediaQuery {
  const listeners = new Set<(ev: MediaQueryListEvent) => void>();
  const mock: MockMediaQuery = {
    matches: initialDark,
    addEventListener: vi.fn((event: string, listener: (ev: MediaQueryListEvent) => void) => {
      if (event === 'change') listeners.add(listener);
    }),
    removeEventListener: vi.fn((event: string, listener: (ev: MediaQueryListEvent) => void) => {
      if (event === 'change') listeners.delete(listener);
    }),
    emit(nextMatches: boolean) {
      mock.matches = nextMatches;
      const ev = { matches: nextMatches } as MediaQueryListEvent;
      for (const listener of listeners) {
        listener(ev);
      }
    },
  };
  return mock;
}

function installMatchMedia(mock: MockMediaQuery | undefined): void {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: mock ? vi.fn(() => mock) : undefined,
  });
}

let latestTheme: ReturnType<typeof useTheme>;
let latestSync: ReturnType<typeof useThemeSync>;
let latestToasts: ReturnType<typeof useToastState>['toasts'];

function Probe() {
  latestTheme = useTheme();
  latestSync = useThemeSync();
  latestToasts = useToastState().toasts;
  return (
    <div data-testid="probe">
      {latestTheme.theme}:{latestTheme.resolvedTheme}
    </div>
  );
}

function renderTheme() {
  return render(
    <ToastProvider>
      <ThemeProvider>
        <Probe />
      </ThemeProvider>
    </ToastProvider>,
  );
}

describe('ThemeContext', () => {
  const originalMatchMedia = window.matchMedia;

  beforeEach(() => {
    window.localStorage.clear();
    delete document.documentElement.dataset.platform;
    delete document.documentElement.dataset.mica;
    delete document.documentElement.dataset.theme;
    document.documentElement.style.colorScheme = '';
    latestToasts = [];
    vi.spyOn(api, 'updateSettings').mockResolvedValue({
      theme: 'dark',
    } as Awaited<ReturnType<typeof api.updateSettings>>);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: originalMatchMedia,
    });
  });

  it('enables data-mica only on Windows when resolvedTheme matches systemDark', () => {
    const mq = createMatchMediaMock(true);
    installMatchMedia(mq);
    document.documentElement.dataset.platform = 'windows';

    renderTheme();
    expect(document.documentElement.dataset.platform).toBe('windows');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(document.documentElement.style.colorScheme).toBe('dark');
    expect(document.documentElement.dataset.mica).toBe('true');

    // 系统切回浅色且偏好为 system，仍同向开启 Mica
    act(() => {
      latestSync.syncSystemDark(false);
    });
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(document.documentElement.dataset.mica).toBe('true');

    // 显式双 dark 仍开启 Mica
    act(() => {
      latestSync.syncSystemDark(true);
      latestSync.syncThemePreference('dark');
    });
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(document.documentElement.dataset.mica).toBe('true');
  });

  it('disables data-mica on Windows inverted themes and on non-Windows platforms', () => {
    const mq = createMatchMediaMock(true);
    installMatchMedia(mq);
    document.documentElement.dataset.platform = 'windows';

    renderTheme();
    expect(document.documentElement.dataset.mica).toBe('true');

    // 系统深色 + 显式浅色（反色） -> 关闭 Mica
    act(() => {
      latestSync.syncThemePreference('light');
    });
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(document.documentElement.dataset.mica).toBe('false');

    // 系统浅色 + 显式深色（反色） -> 关闭 Mica
    act(() => {
      latestSync.syncSystemDark(false);
      latestSync.syncThemePreference('dark');
    });
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(document.documentElement.dataset.mica).toBe('false');

    // 同向但平台切至 darwin / linux -> 始终关闭 Mica
    act(() => {
      latestSync.syncSystemDark(true);
      latestSync.syncPlatform('darwin');
    });
    expect(document.documentElement.dataset.platform).toBe('darwin');
    expect(document.documentElement.dataset.mica).toBe('false');

    act(() => {
      latestSync.syncPlatform('linux');
    });
    expect(document.documentElement.dataset.platform).toBe('linux');
    expect(document.documentElement.dataset.mica).toBe('false');

    // 规范化大小写与空白，且空值/非字符串不覆盖既有平台标记
    act(() => {
      latestSync.syncPlatform('  Windows  ');
    });
    expect(document.documentElement.dataset.platform).toBe('windows');
    expect(document.documentElement.dataset.mica).toBe('true');

    act(() => {
      latestSync.syncPlatform('   ');
      latestSync.syncPlatform(null as unknown as string);
    });
    expect(document.documentElement.dataset.platform).toBe('windows');
  });

  it('keeps matchMedia fallback when systemDark is missing or non-boolean', () => {
    const mq = createMatchMediaMock(true);
    installMatchMedia(mq);

    renderTheme();
    expect(screen.getByTestId('probe').textContent).toBe('system:dark');

    act(() => {
      latestSync.syncSystemDark(undefined);
      latestSync.syncSystemDark(null);
      latestSync.syncSystemDark('false');
      latestSync.syncSystemDark(0);
      latestSync.syncSystemDark({});
    });
    expect(screen.getByTestId('probe').textContent).toBe('system:dark');
    expect(document.documentElement.dataset.theme).toBe('dark');

    // 合法布尔值仍正常同步
    act(() => {
      latestSync.syncSystemDark(false);
    });
    expect(screen.getByTestId('probe').textContent).toBe('system:light');
  });

  it('applies optimistic setTheme without stale system override and persists preference', async () => {
    const mq = createMatchMediaMock(true);
    installMatchMedia(mq);
    document.documentElement.dataset.platform = 'windows';

    let resolveUpdate!: (val: Awaited<ReturnType<typeof api.updateSettings>>) => void;
    vi.spyOn(api, 'updateSettings').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveUpdate = resolve;
        }),
    );

    renderTheme();
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(document.documentElement.dataset.mica).toBe('true');

    let pending!: Promise<void>;
    act(() => {
      pending = latestTheme.setTheme('light');
    });

    // 请求挂起期间乐观更新已生效，反色立即关闭 Mica，不被先前 systemDark=true 覆写
    expect(latestTheme.theme).toBe('light');
    expect(latestTheme.resolvedTheme).toBe('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(document.documentElement.dataset.mica).toBe('false');
    expect(window.localStorage.getItem('displaykvm-theme')).toBe('light');

    await act(async () => {
      resolveUpdate({ theme: 'light' } as Awaited<ReturnType<typeof api.updateSettings>>);
      await pending;
    });

    expect(api.updateSettings).toHaveBeenCalledWith({ theme: 'light' });
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(document.documentElement.dataset.mica).toBe('false');
  });

  it('rolls back theme and surfaces normalized ApiError toast when updateSettings fails', async () => {
    const mq = createMatchMediaMock(false);
    installMatchMedia(mq);
    window.localStorage.setItem('displaykvm-theme', 'light');

    const failure = new Error('network down');
    vi.spyOn(api, 'updateSettings').mockRejectedValueOnce(failure);

    renderTheme();
    expect(document.documentElement.dataset.theme).toBe('light');

    let thrown: unknown;
    await act(async () => {
      try {
        await latestTheme.setTheme('dark');
      } catch (err) {
        thrown = err;
      }
    });

    expect(thrown).toBeInstanceOf(ApiError);
    expect((thrown as ApiError).code).toBe('internal');
    expect((thrown as ApiError).message).toBe('network down');
    expect(latestTheme.theme).toBe('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(window.localStorage.getItem('displaykvm-theme')).toBe('light');
    expect(
      latestToasts.some((item) => item.tone === 'danger' && item.title === 'network down'),
    ).toBe(true);
  });

  it('pairs matchMedia change listener cleanup and degrades safely without matchMedia', () => {
    const mq = createMatchMediaMock(false);
    installMatchMedia(mq);

    const { unmount } = renderTheme();
    expect(mq.addEventListener).toHaveBeenCalledTimes(1);
    const handler = mq.addEventListener.mock.calls[0][1];

    act(() => {
      mq.emit(true);
    });
    expect(document.documentElement.dataset.theme).toBe('dark');

    unmount();
    expect(mq.removeEventListener).toHaveBeenCalledTimes(1);
    expect(mq.removeEventListener).toHaveBeenCalledWith('change', handler);

    // 无 matchMedia 桩时安全降级为浅色不抛错
    installMatchMedia(undefined);
    expect(() => renderTheme()).not.toThrow();
    expect(document.documentElement.dataset.theme).toBe('light');
  });
});
