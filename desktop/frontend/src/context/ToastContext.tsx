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

export interface ToastStateContextValue {
  toasts: ToastItem[];
}

export interface ToastActionsContextValue {
  toast: (input: ToastInput) => string;
  dismissToast: (id: string) => void;
}

export interface ToastContextValue extends ToastStateContextValue, ToastActionsContextValue {}

// 将高频变更的 toasts 列表与稳定引用的 toast/dismissToast 动作拆分为独立 Context，
// 确保仅触发提示的业务组件在 Toast 弹出或消失时不会发生重渲染。
const ToastStateContext = createContext<ToastStateContextValue | null>(null);
const ToastActionsContext = createContext<ToastActionsContextValue | null>(null);

export interface ToastProviderProps {
  children: React.ReactNode;
}

export function ToastProvider({ children }: ToastProviderProps) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastTimers = useRef<Map<string, number>>(new Map());

  const dismissToast = useCallback((id: string) => {
    const timer = toastTimers.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      toastTimers.current.delete(id);
    }
    setToasts((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const toast = useCallback((input: ToastInput): string => {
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
  }, []);

  useEffect(() => {
    return () => {
      for (const timer of toastTimers.current.values()) {
        window.clearTimeout(timer);
      }
      toastTimers.current.clear();
    };
  }, []);

  const stateValue = useMemo<ToastStateContextValue>(() => ({ toasts }), [toasts]);
  const actionsValue = useMemo<ToastActionsContextValue>(
    () => ({ toast, dismissToast }),
    [toast, dismissToast],
  );

  return (
    <ToastActionsContext.Provider value={actionsValue}>
      <ToastStateContext.Provider value={stateValue}>{children}</ToastStateContext.Provider>
    </ToastActionsContext.Provider>
  );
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
