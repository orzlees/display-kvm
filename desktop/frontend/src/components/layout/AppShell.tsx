import {
  Activity,
  Keyboard,
  Layers,
  LayoutGrid,
  Loader2,
  Monitor,
  Play,
  Power,
  RefreshCw,
  Settings,
  Workflow,
} from 'lucide-react';
import type React from 'react';
import { useDaemon, useI18n, useNavigation, useToast } from '../../context/AppContext';
import type { PageId } from '../../types/api';
import { ToastViewport } from '../ui/Toast';

interface NavItemConfig {
  id: PageId;
  labelKey: string;
  fallback: string;
  icon: React.ComponentType<{ className?: string }>;
}

export const NAV_ITEMS: NavItemConfig[] = [
  { id: 'workbench', labelKey: 'nav.workbench', fallback: 'Workbench', icon: LayoutGrid },
  { id: 'displays', labelKey: 'nav.displays', fallback: 'Displays', icon: Monitor },
  { id: 'targets', labelKey: 'nav.targets', fallback: 'Targets & Groups', icon: Layers },
  { id: 'automation', labelKey: 'nav.automation', fallback: 'Automation', icon: Workflow },
  { id: 'hotkeys', labelKey: 'nav.hotkeys', fallback: 'Hotkeys', icon: Keyboard },
  { id: 'diagnostics', labelKey: 'nav.diagnostics', fallback: 'Diagnostics', icon: Activity },
  { id: 'settings', labelKey: 'nav.settings', fallback: 'Settings', icon: Settings },
];

export interface PageHeaderProps {
  title: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  badge?: React.ReactNode;
}

export function PageHeader({ title, description, actions, badge }: PageHeaderProps) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-4 mb-6">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2.5 flex-wrap">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] text-[var(--text-primary)] leading-tight">
            {title}
          </h1>
          {badge}
        </div>
        {description && (
          <p className="mt-1 text-[13px] text-[var(--text-secondary)] leading-relaxed">
            {description}
          </p>
        )}
      </div>
      {actions && <div className="shrink-0 flex items-center gap-2">{actions}</div>}
    </div>
  );
}

function ShellToastViewport() {
  const { toasts, dismissToast } = useToast();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} />;
}

export interface AppShellProps {
  children: React.ReactNode;
}

export function AppShell({ children }: AppShellProps) {
  const {
    platform,
    daemon,
    workbench,
    hotkeys,
    refresh,
    startDaemon,
    startingDaemon,
    stopDaemon,
    stoppingDaemon,
  } = useDaemon();
  const { activePage, navigate } = useNavigation();
  const { t } = useI18n();

  const isMac = platform === 'darwin';
  const titlebarHeightClass = isMac
    ? 'h-[var(--titlebar-height-mac)]'
    : 'h-[var(--titlebar-height)]';
  const conflictCount = hotkeys.filter((h) => h.state === 'conflict').length;
  const unconfiguredCount = workbench?.unconfigured_count ?? 0;

  const daemonTransitioning = startingDaemon || stoppingDaemon || daemon.connecting;

  const statusTone = daemonTransitioning
    ? 'warning'
    : daemon.connected
      ? daemon.busy
        ? 'accent'
        : 'success'
      : 'danger';

  const statusLabel = stoppingDaemon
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
        ? 'bg-[var(--warning-dot)] animate-pulse'
        : statusTone === 'accent'
          ? 'bg-[var(--accent)] animate-pulse'
          : 'bg-[var(--danger-dot)]';

  const activeNav = NAV_ITEMS.find((item) => item.id === activePage);

  const handleStatusAction = () => {
    if (daemon.connected) {
      void refresh().catch(() => {});
    } else {
      void startDaemon().catch(() => {});
    }
  };

  return (
    <div className="flex h-full w-full overflow-hidden bg-[var(--bg-app)] text-[var(--text-primary)]">
      {/* 固定 220px 左侧导航栏（集成 macOS 红绿灯安全区） */}
      <aside
        className="flex flex-col shrink-0 w-[var(--sidebar-width)] bg-[var(--bg-sidebar)] border-r border-[var(--border-subtle)] select-none"
        aria-label={t('nav.label', 'Navigation')}
      >
        {isMac ? (
          <>
            {/* macOS MacTitleBarHiddenInset 红绿灯独占 52px 顶部拖拽安全区，避免跨版本与品牌图标重叠 */}
            <div
              data-testid="mac-titlebar-safe-zone"
              aria-hidden="true"
              className="wails-drag h-[var(--titlebar-height-mac)] shrink-0"
            />
            <div
              data-testid="sidebar-brand"
              className="px-3.5 pt-0.5 pb-2.5 shrink-0 flex items-center gap-2.5"
            >
              <span
                aria-hidden="true"
                className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
              >
                <Monitor className="h-3 w-3" />
              </span>
              <span className="text-[13px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
                DisplayKVM
              </span>
            </div>
          </>
        ) : (
          /* Windows / Linux 紧凑 38px 标题栏拖拽区域 */
          <div
            data-testid="sidebar-brand"
            className="wails-drag h-[var(--titlebar-height)] shrink-0 flex items-center gap-2 pl-4 pr-3"
          >
            <span
              aria-hidden="true"
              className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
            >
              <Monitor className="h-3 w-3" />
            </span>
            <span className="text-[13px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
              DisplayKVM
            </span>
          </div>
        )}

        {/* 7 大核心功能模块导航 */}
        <nav className="flex-1 overflow-y-auto px-2.5 py-2 space-y-0.5">
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const isActive = activePage === item.id;
            const badgeCount =
              item.id === 'displays' && unconfiguredCount > 0
                ? unconfiguredCount
                : item.id === 'hotkeys' && conflictCount > 0
                  ? conflictCount
                  : 0;
            const badgeWarning = item.id === 'hotkeys' && conflictCount > 0;

            return (
              <button
                key={item.id}
                type="button"
                data-nav-id={item.id}
                aria-current={isActive ? 'page' : undefined}
                onClick={() => navigate(item.id)}
                className={[
                  'wails-nodrag w-full flex items-center justify-between gap-2 px-2.5 h-[34px] rounded-[var(--radius-sm)]',
                  'text-[13px] transition-colors duration-[var(--duration-fast)] ease-[var(--ease-standard)] cursor-pointer',
                  isActive
                    ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] font-medium shadow-[var(--shadow-pill)]'
                    : 'text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)] font-normal',
                ].join(' ')}
              >
                <span className="flex items-center gap-2.5 min-w-0">
                  <Icon
                    className={[
                      'h-[15px] w-[15px] shrink-0',
                      isActive ? 'text-[var(--accent)]' : 'text-[var(--text-tertiary)]',
                    ].join(' ')}
                  />
                  <span className="truncate">{t(item.labelKey, item.fallback)}</span>
                </span>
                {badgeCount > 0 && (
                  <span
                    className={[
                      'px-1.5 py-0.2 rounded-full text-[10.5px] font-semibold tabular-nums',
                      badgeWarning
                        ? 'bg-[var(--danger-soft)] text-[var(--danger)]'
                        : 'bg-[var(--accent-soft)] text-[var(--accent)]',
                    ].join(' ')}
                  >
                    {badgeCount}
                  </span>
                )}
              </button>
            );
          })}
        </nav>

        {/* 底部守护进程健康状态胶囊 */}
        <div className="p-2.5 border-t border-[var(--border-subtle)] space-y-1.5">
          <div className="flex items-center justify-between gap-2 px-2.5 py-2 rounded-[var(--radius-md)] bg-[var(--bg-surface)] border border-[var(--border-default)] shadow-[var(--shadow-xs)]">
            <button
              type="button"
              onClick={() => navigate(daemon.connected ? 'diagnostics' : 'workbench')}
              className="flex items-center gap-2 min-w-0 flex-1 text-left cursor-pointer"
              title={daemon.message || statusLabel}
            >
              <span
                aria-hidden="true"
                className={['h-2 w-2 rounded-full shrink-0', statusDotClass].join(' ')}
              />
              <span className="text-[12px] font-medium text-[var(--text-primary)] truncate">
                {statusLabel}
              </span>
            </button>
            {daemon.connected ? (
              <div className="flex items-center gap-0.5 shrink-0">
                <button
                  type="button"
                  onClick={handleStatusAction}
                  disabled={daemonTransitioning || daemon.busy}
                  aria-label={t('common.refresh', 'Refresh')}
                  title={t('common.refresh', 'Refresh')}
                  className="p-1 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40 cursor-pointer transition-colors"
                >
                  <RefreshCw
                    className={['h-3.5 w-3.5', daemon.connecting ? 'animate-spin' : ''].join(' ')}
                  />
                </button>
                <button
                  type="button"
                  data-testid="sidebar-stop-daemon"
                  onClick={() => void stopDaemon()}
                  disabled={daemonTransitioning}
                  aria-label={t('workbench.stop_daemon', '停止后台服务')}
                  title={t('workbench.stop_daemon', '停止后台服务')}
                  className="p-1 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--danger)] hover:bg-[var(--danger-soft)] disabled:opacity-40 cursor-pointer transition-colors"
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
                onClick={handleStatusAction}
                disabled={daemonTransitioning}
                aria-label={t('workbench.start_daemon', '一键启动后台服务')}
                title={t('workbench.start_daemon', '一键启动后台服务')}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-[var(--radius-sm)] bg-[var(--accent)] text-[var(--text-inverse)] hover:opacity-90 disabled:opacity-50 text-[11px] font-medium cursor-pointer transition-opacity shrink-0"
              >
                {daemonTransitioning ? (
                  <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                ) : (
                  <Play className="h-3 w-3" aria-hidden="true" />
                )}
                <span>{t('workbench.start_daemon_short', '启动')}</span>
              </button>
            )}
          </div>
        </div>
      </aside>

      {/* 右侧主内容区域 */}
      <div className="flex-1 flex flex-col min-w-0 h-full overflow-hidden">
        {/* 顶部融合标题栏拖拽条（macOS 52px 与红绿灯垂直居中对齐，Windows/Linux 38px） */}
        <header
          className={[
            'wails-drag shrink-0 flex items-center justify-between px-6 border-b border-[var(--border-subtle)] bg-[var(--bg-app)]',
            titlebarHeightClass,
          ].join(' ')}
        >
          <div className="text-[12.5px] font-medium text-[var(--text-secondary)] truncate">
            {activeNav ? t(activeNav.labelKey, activeNav.fallback) : 'DisplayKVM'}
          </div>
          <div className="wails-nodrag flex items-center gap-2 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
            {workbench && workbench.displays.length > 0 && (
              <span>{t('devices.display_count', { count: workbench.displays.length })}</span>
            )}
          </div>
        </header>

        {/* 自适应居中工作区（最大 960px） */}
        <main className="flex-1 overflow-y-auto px-6 py-6">
          <div className="mx-auto w-full max-w-[var(--workspace-max-width)]">{children}</div>
        </main>
      </div>

      <ShellToastViewport />
    </div>
  );
}
