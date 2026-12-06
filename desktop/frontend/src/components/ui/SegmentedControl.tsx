import type React from 'react';

export interface SegmentedOption<T extends string> {
  value: T;
  label: React.ReactNode;
  icon?: React.ReactNode;
  disabled?: boolean;
}

export interface SegmentedControlProps<T extends string> {
  options: Array<SegmentedOption<T>>;
  value: T;
  onChange: (value: T) => void;
  size?: 'sm' | 'md';
  fullWidth?: boolean;
  disabled?: boolean;
  ariaLabel?: string;
  className?: string;
}

export function SegmentedControl<T extends string>({
  options,
  value,
  onChange,
  size = 'md',
  fullWidth = false,
  disabled = false,
  ariaLabel,
  className = '',
}: SegmentedControlProps<T>) {
  const enabledOptions = options.filter((o) => !o.disabled);

  const handleKeyDown = (ev: React.KeyboardEvent<HTMLButtonElement>, currentValue: T) => {
    if (disabled || enabledOptions.length < 2) return;
    if (ev.key !== 'ArrowRight' && ev.key !== 'ArrowLeft') return;
    ev.preventDefault();
    const idx = enabledOptions.findIndex((o) => o.value === currentValue);
    if (idx < 0) return;
    const delta = ev.key === 'ArrowRight' ? 1 : -1;
    const next = enabledOptions[(idx + delta + enabledOptions.length) % enabledOptions.length];
    if (next) onChange(next.value);
  };

  return (
    <div
      role="radiogroup"
      aria-label={ariaLabel}
      className={[
        'inline-flex items-center p-[3px] rounded-[var(--radius-md)]',
        'bg-[var(--bg-control)] border border-[var(--border-subtle)]',
        fullWidth ? 'w-full' : '',
        disabled ? 'opacity-55 pointer-events-none' : '',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      {options.map((opt) => {
        const active = opt.value === value;
        const optDisabled = disabled || opt.disabled;
        return (
          // biome-ignore lint/a11y/useSemanticElements: 自定义分段控件使用 button[role=radio] 以兼容键盘焦点与测试选择器
          <button
            key={opt.value}
            type="button"
            role="radio"
            aria-checked={active}
            disabled={optDisabled}
            onClick={() => !optDisabled && onChange(opt.value)}
            onKeyDown={(ev) => handleKeyDown(ev, opt.value)}
            className={[
              'inline-flex items-center justify-center gap-1.5 font-medium select-none cursor-pointer',
              'rounded-[calc(var(--radius-md)-3px)] transition-all duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
              size === 'sm' ? 'h-[26px] px-2.5 text-[12px]' : 'h-[30px] px-3 text-[12.5px]',
              fullWidth ? 'flex-1' : '',
              active
                ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-[var(--shadow-pill)]'
                : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]',
              optDisabled ? 'opacity-45 cursor-not-allowed' : '',
            ]
              .filter(Boolean)
              .join(' ')}
          >
            {opt.icon && <span className="inline-flex shrink-0">{opt.icon}</span>}
            <span className="truncate">{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
}
