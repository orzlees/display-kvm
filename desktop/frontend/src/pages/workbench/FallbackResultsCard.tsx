import { CheckCircle2, Eye } from 'lucide-react';
import { Badge, Button, Card } from '../../components/ui';
import type { AppResultView, DisplayID } from '../../types/api';
import { canConfirmResult, resultTone } from './helpers';

export interface FallbackResultsCardProps {
  attemptTarget: string;
  summary: string;
  requestId: string;
  results: AppResultView[];
  confirmingDisplayId: DisplayID | null;
  onConfirmPicture: (displayId: DisplayID) => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function FallbackResultsCard({
  attemptTarget,
  summary,
  requestId,
  results,
  confirmingDisplayId,
  onConfirmPicture,
  t,
}: FallbackResultsCardProps) {
  return (
    <Card padding="md" data-testid="fallback-switch-results" className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div className="space-y-0.5">
          <h3 className="text-[13.5px] font-semibold text-[var(--text-primary)]">
            {attemptTarget
              ? t('overview.last_target', { name: attemptTarget }, `Latest · ${attemptTarget}`)
              : t('workbench.results_title', 'Recent Switch Results')}
          </h3>
          {summary && <p className="text-[12px] text-[var(--text-secondary)]">{summary}</p>}
        </div>
      </div>
      <div className="space-y-2">
        {results.map((res) => {
          const showConfirm = canConfirmResult(res, requestId);
          return (
            <div
              key={res.displayID}
              className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] px-3 py-2"
            >
              <div className="flex flex-wrap items-center gap-2 min-w-0">
                <span className="text-[13px] font-medium text-[var(--text-primary)]">
                  {res.name || res.displayID}
                </span>
                <Badge tone={resultTone(res)} dot size="sm">
                  {res.label || res.state}
                </Badge>
                {res.observation !== undefined && typeof res.observation.value === 'number' && (
                  <span className="text-[11.5px] font-mono text-[var(--text-tertiary)] tabular-nums">
                    #{res.observation.value}
                  </span>
                )}
                {res.detail && (
                  <span className="text-[12px] text-[var(--text-secondary)]">{res.detail}</span>
                )}
              </div>
              {res.manualConfirmed ? (
                <span className="inline-flex items-center gap-1 text-[12px] font-medium text-[var(--success)]">
                  <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                  {t('workbench.picture_confirmed', 'Picture Confirmed')}
                </span>
              ) : showConfirm ? (
                <Button
                  variant="secondary"
                  size="sm"
                  loading={confirmingDisplayId === res.displayID}
                  icon={<Eye className="h-3.5 w-3.5" />}
                  onClick={() => onConfirmPicture(res.displayID)}
                >
                  {t('workbench.confirm_picture', 'I see the picture')}
                </Button>
              ) : null}
            </div>
          );
        })}
      </div>
    </Card>
  );
}
