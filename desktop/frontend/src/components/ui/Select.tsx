import { Check, ChevronDown } from 'lucide-react';
import type React from 'react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';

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

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(-1);

  const containerRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);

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
    if (!open) return;
    const onPointerDown = (ev: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(ev.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const choose = (opt: SelectOption) => {
    if (opt.disabled) return;
    onChange(opt.value);
    setOpen(false);
  };

  const handleKeyDown = (ev: React.KeyboardEvent) => {
    if (disabled) return;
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
        id={triggerId}
        type="button"
        disabled={disabled}
        role="combobox"
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={listboxId}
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

      {open && (
        <div
          id={listboxId}
          role="listbox"
          className="absolute z-40 mt-1.5 w-full rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface)] shadow-[var(--shadow-lg)] overflow-hidden"
        >
          {searchable && (
            <div className="p-2 border-b border-[var(--border-subtle)]">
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
          <div className="max-h-60 overflow-y-auto p-1">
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
                    type="button"
                    role="option"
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
        </div>
      )}

      {error ? (
        <p className="mt-1 text-[12px] text-[var(--danger)]">{error}</p>
      ) : hint ? (
        <p className="mt-1 text-[12px] text-[var(--text-tertiary)]">{hint}</p>
      ) : null}
    </div>
  );
}
