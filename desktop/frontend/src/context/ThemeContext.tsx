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
import { ApiError, api } from '../lib/api';
import type { ResolvedTheme, ThemePreference } from '../types/api';
import { useToastActions } from './ToastContext';

const THEME_STORAGE_KEY = 'displaykvm-theme';

function getSystemDark(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-color-scheme: dark)').matches;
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

function applyThemeToDOM(pref: ThemePreference, resolved: ResolvedTheme): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.theme = resolved;
    document.documentElement.style.colorScheme = resolved;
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
  syncSystemDark: (dark: boolean) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);
const ThemeSyncContext = createContext<ThemeSyncContextValue | null>(null);

export interface ThemeProviderProps {
  children: React.ReactNode;
}

export function ThemeProvider({ children }: ThemeProviderProps) {
  const { toast } = useToastActions();
  const [systemDark, setSystemDark] = useState<boolean>(getSystemDark);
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

  // 同步 HTML data-theme 与 localStorage
  useEffect(() => {
    applyThemeToDOM(theme, resolvedTheme);
  }, [theme, resolvedTheme]);

  // 监听操作系统浅/深主题变化
  useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const handler = (ev: MediaQueryListEvent) => setSystemDark(ev.matches);
    mq.addEventListener?.('change', handler);
    return () => mq.removeEventListener?.('change', handler);
  }, []);

  const syncThemePreference = useCallback((raw: unknown) => {
    setThemeState(normalizeTheme(raw));
  }, []);

  const syncSystemDark = useCallback((dark: boolean) => {
    setSystemDark(dark);
  }, []);

  const setTheme = useCallback(
    async (nextTheme: ThemePreference) => {
      const prevTheme = themeRef.current;
      setThemeState(nextTheme);
      try {
        await api.updateSettings({ theme: nextTheme });
      } catch (err) {
        setThemeState(prevTheme);
        const apiErr =
          err instanceof ApiError ? err : new ApiError(0, { code: 'internal', error: String(err) });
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
    () => ({ syncThemePreference, syncSystemDark }),
    [syncThemePreference, syncSystemDark],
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
