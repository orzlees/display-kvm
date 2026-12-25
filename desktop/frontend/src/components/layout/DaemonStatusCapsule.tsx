import { AlertCircle, Loader2, Play, Power, RefreshCw } from 'lucide-react';
import type { TranslateFn } from '../../context/AppContext';
import type { DaemonStatus, PageId } from '../../types/api';
import { Tooltip } from '../ui/Tooltip';

export interface DaemonStatusCapsuleProps {
  collapsed: boolean;
  loading: boolean;
  reloading: boolean;
  bootstrapFailed: boolean;
  daemon: DaemonStatus;
  startingDaemon: boolean;
  stoppingDaemon: boolean;
  onNavigate: (page: PageId) => void;
  onRefresh: () => void;
  onRetryBootstrap: () => void;
  onStartDaemon: () => void;
  onRequestStopDaemon: () => void;
  t: TranslateFn;
}

type CapsuleState = 'loading' | 'error' | 'transitioning' | 'online' | 'offline';

/**
 * 侧边栏底部守护进程健康状态胶囊：
 * - 区分加载/引导失败/离线/在线四类可视化语义，避免首屏加载或引导失败时误报离线红灯；
 * - 展开态与收起态均保留 >=28px 按钮热区及在线刷新入口，停服统一交由上层 ConfirmModal 确认。
 */
export function DaemonStatusCapsule({
  collapsed,
  loading,
  reloading,
  bootstrapFailed,
  daemon,
  startingDaemon,
  stoppingDaemon,
  onNavigate,
  onRefresh,
  onRetryBootstrap,
  onStartDaemon,
  onRequestStopDaemon,
  t,
}: DaemonStatusCapsuleProps) {
  const isBootstrapping = loading || reloading;
  const daemonTransitioning = startingDaemon || stoppingDaemon || daemon.connecting;

  const capsuleState: CapsuleState = isBootstrapping
    ? 'loading'
    : bootstrapFailed
      ? 'error'
      : daemonTransitioning
        ? 'transitioning'
        : daemon.connected
          ? 'online'
          : 'offline';

  const statusTone =
    capsuleState === 'loading' || capsuleState === 'transitioning' || capsuleState === 'error'
      ? 'warning'
      : capsuleState === 'online'
        ? daemon.busy
          ? 'accent'
          : 'success'
        : 'danger';

  const statusLabel = isBootstrapping
    ? t('nav.daemon_loading', 'Loading…')
    : bootstrapFailed
      ? t('nav.daemon_unavailable', 'Load failed')
      : stoppingDaemon
        ? t('nav.daemon_stopping', 'Stopping…')
        : daemon.connecting || startingDaemon
          ? t('nav.daemon_connecting', 'Connecting…')
          : daemon.connected
            ? daemon.busy
              ? t('nav.daemon_busy', 'Switching…')
              : t('nav.daemon_connected', 'Service Online')
            : t('nav.daemon_disconnected', 'Service Offline');

  const statusDotClass =
    statusTone === 'success'
      ? 'bg-[var(--success-dot)]'
      : statusTone === 'warning'
        ? capsuleState === 'error'
          ? 'bg-[var(--warning-dot)]'
          : 'bg-[var(--warning-dot)] animate-pulse'
        : statusTone === 'accent'
          ? 'bg-[var(--accent)] animate-pulse'
          : 'bg-[var(--danger-dot)]';

  const refreshLabel = t('common.refresh', 'Refresh');
  const retryLabel = t('common.retry', 'Retry');
  const stopLabel = t('workbench.stop_daemon', 'Stop Background Service');
  const startLabel = t('workbench.start_daemon', 'Start Background Service');
  const startShortLabel = t('workbench.start_daemon_short', 'Start');
  const statusTargetPage: PageId = daemon.connected ? 'diagnostics' : 'workbench';
  const statusTitle = capsuleState === 'loading' ? statusLabel : daemon.message || statusLabel;

  const isBusyAction = isBootstrapping || daemonTransitioning;

  if (collapsed) {
    return (
      <div
        data-daemon-state={capsuleState}
        className="flex flex-col items-center gap-1.5 py-1.5 px-1 rounded-[var(--radius-md)] bg-[var(--bg-surface)] border border-[var(--border-default)] shadow-[var(--shadow-xs)]"
      >
        <Tooltip side="right" content={statusTitle}>
          <button
            type="button"
            aria-label={statusLabel}
            onClick={() => onNavigate(statusTargetPage)}
            className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors"
          >
            {capsuleState === 'error' ? (
              <AlertCircle className="h-3.5 w-3.5 text-[var(--warning)]" aria-hidden="true" />
            ) : (
              <span
                aria-hidden="true"
                className={['h-2.5 w-2.5 rounded-full shrink-0', statusDotClass].join(' ')}
              />
            )}
          </button>
        </Tooltip>

        {capsuleState === 'loading' ? (
          <div
            aria-hidden="true"
            className="flex h-7 w-7 items-center justify-center text-[var(--text-tertiary)]"
          >
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          </div>
        ) : capsuleState === 'error' ? (
          <Tooltip side="right" content={retryLabel}>
            <button
              type="button"
              data-testid="sidebar-retry-bootstrap"
              onClick={onRetryBootstrap}
              disabled={isBootstrapping}
              aria-label={retryLabel}
              className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--warning)] hover:bg-[var(--warning-soft)] disabled:opacity-40 cursor-pointer transition-colors"
            >
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </Tooltip>
        ) : daemon.connected ? (
          <>
            <Tooltip side="right" content={refreshLabel}>
              <button
                type="button"
                data-testid="sidebar-refresh-daemon"
                onClick={onRefresh}
                disabled={isBusyAction || daemon.busy}
                aria-label={refreshLabel}
                className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40 cursor-pointer transition-colors"
              >
                <RefreshCw
                  className={['h-3.5 w-3.5', daemon.connecting ? 'animate-spin' : ''].join(' ')}
                  aria-hidden="true"
                />
              </button>
            </Tooltip>
            <Tooltip side="right" content={stopLabel}>
              <button
                type="button"
                data-testid="sidebar-stop-daemon"
                onClick={onRequestStopDaemon}
                disabled={isBusyAction}
                aria-label={stopLabel}
                className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--danger-text)] hover:bg-[var(--danger-soft)] disabled:opacity-40 cursor-pointer transition-colors"
              >
                {stoppingDaemon ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : (
                  <Power className="h-3.5 w-3.5" aria-hidden="true" />
                )}
              </button>
            </Tooltip>
          </>
        ) : (
          <Tooltip side="right" content={startLabel}>
            <button
              type="button"
              data-testid="sidebar-start-daemon"
              onClick={onStartDaemon}
              disabled={isBusyAction}
              aria-label={startLabel}
              className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] bg-[var(--accent-solid)] text-[var(--text-inverse)] hover:bg-[var(--accent-solid-hover)] disabled:opacity-50 cursor-pointer transition-colors"
            >
              {daemonTransitioning ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              ) : (
                <Play className="h-3.5 w-3.5" aria-hidden="true" />
              )}
            </button>
          </Tooltip>
        )}
      </div>
    );
  }

  return (
    <div
      data-daemon-state={capsuleState}
      className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[var(--radius-md)] bg-[var(--bg-surface)] border border-[var(--border-default)] shadow-[var(--shadow-xs)]"
    >
      <button
        type="button"
        onClick={() => onNavigate(statusTargetPage)}
        className="flex items-center gap-2 min-w-0 flex-1 min-h-[28px] text-left cursor-pointer"
        title={statusTitle}
      >
        {capsuleState === 'error' ? (
          <AlertCircle className="h-3.5 w-3.5 text-[var(--warning)] shrink-0" aria-hidden="true" />
        ) : (
          <span
            aria-hidden="true"
            className={['h-2 w-2 rounded-full shrink-0', statusDotClass].join(' ')}
          />
        )}
        <span className="text-[12px] font-medium text-[var(--text-primary)] truncate">
          {statusLabel}
        </span>
      </button>

      {capsuleState === 'loading' ? (
        <div
          aria-hidden="true"
          className="flex h-7 w-7 items-center justify-center text-[var(--text-tertiary)] shrink-0"
        >
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
        </div>
      ) : capsuleState === 'error' ? (
        <button
          type="button"
          data-testid="sidebar-retry-bootstrap"
          onClick={onRetryBootstrap}
          disabled={isBootstrapping}
          aria-label={retryLabel}
          title={retryLabel}
          className="inline-flex h-7 items-center gap-1 px-2 rounded-[var(--radius-sm)] text-[var(--warning)] hover:bg-[var(--warning-soft)] disabled:opacity-40 text-[11px] font-medium cursor-pointer transition-colors shrink-0"
        >
          <RefreshCw className="h-3 w-3" aria-hidden="true" />
          <span>{retryLabel}</span>
        </button>
      ) : daemon.connected ? (
        <div className="flex items-center gap-0.5 shrink-0">
          <button
            type="button"
            data-testid="sidebar-refresh-daemon"
            onClick={onRefresh}
            disabled={isBusyAction || daemon.busy}
            aria-label={refreshLabel}
            title={refreshLabel}
            className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40 cursor-pointer transition-colors"
          >
            <RefreshCw
              className={['h-3.5 w-3.5', daemon.connecting ? 'animate-spin' : ''].join(' ')}
              aria-hidden="true"
            />
          </button>
          <button
            type="button"
            data-testid="sidebar-stop-daemon"
            onClick={onRequestStopDaemon}
            disabled={isBusyAction}
            aria-label={stopLabel}
            title={stopLabel}
            className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--danger-text)] hover:bg-[var(--danger-soft)] disabled:opacity-40 cursor-pointer transition-colors"
          >
            {stoppingDaemon ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Power className="h-3.5 w-3.5" aria-hidden="true" />
            )}
          </button>
        </div>
      ) : (
        <button
          type="button"
          data-testid="sidebar-start-daemon"
          onClick={onStartDaemon}
          disabled={isBusyAction}
          aria-label={startLabel}
          title={startLabel}
          className="inline-flex h-7 items-center gap-1 px-2.5 rounded-[var(--radius-sm)] bg-[var(--accent-solid)] text-[var(--text-inverse)] hover:bg-[var(--accent-solid-hover)] disabled:opacity-50 text-[11px] font-medium cursor-pointer transition-colors shrink-0"
        >
          {daemonTransitioning ? (
            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
          ) : (
            <Play className="h-3 w-3" aria-hidden="true" />
          )}
          <span>{startShortLabel}</span>
        </button>
      )}
    </div>
  );
}
