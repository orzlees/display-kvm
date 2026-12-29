import { AlertTriangle, Check, Copy, RefreshCw } from 'lucide-react';
import type React from 'react';
import { useEffect, useRef, useState } from 'react';
import { copyToClipboard } from '../../pages/core/format';
import { Button } from './Button';

export interface RefreshErrorBannerProps {
  /** 测试定位 ID：如 'automation-stale-banner' | 'diagnostics-stale-banner' | 'settings-stale-banner' | 'targets-stale-banner' | 'preview-poll-halted-banner' */
  testId: string;
  message: React.ReactNode;
  copyText?: string;
  copyLabel?: string;
  copiedLabel?: string;
  copyFailedLabel?: string;
  retryLabel?: string;
  onRetry: () => void;
  retrying?: boolean;
  className?: string;
}

/**
 * 轻量刷新失败陈旧数据提示条：
 * 最近一次刷新失败后继续展示旧缓存数据时使用（与 RemoteUpdateBanner 脏草稿远端变更保护严格正交）。
 */
export function RefreshErrorBanner({
  testId,
  message,
  copyText,
  copyLabel = 'Copy',
  copiedLabel = 'Copied',
  copyFailedLabel = 'Copy failed',
  retryLabel = 'Retry',
  onRetry,
  retrying = false,
  className = '',
}: RefreshErrorBannerProps) {
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const mountedRef = useRef(true);
  const copiedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (copiedTimerRef.current !== null) {
        clearTimeout(copiedTimerRef.current);
        copiedTimerRef.current = null;
      }
    };
  }, []);

  const handleCopy = async () => {
    if (!copyText) return;
    let ok = false;
    try {
      ok = await copyToClipboard(copyText);
    } catch {
      ok = false;
    }
    if (!mountedRef.current) return;
    if (copiedTimerRef.current !== null) {
      clearTimeout(copiedTimerRef.current);
    }
    setCopyState(ok ? 'copied' : 'failed');
    copiedTimerRef.current = setTimeout(() => {
      copiedTimerRef.current = null;
      if (mountedRef.current) {
        setCopyState('idle');
      }
    }, 2000);
  };

  return (
    <div
      role="alert"
      data-testid={testId}
      className={[
        'flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)]',
        'border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5',
        'text-[12.5px] text-[var(--text-primary)]',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <div className="flex min-w-0 flex-1 items-start gap-2">
        <AlertTriangle
          className="mt-0.5 h-4 w-4 shrink-0 text-[var(--warning)]"
          aria-hidden="true"
        />
        <div className="min-w-0 flex-1 break-words leading-relaxed">{message}</div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {copyText && (
          <Button
            variant="ghost"
            size="sm"
            icon={
              copyState === 'copied' ? (
                <Check className="h-3.5 w-3.5" aria-hidden="true" />
              ) : (
                <Copy className="h-3.5 w-3.5" aria-hidden="true" />
              )
            }
            onClick={() => void handleCopy()}
          >
            {copyState === 'copied'
              ? copiedLabel
              : copyState === 'failed'
                ? copyFailedLabel
                : copyLabel}
          </Button>
        )}
        <Button
          variant="secondary"
          size="sm"
          loading={retrying}
          disabled={retrying}
          icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
          onClick={onRetry}
        >
          {retryLabel}
        </Button>
      </div>
    </div>
  );
}
