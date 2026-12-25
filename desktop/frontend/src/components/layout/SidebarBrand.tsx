import { Monitor } from 'lucide-react';

export interface SidebarBrandProps {
  isMac: boolean;
  collapsed: boolean;
}

/**
 * 侧边栏品牌区：macOS 下独占 52px 红绿灯拖拽安全区，避免跨系统版本与品牌图标重叠；
 * Windows / Linux 保持紧凑 38px 标题栏拖拽区域。
 */
export function SidebarBrand({ isMac, collapsed }: SidebarBrandProps) {
  if (isMac) {
    return (
      <>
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
            className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent-solid)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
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
    );
  }

  return (
    <div
      data-testid="sidebar-brand"
      className={[
        'wails-drag h-[var(--titlebar-height)] shrink-0 flex items-center',
        collapsed ? 'justify-center px-2' : 'gap-2 pl-4 pr-3',
      ].join(' ')}
    >
      <span
        aria-hidden="true"
        className="flex h-5 w-5 items-center justify-center rounded-[5px] bg-[var(--accent-solid)] text-[var(--text-inverse)] shadow-[var(--shadow-xs)] shrink-0"
      >
        <Monitor className="h-3 w-3" />
      </span>
      {!collapsed && (
        <span className="text-[13px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
          DisplayKVM
        </span>
      )}
    </div>
  );
}
