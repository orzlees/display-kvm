import { ArrowRight, CheckCircle2, Eye, Loader2 } from 'lucide-react';
import { Badge, Button } from '../../components/ui';
import { useI18n } from '../../context/AppContext';
import type { AppResultView, DisplayID, WorkbenchTargetCard } from '../../types/api';
import { formatShortTime } from '../core/format';
import { canConfirmResult, resultTone } from './helpers';

export interface SwitchTargetCardProps {
  card: WorkbenchTargetCard;
  scopeKey: string;
  isActive: boolean;
  isSending: boolean;
  busy: boolean;
  results: AppResultView[];
  requestId: string;
  confirmingDisplayId: DisplayID | null;
  onSwitch: () => void;
  onConfirm: (displayId: DisplayID) => void;
}

export function SwitchTargetCard({
  card,
  scopeKey,
  isActive,
  isSending,
  busy,
  results,
  requestId,
  confirmingDisplayId,
  onSwitch,
  onConfirm,
}: SwitchTargetCardProps) {
  const { t } = useI18n();
  const disabled = !card.ready || busy || isSending;
  const hasResults = isActive && results.length > 0;
  const allConfirmed =
    hasResults &&
    results.length >= card.display_count &&
    results.every((r) => r.manualConfirmed || r.state === 'confirmed');
  const anyFailed = hasResults && results.some((r) => r.state === 'failed');
  const anyUnknown = hasResults && results.some((r) => r.state === 'unknown');
  const anyWaiting = hasResults && results.some((r) => r.state === 'waiting');
  const anyAccepted = hasResults && results.some((r) => r.state === 'accepted');
  const anySent = hasResults && results.some((r) => r.state === 'sent');

  const statusBadge = isSending ? (
    <Badge tone="accent" dot pulse size="sm">
      {t('workbench.switching', 'Switching…')}
    </Badge>
  ) : !card.ready ? (
    <Badge tone="neutral" size="sm">
      {t('workbench.blocked', 'Unavailable')}
    </Badge>
  ) : anyFailed ? (
    <Badge tone="danger" dot size="sm">
      {t('app.result.failed', 'Failed')}
    </Badge>
  ) : anyUnknown ? (
    <Badge tone="warning" dot size="sm">
      {t('app.result.unknown', 'Result unknown')}
    </Badge>
  ) : allConfirmed ? (
    <Badge tone="success" dot size="sm">
      {t('app.result.confirmed', 'Confirmed')}
    </Badge>
  ) : anyWaiting ? (
    <Badge tone="warning" dot size="sm">
      {t('app.result.waiting', 'Waiting')}
    </Badge>
  ) : anyAccepted ? (
    <Badge tone="warning" dot size="sm">
      {t('app.result.accepted', 'Accepted')}
    </Badge>
  ) : anySent ? (
    <Badge tone="accent" dot size="sm">
      {t('app.result.sent', 'Sent')}
    </Badge>
  ) : isActive ? (
    <Badge tone="accent" dot size="sm">
      {t('overview.selected', 'Selected')}
    </Badge>
  ) : (
    <Badge tone="success" size="sm">
      {t('workbench.ready', 'Ready')}
    </Badge>
  );

  return (
    <div
      data-switch-card={scopeKey}
      className={[
        'group relative flex flex-col rounded-[var(--radius-lg)] border transition-all duration-[var(--duration-fast)] ease-[var(--ease-standard)]',
        'bg-[var(--bg-surface)] shadow-[var(--shadow-sm)]',
        isSending
          ? 'border-[var(--accent)] ring-2 ring-[var(--accent-soft)]'
          : isActive
            ? 'border-[var(--accent)] ring-1 ring-[var(--accent-border)] bg-[var(--accent-soft)]/25'
            : 'border-[var(--border-default)]',
        !disabled
          ? 'hover:border-[var(--border-strong)] hover:shadow-[var(--shadow-md)]'
          : 'opacity-75',
      ].join(' ')}
    >
      <button
        type="button"
        disabled={disabled}
        onClick={onSwitch}
        aria-busy={isSending || undefined}
        className={[
          'w-full text-left p-4 flex flex-col gap-2.5 rounded-[var(--radius-lg)]',
          'transition-transform duration-[var(--duration-fast)]',
          disabled ? 'cursor-not-allowed' : 'cursor-pointer active:scale-[0.99]',
        ].join(' ')}
      >
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 flex-1">
            <div className="text-[14.5px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
              {card.target_name}
            </div>
            <div className="mt-0.5 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
              {t(
                'targets.group_count',
                { count: card.display_count },
                `${card.display_count} display(s)`,
              )}
            </div>
          </div>
          <div className="shrink-0 flex items-center gap-1.5">{statusBadge}</div>
        </div>

        <div className="flex items-center justify-between gap-2 pt-1">
          <span className="text-[12px] text-[var(--text-secondary)] truncate">
            {!card.ready && card.blocked_reason
              ? card.blocked_reason
              : isSending
                ? t('app.switch.waiting', 'Waiting for switch result…')
                : t(
                    'workbench.switch_to',
                    { target: card.target_name },
                    `Switch to ${card.target_name}`,
                  )}
          </span>
          <span
            aria-hidden="true"
            className={[
              'flex h-6 w-6 items-center justify-center rounded-full shrink-0 transition-colors',
              isSending
                ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                : !disabled
                  ? 'bg-[var(--bg-control)] text-[var(--text-secondary)] group-hover:bg-[var(--accent)] group-hover:text-[var(--text-inverse)]'
                  : 'bg-[var(--bg-control)] text-[var(--text-tertiary)]',
            ].join(' ')}
          >
            {isSending ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <ArrowRight className="h-3.5 w-3.5" />
            )}
          </span>
        </div>
      </button>

      {hasResults && (
        <div className="px-4 pb-3.5 pt-2.5 border-t border-[var(--border-subtle)] space-y-2">
          {results.map((res) => {
            const showConfirm = canConfirmResult(res, requestId);
            const observedValue = res.observation?.value;
            return (
              <div
                key={res.displayID}
                className="flex flex-wrap items-center justify-between gap-2 text-[12px]"
              >
                <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                  <Badge tone={resultTone(res)} size="sm" dot>
                    {res.name || res.displayID}: {res.label || res.state}
                  </Badge>
                  {typeof observedValue === 'number' && (
                    <span className="text-[11px] font-mono text-[var(--text-tertiary)] tabular-nums">
                      #{observedValue}
                    </span>
                  )}
                  {res.sentAt && (
                    <span className="text-[11px] text-[var(--text-tertiary)] tabular-nums">
                      {formatShortTime(res.sentAt)}
                    </span>
                  )}
                </div>

                {res.manualConfirmed ? (
                  <span className="inline-flex items-center gap-1 text-[11.5px] font-medium text-[var(--success)]">
                    <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {t('workbench.picture_confirmed', 'Picture Confirmed')}
                  </span>
                ) : showConfirm ? (
                  <Button
                    variant="secondary"
                    size="sm"
                    loading={confirmingDisplayId === res.displayID}
                    icon={<Eye className="h-3 w-3" />}
                    onClick={() => onConfirm(res.displayID)}
                  >
                    {t('workbench.confirm_picture', 'I see the picture')}
                  </Button>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
