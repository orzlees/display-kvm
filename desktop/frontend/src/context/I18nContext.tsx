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
import type { BootstrapResponse, I18nCatalog, LanguagePreference } from '../types/api';
import { useToastActions } from './ToastContext';

const DEFAULT_CATALOG: I18nCatalog = {
  preference: 'system',
  locale: 'en',
  revision: 0,
  messages: {},
};

export function normalizeLanguage(raw: unknown): LanguagePreference {
  if (raw === 'zh-CN' || raw === 'en' || raw === 'system') return raw;
  return 'system';
}

function interpolate(template: string, values?: Record<string, string | number>): string {
  if (!values) return template;
  return template.replace(/\{([^{}]+)\}/g, (token, name: string) =>
    Object.hasOwn(values, name) ? String(values[name]) : token,
  );
}

export type TranslateFn = (
  key: string,
  valuesOrFallback?: Record<string, string | number> | string,
  fallback?: string,
) => string;

export interface I18nContextValue {
  catalog: I18nCatalog;
  language: LanguagePreference;
  locale: string;
  t: TranslateFn;
  setLanguage: (lang: LanguagePreference) => Promise<void>;
}

export interface I18nSyncContextValue {
  applyCatalog: (next: I18nCatalog | undefined) => void;
  syncFallbackPreference: (raw: unknown) => void;
  getCatalog: () => I18nCatalog;
  registerBootstrapListener: (listener: ((data: BootstrapResponse) => void) | null) => void;
}

const I18nContext = createContext<I18nContextValue | null>(null);
const I18nSyncContext = createContext<I18nSyncContextValue | null>(null);

export interface I18nProviderProps {
  children: React.ReactNode;
}

export function I18nProvider({ children }: I18nProviderProps) {
  const { toast } = useToastActions();
  const [catalog, setCatalog] = useState<I18nCatalog>(DEFAULT_CATALOG);
  const [fallbackPreference, setFallbackPreference] = useState<unknown>(undefined);

  const catalogRef = useRef<I18nCatalog>(catalog);
  catalogRef.current = catalog;
  const bootstrapListenerRef = useRef<((data: BootstrapResponse) => void) | null>(null);

  // 同步文档语言属性
  useEffect(() => {
    if (typeof document !== 'undefined' && catalog.locale) {
      document.documentElement.lang = catalog.locale;
    }
  }, [catalog.locale]);

  const applyCatalog = useCallback((next: I18nCatalog | undefined) => {
    if (!next?.messages) return;
    setCatalog((prev) => {
      if (next.revision < prev.revision && prev.revision > 0) {
        return prev;
      }
      return next;
    });
  }, []);

  const syncFallbackPreference = useCallback((raw: unknown) => {
    setFallbackPreference(raw);
  }, []);

  const getCatalog = useCallback(() => catalogRef.current, []);

  const registerBootstrapListener = useCallback(
    (listener: ((data: BootstrapResponse) => void) | null) => {
      bootstrapListenerRef.current = listener;
    },
    [],
  );

  const setLanguage = useCallback(
    async (nextLang: LanguagePreference) => {
      try {
        await api.updateSettings({ language: nextLang });
        // 浏览器开发模式或宿主未触发事件时，通过重新拉取 bootstrap 确保词典同步
        const refreshed = await api.bootstrap();
        bootstrapListenerRef.current?.(refreshed);
        setFallbackPreference(refreshed.language?.preference);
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

  const t = useCallback<TranslateFn>(
    (key, valuesOrFallback, fallback) => {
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

  const language = useMemo<LanguagePreference>(
    () => normalizeLanguage(catalog.preference || fallbackPreference),
    [catalog.preference, fallbackPreference],
  );

  const value = useMemo<I18nContextValue>(
    () => ({
      catalog,
      language,
      locale: catalog.locale || 'en',
      t,
      setLanguage,
    }),
    [catalog, language, t, setLanguage],
  );

  const syncValue = useMemo<I18nSyncContextValue>(
    () => ({
      applyCatalog,
      syncFallbackPreference,
      getCatalog,
      registerBootstrapListener,
    }),
    [applyCatalog, syncFallbackPreference, getCatalog, registerBootstrapListener],
  );

  return (
    <I18nSyncContext.Provider value={syncValue}>
      <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
    </I18nSyncContext.Provider>
  );
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}

export function useI18nSync(): I18nSyncContextValue {
  const ctx = useContext(I18nSyncContext);
  if (!ctx) {
    throw new Error('useI18nSync must be used within I18nProvider');
  }
  return ctx;
}
