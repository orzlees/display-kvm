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

export interface DraftGuardRegistration {
  id: string;
  dirty: boolean;
  label?: string;
  canSave?: boolean;
  onSave: () => Promise<boolean>;
  onDiscard: () => void;
}

export type PendingNavigationGuard =
  | {
      kind: 'page';
      targetPage: PageId;
      dirtyLabels: string[];
      canSaveAll: boolean;
    }
  | {
      kind: 'action';
      onProceed: () => void;
      dirtyLabels: string[];
      canSaveAll: boolean;
    };

export interface NavigationContextValue {
  activePage: PageId;
  navigate: (page: PageId) => void;
  registerDraftGuard: (guard: DraftGuardRegistration) => () => void;
  requestGuardedAction: (action: () => void) => void;
}

export interface NavigationGuardUIContextValue {
  pendingGuard: PendingNavigationGuard | null;
  savingBeforeLeave: boolean;
  cancelPendingGuard: () => void;
  discardAndProceed: () => void;
  saveAndProceed: () => Promise<void>;
}

const NavigationContext = createContext<NavigationContextValue | null>(null);
const NavigationGuardUIContext = createContext<NavigationGuardUIContextValue | null>(null);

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

  const [pendingGuard, setPendingGuard] = useState<PendingNavigationGuard | null>(null);
  const [savingBeforeLeave, setSavingBeforeLeave] = useState(false);

  const activePageRef = useRef<PageId>(activePage);
  activePageRef.current = activePage;
  const guardsRef = useRef<Map<string, DraftGuardRegistration>>(new Map());
  const pendingGuardRef = useRef<PendingNavigationGuard | null>(pendingGuard);
  pendingGuardRef.current = pendingGuard;

  // 监听浏览器前进/后退或宿主 window.SetURL 导航
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onPopState = () => {
      setActivePage(resolvePageFromPath(window.location.pathname));
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  const commitPageChange = useCallback((page: PageId) => {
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

  const collectDirtyGuards = useCallback((): DraftGuardRegistration[] => {
    return Array.from(guardsRef.current.values()).filter((guard) => guard.dirty);
  }, []);

  const registerDraftGuard = useCallback((guard: DraftGuardRegistration) => {
    guardsRef.current.set(guard.id, guard);
    return () => {
      if (guardsRef.current.get(guard.id) === guard) {
        guardsRef.current.delete(guard.id);
      }
    };
  }, []);

  const navigate = useCallback(
    (page: PageId) => {
      if (page === activePageRef.current) {
        return;
      }
      const dirtyGuards = collectDirtyGuards();
      if (dirtyGuards.length === 0) {
        commitPageChange(page);
        return;
      }
      setPendingGuard({
        kind: 'page',
        targetPage: page,
        dirtyLabels: dirtyGuards.map((g) => g.label).filter((v): v is string => Boolean(v)),
        canSaveAll: dirtyGuards.every((g) => g.canSave !== false),
      });
    },
    [collectDirtyGuards, commitPageChange],
  );

  const requestGuardedAction = useCallback(
    (action: () => void) => {
      const dirtyGuards = collectDirtyGuards();
      if (dirtyGuards.length === 0) {
        action();
        return;
      }
      setPendingGuard({
        kind: 'action',
        onProceed: action,
        dirtyLabels: dirtyGuards.map((g) => g.label).filter((v): v is string => Boolean(v)),
        canSaveAll: dirtyGuards.every((g) => g.canSave !== false),
      });
    },
    [collectDirtyGuards],
  );

  const cancelPendingGuard = useCallback(() => {
    if (savingBeforeLeave) return;
    setPendingGuard(null);
  }, [savingBeforeLeave]);

  const executePending = useCallback(
    (pending: PendingNavigationGuard) => {
      if (pending.kind === 'page') {
        commitPageChange(pending.targetPage);
      } else {
        pending.onProceed();
      }
    },
    [commitPageChange],
  );

  const discardAndProceed = useCallback(() => {
    if (savingBeforeLeave) return;
    const pending = pendingGuardRef.current;
    const dirtyGuards = collectDirtyGuards();
    for (const guard of dirtyGuards) {
      guard.onDiscard();
    }
    setPendingGuard(null);
    if (pending) {
      executePending(pending);
    }
  }, [savingBeforeLeave, collectDirtyGuards, executePending]);

  const saveAndProceed = useCallback(async () => {
    if (savingBeforeLeave) return;
    const pending = pendingGuardRef.current;
    if (!pending) return;
    const dirtyGuards = collectDirtyGuards();
    if (dirtyGuards.length === 0) {
      setPendingGuard(null);
      executePending(pending);
      return;
    }
    setSavingBeforeLeave(true);
    try {
      for (const guard of dirtyGuards) {
        const saved = await guard.onSave();
        if (!saved) {
          // 任一草稿校验未通过或保存失败时留在当前页，关闭弹窗以便用户直接查看内联错误与 Toast。
          setPendingGuard(null);
          return;
        }
      }
      setPendingGuard(null);
      executePending(pending);
    } finally {
      setSavingBeforeLeave(false);
    }
  }, [savingBeforeLeave, collectDirtyGuards, executePending]);

  const value = useMemo<NavigationContextValue>(
    () => ({ activePage, navigate, registerDraftGuard, requestGuardedAction }),
    [activePage, navigate, registerDraftGuard, requestGuardedAction],
  );

  const guardUIValue = useMemo<NavigationGuardUIContextValue>(
    () => ({
      pendingGuard,
      savingBeforeLeave,
      cancelPendingGuard,
      discardAndProceed,
      saveAndProceed,
    }),
    [pendingGuard, savingBeforeLeave, cancelPendingGuard, discardAndProceed, saveAndProceed],
  );

  return (
    <NavigationContext.Provider value={value}>
      <NavigationGuardUIContext.Provider value={guardUIValue}>
        {children}
      </NavigationGuardUIContext.Provider>
    </NavigationContext.Provider>
  );
}

export function useNavigation(): NavigationContextValue {
  const ctx = useContext(NavigationContext);
  if (!ctx) {
    throw new Error('useNavigation must be used within NavigationProvider');
  }
  return ctx;
}

export function useNavigationGuardUI(): NavigationGuardUIContextValue {
  const ctx = useContext(NavigationGuardUIContext);
  if (!ctx) {
    throw new Error('useNavigationGuardUI must be used within NavigationProvider');
  }
  return ctx;
}

/**
 * 在草稿编辑页挂载期间向全局导航守卫注册脏状态，通过 ref 实时读取状态与回调，
 * 避免频繁输入草稿触发导航上下文与无关消费者重渲染。
 */
export function useUnsavedDraftGuard(guard: DraftGuardRegistration | null): void {
  const { registerDraftGuard } = useNavigation();
  const guardRef = useRef<DraftGuardRegistration | null>(guard);
  guardRef.current = guard;
  const guardId = guard?.id ?? '';

  useEffect(() => {
    if (!guardId) return;
    const proxy: DraftGuardRegistration = {
      id: guardId,
      get dirty() {
        return Boolean(guardRef.current?.dirty);
      },
      get label() {
        return guardRef.current?.label;
      },
      get canSave() {
        return guardRef.current?.canSave ?? true;
      },
      onSave: () => (guardRef.current ? guardRef.current.onSave() : Promise.resolve(true)),
      onDiscard: () => {
        guardRef.current?.onDiscard();
      },
    };
    return registerDraftGuard(proxy);
  }, [guardId, registerDraftGuard]);
}
