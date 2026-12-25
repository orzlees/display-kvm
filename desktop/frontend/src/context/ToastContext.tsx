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

export type ToastTone = 'info' | 'success' | 'warning' | 'danger';

export interface ToastAction {
  label: string;
  onClick: () => void;
}

export interface ToastItem {
  id: string;
  title: string;
  description?: string;
  tone: ToastTone;
  duration: number;
  action?: ToastAction;
  copyText?: string;
  copyLabel?: string;
  copiedLabel?: string;
  copyFailedLabel?: string;
  count?: number;
  updatedAt?: number;
}

export interface ToastInput {
  /** 可选业务去重键；命中已有同 id 条目时原地更新并递增 count/updatedAt */
  id?: string;
  title: string;
  description?: string;
  tone?: ToastTone;
  duration?: number;
  action?: ToastAction;
  copyText?: string;
  copyLabel?: string;
  copiedLabel?: string;
  copyFailedLabel?: string;
}

export interface ToastStateContextValue {
  toasts: ToastItem[];
}

export interface ToastActionsContextValue {
  toast: (input: ToastInput) => string;
  dismissToast: (id: string) => void;
}

export interface ToastContextValue extends ToastStateContextValue, ToastActionsContextValue {}

interface ToastViewportRegistry {
  registerViewport: () => () => void;
}

const DEFAULT_TOAST_DURATION: Record<ToastTone, number> = {
  info: 4500,
  success: 4500,
  warning: 5500,
  danger: 6500,
};

// 将高频变更的 toasts 列表与稳定引用的 toast/dismissToast 动作拆分为独立 Context，
// 确保仅触发提示的业务组件在 Toast 弹出或消失时不会发生重渲染。
const ToastStateContext = createContext<ToastStateContextValue | null>(null);
const ToastActionsContext = createContext<ToastActionsContextValue | null>(null);
// 独立的视口注册通道：引用计数变更不触发任何状态/动作消费者重渲染
const ToastViewportRegistryContext = createContext<ToastViewportRegistry | null>(null);

function isSameErrorToast(
  existing: ToastItem,
  next: {
    tone: ToastTone;
    title: string;
    description?: string;
    copyText?: string;
  },
): boolean {
  return (
    existing.tone === 'danger' &&
    next.tone === 'danger' &&
    existing.title === next.title &&
    existing.description === next.description &&
    existing.copyText === next.copyText
  );
}

export interface ToastProviderProps {
  children: React.ReactNode;
}

export function ToastProvider({ children }: ToastProviderProps) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastsRef = useRef<ToastItem[]>([]);
  const toastTimers = useRef<Map<string, number>>(new Map());
  const viewportCountRef = useRef(0);
  const updateSeqRef = useRef(0);
  const mountedRef = useRef(true);

  const clearFallbackTimer = useCallback((id: string) => {
    const timer = toastTimers.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      toastTimers.current.delete(id);
    }
  }, []);

  const clearAllFallbackTimers = useCallback(() => {
    for (const timer of toastTimers.current.values()) {
      window.clearTimeout(timer);
    }
    toastTimers.current.clear();
  }, []);

  const applyToasts = useCallback((updater: (prev: ToastItem[]) => ToastItem[]) => {
    const next = updater(toastsRef.current);
    toastsRef.current = next;
    setToasts(next);
  }, []);

  const scheduleFallbackTimer = useCallback(
    (id: string, duration: number) => {
      clearFallbackTimer(id);
      // 仅在无 ToastViewport 挂载时启用兜底自动清理；有视口时由视口单一定时器接管以防双定时器竞态
      if (viewportCountRef.current > 0 || duration <= 0 || typeof window === 'undefined') {
        return;
      }
      const timer = window.setTimeout(() => {
        toastTimers.current.delete(id);
        applyToasts((prev) => prev.filter((tItem) => tItem.id !== id));
      }, duration);
      toastTimers.current.set(id, timer);
    },
    [applyToasts, clearFallbackTimer],
  );

  const dismissToast = useCallback(
    (id: string) => {
      clearFallbackTimer(id);
      applyToasts((prev) => prev.filter((item) => item.id !== id));
    },
    [applyToasts, clearFallbackTimer],
  );

  const toast = useCallback(
    (input: ToastInput): string => {
      const tone = input.tone ?? 'info';
      const duration = input.duration ?? DEFAULT_TOAST_DURATION[tone];
      const nextSeq = ++updateSeqRef.current;

      // 去重规则：显式传入 id 时按 id 合并；未传 id 时仅自动合并同类 danger 错误，
      // 避免影响连续弹出相同文案 success/info/warning 通知的既有隔离行为。
      const prevList = toastsRef.current;
      const existing = input.id
        ? prevList.find((item) => item.id === input.id)
        : tone === 'danger'
          ? prevList.find((item) =>
              isSameErrorToast(item, {
                tone,
                title: input.title,
                description: input.description,
                copyText: input.copyText,
              }),
            )
          : undefined;

      const resolvedId =
        existing?.id ?? input.id ?? `toast-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;

      const nextItem: ToastItem = {
        id: resolvedId,
        title: input.title,
        description: input.description,
        tone,
        duration,
        action: input.action,
        copyText: input.copyText,
        copyLabel: input.copyLabel,
        copiedLabel: input.copiedLabel,
        copyFailedLabel: input.copyFailedLabel,
        count: existing ? (existing.count ?? 1) + 1 : 1,
        updatedAt: nextSeq,
      };

      if (existing) {
        applyToasts((prev) => {
          const rest = prev.filter((item) => item.id !== resolvedId);
          return [...rest, nextItem];
        });
      } else {
        applyToasts((prev) => {
          const kept = prev.slice(-3);
          const keptIds = new Set(kept.map((item) => item.id));
          for (const dropped of prev) {
            if (!keptIds.has(dropped.id)) {
              clearFallbackTimer(dropped.id);
            }
          }
          return [...kept, nextItem];
        });
      }

      scheduleFallbackTimer(resolvedId, duration);
      return resolvedId;
    },
    [applyToasts, clearFallbackTimer, scheduleFallbackTimer],
  );

  const viewportRegistry = useMemo<ToastViewportRegistry>(
    () => ({
      registerViewport: () => {
        viewportCountRef.current += 1;
        if (viewportCountRef.current === 1) {
          // 首个 ToastViewport 挂载时立即移交计时所有权，消除与 Provider 兜底定时器的竞态
          clearAllFallbackTimers();
        }
        let released = false;
        return () => {
          if (released) return;
          released = true;
          viewportCountRef.current = Math.max(0, viewportCountRef.current - 1);
          if (viewportCountRef.current === 0 && mountedRef.current) {
            for (const item of toastsRef.current) {
              if (item.duration > 0 && !toastTimers.current.has(item.id)) {
                scheduleFallbackTimer(item.id, item.duration);
              }
            }
          }
        };
      },
    }),
    [clearAllFallbackTimers, scheduleFallbackTimer],
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearAllFallbackTimers();
    };
  }, [clearAllFallbackTimers]);

  const stateValue = useMemo<ToastStateContextValue>(() => ({ toasts }), [toasts]);
  const actionsValue = useMemo<ToastActionsContextValue>(
    () => ({ toast, dismissToast }),
    [toast, dismissToast],
  );

  return (
    <ToastViewportRegistryContext.Provider value={viewportRegistry}>
      <ToastActionsContext.Provider value={actionsValue}>
        <ToastStateContext.Provider value={stateValue}>{children}</ToastStateContext.Provider>
      </ToastActionsContext.Provider>
    </ToastViewportRegistryContext.Provider>
  );
}

/**
 * 非抛错可选注册 Hook：当 ToastViewport 挂载于 ToastProvider 内时登记自身引用计数，
 * 交由视口单一定时器接管；在无 ToastProvider 的独立挂载场景下安全 no-op。
 */
export function useToastViewportRegistration(): void {
  const registry = useContext(ToastViewportRegistryContext);
  useEffect(() => {
    if (!registry) return;
    return registry.registerViewport();
  }, [registry]);
}

export function useToastActions(): ToastActionsContextValue {
  const ctx = useContext(ToastActionsContext);
  if (!ctx) {
    throw new Error('useToastActions must be used within ToastProvider');
  }
  return ctx;
}

export function useToastState(): ToastStateContextValue {
  const ctx = useContext(ToastStateContext);
  if (!ctx) {
    throw new Error('useToastState must be used within ToastProvider');
  }
  return ctx;
}

export function useToast(): ToastContextValue {
  const { toasts } = useToastState();
  const { toast, dismissToast } = useToastActions();
  return useMemo(() => ({ toasts, toast, dismissToast }), [toasts, toast, dismissToast]);
}
