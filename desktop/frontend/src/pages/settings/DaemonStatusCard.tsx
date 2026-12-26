import { memo } from 'react';
import { Badge, Card, CardHeader, Switch } from '../../components/ui';
import type { DaemonStatus } from '../../types/api';

export interface DaemonStatusCardProps {
  daemon: DaemonStatus;
  daemonTransitioning: boolean;
  onToggleDaemon: (nextRunning: boolean) => void;
  t: (k: string, fb?: string) => string;
}

export const DaemonStatusCard = memo(function DaemonStatusCard({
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
            <span>{t('settings.daemon.title', 'Background Service Status')}</span>
            <Badge
              tone={daemonTransitioning ? 'warning' : daemon.connected ? 'success' : 'neutral'}
              dot
              pulse={daemonTransitioning}
              size="sm"
            >
              {daemonTransitioning
                ? t('settings.daemon.status_transitioning', 'Switching')
                : daemon.connected
                  ? t('settings.daemon.status_running', 'Running')
                  : t('settings.daemon.status_stopped', 'Stopped')}
            </Badge>
          </span>
        }
        description={t('settings.daemon.short_hint', 'Start or stop the background service')}
        tooltip={t(
          'settings.daemon.hint',
          'Stopping the background service pauses display switching, global hotkeys, and automation rules/schedules (login autostart settings are unaffected; closing the window or quitting the desktop app alone will not stop the service).',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          <Switch
            id="settings-daemon-toggle"
            data-testid="settings-daemon-toggle"
            aria-label={t('settings.daemon.title', 'Background Service Status')}
            checked={daemon.connected}
            disabled={daemonTransitioning}
            onChange={onToggleDaemon}
          />
        }
      />
    </Card>
  );
});
