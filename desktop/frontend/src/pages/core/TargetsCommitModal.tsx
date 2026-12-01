import { CheckCircle2, HelpCircle, RefreshCw, ShieldCheck } from 'lucide-react';
import { Badge, Button, Modal } from '../../components/ui';
import type { BadgeTone } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import type { TargetCommitView } from '../../types/api';

function phaseTone(phase: string): BadgeTone {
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

export interface TargetsCommitModalProps {
  open: boolean;
  commit: TargetCommitView | null | undefined;
  groupCount: number;
  targetCount: number;
  applying: boolean;
  cancelling: boolean;
  querying: boolean;
  onCancel: () => void;
  onApply: () => void;
  onQuery: () => void;
}

export function TargetsCommitModal({
  open,
  commit,
  groupCount,
  targetCount,
  applying,
  cancelling,
  querying,
  onCancel,
  onApply,
  onQuery,
}: TargetsCommitModalProps) {
  const { t } = useApp();

  if (!commit) return null;

  const busy = applying || cancelling;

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
      onClose={busy ? () => {} : onCancel}
      closeOnBackdrop={!busy}
      size="md"
      title={t('displays.commit_modal_title', 'Confirm Save & Apply')}
      description={t(
        'targets.save_hint',
        'Saving updates configuration and runtime state without switching displays. Cancelling preserves your draft.',
      )}
      closeLabel={t('common.close', 'Close')}
      footer={
        <>
          <Button
            variant="secondary"
            loading={cancelling}
            disabled={applying}
            onClick={onCancel}
          >
            {commit.can_cancel
              ? t('common.cancel', 'Cancel')
              : t('common.close', 'Close')}
          </Button>
          {commit.can_query && !commit.can_apply && (
            <Button
              variant="secondary"
              loading={querying}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={onQuery}
            >
              {t('targets.query', 'Query Commit Status')}
            </Button>
          )}
          {commit.can_apply && (
            <Button
              variant="primary"
              loading={applying}
              disabled={cancelling}
              icon={<ShieldCheck className="h-3.5 w-3.5" />}
              onClick={onApply}
            >
              {t('targets.ui.save_apply', 'Confirm Save & Apply')}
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
            <Badge tone={phaseTone(commit.phase)} dot>
              {commit.phase}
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

          <div className="flex items-center justify-between gap-2 text-[var(--text-secondary)]">
            <span>{t('targets.ui.groups', 'Screen Groups')}</span>
            <span className="font-medium text-[var(--text-primary)] tabular-nums">{groupCount}</span>
          </div>

          <div className="flex items-center justify-between gap-2 text-[var(--text-secondary)]">
            <span>{t('targets.ui.targets', 'Target Hosts')}</span>
            <span className="font-medium text-[var(--text-primary)] tabular-nums">{targetCount}</span>
          </div>

          <div className="grid grid-cols-2 gap-2 pt-1.5 border-t border-[var(--border-subtle)]">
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
                tone={
                  commit.effective === true ? 'success' : commit.effective === false ? 'neutral' : 'warning'
                }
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
            <span>{t('targets.commit.applied', 'Configuration saved and applied.')}</span>
          </div>
        )}

        {commit.phase === 'unknown' && (
          <div className="flex items-center gap-2 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12.5px] text-[var(--warning)]">
            <HelpCircle className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {t(
                'targets.commit.unknown',
                'Commit outcome is unknown. Query the original commit ID instead of retrying.',
              )}
            </span>
          </div>
        )}
      </div>
    </Modal>
  );
}
