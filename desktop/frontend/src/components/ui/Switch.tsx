import type React from 'react';
import { useId } from 'react';

export interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: React.ReactNode;
  description?: React.ReactNode;
  disabled?: boolean;
  size?: 'sm' | 'md';
  id?: string;
  className?: string;
  'data-testid'?: string;
  'aria-label'?: string;
}

export function Switch({
  checked,
  onChange,
  label,
  description,
  disabled = false,
  size = 'md',
  id,
  className = '',
  'data-testid': testId,
  'aria-label': ariaLabel,
}: SwitchProps) {
  const autoId = useId();
  const switchId = id || autoId;

  const trackClass = size === 'sm' ? 'w-[32px] h-[18px]' : 'w-[38px] h-[22px]';
  const thumbClass = size === 'sm' ? 'w-[14px] h-[14px]' : 'w-[18px] h-[18px]';
  const translateClass =
    size === 'sm'
      ? checked
        ? 'translate-x-[14px]'
        : 'translate-x-0'
      : checked
        ? 'translate-x-[16px]'
        : 'translate-x-0';

  const control = (
    <button
      id={switchId}
      data-testid={testId}
      aria-label={ariaLabel}
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => !disabled && onChange(!checked)}
      className={[
        'relative inline-flex shrink-0 items-center rounded-full p-[2px]',
        'transition-colors duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
        'cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed',
        trackClass,
        checked
          ? 'bg-[var(--accent)]'
          : 'bg-[var(--bg-control-hover)] border border-[var(--border-default)]',
      ].join(' ')}
    >
      <span
        aria-hidden="true"
        className={[
          'pointer-events-none block rounded-full bg-white shadow-[0_1px_2.5px_rgba(0,0,0,0.24)]',
          'transition-transform duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
          thumbClass,
          translateClass,
        ].join(' ')}
      />
    </button>
  );

  if (!label && !description) {
    return control;
  }

  return (
    <div
      className={[
        'flex items-center justify-between gap-3',
        disabled ? 'opacity-60' : '',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <label htmlFor={switchId} className="min-w-0 flex-1 cursor-pointer select-none">
        {label && (
          <div className="text-[13px] font-medium text-[var(--text-primary)] leading-snug">
            {label}
          </div>
        )}
        {description && (
          <div className="mt-0.5 text-[12px] text-[var(--text-secondary)] leading-relaxed">
            {description}
          </div>
        )}
      </label>
      {control}
    </div>
  );
}
