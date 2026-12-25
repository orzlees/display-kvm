import type React from 'react';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { api, toApiError } from '../lib/api';
import type { ResolvedTheme, ThemePreference } from '../types/api';
import { useToastActions } from './ToastContext';

const THEME_STORAGE_KEY = 'displaykvm-theme';

function getSystemDark(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false;
  return Boolean(window.matchMedia('(prefers-color-scheme: dark)')?.matches);
}

function getInitialPlatform(): string {
  if (typeof document === 'undefined') return '';
  return (document.documentElement.dataset.platform ?? '').trim().toLowerCase();
}

export function normalizeTheme(raw: unknown): ThemePreference {
  if (raw === 'light' || raw === 'dark' || raw === 'system') return raw;
  return 'system';
}

function resolveEffectiveTheme(pref: ThemePreference, systemDark: boolean): ResolvedTheme {
  if (pref === 'light') return 'light';
  if (pref === 'dark') return 'dark';
  return systemDark ? 'dark' : 'light';
}

function shouldEnableMica(platform: string, resolved: ResolvedTheme, systemDark: boolean): boolean {
  // 仅 Windows 11 且解析主题与系统浅/深外观同向时开启 Mica 透明材质，避免显式反色对比度坍塌。
  const systemTheme: ResolvedTheme = systemDark ? 'dark' : 'light';
  return platform === 'windows' && resolved === systemTheme;
}

function applyThemeToDOM(
  pref: ThemePreference,
  resolved: ResolvedTheme,
  micaEnabled: boolean,
): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.theme = resolved;
    document.documentElement.style.colorScheme = resolved;
    document.documentElement.dataset.mica = micaEnabled ? 'true' : 'false';
  }
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, pref);
  } catch {
    // ignore storage errors in sandboxed/private contexts
  }
}

export interface ThemeContextValue {
  theme: ThemePreference;
  resolvedTheme: ResolvedTheme;
  setTheme: (theme: ThemePreference) => Promise<void>;
}

export interface ThemeSyncContextValue {
  syncThemePreference: (raw: unknown) => void;
  syncSystemDark: (dark: unknown) => void;
  syncPlatform: (platform: string) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);
const ThemeSyncContext = createContext<ThemeSyncContextValue | null>(null);

export interface ThemeProviderProps {
  children: React.ReactNode;
}

export function ThemeProvider({ children }: ThemeProviderProps) {
  const { toast } = useToastActions();
  const [systemDark, setSystemDark] = useState<boolean>(getSystemDark);
  const [platform, setPlatform] = useState<string>(getInitialPlatform);
  const [theme, setThemeState] = useState<ThemePreference>(() => {
    try {
      return normalizeTheme(window.localStorage.getItem(THEME_STORAGE_KEY));
    } catch {
      return 'system';
    }
  });
  const themeRef = useRef<ThemePreference>(theme);
  themeRef.current = theme;

  const resolvedTheme = useMemo(
    () => resolveEffectiveTheme(theme, systemDark),
    [theme, systemDark],
  );
  const micaEnabled = useMemo(
    () => shouldEnableMica(platform, resolvedTheme, systemDark),
    [platform, resolvedTheme, systemDark],
  );

  // 同步 HTML data-theme / data-mica 与 localStorage（保留既有 data-platform 兼容 AppShell 与单测）
  useEffect(() => {
    applyThemeToDOM(theme, resolvedTheme, micaEnabled);
  }, [theme, resolvedTheme, micaEnabled]);

  // 监听操作系统浅/深主题变化，无 matchMedia 桩时安全降级并成对解绑监听
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    if (!mq || typeof mq.addEventListener !== 'function') return;
    const handler = (ev: MediaQueryListEvent) => setSystemDark(ev.matches);
    mq.addEventListener('change', handler);
    return () => {
      mq.removeEventListener?.('change', handler);
    };
  }, []);

  const syncThemePreference = useCallback((raw: unknown) => {
    setThemeState(normalizeTheme(raw));
  }, []);

  const syncSystemDark = useCallback((dark: unknown) => {
    // 缺字段或非布尔值绝不强转覆写既有 matchMedia 兜底值
    if (typeof dark !== 'boolean') return;
    setSystemDark(dark);
  }, []);

  const syncPlatform = useCallback((nextPlatform: string) => {
    if (typeof nextPlatform !== 'string') return;
    const normalized = nextPlatform.trim().toLowerCase();
    if (!normalized) return;
    setPlatform(normalized);
    if (typeof document !== 'undefined') {
      document.documentElement.dataset.platform = normalized;
    }
  }, []);

  const setTheme = useCallback(
    async (nextTheme: ThemePreference) => {
      const prevTheme = themeRef.current;
      setThemeState(nextTheme);
      try {
        await api.updateSettings({ theme: nextTheme });
      } catch (err) {
        setThemeState(prevTheme);
        const apiErr = toApiError(err);
        toast({ title: apiErr.message, tone: 'danger' });
        throw apiErr;
      }
    },
    [toast],
  );

  const value = useMemo<ThemeContextValue>(
    () => ({ theme, resolvedTheme, setTheme }),
    [theme, resolvedTheme, setTheme],
  );

  const syncValue = useMemo<ThemeSyncContextValue>(
    () => ({ syncThemePreference, syncSystemDark, syncPlatform }),
    [syncThemePreference, syncSystemDark, syncPlatform],
  );

  return (
    <ThemeSyncContext.Provider value={syncValue}>
      <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
    </ThemeSyncContext.Provider>
  );
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) {
    throw new Error('useTheme must be used within ThemeProvider');
  }
  return ctx;
}

export function useThemeSync(): ThemeSyncContextValue {
  const ctx = useContext(ThemeSyncContext);
  if (!ctx) {
    throw new Error('useThemeSync must be used within ThemeProvider');
  }
  return ctx;
}
