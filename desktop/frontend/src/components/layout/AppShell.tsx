import {
  Activity,
  Keyboard,
  Layers,
  LayoutGrid,
  Monitor,
  PanelLeftClose,
  PanelLeftOpen,
  Settings,
  Workflow,
} from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useDaemon, useI18n, useNavigation, useToast } from '../../context/AppContext';
import { isEditableElement } from '../../hooks/useAppShortcuts';
import type { PageId } from '../../types/api';
import { shouldShowUpdateBadge } from '../../types/update';
import { ConfirmModal, Modal } from '../ui/Modal';
import { ToastViewport } from '../ui/Toast';
import { InfoTooltip, Tooltip } from '../ui/Tooltip';
import { DaemonStatusCapsule } from './DaemonStatusCapsule';
import { SidebarBrand } from './SidebarBrand';

const SIDEBAR_STORAGE_KEY = 'displaykvm-sidebar-collapsed';
const COMPACT_BREAKPOINT_PX = 860;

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
    fallback: 'Targets & groups',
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

function getIsNarrowViewport(): boolean {
  if (typeof window === 'undefined') return false;
  return window.innerWidth <= COMPACT_BREAKPOINT_PX;
}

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
      {actions && <div className="shrink-0 flex flex-wrap items-center gap-2">{actions}</div>}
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
    loading,
    reloading,
    error,
    platform,
    daemon,
    workbench,
    hotkeys,
    updateView,
    applyingUpdateRestart,
    refresh,
    reloadBootstrap,
    startDaemon,
    startingDaemon,
    stopDaemon,
    stoppingDaemon,
  } = useDaemon();
  const { activePage, navigate } = useNavigation();
  const { t } = useI18n();

  const [isNarrow, setIsNarrow] = useState<boolean>(getIsNarrowViewport);
  const [manualCollapsed, setManualCollapsed] = useState<boolean | null>(readStoredCollapsePref);
  const [narrowOverride, setNarrowOverride] = useState<boolean | null>(null);
  const [stopConfirmOpen, setStopConfirmOpen] = useState(false);
  const [shortcutHelpOpen, setShortcutHelpOpen] = useState(false);
  const prevActivePageRef = useRef<PageId>(activePage);

  // 同步平台标记至根文档，供 Windows Mica 透明层级按平台启用，非 Windows 平台保持实底；
  // 跳过 unknown 占位值，避免 bootstrap 未完成时覆写既有平台标记。
  useEffect(() => {
    if (typeof document === 'undefined' || !platform || platform === 'unknown') return;
    document.documentElement.dataset.platform = platform;
    return () => {
      if (document.documentElement.dataset.platform === platform) {
        delete document.documentElement.dataset.platform;
      }
    };
  }, [platform]);

  // 监听窗口宽度变化：<= 860px 窄窗自动进入紧凑收起模式；同时订阅 matchMedia 与 resize 兼容 WebView 与 jsdom。
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const syncNarrow = (nextNarrow: boolean) => {
      setIsNarrow((prev) => {
        if (prev !== nextNarrow) {
          setNarrowOverride(null);
        }
        return nextNarrow;
      });
    };
    const onResize = () => syncNarrow(getIsNarrowViewport());
    window.addEventListener('resize', onResize);

    const mq =
      typeof window.matchMedia === 'function'
        ? window.matchMedia(`(max-width: ${COMPACT_BREAKPOINT_PX}px)`)
        : null;
    const onMediaChange = (ev: MediaQueryListEvent) => syncNarrow(ev.matches);
    mq?.addEventListener?.('change', onMediaChange);

    return () => {
      window.removeEventListener('resize', onResize);
      mq?.removeEventListener?.('change', onMediaChange);
    };
  }, []);

  const collapsed =
    narrowOverride !== null ? narrowOverride : isNarrow ? true : manualCollapsed === true;
  const isDrawerOpen = isNarrow && !collapsed;

  // 监听 activePage 实质变化（排除首挂载与窗口变窄瞬间），确保快捷键或托盘 desktop:navigate 切页时也能自动收起窄窗抽屉
  useEffect(() => {
    if (prevActivePageRef.current !== activePage) {
      prevActivePageRef.current = activePage;
      if (isNarrow) {
        setNarrowOverride(true);
      }
    }
  }, [activePage, isNarrow]);

  const handleToggleSidebar = useCallback(() => {
    const next = !collapsed;
    if (isNarrow) {
      setNarrowOverride(next);
    } else {
      setManualCollapsed(next);
      writeStoredCollapsePref(next);
    }
  }, [collapsed, isNarrow]);

  const handleNavClick = useCallback(
    (page: PageId) => {
      navigate(page);
      if (isNarrow) {
        setNarrowOverride(true);
      }
    },
    [isNarrow, navigate],
  );

  // 窄窗抽屉展开时支持按 Escape 收起（有弹窗打开时交由 Modal 自行处理）
  useEffect(() => {
    if (!isDrawerOpen) return;
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape' && !ev.isComposing && !document.querySelector('[role="dialog"]')) {
        setNarrowOverride(true);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [isDrawerOpen]);

  // 无主修饰键 `?` 打开快捷键速查弹窗：四重互斥守卫防止输入框、热键录制、下拉与既有弹窗冲突
  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key !== '?') return;
      if (ev.metaKey || ev.ctrlKey || ev.altKey || ev.isComposing) return;
      if (isEditableElement(ev.target) || isEditableElement(document.activeElement)) return;
      if (document.querySelector('[data-hotkey-recording="true"]')) return;
      if (document.querySelector('[role="dialog"], [role="listbox"]')) return;
      ev.preventDefault();
      setShortcutHelpOpen(true);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const handleRefresh = useCallback(() => {
    void refresh().catch(() => {});
  }, [refresh]);

  const handleRetryBootstrap = useCallback(() => {
    void reloadBootstrap({ notifyOnError: true });
  }, [reloadBootstrap]);

  const handleStartDaemon = useCallback(() => {
    void startDaemon().catch(() => {});
  }, [startDaemon]);

  const handleRequestStopDaemon = useCallback(() => {
    setStopConfirmOpen(true);
  }, []);

  const handleConfirmStopDaemon = useCallback(async () => {
    try {
      await stopDaemon();
    } finally {
      setStopConfirmOpen(false);
    }
  }, [stopDaemon]);

  const isMac = platform === 'darwin';
  const modKeyLabel = isMac ? '⌘' : 'Ctrl+';
  const titlebarHeightClass = isMac
    ? 'h-[var(--titlebar-height-mac)]'
    : 'h-[var(--titlebar-height)]';
  const conflictCount = hotkeys.filter((h) => h.state === 'conflict').length;
  const unconfiguredCount = workbench?.unconfigured_count ?? 0;
  const showSettingsUpdateBadge =
    !applyingUpdateRestart && shouldShowUpdateBadge(updateView?.state?.status);
  const bootstrapFailed = !loading && !reloading && Boolean(error && !workbench);

  const activeNav = NAV_ITEMS.find((item) => item.id === activePage);
  const toggleSidebarLabel = collapsed
    ? t('nav.expand_sidebar', 'Expand sidebar')
    : t('nav.collapse_sidebar', 'Collapse sidebar');
  const shortcutHelpLabel = t('nav.shortcuts_help', 'Keyboard shortcuts');

  const shortcutHelpRows = [
    {
      keys: `${modKeyLabel}1–7`,
      label: t('nav.shortcuts_switch_page', 'Switch between core pages'),
    },
    {
      keys: `${modKeyLabel},`,
      label: t('nav.shortcuts_open_settings', 'Open settings'),
    },
    {
      keys: `${modKeyLabel}S`,
      label: t('nav.shortcuts_save', 'Save current page'),
    },
    {
      keys: `${modKeyLabel}R`,
      label: t('nav.shortcuts_refresh', 'Refresh current page'),
    },
    {
      keys: '?',
      label: t('nav.shortcuts_help', 'Keyboard shortcuts'),
    },
  ];

  return (
    <div
      data-platform={platform}
      className="flex h-full w-full overflow-hidden bg-[var(--bg-app)] text-[var(--text-primary)]"
    >
      {/* 窄窗抽屉展开时保留紧凑占位并渲染遮罩层，避免主工作区宽度跳变 */}
      {isDrawerOpen && (
        <>
          <div aria-hidden="true" className="w-[var(--sidebar-width-collapsed)] shrink-0" />
          <div
            data-testid="sidebar-backdrop"
            aria-hidden="true"
            onClick={() => setNarrowOverride(true)}
            className="fixed inset-0 z-30 bg-[var(--bg-overlay)]"
          />
        </>
      )}

      {/* 可紧凑收起的左侧导航栏（展开 220px / 紧凑 64px，集成 macOS 红绿灯安全区与 Windows Mica 透层） */}
      <aside
        data-collapsed={collapsed ? 'true' : 'false'}
        className={[
          'flex flex-col shrink-0 bg-[var(--bg-sidebar)] border-r border-[var(--border-subtle)] select-none',
          'transition-[width] duration-[var(--duration-normal)] ease-[var(--ease-standard)]',
          isDrawerOpen ? 'fixed inset-y-0 left-0 z-40 shadow-[var(--shadow-lg)]' : '',
          collapsed ? 'w-[var(--sidebar-width-collapsed)]' : 'w-[var(--sidebar-width)]',
        ]
          .filter(Boolean)
          .join(' ')}
        aria-label={t('nav.label', 'Navigation')}
      >
        <SidebarBrand isMac={isMac} collapsed={collapsed} />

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
            const showUpdateDot = item.id === 'settings' && showSettingsUpdateBadge;
            const updateBadgeLabel = t('nav.settings_update_available', 'Update available');
            const collapsedAriaLabel = showUpdateDot ? `${label} (${updateBadgeLabel})` : label;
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
                  aria-label={collapsed ? collapsedAriaLabel : undefined}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => handleNavClick(item.id)}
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
                            ? 'bg-[var(--danger-soft)] text-[var(--danger-text)]'
                            : 'bg-[var(--accent-soft)] text-[var(--accent)]',
                        ].join(' ')}
                      >
                        {badgeCount}
                      </span>
                    ))}
                  {showUpdateDot && (
                    <>
                      <span
                        data-testid="nav-settings-update-badge"
                        aria-hidden="true"
                        className={
                          collapsed
                            ? 'absolute top-1.5 right-1.5 h-2 w-2 rounded-full bg-[var(--accent)]'
                            : 'h-2 w-2 rounded-full bg-[var(--accent)] shrink-0'
                        }
                      />
                      {!collapsed && <span className="sr-only"> ({updateBadgeLabel})</span>}
                    </>
                  )}
                </button>
              </Tooltip>
            );
          })}
        </nav>

        {/* 底部守护进程健康状态胶囊（紧凑模式保留完整启停、刷新与诊断入口） */}
        <div
          className={['border-t border-[var(--border-subtle)]', collapsed ? 'p-2' : 'p-2.5'].join(
            ' ',
          )}
        >
          <DaemonStatusCapsule
            collapsed={collapsed}
            loading={loading}
            reloading={reloading}
            bootstrapFailed={bootstrapFailed}
            daemon={daemon}
            startingDaemon={startingDaemon}
            stoppingDaemon={stoppingDaemon || applyingUpdateRestart}
            onNavigate={handleNavClick}
            onRefresh={handleRefresh}
            onRetryBootstrap={handleRetryBootstrap}
            onStartDaemon={handleStartDaemon}
            onRequestStopDaemon={handleRequestStopDaemon}
            t={t}
          />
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
            <Tooltip side="bottom" content={toggleSidebarLabel} className="wails-nodrag">
              <button
                type="button"
                data-testid="sidebar-collapse-toggle"
                aria-expanded={!collapsed}
                aria-label={toggleSidebarLabel}
                onClick={handleToggleSidebar}
                className="wails-nodrag inline-flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors shrink-0"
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
            <Tooltip side="bottom" align="end" content={shortcutHelpLabel} className="wails-nodrag">
              <button
                type="button"
                data-testid="shortcut-help-toggle"
                aria-label={shortcutHelpLabel}
                onClick={() => setShortcutHelpOpen(true)}
                className="wails-nodrag inline-flex h-7 w-7 items-center justify-center rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors shrink-0"
              >
                <Keyboard className="h-4 w-4" aria-hidden="true" />
              </button>
            </Tooltip>
          </div>
        </header>

        {/* 自适应居中工作区（最大 960px） */}
        <main className="flex-1 overflow-y-auto px-5 sm:px-6 py-5 sm:py-6">
          <div className="mx-auto w-full max-w-[var(--workspace-max-width)]">{children}</div>
        </main>
      </div>

      {/* 停服二次确认弹窗，防止侧边栏一键误触中断后台服务与热键监听 */}
      <ConfirmModal
        open={stopConfirmOpen}
        onClose={() => setStopConfirmOpen(false)}
        onConfirm={() => void handleConfirmStopDaemon()}
        title={t('workbench.stop_daemon_confirm_title', 'Stop background service?')}
        description={t(
          'workbench.stop_daemon_confirm_desc',
          'Active global hotkeys and automated switching will pause until the service is started again.',
        )}
        confirmLabel={t('workbench.stop_daemon', 'Stop Background Service')}
        cancelLabel={t('common.cancel', 'Cancel')}
        closeLabel={t('common.close', 'Close')}
        danger
        loading={stoppingDaemon}
      />

      {/* 全局快捷键速查弹窗 */}
      <Modal
        open={shortcutHelpOpen}
        onClose={() => setShortcutHelpOpen(false)}
        title={shortcutHelpLabel}
        closeLabel={t('common.close', 'Close')}
        size="sm"
      >
        <ul data-testid="shortcut-help-list" className="divide-y divide-[var(--border-subtle)]">
          {shortcutHelpRows.map((row) => (
            <li
              key={row.keys}
              className="flex items-center justify-between gap-4 py-2.5 text-[13px]"
            >
              <span className="text-[var(--text-secondary)]">{row.label}</span>
              <kbd className="shrink-0 rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] px-2 py-0.5 font-mono text-[11.5px] text-[var(--text-primary)]">
                {row.keys}
              </kbd>
            </li>
          ))}
        </ul>
      </Modal>

      <ShellToastViewport />
    </div>
  );
}
