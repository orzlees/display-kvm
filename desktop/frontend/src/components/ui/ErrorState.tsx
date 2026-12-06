import { AlertCircle, RefreshCw } from 'lucide-react';
import type React from 'react';
import { Button } from './Button';

export interface ErrorStateProps {
  title: React.ReactNode;
  description?: React.ReactNode;
  retryLabel?: string;
  onRetry?: () => void;
  retrying?: boolean;
  secondaryAction?: React.ReactNode;
  compact?: boolean;
  className?: string;
}

/**
 * 统一错误重试态组件：用于接口加载失败或配置未就绪时明确呈现原因与一键重试入口。
 */
export function ErrorState({
  title,
  description,
  retryLabel = 'Retry',
  onRetry,
  retrying = false,
  secondaryAction,
  compact = false,
  className = '',
}: ErrorStateProps) {
  return (
    <div
      role="alert"
      data-testid="error-state"
      className={[
        'flex flex-col items-center justify-center text-center rounded-[var(--radius-lg)]',
        'border border-[var(--danger-border)] bg-[var(--danger-soft)]/50',
        compact ? 'px-4 py-5' : 'px-6 py-9',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <div className="mb-3 flex h-10 w-10 items-center justify-center rounded-[var(--radius-md)] bg-[var(--bg-surface)] border border-[var(--danger-border)] text-[var(--danger)] shadow-[var(--shadow-xs)]">
        <AlertCircle className="h-5 w-5" aria-hidden="true" />
      </div>
      <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">{title}</h3>
      {description && (
        <p className="mt-1 max-w-[440px] text-[12.5px] text-[var(--text-secondary)] leading-relaxed break-words">
          {description}
        </p>
      )}
      {(onRetry || secondaryAction) && (
        <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
          {onRetry && (
            <Button
              variant="primary"
              size="sm"
              loading={retrying}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={onRetry}
            >
              {retryLabel}
            </Button>
          )}
          {secondaryAction}
        </div>
      )}
    </div>
  );
}
