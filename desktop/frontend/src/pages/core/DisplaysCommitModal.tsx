import { useEffect, useState } from 'react';
import { CheckCircle2, HelpCircle, RefreshCw, ShieldCheck } from 'lucide-react';
import { Badge, Button, Modal } from '../../components/ui';
import type { BadgeTone } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import type { DisplayCommitState } from '../../types/api';

function commitPhaseTone(phase: string): BadgeTone {
  switch (phase) {
    case 'applied':
      return 'success';
    case 'accepted':
    case 'saving':
    case 'saved':
    case 'applying':
      return 'accent';
    case 'failed':
      return 'danger';
    default:
      return 'warning';
  }
}

export interface DisplaysCommitModalProps {
  open: boolean;
  commit: DisplayCommitState | null | undefined;
  applying: boolean;
  querying: boolean;
  onClose: () => void;
  onApply: () => void;
  onQuery: () => void;
}

export function DisplaysCommitModal({
  open,
  commit,
  applying,
  querying,
  onClose,
  onApply,
  onQuery,
}: DisplaysCommitModalProps) {
  const { t } = useApp();
  const [confirmed, setConfirmed] = useState(false);

  useEffect(() => {
    if (open) {
      setConfirmed(false);
    }
  }, [open, commit?.id]);

  if (!commit) return null;

  const phaseLabel =
    commit.phase === 'accepted'
      ? t('devices.commit_accepted', 'Preview accepted, not saved yet')
      : commit.phase === 'saving'
        ? t('devices.commit_saving', 'Saving…')
        : commit.phase === 'saved'
          ? t('devices.commit_saved', 'Saved, awaiting runtime apply')
          : commit.phase === 'applying'
            ? t('devices.commit_applying', 'Applying…')
            : commit.phase === 'applied'
              ? t('devices.commit_applied', 'Applied')
              : commit.phase === 'failed'
                ? t('devices.commit_failed', 'Commit failed')
                : t('common.unknown', 'Unknown');

  const savedLabel =
    commit.saved === true
      ? t('targets.saved.yes', 'Saved')
      : commit.saved === false
        ? t('targets.saved.no', 'Not saved')
        : t('common.unknown', 'Unknown');

  const effectiveLabel =
    commit.effective === true
      ? t('targets.effective.yes', 'Effective')
      : commit.effective === false
        ? t('targets.effective.no', 'Not effective')
        : t('common.unknown', 'Unknown');

  return (
    <Modal
      open={open}
      onClose={applying ? () => {} : onClose}
      closeOnBackdrop={!applying}
      size="md"
      title={t('displays.commit_modal_title', 'Confirm Configuration Commit')}
      description={t(
        'devices.commit_note',
        'Accepted, saved, and effective are distinct phases. If unknown, query the original commit ID instead of re-submitting.',
      )}
      closeLabel={t('common.close', 'Close')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={applying}>
            {commit.phase === 'applied' || commit.phase === 'failed'
              ? t('common.close', 'Close')
              : t('common.cancel', 'Cancel')}
          </Button>
          {commit.can_query && !commit.can_apply && (
            <Button
              variant="secondary"
              loading={querying}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={onQuery}
            >
              {t('devices.commit_query', 'Query Commit Status')}
            </Button>
          )}
          {commit.can_apply && (
            <Button
              variant="primary"
              loading={applying}
              disabled={!confirmed || applying}
              icon={<ShieldCheck className="h-3.5 w-3.5" />}
              onClick={onApply}
            >
              {t('displays.commit_apply', 'Confirm & Apply')}
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-4">
        <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-2.5 text-[12.5px]">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[var(--text-secondary)]">
              {t('common.status', 'Status')}
            </span>
            <Badge tone={commitPhaseTone(commit.phase)} dot>
              {phaseLabel}
            </Badge>
          </div>

          <div className="flex items-center justify-between gap-2">
            <span className="text-[var(--text-secondary)]">
              {t('devices.commit_id', 'Commit ID')}
            </span>
            <code
              data-selectable="true"
              className="font-mono text-[11.5px] text-[var(--text-primary)] bg-[var(--bg-surface)] px-2 py-0.5 rounded border border-[var(--border-subtle)]"
            >
              {commit.id}
            </code>
          </div>

          <div className="grid grid-cols-2 gap-2 pt-1 border-t border-[var(--border-subtle)]">
            <div className="flex items-center justify-between gap-1.5">
              <span className="text-[var(--text-tertiary)]">
                {t('targets.configuration_saved', 'Config Saved')}
              </span>
              <Badge
                tone={commit.saved === true ? 'success' : commit.saved === false ? 'neutral' : 'warning'}
                size="sm"
              >
                {savedLabel}
              </Badge>
            </div>
            <div className="flex items-center justify-between gap-1.5">
              <span className="text-[var(--text-tertiary)]">
                {t('targets.runtime_effective', 'Runtime Effective')}
              </span>
              <Badge
                tone={commit.effective === true ? 'success' : commit.effective === false ? 'neutral' : 'warning'}
                size="sm"
              >
                {effectiveLabel}
              </Badge>
            </div>
          </div>

          {commit.error && (
            <div className="pt-2 border-t border-[var(--border-subtle)] text-[12px] text-[var(--danger)]">
              {commit.error.message}
            </div>
          )}
        </div>

        {commit.phase === 'applied' && (
          <div className="flex items-center gap-2 rounded-[var(--radius-md)] border border-[var(--success-border)] bg-[var(--success-soft)] px-3 py-2 text-[12.5px] text-[var(--success)]">
            <CheckCircle2 className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>{t('devices.commit_applied', 'Configuration commit has completed.')}</span>
          </div>
        )}

        {commit.phase === 'unknown' && (
          <div className="flex items-center gap-2 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12.5px] text-[var(--warning)]">
            <HelpCircle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {t(
                'devices.error.apply_unknown',
                'Commit status is unknown. Query the original commit ID instead of retrying.',
              )}
            </span>
          </div>
        )}

        {commit.can_apply && (
          <label className="flex items-start gap-2.5 cursor-pointer select-none rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3 hover:border-[var(--accent-border)] transition-colors">
            <input
              type="checkbox"
              checked={confirmed}
              onChange={(ev) => setConfirmed(ev.target.checked)}
              className="mt-0.5 h-4 w-4 accent-[var(--accent)] cursor-pointer"
            />
            <span className="text-[12.5px] text-[var(--text-primary)] leading-relaxed">
              {t('devices.apply_confirmation', 'I confirm applying this prepared configuration preview.')}
            </span>
          </label>
        )}
      </div>
    </Modal>
  );
}
