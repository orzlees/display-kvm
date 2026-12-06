import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ToastItem, ToastTone } from '../../context/ToastContext';

export interface ToastViewportProps {
  toasts: ToastItem[];
  onDismiss: (id: string) => void;
  dismissLabel?: string;
  exitDurationMs?: number;
}

const ICON_MAP: Record<ToastTone, React.ReactNode> = {
  info: <Info className="h-4 w-4 text-[var(--accent)] shrink-0" aria-hidden="true" />,
  success: (
    <CheckCircle2 className="h-4 w-4 text-[var(--success-dot)] shrink-0" aria-hidden="true" />
  ),
  warning: (
    <AlertTriangle className="h-4 w-4 text-[var(--warning-dot)] shrink-0" aria-hidden="true" />
  ),
  danger: <AlertCircle className="h-4 w-4 text-[var(--danger-dot)] shrink-0" aria-hidden="true" />,
};

const BORDER_MAP: Record<ToastTone, string> = {
  info: 'border-[var(--border-default)]',
  success: 'border-[var(--success-border)]',
  warning: 'border-[var(--warning-border)]',
  danger: 'border-[var(--danger-border)]',
};

interface ManagedToast {
  item: ToastItem;
  paused: boolean;
  exiting: boolean;
}

interface TimerMeta {
  remainingMs: number;
  startedAt: number;
  paused: boolean;
  everPaused: boolean;
  manuallyDismissed: boolean;
  timerId: number | null;
  exitTimerId: number | null;
}

/**
 * 统一 Toast 视口：支持鼠标悬停/键盘聚焦暂停自动消失倒计时（离开后按剩余时间恢复）以及平滑进出动画；
 * 即使上游 ToastProvider 按原始 duration 提前移除条目，正在悬停或已延期的条目也会由视口安全暂留直至剩余时间归零。
 */
export function ToastViewport({
  toasts,
  onDismiss,
  dismissLabel = 'Dismiss',
  exitDurationMs = 150,
}: ToastViewportProps) {
  const [entries, setEntries] = useState<ManagedToast[]>(() =>
    toasts.map((item) => ({ item, paused: false, exiting: false })),
  );
  const metaMapRef = useRef<Map<string, TimerMeta>>(new Map());
  const onDismissRef = useRef(onDismiss);
  onDismissRef.current = onDismiss;

  const removeEntry = useCallback((id: string) => {
    const meta = metaMapRef.current.get(id);
    if (meta) {
      if (meta.timerId !== null) window.clearTimeout(meta.timerId);
      if (meta.exitTimerId !== null) window.clearTimeout(meta.exitTimerId);
      metaMapRef.current.delete(id);
    }
    setEntries((prev) => prev.filter((e) => e.item.id !== id));
  }, []);

  const beginExit = useCallback(
    (id: string, notifyParent: boolean) => {
      const meta = metaMapRef.current.get(id);
      if (meta) {
        if (meta.timerId !== null) {
          window.clearTimeout(meta.timerId);
          meta.timerId = null;
        }
        meta.remainingMs = 0;
        meta.paused = false;
      }
      if (notifyParent) {
        onDismissRef.current(id);
      }
      if (exitDurationMs <= 0) {
        removeEntry(id);
        return;
      }
      setEntries((prev) => prev.map((e) => (e.item.id === id ? { ...e, exiting: true } : e)));
      if (meta && meta.exitTimerId === null) {
        meta.exitTimerId = window.setTimeout(() => {
          removeEntry(id);
        }, exitDurationMs);
      } else if (!meta) {
        window.setTimeout(() => removeEntry(id), exitDurationMs);
      }
    },
    [exitDurationMs, removeEntry],
  );

  const scheduleCountdown = useCallback(
    (id: string, durationMs: number) => {
      const meta = metaMapRef.current.get(id);
      if (!meta || durationMs <= 0) return;
      if (meta.timerId !== null) {
        window.clearTimeout(meta.timerId);
      }
      meta.remainingMs = durationMs;
      meta.startedAt = Date.now();
      meta.paused = false;
      meta.timerId = window.setTimeout(() => {
        meta.timerId = null;
        beginExit(id, true);
      }, durationMs);
    },
    [beginExit],
  );

  // 同步上游 toasts 增删：新增立即启动计时；若上游移除了正暂停或曾延期的条目则继续暂留至到期
  useEffect(() => {
    const incomingIds = new Set(toasts.map((t) => t.id));

    for (const item of toasts) {
      if (!metaMapRef.current.has(item.id)) {
        const meta: TimerMeta = {
          remainingMs: item.duration,
          startedAt: Date.now(),
          paused: false,
          everPaused: false,
          manuallyDismissed: false,
          timerId: null,
          exitTimerId: null,
        };
        metaMapRef.current.set(item.id, meta);
        if (item.duration > 0) {
          scheduleCountdown(item.id, item.duration);
        }
      }
    }

    setEntries((prev) => {
      const next: ManagedToast[] = [];
      const seen = new Set<string>();

      for (const existing of prev) {
        const id = existing.item.id;
        if (incomingIds.has(id)) {
          const fresh = toasts.find((t) => t.id === id) ?? existing.item;
          next.push({ ...existing, item: fresh });
          seen.add(id);
        } else {
          const meta = metaMapRef.current.get(id);
          const shouldHold =
            meta &&
            !meta.manuallyDismissed &&
            !existing.exiting &&
            (meta.paused || (meta.everPaused && meta.remainingMs > 0));
          if (shouldHold) {
            next.push(existing);
            seen.add(id);
          } else if (existing.exiting) {
            next.push(existing);
            seen.add(id);
          } else {
            // 上游已主动移除且未暂停：直接清理
            if (meta) {
              if (meta.timerId !== null) window.clearTimeout(meta.timerId);
              if (meta.exitTimerId !== null) window.clearTimeout(meta.exitTimerId);
              metaMapRef.current.delete(id);
            }
          }
        }
      }

      for (const item of toasts) {
        if (!seen.has(item.id)) {
          next.push({ item, paused: false, exiting: false });
        }
      }
      return next;
    });
  }, [toasts, scheduleCountdown]);

  // 卸载清理所有定时器
  useEffect(() => {
    const map = metaMapRef.current;
    return () => {
      for (const meta of map.values()) {
        if (meta.timerId !== null) window.clearTimeout(meta.timerId);
        if (meta.exitTimerId !== null) window.clearTimeout(meta.exitTimerId);
      }
      map.clear();
    };
  }, []);

  const handlePause = useCallback((id: string) => {
    const meta = metaMapRef.current.get(id);
    if (!meta || meta.paused || meta.manuallyDismissed || meta.exitTimerId !== null) return;
    if (meta.timerId !== null) {
      window.clearTimeout(meta.timerId);
      meta.timerId = null;
    }
    const elapsed = Math.max(0, Date.now() - meta.startedAt);
    meta.remainingMs = Math.max(0, meta.remainingMs - elapsed);
    meta.paused = true;
    meta.everPaused = true;
    setEntries((prev) => prev.map((e) => (e.item.id === id ? { ...e, paused: true } : e)));
  }, []);

  const handleResume = useCallback(
    (id: string) => {
      const meta = metaMapRef.current.get(id);
      if (!meta?.paused || meta.manuallyDismissed || meta.exitTimerId !== null) return;
      meta.paused = false;
      setEntries((prev) => prev.map((e) => (e.item.id === id ? { ...e, paused: false } : e)));
      if (meta.remainingMs > 0) {
        scheduleCountdown(id, meta.remainingMs);
      } else if (meta.everPaused) {
        beginExit(id, true);
      }
    },
    [scheduleCountdown, beginExit],
  );

  const handleManualDismiss = useCallback(
    (id: string) => {
      const meta = metaMapRef.current.get(id);
      if (meta) {
        meta.manuallyDismissed = true;
      }
      beginExit(id, true);
    },
    [beginExit],
  );

  if (entries.length === 0) return null;

  return (
    <div
      aria-live="polite"
      aria-atomic="false"
      className="fixed bottom-4 right-4 z-50 flex flex-col gap-2 w-[340px] max-w-[calc(100vw-2rem)] pointer-events-none"
    >
      {entries.map(({ item, paused, exiting }) => (
        // biome-ignore lint/a11y/noStaticElementInteractions: Toast 悬停与子焦点事件用于暂停自动消失计时（WCAG 2.2.1）
        <div
          key={item.id}
          role={item.tone === 'danger' ? 'alert' : 'status'}
          data-toast-id={item.id}
          data-toast-paused={paused ? 'true' : 'false'}
          data-toast-exiting={exiting ? 'true' : 'false'}
          onMouseEnter={() => handlePause(item.id)}
          onMouseLeave={() => handleResume(item.id)}
          onFocus={() => handlePause(item.id)}
          onBlur={(ev) => {
            const nextTarget = ev.relatedTarget as Node | null;
            if (nextTarget && ev.currentTarget.contains(nextTarget)) return;
            handleResume(item.id);
          }}
          className={[
            'pointer-events-auto flex items-start gap-2.5 px-3.5 py-2.5 rounded-[var(--radius-md)]',
            'bg-[var(--bg-surface-elevated)] border shadow-[var(--shadow-md)]',
            'transition-shadow duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
            exiting ? 'dk-toast-exit' : 'dk-toast-enter',
            paused ? 'shadow-[var(--shadow-lg)]' : '',
            BORDER_MAP[item.tone],
          ]
            .filter(Boolean)
            .join(' ')}
        >
          <div className="mt-0.5">{ICON_MAP[item.tone]}</div>
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--text-primary)] leading-snug">
              {item.title}
            </div>
            {item.description && (
              <div className="mt-0.5 text-[12px] text-[var(--text-secondary)] leading-relaxed">
                {item.description}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={() => handleManualDismiss(item.id)}
            aria-label={dismissLabel}
            className="p-0.5 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      ))}
    </div>
  );
}
