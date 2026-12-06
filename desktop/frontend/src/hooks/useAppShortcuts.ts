import { useEffect, useRef } from 'react';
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

let nextHandlerId = 1;
const handlerStack: HandlerEntry[] = [];

/**
 * 供各业务页面或子标签注册 Cmd/Ctrl+S 保存与 Cmd/Ctrl+R 刷新处理器；
 * 支持父页面与当前活动子标签同时挂载，触发时按栈顶优先查找首个可用处理器。
 */
export function usePageShortcuts(handlers: PageShortcutHandlers): void {
  const handlersRef = useRef<PageShortcutHandlers>(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    const entry: HandlerEntry = { id: nextHandlerId++, ref: handlersRef };
    handlerStack.push(entry);
    return () => {
      const idx = handlerStack.findIndex((item) => item.id === entry.id);
      if (idx >= 0) {
        handlerStack.splice(idx, 1);
      }
    };
  }, []);
}

function dispatchPageAction(kind: 'save' | 'refresh'): boolean {
  for (let i = handlerStack.length - 1; i >= 0; i -= 1) {
    const fn =
      kind === 'save' ? handlerStack[i].ref.current.onSave : handlerStack[i].ref.current.onRefresh;
    if (fn) {
      fn();
      return true;
    }
  }
  return false;
}

function isEditableElement(node: EventTarget | null): boolean {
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
  // 模态弹窗打开时屏蔽底层页面快捷键，避免穿透触发后台切页或保存
  if (document.querySelector('[role="dialog"][aria-modal="true"]')) {
    return true;
  }
  return false;
}

export interface UseAppShortcutsOptions {
  navigate: (page: PageId) => void;
  onFallbackRefresh?: () => void;
}

/**
 * 全局应用内快捷键：
 * - Cmd/Ctrl + 1..7：切换 7 大核心功能页
 * - Cmd/Ctrl + ,：直达设置页
 * - Cmd/Ctrl + S：触发当前页保存
 * - Cmd/Ctrl + R：触发当前页刷新（未注册时回退全局刷新）
 */
export function useAppShortcuts({ navigate, onFallbackRefresh }: UseAppShortcutsOptions): void {
  const navigateRef = useRef(navigate);
  navigateRef.current = navigate;
  const fallbackRefreshRef = useRef(onFallbackRefresh);
  fallbackRefreshRef.current = onFallbackRefresh;

  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent) => {
      if (!(ev.metaKey || ev.ctrlKey)) return;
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
        ev.preventDefault();
        dispatchPageAction('save');
        return;
      }

      if (lower === 'r') {
        ev.preventDefault();
        if (!dispatchPageAction('refresh')) {
          fallbackRefreshRef.current?.();
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);
}
