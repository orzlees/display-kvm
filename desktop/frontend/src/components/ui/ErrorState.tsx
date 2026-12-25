import { AlertCircle, Check, Copy, RefreshCw } from 'lucide-react';
import type React from 'react';
import { useEffect, useRef, useState } from 'react';
import { Button } from './Button';

export interface ErrorStateProps {
  title: React.ReactNode;
  description?: React.ReactNode;
  retryLabel?: string;
  onRetry?: () => void;
  retrying?: boolean;
  secondaryAction?: React.ReactNode;
  copyText?: string;
  copyLabel?: string;
  copiedLabel?: string;
  copyFailedLabel?: string;
  compact?: boolean;
  className?: string;
}

type CopyStatus = 'idle' | 'copied' | 'error';

/**
 * 统一错误重试态组件：用于接口加载失败或配置未就绪时明确呈现原因、一键重试与可选诊断摘要复制入口。
 */
export function ErrorState({
  title,
  description,
  retryLabel = 'Retry',
  onRetry,
  retrying = false,
  secondaryAction,
  copyText,
  copyLabel = 'Copy details',
  copiedLabel = 'Copied',
  copyFailedLabel = 'Copy failed',
  compact = false,
  className = '',
}: ErrorStateProps) {
  const [copyStatus, setCopyStatus] = useState<CopyStatus>('idle');
  const resetTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (resetTimerRef.current !== null) {
        window.clearTimeout(resetTimerRef.current);
      }
    };
  }, []);

  const handleCopy = async () => {
    if (!copyText) return;
    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current);
      resetTimerRef.current = null;
    }

    const writeText = navigator.clipboard?.writeText;
    if (typeof writeText !== 'function') {
      setCopyStatus('error');
    } else {
      try {
        await writeText.call(navigator.clipboard, copyText);
        setCopyStatus('copied');
      } catch {
        // 剪贴板写入被拒绝或失败时如实反馈失败态，严禁静默假报“已复制”
        setCopyStatus('error');
      }
    }

    resetTimerRef.current = window.setTimeout(() => {
      resetTimerRef.current = null;
      setCopyStatus('idle');
    }, 2000);
  };

  const hasActions = Boolean(onRetry || copyText || secondaryAction);
  const currentCopyLabel =
    copyStatus === 'copied' ? copiedLabel : copyStatus === 'error' ? copyFailedLabel : copyLabel;
  const currentCopyIcon =
    copyStatus === 'copied' ? (
      <Check className="h-3.5 w-3.5" aria-hidden="true" />
    ) : copyStatus === 'error' ? (
      <AlertCircle className="h-3.5 w-3.5 text-[var(--danger)]" aria-hidden="true" />
    ) : (
      <Copy className="h-3.5 w-3.5" aria-hidden="true" />
    );

  return (
    <div
      role="alert"
      data-testid="error-state"
      className={[
        'select-text flex flex-col items-center justify-center text-center rounded-[var(--radius-lg)]',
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
      <h3 className="text-[14px] font-semibold text-[var(--text-primary)] select-text">{title}</h3>
      {description && (
        <p className="mt-1 max-w-[440px] text-[12.5px] text-[var(--text-secondary)] leading-relaxed break-words select-text">
          {description}
        </p>
      )}
      {hasActions && (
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
          {copyText && (
            <Button
              variant="secondary"
              size="sm"
              data-copy-state={copyStatus}
              icon={currentCopyIcon}
              onClick={() => void handleCopy()}
            >
              {currentCopyLabel}
            </Button>
          )}
          {secondaryAction}
        </div>
      )}
    </div>
  );
}
