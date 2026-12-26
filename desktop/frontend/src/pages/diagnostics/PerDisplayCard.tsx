import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Monitor,
  Play,
} from 'lucide-react';
import { Badge, Button, Card, CardHeader, EmptyState } from '../../components/ui';
import type { DiagnosticsStateResponse, DisplayID } from '../../types/api';
import type { TranslateFn } from '../ops/sharedModels';
import { hasDisplayIssues } from './health';

export interface PerDisplayDiagnosticsCardProps {
  state: DiagnosticsStateResponse;
  expandedDisplays: Record<string, boolean>;
  runningDisplayId: DisplayID | null;
  actionsDisabled: boolean;
  onToggleRaw: (displayId: string) => void;
  onRunDisplay: (displayId: DisplayID) => void;
  t: TranslateFn;
}

export function PerDisplayDiagnosticsCard({
  state,
  expandedDisplays,
  runningDisplayId,
  actionsDisabled,
  onToggleRaw,
  onRunDisplay,
  t,
}: PerDisplayDiagnosticsCardProps) {
  return (
    <Card>
      <CardHeader
        title={t('diagnostics.per_display', 'Per-Display Diagnostics')}
        description={t(
          'devices.advanced_description',
          'Device identity, capabilities and readback evidence',
        )}
      />

      {state.displays.length === 0 ? (
        <EmptyState
          compact
          icon={<Monitor className="h-5 w-5" aria-hidden="true" />}
          title={t('displays.empty_title', 'No displays configured')}
        />
      ) : (
        <div className="space-y-3">
          {state.displays.map((disp) => {
            const diag = state.per_display?.[disp.id];
            const isExpanded = Boolean(expandedDisplays[disp.id]);
            const runningThis = runningDisplayId === disp.id;
            const degraded = diag ? hasDisplayIssues(diag) : false;

            return (
              <div
                key={disp.id}
                data-diag-display-id={disp.id}
                className="space-y-2.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 p-3.5"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                    <Monitor
                      className="h-4 w-4 shrink-0 text-[var(--text-secondary)]"
                      aria-hidden="true"
                    />
                    <span className="min-w-0 break-words text-[13.5px] font-semibold text-[var(--text-primary)]">
                      {disp.name || disp.id}
                    </span>
                    <span className="min-w-0 break-all font-mono text-[11.5px] text-[var(--text-tertiary)]">
                      {disp.id}
                    </span>
                    {diag && (
                      <Badge
                        tone={degraded ? 'warning' : 'success'}
                        dot
                        size="sm"
                        className="tabular-nums"
                      >
                        {degraded
                          ? t('diagnostics.health.degraded', 'Degraded')
                          : t('diagnostics.health.healthy', 'Healthy')}
                      </Badge>
                    )}
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    {diag && (
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-expanded={isExpanded}
                        icon={
                          isExpanded ? (
                            <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
                          )
                        }
                        onClick={() => onToggleRaw(disp.id)}
                      >
                        {t('diagnostics.raw_details_display', 'Display raw details')}
                      </Button>
                    )}
                    <Button
                      size="sm"
                      variant="secondary"
                      loading={runningThis}
                      disabled={actionsDisabled}
                      icon={<Play className="h-3.5 w-3.5" aria-hidden="true" />}
                      onClick={() => onRunDisplay(disp.id)}
                    >
                      {t('diagnostics.run_display', 'Inspect Display')}
                    </Button>
                  </div>
                </div>

                {diag && (
                  <div className="space-y-2 text-[12px]">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone={diag.CanCalibrate ? 'success' : 'neutral'} size="sm">
                        {diag.CanCalibrate ? (
                          <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
                        ) : (
                          <AlertTriangle className="h-3 w-3" aria-hidden="true" />
                        )}
                        {t('diagnostics.can_calibrate', 'Calibratable')}:{' '}
                        {diag.CanCalibrate ? t('common.yes', 'Yes') : t('common.no', 'No')}
                      </Badge>
                      <Badge tone="neutral" size="sm">
                        {t('diagnostics.confidence', 'Confidence')}: {diag.InputConfidence}
                      </Badge>
                      {(diag.Capabilities?.protocols?.length ?? 0) > 0 && (
                        <Badge tone="accent" size="sm">
                          {diag.Capabilities.protocols.join(' / ')}
                        </Badge>
                      )}
                      {diag.Observation?.value !== undefined && (
                        <Badge tone="neutral" size="sm" className="tabular-nums">
                          {t('diagnostics.readback', 'Readback')}: {diag.Observation.value}
                        </Badge>
                      )}
                    </div>

                    {diag.Note && (
                      <p className="min-w-0 break-words text-[var(--text-secondary)]">
                        {diag.Note}
                      </p>
                    )}

                    {hasDisplayIssues(diag) && (
                      <div role="alert" className="space-y-1 text-[var(--danger)]">
                        {diag.BackendIssue && (
                          <div className="min-w-0 break-words">
                            {t('diagnostics.issue_backend', 'Backend')}: {diag.BackendIssue.message}
                          </div>
                        )}
                        {diag.IdentityIssue && (
                          <div className="min-w-0 break-words">
                            {t('diagnostics.issue_identity', 'Identity')}:{' '}
                            {diag.IdentityIssue.message}
                          </div>
                        )}
                        {diag.CapabilityIssue && (
                          <div className="min-w-0 break-words">
                            {t('diagnostics.issue_capability', 'Capability')}:{' '}
                            {diag.CapabilityIssue.message}
                          </div>
                        )}
                        {diag.ObservationIssue && (
                          <div className="min-w-0 break-words text-[var(--warning)]">
                            {t('diagnostics.readback', 'Readback')}: {diag.ObservationIssue.message}
                          </div>
                        )}
                      </div>
                    )}

                    {isExpanded && (
                      <pre
                        data-selectable="true"
                        className="mt-2 overflow-x-auto rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3 font-mono text-[11.5px] leading-relaxed text-[var(--text-primary)]"
                      >
                        {JSON.stringify(diag, null, 2)}
                      </pre>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </Card>
  );
}
