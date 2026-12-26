import { AlertTriangle } from 'lucide-react';
import { memo } from 'react';
import { Badge, Card, CardHeader, Switch } from '../../components/ui';
import type { LoginState, SettingsResponse } from '../../types/api';

function loginStateSummary(
  state: LoginState | undefined,
  t: (key: string, fb?: string) => string,
): { available: boolean; reason?: string } {
  if (!state) {
    return { available: false, reason: t('common.loading', 'Loading…') };
  }
  if (!state.supported) {
    return {
      available: false,
      reason: state.error || t('diagnostics.unavailable', 'Unavailable on this platform'),
    };
  }
  if (!state.known) {
    return {
      available: false,
      reason: state.error || t('common.unknown', 'Current state unknown'),
    };
  }
  return { available: true, reason: state.error };
}

export interface AutostartCardProps {
  settings: SettingsResponse | null;
  savingStartup: 'service' | 'desktop' | null;
  onToggleAutostart: (kind: 'service' | 'desktop', checked: boolean) => void;
  t: (k: string, fb?: string) => string;
}

export const AutostartCard = memo(function AutostartCard({
  settings,
  savingStartup,
  onToggleAutostart,
  t,
}: AutostartCardProps) {
  const serviceStatus = loginStateSummary(settings?.service, t);
  const desktopStatus = loginStateSummary(settings?.desktop, t);
  const serviceLabel = t('settings.autostart.service', 'Background Service (displaykvmd)');
  const desktopLabel = t('settings.autostart.desktop', 'Desktop App');

  return (
    <Card>
      <CardHeader
        title={t('settings.ui.autostart_title', 'Login Startup')}
        tooltip={t(
          'settings.ui.autostart_hint',
          'Background service and desktop client start independently on sign-in.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      <div className="space-y-3.5">
        <div className="flex items-start justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3">
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[13px] font-medium text-[var(--text-primary)]">
                {serviceLabel}
              </span>
              {!serviceStatus.available && (
                <Badge tone="warning" size="sm">
                  {t('diagnostics.unavailable', 'Unavailable')}
                </Badge>
              )}
            </div>
            {serviceStatus.reason && (
              <p className="text-[12px] text-[var(--text-secondary)]">{serviceStatus.reason}</p>
            )}
          </div>
          <Switch
            id="settings-service-autostart"
            aria-label={serviceLabel}
            checked={Boolean(settings?.service?.enabled)}
            disabled={!serviceStatus.available || savingStartup !== null}
            onChange={(checked) => onToggleAutostart('service', checked)}
          />
        </div>

        <div className="flex items-start justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3">
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[13px] font-medium text-[var(--text-primary)]">
                {desktopLabel}
              </span>
              {!desktopStatus.available && (
                <Badge tone="warning" size="sm">
                  {t('diagnostics.unavailable', 'Unavailable')}
                </Badge>
              )}
            </div>
            {desktopStatus.reason && (
              <p className="text-[12px] text-[var(--text-secondary)]">{desktopStatus.reason}</p>
            )}
          </div>
          <Switch
            id="settings-desktop-autostart"
            aria-label={desktopLabel}
            checked={Boolean(settings?.desktop?.enabled)}
            disabled={!desktopStatus.available || savingStartup !== null}
            onChange={(checked) => onToggleAutostart('desktop', checked)}
          />
        </div>

        {settings?.result?.problems && settings.result.problems.length > 0 && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)]"
          >
            <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
            <div className="space-y-0.5">
              {settings.result.problems.map((p) => (
                <div key={`${p.field ?? 'problem'}-${p.message}`}>{p.message}</div>
              ))}
            </div>
          </div>
        )}
      </div>
    </Card>
  );
});
