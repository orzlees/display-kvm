import type React from 'react';
import {
  createContext,
  createElement,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
} from 'react';
import type { PageId } from '../types/api';

export const SHORTCUT_PAGE_ORDER: readonly PageId[] = [
  'workbench',
  'displays',
  'targets',
  'automation',
  'hotkeys',
  'diagnostics',
  'settings',
] as const;

export interface PageShortcutHandlers {
  onSave?: (() => void) | undefined;
  onRefresh?: (() => void) | undefined;
}

interface HandlerEntry {
  id: number;
  ref: React.MutableRefObject<PageShortcutHandlers>;
}

interface ShortcutStackState {
  nextId: number;
  entries: HandlerEntry[];
}

export interface ShortcutStackContextValue {
  register: (ref: React.MutableRefObject<PageShortcutHandlers>) => () => void;
  dispatch: (kind: 'save' | 'refresh') => boolean;
}

const ShortcutStackContext = createContext<ShortcutStackContextValue | null>(null);

function dispatchFromStack(state: ShortcutStackState, kind: 'save' | 'refresh'): boolean {
  for (let i = state.entries.length - 1; i >= 0; i -= 1) {
    const entry = state.entries[i];
    const fn = kind === 'save' ? entry.ref.current.onSave : entry.ref.current.onRefresh;
    if (fn) {
      fn();
      return true;
    }
  }
  return false;
}

function registerInStack(
  state: ShortcutStackState,
  ref: React.MutableRefObject<PageShortcutHandlers>,
): () => void {
  const entry: HandlerEntry = { id: state.nextId++, ref };
  state.entries.push(entry);
  return () => {
    const idx = state.entries.findIndex((item) => item.id === entry.id);
    if (idx >= 0) {
      state.entries.splice(idx, 1);
    }
  };
}

/**
 * 轻量化页面快捷键栈 Provider：将原先模块级单例栈迁入 React Context，
 * 避免多根挂载或测试并发场景下跨实例串台污染。
 */
export function ShortcutStackProvider({ children }: { children: React.ReactNode }) {
  const stateRef = useRef<ShortcutStackState>({ nextId: 1, entries: [] });

  const register = useCallback(
    (ref: React.MutableRefObject<PageShortcutHandlers>) => registerInStack(stateRef.current, ref),
    [],
  );
  const dispatch = useCallback(
    (kind: 'save' | 'refresh') => dispatchFromStack(stateRef.current, kind),
    [],
  );

  const value = useMemo<ShortcutStackContextValue>(
    () => ({ register, dispatch }),
    [register, dispatch],
  );

  return createElement(ShortcutStackContext.Provider, { value }, children);
}

/**
 * 供各业务页面或子标签注册 Cmd/Ctrl+S 保存与 Cmd/Ctrl+R 刷新处理器；
 * 支持父页面与当前活动子标签同时挂载，触发时按栈顶优先查找首个可用处理器。
 * 无 ShortcutStackProvider 时兜底使用组件实例局部栈，杜绝模块级单例污染。
 */
export function usePageShortcuts(handlers: PageShortcutHandlers): void {
  const ctx = useContext(ShortcutStackContext);
  const localStackRef = useRef<ShortcutStackState>({ nextId: 1, entries: [] });
  const handlersRef = useRef<PageShortcutHandlers>(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    if (ctx) {
      return ctx.register(handlersRef);
    }
    return registerInStack(localStackRef.current, handlersRef);
  }, [ctx]);
}

export function isEditableElement(node: EventTarget | null): boolean {
  if (!(node instanceof HTMLElement)) return false;
  const tag = node.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if (node.isContentEditable) {
    return true;
  }
  if (node.closest('[contenteditable="true"], [contenteditable=""], [role="textbox"]')) {
    return true;
  }
  return false;
}

function isShortcutBlocked(ev: KeyboardEvent): boolean {
  if (ev.isComposing || ev.altKey || ev.shiftKey) {
    return true;
  }
  if (isEditableElement(ev.target) || isEditableElement(document.activeElement)) {
    return true;
  }
  // 热键录制期间禁止截获任何组合键，确保录制器可完整捕获 Cmd/Ctrl+1..7 / S / R / ,
  if (document.querySelector('[data-hotkey-recording="true"]')) {
    return true;
  }
  // 模态弹窗或下拉选项列表展开时屏蔽底层页面快捷键，避免穿透触发切页或保存
  if (document.querySelector('[role="dialog"][aria-modal="true"], [role="listbox"]')) {
    return true;
  }
  return false;
}

function resolvePlatform(explicit?: string): string {
  if (explicit?.trim()) {
    return explicit.trim().toLowerCase();
  }
  if (typeof document !== 'undefined') {
    return document.documentElement.dataset.platform?.trim().toLowerCase() ?? '';
  }
  return '';
}

function matchesPrimaryModifier(ev: KeyboardEvent, platform: string): boolean {
  // 按平台严格收敛主修饰键：macOS 仅响应 Command，非 macOS 仅响应 Ctrl，避免跨键误触发
  if (platform === 'darwin') {
    return ev.metaKey && !ev.ctrlKey && !ev.altKey;
  }
  return ev.ctrlKey && !ev.metaKey && !ev.altKey;
}

export interface UseAppShortcutsOptions {
  navigate: (page: PageId) => void;
  onFallbackRefresh?: () => void;
  platform?: string;
}

/**
 * 全局应用内快捷键：
 * - Cmd/Ctrl + 1..7：切换 7 大核心功能页
 * - Cmd/Ctrl + ,：直达设置页
 * - Cmd/Ctrl + S：触发当前页保存（未注册 onSave 时不拦截浏览器默认行为）
 * - Cmd/Ctrl + R：触发当前页刷新（未注册时回退全局刷新）
 */
export function useAppShortcuts({
  navigate,
  onFallbackRefresh,
  platform,
}: UseAppShortcutsOptions): void {
  const ctx = useContext(ShortcutStackContext);
  const localStackRef = useRef<ShortcutStackState>({ nextId: 1, entries: [] });
  const navigateRef = useRef(navigate);
  navigateRef.current = navigate;
  const fallbackRefreshRef = useRef(onFallbackRefresh);
  fallbackRefreshRef.current = onFallbackRefresh;
  const platformRef = useRef(platform);
  platformRef.current = platform;

  useEffect(() => {
    const dispatch = (kind: 'save' | 'refresh') =>
      ctx ? ctx.dispatch(kind) : dispatchFromStack(localStackRef.current, kind);

    const onKeyDown = (ev: KeyboardEvent) => {
      if (!matchesPrimaryModifier(ev, resolvePlatform(platformRef.current))) return;
      if (isShortcutBlocked(ev)) return;

      const key = ev.key;
      if (key >= '1' && key <= '7') {
        const index = Number(key) - 1;
        const targetPage = SHORTCUT_PAGE_ORDER[index];
        if (targetPage) {
          ev.preventDefault();
          navigateRef.current(targetPage);
        }
        return;
      }

      if (key === ',') {
        ev.preventDefault();
        navigateRef.current('settings');
        return;
      }

      const lower = key.toLowerCase();
      if (lower === 's') {
        if (dispatch('save')) {
          ev.preventDefault();
        }
        return;
      }

      if (lower === 'r') {
        if (dispatch('refresh')) {
          ev.preventDefault();
          return;
        }
        if (fallbackRefreshRef.current) {
          ev.preventDefault();
          fallbackRefreshRef.current();
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [ctx]);
}
