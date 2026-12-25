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
import { subscribeNavigateEvent } from '../lib/events';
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

function normalizeRoutePath(route: string): string {
  const trimmed = route.trim();
  if (!trimmed) return '/';
  try {
    return new URL(trimmed, 'http://localhost').pathname;
  } catch {
    return trimmed.split(/[?#]/)[0] || '/';
  }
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
  // 同步 ref 锁，防止 React 批量提交前连点或外部事件在保存期内重入。
  const savingBeforeLeaveRef = useRef(false);
  // 记录取消 popstate 守卫时需要回写的原路径。
  const rollbackPathRef = useRef<string | null>(null);
  const lastCommittedPathRef = useRef<string>(
    typeof window !== 'undefined' ? window.location.pathname : PAGE_ROUTES[activePage] || '/',
  );

  const replaceHistoryPath = useCallback((page: PageId, path: string) => {
    if (typeof window === 'undefined' || !window.history?.replaceState) return;
    try {
      window.history.replaceState({ page }, '', path);
    } catch {
      // ignore history restrictions in non-standard schemes
    }
  }, []);

  const commitPageChange = useCallback((page: PageId, opts?: { skipHistoryPush?: boolean }) => {
    setActivePage(page);
    rollbackPathRef.current = null;
    const targetPath = PAGE_ROUTES[page] || '/';
    if (typeof window === 'undefined') {
      lastCommittedPathRef.current = targetPath;
      return;
    }
    if (opts?.skipHistoryPush) {
      lastCommittedPathRef.current = window.location.pathname || targetPath;
      return;
    }
    lastCommittedPathRef.current = targetPath;
    if (window.history?.pushState && window.location.pathname !== targetPath) {
      try {
        window.history.pushState({ page }, '', targetPath);
      } catch {
        // ignore history restrictions in non-standard schemes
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

  const requestPageNavigation = useCallback(
    (page: PageId, opts?: { fromPopState?: boolean }) => {
      if (savingBeforeLeaveRef.current) {
        if (opts?.fromPopState) {
          replaceHistoryPath(activePageRef.current, lastCommittedPathRef.current);
        }
        return;
      }
      if (page === activePageRef.current) {
        if (opts?.fromPopState) {
          if (typeof window !== 'undefined') {
            lastCommittedPathRef.current = window.location.pathname;
          }
          // 浏览器前进/后退回到当前活动页时，撤销挂起的页面切换守卫并清理回滚路径
          if (pendingGuardRef.current?.kind === 'page') {
            rollbackPathRef.current = null;
            setPendingGuard(null);
          }
        }
        return;
      }
      const dirtyGuards = collectDirtyGuards();
      if (dirtyGuards.length === 0) {
        commitPageChange(page, { skipHistoryPush: opts?.fromPopState });
        return;
      }
      // popstate 守卫弹窗挂起期间若再触发非 popstate 导航（如 desktop:navigate），
      // 保留既有 rollbackPathRef 以保证取消后仍可回滚至原页面路径。
      if (opts?.fromPopState) {
        rollbackPathRef.current = lastCommittedPathRef.current;
      }
      setPendingGuard({
        kind: 'page',
        targetPage: page,
        dirtyLabels: dirtyGuards.map((g) => g.label).filter((v): v is string => Boolean(v)),
        canSaveAll: dirtyGuards.every((g) => g.canSave !== false),
      });
    },
    [collectDirtyGuards, commitPageChange, replaceHistoryPath],
  );

  const navigate = useCallback(
    (page: PageId) => {
      requestPageNavigation(page);
    },
    [requestPageNavigation],
  );

  // 统一拦截浏览器 popstate 与宿主 desktop:navigate 事件，确保均经过脏草稿门禁且不触发 SSE。
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onPopState = () => {
      requestPageNavigation(resolvePageFromPath(window.location.pathname), {
        fromPopState: true,
      });
    };
    window.addEventListener('popstate', onPopState);
    const unsubscribeNavigate = subscribeNavigateEvent((payload) => {
      const targetPage = resolvePageFromPath(normalizeRoutePath(payload.route));
      requestPageNavigation(targetPage);
    });
    return () => {
      window.removeEventListener('popstate', onPopState);
      unsubscribeNavigate();
    };
  }, [requestPageNavigation]);

  const requestGuardedAction = useCallback(
    (action: () => void) => {
      if (savingBeforeLeaveRef.current) return;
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
    if (savingBeforeLeaveRef.current) return;
    const rollbackPath = rollbackPathRef.current;
    rollbackPathRef.current = null;
    if (rollbackPath) {
      replaceHistoryPath(activePageRef.current, rollbackPath);
    }
    setPendingGuard(null);
  }, [replaceHistoryPath]);

  const executePending = useCallback(
    (pending: PendingNavigationGuard) => {
      if (pending.kind === 'page') {
        commitPageChange(pending.targetPage);
      } else {
        // 执行非导航动作仍停留在 activePage，若先前存在 popstate 挂起回滚路径需先回写地址栏
        const rollbackPath = rollbackPathRef.current;
        rollbackPathRef.current = null;
        if (rollbackPath) {
          replaceHistoryPath(activePageRef.current, rollbackPath);
        }
        pending.onProceed();
      }
    },
    [commitPageChange, replaceHistoryPath],
  );

  const discardAndProceed = useCallback(() => {
    if (savingBeforeLeaveRef.current) return;
    const pending = pendingGuardRef.current;
    const dirtyGuards = collectDirtyGuards();
    for (const guard of dirtyGuards) {
      guard.onDiscard();
    }
    setPendingGuard(null);
    if (pending) {
      executePending(pending);
    }
  }, [collectDirtyGuards, executePending]);

  const saveAndProceed = useCallback(async () => {
    if (savingBeforeLeaveRef.current) return;
    const pending = pendingGuardRef.current;
    if (!pending) return;
    const dirtyGuards = collectDirtyGuards();
    if (dirtyGuards.length === 0) {
      setPendingGuard(null);
      executePending(pending);
      return;
    }
    savingBeforeLeaveRef.current = true;
    setSavingBeforeLeave(true);
    try {
      for (const guard of dirtyGuards) {
        const saved = await guard.onSave();
        if (!saved) {
          // 任一草稿校验未通过或保存失败时留在当前页，关闭弹窗以便用户直接查看内联错误与 Toast。
          const rollbackPath = rollbackPathRef.current;
          rollbackPathRef.current = null;
          if (rollbackPath) {
            replaceHistoryPath(activePageRef.current, rollbackPath);
          }
          setPendingGuard(null);
          return;
        }
      }
      setPendingGuard(null);
      executePending(pending);
    } finally {
      savingBeforeLeaveRef.current = false;
      setSavingBeforeLeave(false);
    }
  }, [collectDirtyGuards, executePending, replaceHistoryPath]);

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
