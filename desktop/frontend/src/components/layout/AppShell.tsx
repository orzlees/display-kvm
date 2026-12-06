import {
  Activity,
  Keyboard,
  Layers,
  LayoutGrid,
  Loader2,
  Monitor,
  PanelLeftClose,
  PanelLeftOpen,
  Play,
  Power,
  RefreshCw,
  Settings,
  Workflow,
} from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import { useDaemon, useI18n, useNavigation, useToast } from '../../context/AppContext';
import type { PageId } from '../../types/api';
import { ToastViewport } from '../ui/Toast';
import { InfoTooltip, Tooltip } from '../ui/Tooltip';

const SIDEBAR_STORAGE_KEY = 'displaykvm-sidebar-collapsed';
const COMPACT_BREAKPOINT_PX = 900;

interface NavItemConfig {
  id: PageId;
  labelKey: string;
  fallback: string;
  shortcutDigit: string;
  icon: React.ComponentType<{ className?: string }>;
}

export const NAV_ITEMS: NavItemConfig[] = [
  {
    id: 'workbench',
    labelKey: 'nav.workbench',
    fallback: 'Workbench',
    shortcutDigit: '1',
    icon: LayoutGrid,
  },
  {
    id: 'displays',
    labelKey: 'nav.displays',
    fallback: 'Displays',
    shortcutDigit: '2',
    icon: Monitor,
  },
  {
    id: 'targets',
    labelKey: 'nav.targets',
    fallback: 'Targets & Groups',
    shortcutDigit: '3',
    icon: Layers,
  },
  {
    id: 'automation',
    labelKey: 'nav.automation',
    fallback: 'Automation',
    shortcutDigit: '4',
    icon: Workflow,
  },
  {
    id: 'hotkeys',
    labelKey: 'nav.hotkeys',
    fallback: 'Hotkeys',
    shortcutDigit: '5',
    icon: Keyboard,
  },
  {
    id: 'diagnostics',
    labelKey: 'nav.diagnostics',
    fallback: 'Diagnostics',
    shortcutDigit: '6',
    icon: Activity,
  },
  {
    id: 'settings',
    labelKey: 'nav.settings',
    fallback: 'Settings',
    shortcutDigit: '7',
    icon: Settings,
  },
];

function readStoredCollapsePref(): boolean | null {
  if (typeof window === 'undefined') return null;
  try {
    const raw = window.localStorage.getItem(SIDEBAR_STORAGE_KEY);
    if (raw === 'true') return true;
    if (raw === 'false') return false;
  } catch {
    // 忽略沙盒或隐私模式下的存储异常
  }
  return null;
}

function writeStoredCollapsePref(collapsed: boolean): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(SIDEBAR_STORAGE_KEY, collapsed ? 'true' : 'false');
  } catch {
    // 忽略存储异常
  }
}

export interface PageHeaderProps {
  title: React.ReactNode;
  description?: React.ReactNode;
  tooltip?: React.ReactNode;
  tooltipLabel?: string;
  actions?: React.ReactNode;
  badge?: React.ReactNode;
}

export function PageHeader({
  title,
  description,
  tooltip,
  tooltipLabel,
  actions,
  badge,
}: PageHeaderProps) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-4 mb-6">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 flex-wrap">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] text-[var(--text-primary)] leading-tight">
            {title}
          </h1>
          {tooltip && <InfoTooltip content={tooltip} label={tooltipLabel} />}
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
  const { t } = useI18n();
  return (
    <ToastViewport
      toasts={toasts}
      onDismiss={dismissToast}
      dismissLabel={t('common.close', 'Close')}
    />
  );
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

  const [isNarrow, setIsNarrow] = useState<boolean>(
    () => typeof window !== 'undefined' && window.innerWidth <= COMPACT_BREAKPOINT_PX,
  );
  const [manualCollapsed, setManualCollapsed] = useState<boolean | null>(readStoredCollapsePref);
  const [narrowOverride, setNarrowOverride] = useState<boolean | null>(null);

  // 同步平台标记至根文档，供 Windows Mica 透明层级按平台启用，非 Windows 平台保持实底
  useEffect(() => {
    if (typeof document === 'undefined') return;
    document.documentElement.dataset.platform = platform;
    return () => {
      if (document.documentElement.dataset.platform === platform) {
        delete document.documentElement.dataset.platform;
      }
    };
  }, [platform]);

  // 监听窗口宽度变化：860px 窄窗自动进入紧凑收起模式，避免挤压主工作区
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onResize = () => {
      const nextNarrow = window.innerWidth <= COMPACT_BREAKPOINT_PX;
      setIsNarrow((prev) => {
        if (prev !== nextNarrow) {
          setNarrowOverride(null);
        }
        return nextNarrow;
      });
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  const collapsed =
    narrowOverride !== null ? narrowOverride : isNarrow ? true : manualCollapsed === true;

  const handleToggleSidebar = useCallback(() => {
    const next = !collapsed;
    if (isNarrow) {
      setNarrowOverride(next);
    } else {
      setManualCollapsed(next);
      writeStoredCollapsePref(next);
    }
  }, [collapsed, isNarrow]);

  const isMac = platform === 'darwin';
  const modKeyLabel = isMac ? '⌘' : 'Ctrl+';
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
  const toggleSidebarLabel = collapsed
    ? t('nav.expand_sidebar', 'Expand sidebar')
    : t('nav.collapse_sidebar', 'Collapse sidebar');

  const handleStatusAction = () => {
    if (daemon.connected) {
      void refresh().catch(() => {});
    } else {
      void startDaemon().catch(() => {});
    }
  };

  return (
    <div
      data-platform={platform}
      className="flex h-full w-full overflow-hidden bg-[var(--bg-app)] text-[var(--text-primary)]"
    >
      {/* 可紧凑收起的左侧导航栏（展开 220px / 紧凑 64px，集成 macOS 红绿灯安全区与 Windows Mica 透层） */}
      <aside
        data-collapsed={collapsed ? 'true' : 'false'}
        className={[
          'flex flex-col shrink-0 bg-[var(--bg-sidebar)] border-r border-[var(--border-subtle)] select-none',
          'transition-[width] duration-[var(--duration-normal)] ease-[var(--ease-standard)]',
          collapsed ? 'w-[var(--sidebar-width-collapsed)]' : 'w-[var(--sidebar-width)]',
        ].join(' ')}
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
              className={[
                'pt-0.5 pb-2.5 shrink-0 flex items-center',
                collapsed ? 'justify-center px-2' : 'px-3.5 gap-2.5',
              ].join(' ')}
            >
              <span
                aria-hidden="true"
                className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
              >
                <Monitor className="h-3 w-3" />
              </span>
              {!collapsed && (
                <span className="text-[13px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
                  DisplayKVM
                </span>
              )}
            </div>
          </>
        ) : (
          /* Windows / Linux 紧凑 38px 标题栏拖拽区域 */
          <div
            data-testid="sidebar-brand"
            className={[
              'wails-drag h-[var(--titlebar-height)] shrink-0 flex items-center',
              collapsed ? 'justify-center px-2' : 'gap-2 pl-4 pr-3',
            ].join(' ')}
          >
            <span
              aria-hidden="true"
              className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
            >
              <Monitor className="h-3 w-3" />
            </span>
            {!collapsed && (
              <span className="text-[13px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
                DisplayKVM
              </span>
            )}
          </div>
        )}

        {/* 7 大核心功能模块导航（紧凑模式下以图标 + 右侧 Tooltip 呈现） */}
        <nav
          className={[
            'flex-1 overflow-y-auto py-2 space-y-0.5',
            collapsed ? 'px-2' : 'px-2.5',
          ].join(' ')}
        >
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const isActive = activePage === item.id;
            const label = t(item.labelKey, item.fallback);
            const badgeCount =
              item.id === 'displays' && unconfiguredCount > 0
                ? unconfiguredCount
                : item.id === 'hotkeys' && conflictCount > 0
                  ? conflictCount
                  : 0;
            const badgeWarning = item.id === 'hotkeys' && conflictCount > 0;
            const shortcutText = `${modKeyLabel}${item.shortcutDigit}`;

            return (
              <Tooltip
                key={item.id}
                side="right"
                disabled={!collapsed}
                className="w-full"
                content={
                  <span className="inline-flex items-center gap-2">
                    <span>{label}</span>
                    <kbd className="rounded-[3px] border border-white/20 px-1 py-0.2 font-mono text-[10.5px] opacity-85">
                      {shortcutText}
                    </kbd>
                  </span>
                }
              >
                <button
                  type="button"
                  data-nav-id={item.id}
                  aria-label={collapsed ? label : undefined}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => navigate(item.id)}
                  className={[
                    'wails-nodrag relative w-full flex items-center h-[34px] rounded-[var(--radius-sm)]',
                    'text-[13px] transition-colors duration-[var(--duration-fast)] ease-[var(--ease-standard)] cursor-pointer',
                    collapsed ? 'justify-center px-0' : 'justify-between gap-2 px-2.5',
                    isActive
                      ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] font-medium shadow-[var(--shadow-pill)]'
                      : 'text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)] font-normal',
                  ].join(' ')}
                >
                  <span
                    className={[
                      'flex items-center min-w-0',
                      collapsed ? 'justify-center' : 'gap-2.5',
                    ].join(' ')}
                  >
                    <Icon
                      className={[
                        'h-[15px] w-[15px] shrink-0',
                        isActive ? 'text-[var(--accent)]' : 'text-[var(--text-tertiary)]',
                      ].join(' ')}
                    />
                    {!collapsed && <span className="truncate">{label}</span>}
                  </span>
                  {badgeCount > 0 &&
                    (collapsed ? (
                      <span
                        aria-hidden="true"
                        className={[
                          'absolute top-1.5 right-1.5 h-2 w-2 rounded-full',
                          badgeWarning ? 'bg-[var(--danger-dot)]' : 'bg-[var(--accent)]',
                        ].join(' ')}
                      />
                    ) : (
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
                    ))}
                </button>
              </Tooltip>
            );
          })}
        </nav>

        {/* 底部守护进程健康状态胶囊（紧凑模式保留完整启停与诊断入口） */}
        <div
          className={[
            'border-t border-[var(--border-subtle)] space-y-1.5',
            collapsed ? 'p-2' : 'p-2.5',
          ].join(' ')}
        >
          {collapsed ? (
            <div className="flex flex-col items-center gap-1.5 py-1.5 px-1 rounded-[var(--radius-md)] bg-[var(--bg-surface)] border border-[var(--border-default)] shadow-[var(--shadow-xs)]">
              <Tooltip side="right" content={daemon.message || statusLabel}>
                <button
                  type="button"
                  aria-label={statusLabel}
                  onClick={() => navigate(daemon.connected ? 'diagnostics' : 'workbench')}
                  className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors"
                >
                  <span
                    aria-hidden="true"
                    className={['h-2.5 w-2.5 rounded-full shrink-0', statusDotClass].join(' ')}
                  />
                </button>
              </Tooltip>
              {daemon.connected ? (
                <Tooltip side="right" content={t('workbench.stop_daemon', '停止后台服务')}>
                  <button
                    type="button"
                    data-testid="sidebar-stop-daemon"
                    onClick={() => void stopDaemon()}
                    disabled={daemonTransitioning}
                    aria-label={t('workbench.stop_daemon', '停止后台服务')}
                    className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--danger)] hover:bg-[var(--danger-soft)] disabled:opacity-40 cursor-pointer transition-colors"
                  >
                    {stoppingDaemon ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                    ) : (
                      <Power className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                  </button>
                </Tooltip>
              ) : (
                <Tooltip side="right" content={t('workbench.start_daemon', '一键启动后台服务')}>
                  <button
                    type="button"
                    data-testid="sidebar-start-daemon"
                    onClick={handleStatusAction}
                    disabled={daemonTransitioning}
                    aria-label={t('workbench.start_daemon', '一键启动后台服务')}
                    className="flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] bg-[var(--accent)] text-[var(--text-inverse)] hover:opacity-90 disabled:opacity-50 cursor-pointer transition-opacity"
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
          ) : (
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
          )}
        </div>
      </aside>

      {/* 右侧主内容区域 */}
      <div className="flex-1 flex flex-col min-w-0 h-full overflow-hidden">
        {/* 顶部融合标题栏拖拽条（macOS 52px 与红绿灯垂直居中对齐，Windows/Linux 38px） */}
        <header
          className={[
            'wails-drag shrink-0 flex items-center justify-between px-4 sm:px-6 border-b border-[var(--border-subtle)] bg-[var(--bg-header)]',
            titlebarHeightClass,
          ].join(' ')}
        >
          <div className="flex items-center gap-2 min-w-0">
            <Tooltip side="bottom" content={toggleSidebarLabel}>
              <button
                type="button"
                data-testid="sidebar-collapse-toggle"
                aria-expanded={!collapsed}
                aria-label={toggleSidebarLabel}
                onClick={handleToggleSidebar}
                className="wails-nodrag p-1 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors shrink-0"
              >
                {collapsed ? (
                  <PanelLeftOpen className="h-4 w-4" aria-hidden="true" />
                ) : (
                  <PanelLeftClose className="h-4 w-4" aria-hidden="true" />
                )}
              </button>
            </Tooltip>
            <div className="text-[12.5px] font-medium text-[var(--text-secondary)] truncate">
              {activeNav ? t(activeNav.labelKey, activeNav.fallback) : 'DisplayKVM'}
            </div>
          </div>
          <div className="wails-nodrag flex items-center gap-2 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
            {workbench?.displays && workbench.displays.length > 0 && (
              <span>{t('devices.display_count', { count: workbench.displays.length })}</span>
            )}
          </div>
        </header>

        {/* 自适应居中工作区（最大 960px） */}
        <main className="flex-1 overflow-y-auto px-5 sm:px-6 py-5 sm:py-6">
          <div className="mx-auto w-full max-w-[var(--workspace-max-width)]">{children}</div>
        </main>
      </div>

      <ShellToastViewport />
    </div>
  );
}
