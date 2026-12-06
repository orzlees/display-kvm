import { Badge, Card, CardHeader, Switch } from '../../components/ui';
import type { DaemonStatus } from '../../types/api';

export interface DaemonStatusCardProps {
  daemon: DaemonStatus;
  daemonTransitioning: boolean;
  onToggleDaemon: (nextRunning: boolean) => void;
  t: (k: string, fb?: string) => string;
}

export function DaemonStatusCard({
  daemon,
  daemonTransitioning,
  onToggleDaemon,
  t,
}: DaemonStatusCardProps) {
  return (
    <Card>
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex flex-wrap items-center gap-2">
            <span>{t('settings.daemon.title', '后台服务运行状态')}</span>
            <Badge
              tone={daemonTransitioning ? 'warning' : daemon.connected ? 'success' : 'neutral'}
              dot
              pulse={daemonTransitioning}
              size="sm"
            >
              {daemonTransitioning
                ? t('settings.daemon.status_transitioning', '切换中')
                : daemon.connected
                  ? t('settings.daemon.status_running', '运行中')
                  : t('settings.daemon.status_stopped', '已停止')}
            </Badge>
          </span>
        }
        description={t('settings.daemon.short_hint', 'Start or stop the background service')}
        tooltip={t(
          'settings.daemon.hint',
          '关闭后台将暂停切屏控制、全局快捷键与自动规则/日程（不影响开机自启配置；仅关闭桌面窗口或退出桌面程序不会停止后台）。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          <Switch
            id="settings-daemon-toggle"
            data-testid="settings-daemon-toggle"
            aria-label={t('settings.daemon.title', '后台服务运行状态')}
            checked={daemon.connected}
            disabled={daemonTransitioning}
            onChange={onToggleDaemon}
          />
        }
      />
    </Card>
  );
}
