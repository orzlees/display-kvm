import { Check, ChevronDown } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

export interface SelectOption {
  value: string;
  label: string;
  description?: string;
  disabled?: boolean;
}

export interface SelectProps {
  options: SelectOption[];
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  label?: string;
  hint?: string;
  error?: string;
  disabled?: boolean;
  searchable?: boolean;
  searchPlaceholder?: string;
  id?: string;
  className?: string;
}

interface DropdownCoords {
  left: number;
  width: number;
  top?: number;
  bottom?: number;
  maxHeight: number;
  side: 'top' | 'bottom';
}

const DROPDOWN_GAP = 6;
const VIEWPORT_PAD = 8;

function computeDropdownCoords(
  triggerRect: DOMRect,
  measuredHeight: number,
  searchable: boolean,
): DropdownCoords {
  const vw = typeof window !== 'undefined' && window.innerWidth > 0 ? window.innerWidth : 1024;
  const vh = typeof window !== 'undefined' && window.innerHeight > 0 ? window.innerHeight : 768;
  const preferredMax = searchable ? 292 : 248;
  const effectiveHeight = Math.min(
    measuredHeight > 0 ? measuredHeight : preferredMax,
    preferredMax,
  );

  const spaceBelow = vh - triggerRect.bottom - VIEWPORT_PAD;
  const spaceAbove = triggerRect.top - VIEWPORT_PAD;
  const openUp = spaceBelow < effectiveHeight + DROPDOWN_GAP && spaceAbove > spaceBelow;
  const availableHeight = Math.max(
    120,
    Math.min(preferredMax, (openUp ? spaceAbove : spaceBelow) - DROPDOWN_GAP),
  );

  const width = Math.min(triggerRect.width, Math.max(0, vw - VIEWPORT_PAD * 2));
  const maxLeft = Math.max(VIEWPORT_PAD, vw - width - VIEWPORT_PAD);
  const left = Math.min(Math.max(VIEWPORT_PAD, triggerRect.left), maxLeft);

  if (openUp) {
    return {
      left,
      width,
      bottom: Math.max(VIEWPORT_PAD, vh - triggerRect.top + DROPDOWN_GAP),
      maxHeight: availableHeight,
      side: 'top',
    };
  }

  return {
    left,
    width,
    top: Math.max(VIEWPORT_PAD, triggerRect.bottom + DROPDOWN_GAP),
    maxHeight: availableHeight,
    side: 'bottom',
  };
}

export function Select({
  options,
  value,
  onChange,
  placeholder = 'Select…',
  label,
  hint,
  error,
  disabled = false,
  searchable = false,
  searchPlaceholder = 'Search…',
  id,
  className = '',
}: SelectProps) {
  const autoId = useId();
  const triggerId = id || autoId;
  const listboxId = `${triggerId}-listbox`;
  const errorId = `${triggerId}-error`;
  const hintId = `${triggerId}-hint`;
  const describedBy = error ? errorId : hint ? hintId : undefined;

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(-1);
  const [coords, setCoords] = useState<DropdownCoords>({
    left: 0,
    width: 0,
    top: 0,
    maxHeight: searchable ? 292 : 248,
    side: 'bottom',
  });

  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const listboxRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const optionRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const selectedOption = useMemo(
    () => options.find((opt) => opt.value === value),
    [options, value],
  );

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter(
      (opt) =>
        opt.label.toLowerCase().includes(q) ||
        opt.value.toLowerCase().includes(q) ||
        Boolean(opt.description?.toLowerCase().includes(q)),
    );
  }, [options, query]);

  const updatePosition = useCallback(() => {
    const triggerEl = triggerRef.current;
    if (!triggerEl) return;
    const rect = triggerEl.getBoundingClientRect();
    const measuredHeight = listboxRef.current?.offsetHeight ?? 0;
    setCoords(computeDropdownCoords(rect, measuredHeight, searchable));
  }, [searchable]);

  useLayoutEffect(() => {
    if (!open) return;
    updatePosition();
  }, [open, updatePosition]);

  useEffect(() => {
    if (!open) {
      setQuery('');
      return;
    }
    if (searchable) {
      window.requestAnimationFrame(() => searchRef.current?.focus());
    }
  }, [open, searchable]);

  useEffect(() => {
    if (!open) return;
    const idx = filtered.findIndex((o) => o.value === value && !o.disabled);
    setHighlightedIndex(idx >= 0 ? idx : filtered.findIndex((o) => !o.disabled));
  }, [open, filtered, value]);

  useEffect(() => {
    if (!open || highlightedIndex < 0) return;
    optionRefs.current[highlightedIndex]?.scrollIntoView?.({ block: 'nearest' });
  }, [open, highlightedIndex]);

  useEffect(() => {
    if (!open) return;

    const onPointerDown = (ev: MouseEvent) => {
      const target = ev.target as Node;
      // Portal 挂载至 document.body 后，outside-click 必须同时排除触发容器与浮层容器
      if (containerRef.current?.contains(target) || listboxRef.current?.contains(target)) {
        return;
      }
      setOpen(false);
    };

    const onKey = (ev: KeyboardEvent) => {
      if (ev.isComposing) return;
      if (ev.key === 'Escape') {
        // 捕获阶段阻断 Escape 冒泡，避免嵌套在 Modal 内时误关外层弹窗，并还原焦点至触发按钮
        ev.preventDefault();
        ev.stopPropagation();
        setOpen(false);
        triggerRef.current?.focus();
        return;
      }
      if (ev.key === 'Tab') {
        // 焦点位于 Portal 浮层内时先同步还焦点至触发按钮，避免卸载后焦点掉回 body（不阻断默认 Tab 流转）
        if (listboxRef.current?.contains(document.activeElement)) {
          triggerRef.current?.focus();
        }
        setOpen(false);
      }
    };

    const onResize = () => {
      setOpen(false);
    };

    const onScroll = (ev: Event) => {
      const target = ev.target;
      if (target instanceof Node && listboxRef.current?.contains(target)) {
        return;
      }
      setOpen(false);
    };

    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKey, true);
    window.addEventListener('resize', onResize);
    window.addEventListener('scroll', onScroll, true);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKey, true);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('scroll', onScroll, true);
    };
  }, [open]);

  const choose = (opt: SelectOption) => {
    if (opt.disabled) return;
    onChange(opt.value);
    setOpen(false);
    triggerRef.current?.focus();
  };

  const handleKeyDown = (ev: React.KeyboardEvent) => {
    if (disabled || ev.nativeEvent.isComposing) return;
    if (!open) {
      if (ev.key === 'ArrowDown' || ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        setOpen(true);
      }
      return;
    }
    if (ev.key === 'ArrowDown') {
      ev.preventDefault();
      if (filtered.length === 0) return;
      setHighlightedIndex((prev) => {
        for (let step = 1; step <= filtered.length; step++) {
          const next = (prev + step) % filtered.length;
          if (!filtered[next]?.disabled) return next;
        }
        return prev;
      });
    } else if (ev.key === 'ArrowUp') {
      ev.preventDefault();
      if (filtered.length === 0) return;
      setHighlightedIndex((prev) => {
        for (let step = 1; step <= filtered.length; step++) {
          const next = (prev - step + filtered.length) % filtered.length;
          if (!filtered[next]?.disabled) return next;
        }
        return prev;
      });
    } else if (ev.key === 'Enter') {
      ev.preventDefault();
      const target = filtered[highlightedIndex];
      if (target && !target.disabled) {
        choose(target);
      }
    }
  };

  const portalTarget = typeof document !== 'undefined' ? document.body : null;

  return (
    <div ref={containerRef} className={['relative w-full', className].filter(Boolean).join(' ')}>
      {label && (
        <label
          htmlFor={triggerId}
          className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
        >
          {label}
        </label>
      )}
      <button
        ref={triggerRef}
        id={triggerId}
        type="button"
        disabled={disabled}
        role="combobox"
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={listboxId}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        onClick={() => !disabled && setOpen((prev) => !prev)}
        onKeyDown={handleKeyDown}
        className={[
          'w-full min-h-[34px] px-3 py-1.5 rounded-[var(--radius-sm)] border text-left',
          'flex items-center justify-between gap-2 text-[13px] cursor-pointer',
          'bg-[var(--bg-surface)] shadow-[var(--shadow-xs)]',
          'transition-colors duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
          error
            ? 'border-[var(--danger)]'
            : open
              ? 'border-[var(--accent)] ring-3 ring-[var(--accent-soft)]'
              : 'border-[var(--border-default)] hover:border-[var(--border-strong)]',
          disabled ? 'opacity-55 cursor-not-allowed bg-[var(--bg-surface-subtle)]' : '',
        ]
          .filter(Boolean)
          .join(' ')}
      >
        <span
          className={[
            'truncate',
            selectedOption ? 'text-[var(--text-primary)]' : 'text-[var(--text-tertiary)]',
          ].join(' ')}
        >
          {selectedOption ? selectedOption.label : placeholder}
        </span>
        <ChevronDown
          className={[
            'h-3.5 w-3.5 shrink-0 text-[var(--text-tertiary)] transition-transform duration-[var(--duration-fast)]',
            open ? 'rotate-180' : '',
          ].join(' ')}
          aria-hidden="true"
        />
      </button>

      {open &&
        portalTarget &&
        createPortal(
          <div
            ref={listboxRef}
            id={listboxId}
            role="listbox"
            data-side={coords.side}
            style={{
              position: 'fixed',
              left: `${coords.left}px`,
              width: `${coords.width}px`,
              maxHeight: `${coords.maxHeight}px`,
              ...(coords.side === 'top'
                ? { bottom: `${coords.bottom}px` }
                : { top: `${coords.top}px` }),
            }}
            className="z-[55] flex flex-col rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface)] shadow-[var(--shadow-lg)] overflow-hidden"
          >
            {searchable && (
              <div className="shrink-0 p-2 border-b border-[var(--border-subtle)]">
                <input
                  ref={searchRef}
                  type="text"
                  value={query}
                  onChange={(ev) => {
                    setQuery(ev.target.value);
                    setHighlightedIndex(0);
                  }}
                  onKeyDown={handleKeyDown}
                  placeholder={searchPlaceholder}
                  className="dk-input !min-h-[30px] !py-1 !text-[12.5px]"
                />
              </div>
            )}
            <div className="min-h-0 flex-1 max-h-60 overflow-y-auto p-1">
              {filtered.length === 0 ? (
                <div className="px-2.5 py-3 text-center text-[12px] text-[var(--text-tertiary)]">
                  —
                </div>
              ) : (
                filtered.map((opt, idx) => {
                  const isSelected = opt.value === value;
                  const isHighlighted = idx === highlightedIndex;
                  return (
                    <button
                      key={opt.value}
                      ref={(el) => {
                        optionRefs.current[idx] = el;
                      }}
                      type="button"
                      role="option"
                      tabIndex={-1}
                      aria-selected={isSelected}
                      disabled={opt.disabled}
                      onMouseEnter={() => setHighlightedIndex(idx)}
                      onClick={() => choose(opt)}
                      className={[
                        'w-full px-2.5 py-1.5 rounded-[var(--radius-sm)] text-left flex items-center justify-between gap-2 text-[13px]',
                        'transition-colors duration-[var(--duration-fast)] cursor-pointer',
                        isHighlighted ? 'bg-[var(--bg-surface-hover)]' : '',
                        isSelected
                          ? 'text-[var(--accent)] font-medium'
                          : 'text-[var(--text-primary)]',
                        opt.disabled ? 'opacity-45 cursor-not-allowed' : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="truncate">{opt.label}</div>
                        {opt.description && (
                          <div className="truncate text-[11.5px] font-normal text-[var(--text-tertiary)]">
                            {opt.description}
                          </div>
                        )}
                      </div>
                      {isSelected && (
                        <Check
                          className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]"
                          aria-hidden="true"
                        />
                      )}
                    </button>
                  );
                })
              )}
            </div>
          </div>,
          portalTarget,
        )}

      {error ? (
        <p id={errorId} className="mt-1 text-[12px] text-[var(--danger)]">
          {error}
        </p>
      ) : hint ? (
        <p id={hintId} className="mt-1 text-[12px] text-[var(--text-tertiary)]">
          {hint}
        </p>
      ) : null}
    </div>
  );
}
