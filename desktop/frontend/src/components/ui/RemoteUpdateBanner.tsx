import { RefreshCw } from 'lucide-react';
import type React from 'react';
import { Button } from './Button';

export interface RemoteUpdateBannerProps {
  message: React.ReactNode;
  reloadLabel?: string;
  keepLabel?: string;
  onReload: () => void;
  onKeep?: () => void;
  reloading?: boolean;
  className?: string;
}

/**
 * 纯展示远端变更提示条：当本地存在未保存草稿而远端配置已更新时，提示用户选择保留草稿或拉取最新状态。
 */
export function RemoteUpdateBanner({
  message,
  reloadLabel = 'Reload latest',
  keepLabel = 'Keep draft',
  onReload,
  onKeep,
  reloading = false,
  className = '',
}: RemoteUpdateBannerProps) {
  return (
    <div
      role="status"
      aria-live="polite"
      data-testid="remote-update-banner"
      className={[
        'flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)]',
        'border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <p className="min-w-0 flex-1 text-[12.5px] font-medium text-[var(--text-primary)] leading-relaxed">
        {message}
      </p>
      <div className="flex flex-wrap items-center gap-2">
        {onKeep && (
          <Button variant="secondary" size="sm" onClick={onKeep} disabled={reloading}>
            {keepLabel}
          </Button>
        )}
        <Button
          variant="primary"
          size="sm"
          loading={reloading}
          icon={<RefreshCw className="h-3.5 w-3.5" />}
          onClick={onReload}
        >
          {reloadLabel}
        </Button>
      </div>
    </div>
  );
}
