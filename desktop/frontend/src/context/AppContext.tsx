import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { subscribeDesktopEvents } from '../lib/events';
import type {
  AppView,
  BootstrapResponse,
  DaemonStatus,
  HotkeyStatus,
  I18nCatalog,
  LanguagePreference,
  PageId,
  ResolvedTheme,
  ThemePreference,
  WorkbenchResponse,
} from '../types/api';

const THEME_STORAGE_KEY = 'displaykvm-theme';

export type ToastTone = 'info' | 'success' | 'warning' | 'danger';

export interface ToastItem {
  id: string;
  title: string;
  description?: string;
  tone: ToastTone;
  duration: number;
}

export interface ToastInput {
  title: string;
  description?: string;
  tone?: ToastTone;
  duration?: number;
}

export interface AppContextValue {
  loading: boolean;
  error: ApiError | null;
  platform: string;
  bootstrap: BootstrapResponse | null;
  workbench: WorkbenchResponse | null;
  daemon: DaemonStatus;
  catalog: I18nCatalog;
  language: LanguagePreference;
  locale: string;
  theme: ThemePreference;
  resolvedTheme: ResolvedTheme;
  hotkeys: HotkeyStatus[];
  activePage: PageId;
  navigate: (page: PageId) => void;
  t: (key: string, valuesOrFallback?: Record<string, string | number> | string, fallback?: string) => string;
  refresh: () => Promise<void>;
  reconnect: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startDaemon: (opts?: { silent?: boolean }) => Promise<WorkbenchResponse>;
  startingDaemon: boolean;
  reloadBootstrap: () => Promise<void>;
  setWorkbench: React.Dispatch<React.SetStateAction<WorkbenchResponse | null>>;
  setHotkeys: React.Dispatch<React.SetStateAction<HotkeyStatus[]>>;
  setTheme: (theme: ThemePreference) => Promise<void>;
  setLanguage: (lang: LanguagePreference) => Promise<void>;
  toasts: ToastItem[];
  toast: (input: ToastInput) => string;
  dismissToast: (id: string) => void;
}

const DEFAULT_CATALOG: I18nCatalog = {
  preference: 'system',
  locale: 'en',
  revision: 0,
  messages: {},
};

const DEFAULT_DAEMON: DaemonStatus = {
  connected: false,
  connecting: false,
  busy: false,
  message: '',
};

const PAGE_ROUTES: Record<PageId, string> = {
  workbench: '/',
  displays: '/displays',
  targets: '/targets',
  automation: '/automation',
  hotkeys: '/hotkeys',
  diagnostics: '/diagnostics',
  settings: '/settings',
};

export function resolvePageFromPath(pathname: string): PageId {
  const clean = pathname.replace(/\/+$/, '').toLowerCase() || '/';
  if (clean === '/' || clean === '/workbench' || clean === '/overview') return 'workbench';
  if (clean === '/displays' || clean === '/devices') return 'displays';
  if (clean === '/targets') return 'targets';
  if (clean === '/automation' || clean === '/rules' || clean === '/schedules') return 'automation';
  if (clean === '/hotkeys') return 'hotkeys';
  if (clean === '/diagnostics') return 'diagnostics';
  if (clean === '/settings' || clean === '/startup') return 'settings';
  return 'workbench';
}

function getSystemDark(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-color-scheme: dark)').matches;
}

function normalizeTheme(raw: unknown): ThemePreference {
  if (raw === 'light' || raw === 'dark' || raw === 'system') return raw;
  return 'system';
}

function normalizeLanguage(raw: unknown): LanguagePreference {
  if (raw === 'zh-CN' || raw === 'en' || raw === 'system') return raw;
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

function isWorkbenchResponse(payload: WorkbenchResponse | AppView): payload is WorkbenchResponse {
  return typeof payload === 'object' && payload !== null && 'view' in payload;
}

function interpolate(template: string, values?: Record<string, string | number>): string {
  if (!values) return template;
  return template.replace(/\{([^{}]+)\}/g, (token, name: string) =>
    Object.prototype.hasOwnProperty.call(values, name) ? String(values[name]) : token,
  );
}

const AppContext = createContext<AppContextValue | null>(null);

export interface AppProviderProps {
  children: React.ReactNode;
  initialPage?: PageId;
}

export function AppProvider({ children, initialPage }: AppProviderProps) {
  const [loading, setLoading] = useState(true);
  const [startingDaemon, setStartingDaemon] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);
  const [bootstrapData, setBootstrapData] = useState<BootstrapResponse | null>(null);
  const [workbench, setWorkbench] = useState<WorkbenchResponse | null>(null);
  const [catalog, setCatalog] = useState<I18nCatalog>(DEFAULT_CATALOG);
  const [hotkeys, setHotkeys] = useState<HotkeyStatus[]>([]);
  const [systemDark, setSystemDark] = useState<boolean>(getSystemDark);
  const [theme, setThemeState] = useState<ThemePreference>(() => {
    try {
      return normalizeTheme(window.localStorage.getItem(THEME_STORAGE_KEY));
    } catch {
      return 'system';
    }
  });
  const [activePage, setActivePage] = useState<PageId>(() => {
    if (initialPage) return initialPage;
    if (typeof window !== 'undefined') {
      return resolvePageFromPath(window.location.pathname);
    }
    return 'workbench';
  });
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const toastTimers = useRef<Map<string, number>>(new Map());
  const catalogRef = useRef<I18nCatalog>(catalog);
  catalogRef.current = catalog;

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

  // 同步文档语言属性
  useEffect(() => {
    if (typeof document !== 'undefined' && catalog.locale) {
      document.documentElement.lang = catalog.locale;
    }
  }, [catalog.locale]);

  // 监听浏览器前进/后退或宿主 window.SetURL 导航
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onPopState = () => {
      setActivePage(resolvePageFromPath(window.location.pathname));
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  const navigate = useCallback((page: PageId) => {
    setActivePage(page);
    if (typeof window !== 'undefined' && window.history?.pushState) {
      const targetPath = PAGE_ROUTES[page] || '/';
      if (window.location.pathname !== targetPath) {
        try {
          window.history.pushState({ page }, '', targetPath);
        } catch {
          // ignore history restrictions in non-standard schemes
        }
      }
    }
  }, []);

  const dismissToast = useCallback((id: string) => {
    const timer = toastTimers.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      toastTimers.current.delete(id);
    }
    setToasts((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const toast = useCallback(
    (input: ToastInput): string => {
      const id = `toast-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
      const duration = input.duration ?? 4000;
      const item: ToastItem = {
        id,
        title: input.title,
        description: input.description,
        tone: input.tone ?? 'info',
        duration,
      };
      setToasts((prev) => [...prev.slice(-3), item]);
      if (duration > 0 && typeof window !== 'undefined') {
        const timer = window.setTimeout(() => {
          toastTimers.current.delete(id);
          setToasts((prev) => prev.filter((tItem) => tItem.id !== id));
        }, duration);
        toastTimers.current.set(id, timer);
      }
      return id;
    },
    [],
  );

  useEffect(() => {
    return () => {
      for (const timer of toastTimers.current.values()) {
        window.clearTimeout(timer);
      }
      toastTimers.current.clear();
    };
  }, []);

  const applyCatalog = useCallback((next: I18nCatalog | undefined) => {
    if (!next || !next.messages) return;
    setCatalog((prev) => {
      if (next.revision < prev.revision && prev.revision > 0) {
        return prev;
      }
      return next;
    });
  }, []);

  const reloadBootstrap = useCallback(async () => {
    try {
      const data = await api.bootstrap();
      setBootstrapData(data);
      setWorkbench(data.workbench);
      setHotkeys(data.hotkeys || []);
      applyCatalog(data.i18n);
      const nextTheme = normalizeTheme(data.theme);
      setThemeState(nextTheme);
      setError(null);
    } catch (err) {
      const apiErr =
        err instanceof ApiError
          ? err
          : new ApiError(0, { code: 'transport', error: String(err) });
      setError(apiErr);
    } finally {
      setLoading(false);
    }
  }, [applyCatalog]);

  // 首次挂载拉取 bootstrap，并建立事件订阅
  useEffect(() => {
    void reloadBootstrap();

    const unsubscribe = subscribeDesktopEvents({
      onState: (payload) => {
        if (isWorkbenchResponse(payload)) {
          setWorkbench(payload);
        } else {
          // 宿主原生回调可能仅发送 app.View，合并至现有 WorkbenchResponse 或回拉完整快照
          setWorkbench((prev) => (prev ? { ...prev, view: payload } : prev));
          void api
            .getWorkbench()
            .then((full) => setWorkbench(full))
            .catch(() => {});
        }
      },
      onLanguage: (nextCatalog) => {
        applyCatalog(nextCatalog);
      },
      onTheme: (payload) => {
        if (typeof payload.systemDark === 'boolean') {
          setSystemDark(payload.systemDark);
        }
        const pref = payload.preference ?? payload.theme;
        if (pref) {
          setThemeState(normalizeTheme(pref));
        }
      },
      onHotkeys: (statuses) => {
        setHotkeys(statuses);
      },
      onFocusSync: () => {
        void api
          .getWorkbench()
          .then((full) => setWorkbench(full))
          .catch(() => {});
      },
    });

    return unsubscribe;
  }, [reloadBootstrap, applyCatalog]);

  const refresh = useCallback(async () => {
    try {
      const next = await api.refresh();
      setWorkbench(next);
      setError(null);
    } catch (err) {
      const apiErr =
        err instanceof ApiError ? err : new ApiError(0, { code: 'transport', error: String(err) });
      toast({ title: apiErr.message, tone: 'danger' });
      throw apiErr;
    }
  }, [toast]);

  const reconnect = useCallback(async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
    try {
      const next = await api.reconnect();
      if (next && typeof next === 'object' && 'view' in next && next.view) {
        setWorkbench(next);
      }
      setError(null);
      return next;
    } catch (err) {
      const apiErr =
        err instanceof ApiError ? err : new ApiError(0, { code: 'transport', error: String(err) });
      if (!opts?.silent) {
        toast({ title: apiErr.message, tone: 'danger' });
      }
      throw apiErr;
    }
  }, [toast]);

  const startDaemon = useCallback(
    async (opts?: { silent?: boolean }): Promise<WorkbenchResponse> => {
      setStartingDaemon(true);
      try {
        const next = await api.startDaemon();
        if (next && typeof next === 'object' && 'view' in next && next.view) {
          setWorkbench(next);
        }
        setError(null);
        if (!opts?.silent) {
          const msg = catalogRef.current.messages['workbench.daemon_started'] || '后台服务已启动';
          toast({ title: msg, tone: 'success', duration: 2600 });
        }
        return next;
      } catch (err) {
        const apiErr =
          err instanceof ApiError ? err : new ApiError(0, { code: 'transport', error: String(err) });
        if (!opts?.silent) {
          toast({ title: apiErr.message, tone: 'danger' });
        }
        throw apiErr;
      } finally {
        setStartingDaemon(false);
      }
    },
    [toast],
  );

  const setTheme = useCallback(
    async (nextTheme: ThemePreference) => {
      const prevTheme = theme;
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
    [theme, toast],
  );

  const setLanguage = useCallback(
    async (nextLang: LanguagePreference) => {
      try {
        await api.updateSettings({ language: nextLang });
        // 浏览器开发模式或宿主未触发事件时，通过重新拉取 bootstrap 确保词典同步
        const refreshed = await api.bootstrap();
        setBootstrapData(refreshed);
        applyCatalog(refreshed.i18n);
      } catch (err) {
        const apiErr =
          err instanceof ApiError ? err : new ApiError(0, { code: 'internal', error: String(err) });
        toast({ title: apiErr.message, tone: 'danger' });
        throw apiErr;
      }
    },
    [applyCatalog, toast],
  );

  const t = useCallback(
    (
      key: string,
      valuesOrFallback?: Record<string, string | number> | string,
      fallback?: string,
    ): string => {
      const values = typeof valuesOrFallback === 'object' ? valuesOrFallback : undefined;
      const fb = typeof valuesOrFallback === 'string' ? valuesOrFallback : fallback;
      const raw = catalog.messages[key];
      if (raw !== undefined) {
        return interpolate(raw, values);
      }
      if (fb !== undefined) {
        return interpolate(fb, values);
      }
      return key;
    },
    [catalog.messages],
  );

  const daemon = useMemo<DaemonStatus>(() => {
    if (workbench?.view) {
      return {
        connected: workbench.view.connected,
        connecting: workbench.view.connecting,
        busy: workbench.view.busy,
        message: workbench.view.connectionMessage,
        diagnostic: workbench.view.connectionDiagnostic,
      };
    }
    return bootstrapData?.daemon || DEFAULT_DAEMON;
  }, [workbench, bootstrapData]);

  const language = useMemo<LanguagePreference>(
    () => normalizeLanguage(catalog.preference || bootstrapData?.language?.preference),
    [catalog.preference, bootstrapData?.language?.preference],
  );

  const value = useMemo<AppContextValue>(
    () => ({
      loading,
      error,
      platform: bootstrapData?.platform || 'unknown',
      bootstrap: bootstrapData,
      workbench,
      daemon,
      catalog,
      language,
      locale: catalog.locale || 'en',
      theme,
      resolvedTheme,
      hotkeys,
      activePage,
      navigate,
      t,
      refresh,
      reconnect,
      startDaemon,
      startingDaemon,
      reloadBootstrap,
      setWorkbench,
      setHotkeys,
      setTheme,
      setLanguage,
      toasts,
      toast,
      dismissToast,
    }),
    [
      loading,
      error,
      bootstrapData,
      workbench,
      daemon,
      catalog,
      language,
      theme,
      resolvedTheme,
      hotkeys,
      activePage,
      navigate,
      t,
      refresh,
      reconnect,
      startDaemon,
      startingDaemon,
      reloadBootstrap,
      setTheme,
      setLanguage,
      toasts,
      toast,
      dismissToast,
    ],
  );

  return <AppContext.Provider value={value}>{children}</AppContext.Provider>;
}

export function useApp(): AppContextValue {
  const ctx = useContext(AppContext);
  if (!ctx) {
    throw new Error('useApp must be used within AppProvider');
  }
  return ctx;
}
