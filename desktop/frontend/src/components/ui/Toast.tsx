import { AlertCircle, AlertTriangle, Check, CheckCircle2, Copy, Info, X } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  type ToastItem,
  type ToastTone,
  useToastViewportRegistration,
} from '../../context/ToastContext';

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
  duration: number;
  remainingMs: number;
  startedAt: number;
  paused: boolean;
  everPaused: boolean;
  activeHover: boolean;
  activeFocus: boolean;
  manuallyDismissed: boolean;
  lastUpdatedAt: number | undefined;
  timerId: number | null;
  exitTimerId: number | null;
}

type PauseSource = 'pointer' | 'focus';

type CopyState = 'idle' | 'copied' | 'failed';

interface ToastCardProps {
  entry: ManagedToast;
  dismissLabel: string;
  onPause: (id: string, source: PauseSource) => void;
  onResume: (id: string, source: PauseSource) => void;
  onDismiss: (id: string) => void;
}

function ToastCard({ entry, dismissLabel, onPause, onResume, onDismiss }: ToastCardProps) {
  const { item, paused, exiting } = entry;
  const [copyState, setCopyState] = useState<CopyState>('idle');
  const copyResetTimerRef = useRef<number | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (copyResetTimerRef.current !== null) {
        window.clearTimeout(copyResetTimerRef.current);
        copyResetTimerRef.current = null;
      }
    };
  }, []);

  const handleCopy = useCallback(async () => {
    if (!item.copyText) return;
    if (copyResetTimerRef.current !== null) {
      window.clearTimeout(copyResetTimerRef.current);
      copyResetTimerRef.current = null;
    }
    try {
      if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
        throw new Error('Clipboard API unavailable');
      }
      await navigator.clipboard.writeText(item.copyText);
      if (!mountedRef.current) return;
      setCopyState('copied');
    } catch {
      if (!mountedRef.current) return;
      setCopyState('failed');
    }
    copyResetTimerRef.current = window.setTimeout(() => {
      copyResetTimerRef.current = null;
      if (mountedRef.current) {
        setCopyState('idle');
      }
    }, 2000);
  }, [item.copyText]);

  const copyLabel =
    copyState === 'copied'
      ? (item.copiedLabel ?? 'Copied')
      : copyState === 'failed'
        ? (item.copyFailedLabel ?? 'Copy failed')
        : (item.copyLabel ?? 'Copy');

  const count = item.count ?? 1;

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: Toast 悬停与子焦点事件用于暂停自动消失计时（WCAG 2.2.1）
    <div
      role={item.tone === 'danger' ? undefined : 'status'}
      data-toast-id={item.id}
      data-toast-paused={paused ? 'true' : 'false'}
      data-toast-exiting={exiting ? 'true' : 'false'}
      onMouseEnter={() => onPause(item.id, 'pointer')}
      onMouseLeave={() => onResume(item.id, 'pointer')}
      onFocus={() => onPause(item.id, 'focus')}
      onBlur={(ev) => {
        const nextTarget = ev.relatedTarget as Node | null;
        if (nextTarget && ev.currentTarget.contains(nextTarget)) return;
        onResume(item.id, 'focus');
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
      <div className="min-w-0 flex-1 select-text">
        <div className="flex items-center gap-1.5 text-[13px] font-medium text-[var(--text-primary)] leading-snug">
          <span className="min-w-0 break-words">{item.title}</span>
          {count > 1 && (
            <span
              data-testid="toast-count-badge"
              className="shrink-0 rounded-full bg-[var(--bg-surface-hover)] px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-[var(--text-secondary)]"
            >
              ×{count}
            </span>
          )}
        </div>
        {item.description && (
          <div className="mt-0.5 text-[12px] text-[var(--text-secondary)] leading-relaxed break-words">
            {item.description}
          </div>
        )}
        {(item.action || item.copyText) && (
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            {item.action && (
              <button
                type="button"
                onClick={item.action.onClick}
                className="inline-flex items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 py-0.5 text-[11px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors"
              >
                {item.action.label}
              </button>
            )}
            {item.copyText && (
              <button
                type="button"
                data-copy-state={copyState}
                onClick={() => {
                  void handleCopy();
                }}
                className={[
                  'inline-flex items-center gap-1 rounded-[var(--radius-sm)] border px-2 py-0.5 text-[11px] font-medium cursor-pointer transition-colors',
                  copyState === 'failed'
                    ? 'border-[var(--danger-border)] text-[var(--danger-text)] bg-[var(--bg-surface)]'
                    : 'border-[var(--border-default)] text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] bg-[var(--bg-surface)]',
                ].join(' ')}
              >
                {copyState === 'copied' ? (
                  <Check className="h-3 w-3 shrink-0" aria-hidden="true" />
                ) : (
                  <Copy className="h-3 w-3 shrink-0" aria-hidden="true" />
                )}
                <span>{copyLabel}</span>
              </button>
            )}
          </div>
        )}
      </div>
      <button
        type="button"
        onClick={() => onDismiss(item.id)}
        aria-label={dismissLabel}
        className="p-0.5 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors shrink-0"
      >
        <X className="h-3.5 w-3.5" aria-hidden="true" />
      </button>
    </div>
  );
}

/**
 * 统一 Toast 视口：常驻分离 polite/assertive 双 aria-live 区域，单一定时器驱动悬停暂停/恢复与退出动画；
 * 挂载在 ToastProvider 内时通过可选注册 Hook 接管计时，独立挂载于无 Provider 场景时安全 no-op。
 */
export function ToastViewport({
  toasts,
  onDismiss,
  dismissLabel = 'Dismiss',
  exitDurationMs = 160,
}: ToastViewportProps) {
  useToastViewportRegistration();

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

  // 同步上游 toasts 增删与去重复活：命中同 id 且 updatedAt 递增时取消退出/旧倒计时并满额重启
  useEffect(() => {
    const incomingById = new Map(toasts.map((t) => [t.id, t]));
    const revivedIds = new Set<string>();

    for (const item of toasts) {
      const existingMeta = metaMapRef.current.get(item.id);
      if (!existingMeta) {
        const meta: TimerMeta = {
          duration: item.duration,
          remainingMs: item.duration,
          startedAt: Date.now(),
          paused: false,
          everPaused: false,
          activeHover: false,
          activeFocus: false,
          manuallyDismissed: false,
          lastUpdatedAt: item.updatedAt,
          timerId: null,
          exitTimerId: null,
        };
        metaMapRef.current.set(item.id, meta);
        if (item.duration > 0) {
          scheduleCountdown(item.id, item.duration);
        }
      } else if (item.updatedAt !== undefined && item.updatedAt !== existingMeta.lastUpdatedAt) {
        // 去重命中（包括退出动画窗口中途）：取消在途倒计时与退出句柄并满额复位
        if (existingMeta.timerId !== null) {
          window.clearTimeout(existingMeta.timerId);
          existingMeta.timerId = null;
        }
        if (existingMeta.exitTimerId !== null) {
          window.clearTimeout(existingMeta.exitTimerId);
          existingMeta.exitTimerId = null;
        }
        existingMeta.lastUpdatedAt = item.updatedAt;
        existingMeta.manuallyDismissed = false;
        existingMeta.duration = item.duration;
        existingMeta.remainingMs = item.duration;
        existingMeta.startedAt = Date.now();
        existingMeta.everPaused = false;
        revivedIds.add(item.id);
        if (item.duration <= 0) {
          // 若同 id 复活为常驻 Toast，强制复位暂停标记防止后续移出/失焦误触发退出
          existingMeta.paused = false;
          existingMeta.everPaused = false;
        } else if (existingMeta.activeHover || existingMeta.activeFocus) {
          existingMeta.paused = true;
          existingMeta.everPaused = true;
        } else {
          existingMeta.paused = false;
          scheduleCountdown(item.id, item.duration);
        }
      }
    }

    setEntries((prev) => {
      const next: ManagedToast[] = [];
      const seen = new Set<string>();

      for (const existing of prev) {
        const id = existing.item.id;
        const fresh = incomingById.get(id);
        if (fresh) {
          const revived = revivedIds.has(id);
          const meta = metaMapRef.current.get(id);
          next.push({
            item: fresh,
            paused: revived ? Boolean(meta?.paused) : existing.paused,
            exiting: revived ? false : existing.exiting,
          });
          seen.add(id);
        } else {
          const meta = metaMapRef.current.get(id);
          const shouldHold =
            meta &&
            !meta.manuallyDismissed &&
            !existing.exiting &&
            (meta.paused || (meta.everPaused && meta.remainingMs > 0));
          if (shouldHold || existing.exiting) {
            next.push(existing);
            seen.add(id);
          } else if (meta) {
            // 上游已主动移除且未暂停：直接清理
            if (meta.timerId !== null) window.clearTimeout(meta.timerId);
            if (meta.exitTimerId !== null) window.clearTimeout(meta.exitTimerId);
            metaMapRef.current.delete(id);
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

  const handlePause = useCallback((id: string, source: PauseSource) => {
    const meta = metaMapRef.current.get(id);
    if (!meta) return;
    if (source === 'pointer') {
      meta.activeHover = true;
    } else {
      meta.activeFocus = true;
    }
    // 常驻 Toast（duration <= 0）无自动消失倒计时，跳过暂停标记防恢复时误触 beginExit
    if (meta.duration <= 0 || meta.paused || meta.manuallyDismissed || meta.exitTimerId !== null) {
      return;
    }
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
    (id: string, source: PauseSource) => {
      const meta = metaMapRef.current.get(id);
      if (!meta) return;
      if (source === 'pointer') {
        meta.activeHover = false;
      } else {
        meta.activeFocus = false;
      }
      // 悬停与焦点任一仍激活，或条目已为常驻时，均不恢复倒计时或触发退出
      if (meta.activeHover || meta.activeFocus || meta.duration <= 0) return;
      if (!meta.paused || meta.manuallyDismissed || meta.exitTimerId !== null) return;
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

  const politeEntries = entries.filter((entry) => entry.item.tone !== 'danger');
  const assertiveEntries = entries.filter((entry) => entry.item.tone === 'danger');

  return (
    <div className="fixed bottom-4 right-4 z-50 flex flex-col gap-2 w-[340px] max-w-[calc(100vw-2rem)] pointer-events-none">
      {/* 常驻双 aria-live 区域：空列表不卸载、外层不设 role="status"，danger 与非 danger 严格分离 */}
      <div
        data-toast-region="polite"
        aria-live="polite"
        aria-atomic="false"
        className="flex flex-col gap-2"
      >
        {politeEntries.map((entry) => (
          <ToastCard
            key={entry.item.id}
            entry={entry}
            dismissLabel={dismissLabel}
            onPause={handlePause}
            onResume={handleResume}
            onDismiss={handleManualDismiss}
          />
        ))}
      </div>
      <div
        data-toast-region="assertive"
        aria-live="assertive"
        aria-atomic="false"
        className="flex flex-col gap-2"
      >
        {assertiveEntries.map((entry) => (
          <ToastCard
            key={entry.item.id}
            entry={entry}
            dismissLabel={dismissLabel}
            onPause={handlePause}
            onResume={handleResume}
            onDismiss={handleManualDismiss}
          />
        ))}
      </div>
    </div>
  );
}
