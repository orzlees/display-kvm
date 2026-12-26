import { AlertTriangle, Cpu } from 'lucide-react';
import { Badge, Card, CardHeader } from '../../components/ui';
import type { DiagnosticsStateResponse } from '../../types/api';
import { formatTimestamp } from '../ops/formatters';
import type { TranslateFn } from '../ops/sharedModels';
import { deriveDiagnosticsHealth, healthBadgeTone, platformStackLabel } from './health';

export interface DiagnosticsSummaryCardsProps {
  state: DiagnosticsStateResponse;
  locale: string;
  t: TranslateFn;
}

export function DiagnosticsSummaryCards({ state, locale, t }: DiagnosticsSummaryCardsProps) {
  const health = deriveDiagnosticsHealth(state);
  const hasFatalError = Boolean(state.error);

  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <Card>
        <CardHeader
          title={t('diagnostics.service_status', 'Service Status')}
          description={platformStackLabel(
            state.platform,
            t('diagnostics.platform_unknown', 'Unknown'),
          )}
          action={
            <Badge tone={healthBadgeTone(health, hasFatalError)} dot className="tabular-nums">
              {t(`diagnostics.health.${health}`, health)}
            </Badge>
          }
        />

        <dl className="space-y-2 text-[12.5px]">
          <div className="flex items-center justify-between gap-2">
            <dt className="text-[var(--text-secondary)]">
              {t('diagnostics.platform', 'Platform')}
            </dt>
            <dd className="min-w-0 break-all font-mono text-[var(--text-primary)]">
              {state.platform}
            </dd>
          </div>
          <div className="flex items-center justify-between gap-2">
            <dt className="text-[var(--text-secondary)]">
              {t('diagnostics.last_run', 'Last check')}
            </dt>
            <dd className="tabular-nums text-[var(--text-primary)]">
              {state.last_run_at ? formatTimestamp(state.last_run_at, locale) : '—'}
            </dd>
          </div>
          {state.backend && (
            <>
              <div className="flex items-center justify-between gap-2">
                <dt className="text-[var(--text-secondary)]">{t('devices.backend', 'Service')}</dt>
                <dd>
                  <Badge tone={state.backend.Available ? 'success' : 'danger'} size="sm">
                    {state.backend.Available
                      ? t('diagnostics.available', 'Available')
                      : t('diagnostics.unavailable', 'Unavailable')}
                  </Badge>
                </dd>
              </div>
              <div className="flex items-center justify-between gap-2">
                <dt className="text-[var(--text-secondary)]">
                  {t('diagnostics.detected_devices', 'Detected Devices')}
                </dt>
                <dd className="font-medium tabular-nums text-[var(--text-primary)]">
                  {state.backend.Devices?.length ?? 0}
                </dd>
              </div>
            </>
          )}
        </dl>

        {(state.backend?.Note || state.backend?.Issue || state.error) && (
          <div className="mt-3 space-y-2 text-[12px]">
            {state.backend?.Note && (
              <p className="min-w-0 break-words text-[var(--text-secondary)]">
                {state.backend.Note}
              </p>
            )}
            {(state.backend?.Issue || state.error) && (
              <div
                role="alert"
                className="flex items-start gap-2 rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[var(--danger)]"
              >
                <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span className="min-w-0 flex-1 break-words">
                  {state.backend?.Issue?.message || state.error?.message}
                </span>
              </div>
            )}
          </div>
        )}
      </Card>

      <Card>
        <CardHeader
          title={t('diagnostics.capabilities', 'Event Capabilities')}
          description={t('diagnostics.timer_state', 'Scheduler Runtime')}
          action={
            <Badge
              tone={state.timer.running ? 'success' : 'neutral'}
              dot
              size="sm"
              className="tabular-nums"
            >
              <Cpu className="h-3 w-3" aria-hidden="true" />
              {state.timer.running
                ? t('common.active', 'Active')
                : t('common.inactive', 'Inactive')}
            </Badge>
          }
        />

        {state.capabilities.length === 0 ? (
          <p className="text-[12.5px] text-[var(--text-tertiary)]">
            {t(
              'devices.capabilities_empty',
              'The capability list is empty; this does not prove a lack of support',
            )}
          </p>
        ) : (
          <div className="space-y-2">
            {state.capabilities.map((cap) => (
              <div
                key={cap.kind}
                className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-2.5 py-2 text-[12px]"
              >
                <div className="min-w-0 flex-1">
                  <div className="break-words font-medium text-[var(--text-primary)]">
                    {t(`rules.event.${cap.kind}`, cap.kind)}
                  </div>
                  {cap.reason && (
                    <div className="break-words text-[11.5px] text-[var(--text-secondary)]">
                      {cap.reason}
                    </div>
                  )}
                </div>
                <Badge tone={cap.available ? 'success' : 'warning'} size="sm">
                  {cap.available
                    ? t('diagnostics.available', 'Available')
                    : t('diagnostics.unavailable', 'Unavailable')}
                </Badge>
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  );
}
