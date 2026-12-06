import React from 'react';
import { InfoTooltip } from './Tooltip';

export interface CardProps extends React.HTMLAttributes<HTMLDivElement> {
  interactive?: boolean;
  selected?: boolean;
  subtle?: boolean;
  elevated?: boolean;
  padding?: 'none' | 'sm' | 'md' | 'lg';
}

const PADDING_CLASSES: Record<NonNullable<CardProps['padding']>, string> = {
  none: '',
  sm: 'p-3',
  md: 'p-4',
  lg: 'p-5',
};

export const Card = React.forwardRef<HTMLDivElement, CardProps>(function Card(
  {
    interactive = false,
    selected = false,
    subtle = false,
    elevated = false,
    padding = 'md',
    className = '',
    children,
    ...rest
  },
  ref,
) {
  return (
    <div
      ref={ref}
      className={[
        'rounded-[var(--radius-lg)] border transition-all duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
        subtle
          ? 'bg-[var(--bg-surface-subtle)] border-[var(--border-subtle)]'
          : elevated
            ? 'bg-[var(--bg-surface-elevated)] shadow-[var(--shadow-md)]'
            : 'bg-[var(--bg-surface)] shadow-[var(--shadow-sm)]',
        selected
          ? 'border-[var(--accent)] ring-1 ring-[var(--accent-border)] bg-[var(--accent-soft)]/30'
          : subtle
            ? ''
            : 'border-[var(--border-default)]',
        interactive
          ? 'cursor-pointer hover:border-[var(--border-strong)] hover:shadow-[var(--shadow-md)] active:scale-[0.995]'
          : '',
        PADDING_CLASSES[padding],
        className,
      ]
        .filter(Boolean)
        .join(' ')}
      {...rest}
    >
      {children}
    </div>
  );
});

export interface CardHeaderProps extends Omit<React.HTMLAttributes<HTMLDivElement>, 'title'> {
  title?: React.ReactNode;
  description?: React.ReactNode;
  tooltip?: React.ReactNode;
  tooltipLabel?: string;
  action?: React.ReactNode;
}

export function CardHeader({
  title,
  description,
  tooltip,
  tooltipLabel,
  action,
  className = '',
  children,
  ...rest
}: CardHeaderProps) {
  return (
    <div
      className={['flex items-start justify-between gap-3 mb-3.5', className]
        .filter(Boolean)
        .join(' ')}
      {...rest}
    >
      <div className="min-w-0 flex-1">
        {title && (
          <div className="flex items-center gap-1.5 flex-wrap">
            <h3 className="text-[14px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] leading-snug">
              {title}
            </h3>
            {tooltip && <InfoTooltip content={tooltip} label={tooltipLabel} />}
          </div>
        )}
        {description && (
          <p className="mt-0.5 text-[12.5px] text-[var(--text-secondary)] leading-relaxed">
            {description}
          </p>
        )}
        {children}
      </div>
      {action && <div className="shrink-0 flex items-center gap-2">{action}</div>}
    </div>
  );
}

export function CardFooter({
  className = '',
  children,
  ...rest
}: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={[
        'mt-4 pt-3.5 border-t border-[var(--border-subtle)] flex items-center justify-between gap-3',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
      {...rest}
    >
      {children}
    </div>
  );
}
