import type React from 'react';
import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import type { PageId } from '../types/api';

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

export interface NavigationContextValue {
  activePage: PageId;
  navigate: (page: PageId) => void;
}

const NavigationContext = createContext<NavigationContextValue | null>(null);

export interface NavigationProviderProps {
  children: React.ReactNode;
  initialPage?: PageId;
}

export function NavigationProvider({ children, initialPage }: NavigationProviderProps) {
  const [activePage, setActivePage] = useState<PageId>(() => {
    if (initialPage) return initialPage;
    if (typeof window !== 'undefined') {
      return resolvePageFromPath(window.location.pathname);
    }
    return 'workbench';
  });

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

  const value = useMemo<NavigationContextValue>(
    () => ({ activePage, navigate }),
    [activePage, navigate],
  );

  return <NavigationContext.Provider value={value}>{children}</NavigationContext.Provider>;
}

export function useNavigation(): NavigationContextValue {
  const ctx = useContext(NavigationContext);
  if (!ctx) {
    throw new Error('useNavigation must be used within NavigationProvider');
  }
  return ctx;
}
