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
  // 记录最后一次经服务端/初始持久化确认的主题，并发快切失败回滚时避免回退到未确认的乐观态。
  const committedThemeRef = useRef<ThemePreference>(theme);
  const themeRequestSeqRef = useRef<number>(0);
  const lastCommittedSeqRef = useRef<number>(0);
  // 追踪本地在途 setTheme 请求计数，防止早发请求的 desktop:theme 广播覆盖最新乐观态或吞掉最新请求失败回滚。
  const inFlightCountRef = useRef<number>(0);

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
    const next = normalizeTheme(raw);
    committedThemeRef.current = next;
    if (inFlightCountRef.current > 0) {
      // 存在在途本地 setTheme 请求时仅更新已提交基线，不递增请求序号也不覆写乐观 themeState，
      // 避免早发落盘广播导致最新乐观主题闪烁，并保证最新请求失败时回滚到服务端真实已提交主题。
      return;
    }
    const syncSeq = ++themeRequestSeqRef.current;
    lastCommittedSeqRef.current = syncSeq;
    themeRef.current = next;
    setThemeState(next);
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
      const reqSeq = ++themeRequestSeqRef.current;
      inFlightCountRef.current += 1;
      themeRef.current = nextTheme;
      setThemeState(nextTheme);
      try {
        await api.updateSettings({ theme: nextTheme });
        if (reqSeq > lastCommittedSeqRef.current) {
          lastCommittedSeqRef.current = reqSeq;
          committedThemeRef.current = nextTheme;
        }
      } catch (err) {
        const apiErr = toApiError(err);
        if (reqSeq === themeRequestSeqRef.current) {
          const rollback = committedThemeRef.current;
          themeRef.current = rollback;
          setThemeState(rollback);
          toast({ title: apiErr.message, tone: 'danger' });
        }
        throw apiErr;
      } finally {
        inFlightCountRef.current = Math.max(0, inFlightCountRef.current - 1);
        if (inFlightCountRef.current === 0 && themeRef.current !== committedThemeRef.current) {
          // 全部在途本地请求归零后，若期间发生乱序结算或外部 desktop:theme 广播导致展示态偏离已提交基线，则立即稳态收敛。
          const settledTheme = committedThemeRef.current;
          lastCommittedSeqRef.current = themeRequestSeqRef.current;
          themeRef.current = settledTheme;
          setThemeState(settledTheme);
        }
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
