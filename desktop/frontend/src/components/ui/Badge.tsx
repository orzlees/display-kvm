import type React from 'react';

export type BadgeTone = 'neutral' | 'accent' | 'success' | 'warning' | 'danger';

export interface BadgeProps extends React.HTMLAttributes<HTMLSpanElement> {
  tone?: BadgeTone;
  dot?: boolean;
  pulse?: boolean;
  size?: 'sm' | 'md';
}

const TONE_CLASSES: Record<BadgeTone, string> = {
  neutral: 'bg-[var(--bg-control)] text-[var(--text-secondary)] border-[var(--border-subtle)]',
  accent: 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]',
  success: 'bg-[var(--success-soft)] text-[var(--success)] border-[var(--success-border)]',
  warning: 'bg-[var(--warning-soft)] text-[var(--warning)] border-[var(--warning-border)]',
  danger: 'bg-[var(--danger-soft)] text-[var(--danger)] border-[var(--danger-border)]',
};

const DOT_CLASSES: Record<BadgeTone, string> = {
  neutral: 'bg-[var(--text-tertiary)]',
  accent: 'bg-[var(--accent)]',
  success: 'bg-[var(--success-dot)]',
  warning: 'bg-[var(--warning-dot)]',
  danger: 'bg-[var(--danger-dot)]',
};

export function Badge({
  tone = 'neutral',
  dot = false,
  pulse = false,
  size = 'md',
  className = '',
  children,
  ...rest
}: BadgeProps) {
  return (
    <span
      className={[
        'inline-flex items-center gap-1.5 rounded-[var(--radius-pill)] border font-medium whitespace-nowrap',
        size === 'sm'
          ? 'px-2 py-0.5 text-[11px] leading-tight'
          : 'px-2.5 py-0.5 text-[11.5px] leading-snug',
        TONE_CLASSES[tone],
        className,
      ]
        .filter(Boolean)
        .join(' ')}
      {...rest}
    >
      {dot && (
        <span
          aria-hidden="true"
          className={[
            'h-[6px] w-[6px] rounded-full shrink-0',
            DOT_CLASSES[tone],
            pulse ? 'animate-pulse' : '',
          ]
            .filter(Boolean)
            .join(' ')}
        />
      )}
      {children}
    </span>
  );
}
