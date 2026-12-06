import type React from 'react';

export interface SkeletonProps extends React.HTMLAttributes<HTMLDivElement> {
  width?: string | number;
  height?: string | number;
  rounded?: 'sm' | 'md' | 'lg' | 'full';
}

const ROUNDED_MAP: Record<NonNullable<SkeletonProps['rounded']>, string> = {
  sm: 'rounded-[var(--radius-sm)]',
  md: 'rounded-[var(--radius-md)]',
  lg: 'rounded-[var(--radius-lg)]',
  full: 'rounded-full',
};

export function Skeleton({
  width,
  height = 14,
  rounded = 'sm',
  className = '',
  style,
  ...rest
}: SkeletonProps) {
  return (
    <div
      aria-hidden="true"
      className={['dk-skeleton', ROUNDED_MAP[rounded], className].filter(Boolean).join(' ')}
      style={{ width, height, ...style }}
      {...rest}
    />
  );
}

export function SkeletonCard({
  lines = 3,
  className = '',
}: {
  lines?: number;
  className?: string;
}) {
  return (
    <div
      aria-hidden="true"
      className={[
        'rounded-[var(--radius-lg)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 shadow-[var(--shadow-xs)]',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <div className="flex items-center justify-between gap-3 mb-3">
        <Skeleton width="38%" height={16} />
        <Skeleton width={64} height={20} rounded="full" />
      </div>
      <div className="space-y-2">
        {Array.from({ length: lines }, (_, idx) => ({
          id: `skeleton-line-${idx}`,
          isLast: idx === lines - 1,
        })).map((line) => (
          <Skeleton key={line.id} width={line.isLast ? '68%' : '100%'} height={12} />
        ))}
      </div>
    </div>
  );
}
