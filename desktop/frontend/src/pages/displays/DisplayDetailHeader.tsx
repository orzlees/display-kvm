import { AlertTriangle, RefreshCw } from 'lucide-react';
import type { BadgeTone } from '../../components/ui';
import { Badge, Button, Card } from '../../components/ui';
import type { DisplayCandidateView, DisplayItemView, DisplaysStateResponse } from '../../types/api';
import {
  buildIdentityChips,
  defaultCandidateName,
  getDisplayCandidatePlans,
  type ResolvedDisplayDiag,
} from './helpers';

export interface DisplayDetailHeaderProps {
  display: DisplayItemView;
  state: DisplaysStateResponse;
  badge: { tone: BadgeTone; label: string; detail?: string };
  diag: ResolvedDisplayDiag;
  probing: boolean;
  canBind: boolean;
  rebinding: boolean;
  onReprobeAll: () => void;
  onRebindExisting: (display: DisplayItemView, candidate: DisplayCandidateView) => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function DisplayDetailHeader({
  display,
  state,
  badge,
  diag,
  probing,
  canBind,
  rebinding,
  onReprobeAll,
  onRebindExisting,
  t,
}: DisplayDetailHeaderProps) {
  const idChips = buildIdentityChips(display.identity, display.binding?.path);
  // 行内异常提示与直接重绑入口限 'ambiguous' | 'missing' | 'unconfirmed' 状态（K03）
  const showInlineBindingAlert =
    display.match_status === 'ambiguous' ||
    display.match_status === 'missing' ||
    display.match_status === 'unconfirmed';
  const candidatePlans = showInlineBindingAlert ? getDisplayCandidatePlans(display, state) : [];

  return (
    <Card padding="md" className="space-y-3" data-testid="display-detail-header">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-[16px] font-semibold text-[var(--text-primary)]">{display.name}</h2>
            <Badge tone={badge.tone} dot size="sm" data-testid="display-ddc-badge">
              {badge.label}
            </Badge>
          </div>

          <div
            data-testid="display-current-input"
            className="flex flex-wrap items-center gap-2 text-[13px]"
          >
            {diag.currentInputLabel ? (
              <span className="font-medium text-[var(--text-primary)]">
                {t('displays.current_input_prefix', 'Current Input: ')}
                <span className="text-[var(--accent)]">{diag.currentInputLabel}</span>
              </span>
            ) : (
              <span className="text-[var(--text-secondary)]">
                {diag.probed
                  ? t(
                      'displays.current_input_unreadable',
                      'Current Input: Unreadable (switching may still work)',
                    )
                  : t('displays.current_input_pending', 'Current Input: Pending probe')}
              </span>
            )}
          </div>

          {badge.detail && (
            <p
              data-testid="display-ddc-message"
              className="text-[12px] text-[var(--warning)] flex items-start gap-1.5"
            >
              <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
              <span>{badge.detail}</span>
            </p>
          )}

          {idChips.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
              {idChips.map((chip) => (
                <span
                  key={chip.key}
                  className="max-w-full break-all px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
                >
                  {chip.label}
                </span>
              ))}
            </div>
          )}
        </div>

        <Button
          variant="secondary"
          size="sm"
          loading={probing}
          icon={<RefreshCw className="h-3.5 w-3.5" />}
          onClick={onReprobeAll}
        >
          {t('displays.reprobe', 'Re-probe')}
        </Button>
      </div>

      {showInlineBindingAlert && (
        <div
          data-testid="display-rebind-panel"
          className="rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2.5 text-[12px] text-[var(--warning)] space-y-2"
        >
          <div className="flex items-start gap-2">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
            <span>
              {display.diagnostic?.message ||
                (display.match_status === 'missing'
                  ? t(
                      'displays.missing_hint',
                      'This monitor is currently offline. Scan and rebind after reconnecting.',
                    )
                  : display.match_status === 'unconfirmed'
                    ? t(
                        'displays.unconfirmed_hint',
                        'This binding has not been confirmed yet. Select the matching physical monitor below.',
                      )
                    : t(
                        'displays.ambiguous_hint',
                        'Multiple identical monitors detected; scan and rebind to the exact physical monitor.',
                      ))}
            </span>
          </div>

          {candidatePlans.length > 0 && (
            <div className="space-y-1.5 pt-1">
              {candidatePlans.map(({ candidate, ownerId, plan }) => (
                <div
                  key={candidate.backend_id}
                  data-rebind-candidate={candidate.backend_id}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-[var(--text-primary)]"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="text-[12px] font-medium truncate">
                      {defaultCandidateName(candidate)}
                    </div>
                    <div className="text-[11px] font-mono text-[var(--text-tertiary)] max-w-full break-all">
                      {candidate.identity.path || candidate.backend_id}
                      {ownerId
                        ? ` · ${t('displays.bound_to_owner', { owner: ownerId }, `bound to ${ownerId}`)}`
                        : ''}
                    </div>
                  </div>
                  <Button
                    variant={plan?.kind === 'swap' ? 'secondary' : 'primary'}
                    size="sm"
                    loading={rebinding}
                    disabled={!canBind || !plan || rebinding}
                    onClick={() => onRebindExisting(display, candidate)}
                  >
                    {plan?.kind === 'swap'
                      ? t(
                          'displays.rebind_swap_with',
                          { owner: plan.swapWithDisplayId ?? '' },
                          `Swap with ${plan.swapWithDisplayId ?? ''}`,
                        )
                      : plan?.kind === 'rebind'
                        ? t('displays.rebind_confirm', 'Confirm / Rebind')
                        : t('displays.bind_unavailable', 'Unavailable')}
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
