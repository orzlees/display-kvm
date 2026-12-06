import { Info } from 'lucide-react';
import React, { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

export type TooltipSide = 'top' | 'bottom' | 'left' | 'right';
export type TooltipAlign = 'center' | 'start' | 'end';

export interface TooltipProps {
  content: React.ReactNode;
  children: React.ReactNode;
  side?: TooltipSide;
  align?: TooltipAlign;
  delayMs?: number;
  disabled?: boolean;
  maxWidth?: number;
  className?: string;
}

const GAP = 8;
const VIEWPORT_PAD = 8;

interface Coords {
  top: number;
  left: number;
  side: TooltipSide;
}

function computeTooltipCoords(
  triggerRect: DOMRect,
  tipWidth: number,
  tipHeight: number,
  preferredSide: TooltipSide,
  align: TooltipAlign,
): Coords {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024;
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768;

  let side = preferredSide;
  const spaceTop = triggerRect.top - VIEWPORT_PAD;
  const spaceBottom = vh - triggerRect.bottom - VIEWPORT_PAD;
  const spaceLeft = triggerRect.left - VIEWPORT_PAD;
  const spaceRight = vw - triggerRect.right - VIEWPORT_PAD;

  // 视口边界空间不足时自动翻转，避免浮层被窗口裁切
  if (side === 'top' && spaceTop < tipHeight + GAP && spaceBottom > spaceTop) {
    side = 'bottom';
  } else if (side === 'bottom' && spaceBottom < tipHeight + GAP && spaceTop > spaceBottom) {
    side = 'top';
  } else if (side === 'left' && spaceLeft < tipWidth + GAP && spaceRight > spaceLeft) {
    side = 'right';
  } else if (side === 'right' && spaceRight < tipWidth + GAP && spaceLeft > spaceRight) {
    side = 'left';
  }

  let top = 0;
  let left = 0;

  if (side === 'top' || side === 'bottom') {
    top = side === 'top' ? triggerRect.top - tipHeight - GAP : triggerRect.bottom + GAP;
    if (align === 'start') {
      left = triggerRect.left;
    } else if (align === 'end') {
      left = triggerRect.right - tipWidth;
    } else {
      left = triggerRect.left + (triggerRect.width - tipWidth) / 2;
    }
  } else {
    left = side === 'left' ? triggerRect.left - tipWidth - GAP : triggerRect.right + GAP;
    if (align === 'start') {
      top = triggerRect.top;
    } else if (align === 'end') {
      top = triggerRect.bottom - tipHeight;
    } else {
      top = triggerRect.top + (triggerRect.height - tipHeight) / 2;
    }
  }

  const maxLeft = Math.max(VIEWPORT_PAD, vw - tipWidth - VIEWPORT_PAD);
  const maxTop = Math.max(VIEWPORT_PAD, vh - tipHeight - VIEWPORT_PAD);
  left = Math.min(Math.max(VIEWPORT_PAD, left), maxLeft);
  top = Math.min(Math.max(VIEWPORT_PAD, top), maxTop);

  return { top, left, side };
}

export function Tooltip({
  content,
  children,
  side = 'top',
  align = 'center',
  delayMs = 120,
  disabled = false,
  maxWidth = 260,
  className = '',
}: TooltipProps) {
  const tooltipId = useId();
  const triggerRef = useRef<HTMLSpanElement>(null);
  const tipRef = useRef<HTMLDivElement>(null);
  const openTimerRef = useRef<number | null>(null);
  const closeTimerRef = useRef<number | null>(null);

  const [open, setOpen] = useState(false);
  const [coords, setCoords] = useState<Coords>({ top: 0, left: 0, side });

  const clearTimers = useCallback(() => {
    if (openTimerRef.current !== null) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearTimers, [clearTimers]);

  useEffect(() => {
    if (disabled && open) {
      setOpen(false);
    }
  }, [disabled, open]);

  const scheduleOpen = useCallback(
    (immediate: boolean) => {
      if (disabled || content == null || content === '') return;
      clearTimers();
      if (immediate || delayMs <= 0) {
        setOpen(true);
        return;
      }
      openTimerRef.current = window.setTimeout(() => {
        openTimerRef.current = null;
        setOpen(true);
      }, delayMs);
    },
    [disabled, content, clearTimers, delayMs],
  );

  const scheduleClose = useCallback(
    (immediate: boolean) => {
      clearTimers();
      if (immediate) {
        setOpen(false);
        return;
      }
      closeTimerRef.current = window.setTimeout(() => {
        closeTimerRef.current = null;
        setOpen(false);
      }, 80);
    },
    [clearTimers],
  );

  const updatePosition = useCallback(() => {
    const triggerEl = triggerRef.current;
    if (!triggerEl) return;
    const rect = triggerEl.getBoundingClientRect();
    const tipEl = tipRef.current;
    const tipWidth = tipEl?.offsetWidth || Math.min(maxWidth, 240);
    const tipHeight = tipEl?.offsetHeight || 32;
    setCoords(computeTooltipCoords(rect, tipWidth, tipHeight, side, align));
  }, [side, align, maxWidth]);

  useLayoutEffect(() => {
    if (!open) return;
    updatePosition();
  }, [open, updatePosition]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        ev.stopPropagation();
        clearTimers();
        setOpen(false);
      }
    };
    const onReposition = () => updatePosition();
    document.addEventListener('keydown', onKeyDown, true);
    window.addEventListener('resize', onReposition);
    window.addEventListener('scroll', onReposition, true);
    return () => {
      document.removeEventListener('keydown', onKeyDown, true);
      window.removeEventListener('resize', onReposition);
      window.removeEventListener('scroll', onReposition, true);
    };
  }, [open, clearTimers, updatePosition]);

  if (disabled || content == null || content === '') {
    return <>{children}</>;
  }

  const triggerNode = React.isValidElement<Record<string, unknown>>(children)
    ? React.cloneElement(children, {
        'aria-describedby': open
          ? [children.props['aria-describedby'], tooltipId].filter(Boolean).join(' ')
          : children.props['aria-describedby'],
      })
    : children;

  const portalTarget = typeof document !== 'undefined' ? document.body : null;

  return (
    <>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: 容器仅透传悬停与子焦点事件，实际交互由内部可聚焦触发元素承担 */}
      <span
        ref={triggerRef}
        className={['inline-flex items-center', className].filter(Boolean).join(' ')}
        onMouseEnter={() => scheduleOpen(false)}
        onMouseLeave={() => scheduleClose(false)}
        onFocus={() => scheduleOpen(true)}
        onBlur={(ev) => {
          const nextTarget = ev.relatedTarget as Node | null;
          if (
            nextTarget &&
            (triggerRef.current?.contains(nextTarget) || tipRef.current?.contains(nextTarget))
          ) {
            return;
          }
          scheduleClose(true);
        }}
      >
        {triggerNode}
      </span>
      {open &&
        portalTarget &&
        createPortal(
          <div
            ref={tipRef}
            id={tooltipId}
            role="tooltip"
            data-side={coords.side}
            onMouseEnter={() => clearTimers()}
            onMouseLeave={() => scheduleClose(false)}
            style={{
              position: 'fixed',
              top: `${coords.top}px`,
              left: `${coords.left}px`,
              maxWidth: `${maxWidth}px`,
            }}
            className={[
              'dk-tooltip-pop z-[60] rounded-[var(--radius-sm)] border border-[var(--border-tooltip)]',
              'bg-[var(--bg-tooltip)] px-2.5 py-1.5 text-[12px] leading-relaxed font-normal',
              'text-[var(--text-tooltip)] shadow-[var(--shadow-md)] break-words',
            ].join(' ')}
          >
            {content}
          </div>,
          portalTarget,
        )}
    </>
  );
}

export interface InfoTooltipProps {
  content: React.ReactNode;
  label?: string;
  side?: TooltipSide;
  align?: TooltipAlign;
  maxWidth?: number;
  className?: string;
}

/**
 * 统一信息图标 Tooltip：将冗长静态说明收纳至轻量化「i」图标，支持鼠标悬停、键盘聚焦与 Escape 关闭。
 */
export function InfoTooltip({
  content,
  label = 'More information',
  side = 'top',
  align = 'center',
  maxWidth = 280,
  className = '',
}: InfoTooltipProps) {
  if (content == null || content === '') return null;

  return (
    <Tooltip content={content} side={side} align={align} maxWidth={maxWidth} className={className}>
      <button
        type="button"
        aria-label={label}
        data-testid="info-tooltip-trigger"
        className={[
          'inline-flex h-[18px] w-[18px] items-center justify-center rounded-full shrink-0',
          'text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]',
          'transition-colors duration-[var(--duration-fast)] ease-[var(--ease-standard)] cursor-help',
        ].join(' ')}
      >
        <Info className="h-3.5 w-3.5" aria-hidden="true" />
      </button>
    </Tooltip>
  );
}
