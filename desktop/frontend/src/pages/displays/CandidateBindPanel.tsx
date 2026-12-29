import { Link2 } from 'lucide-react';
import { Button, Card, CardHeader } from '../../components/ui';
import type { DisplayCandidateView } from '../../types/api';
import { buildIdentityChips, defaultCandidateName } from './helpers';

export interface CandidateBindPanelProps {
  candidate: DisplayCandidateView;
  draftName: string;
  draftDisplayId: string;
  canBind: boolean;
  bindError: string;
  bindingBackendId: string | null;
  onDraftNameChange: (value: string) => void;
  onDraftDisplayIdChange: (value: string) => void;
  onQuickBind: (candidate: DisplayCandidateView) => void;
  t: (k: string, fb?: string) => string;
}

export function CandidateBindPanel({
  candidate,
  draftName,
  draftDisplayId,
  canBind,
  bindError,
  bindingBackendId,
  onDraftNameChange,
  onDraftDisplayIdChange,
  onQuickBind,
  t,
}: CandidateBindPanelProps) {
  const idChips = buildIdentityChips(
    candidate.identity,
    candidate.identity.path || candidate.backend_id,
  );

  return (
    <Card padding="md" data-testid="candidate-bind-panel" className="space-y-4">
      <form
        className="space-y-4"
        onSubmit={(ev) => {
          ev.preventDefault();
          onQuickBind(candidate);
        }}
      >
        <CardHeader
          className="mb-0"
          title={defaultCandidateName(candidate)}
          description={t(
            'displays.quick_bind_desc',
            'Confirm the display name and bind it immediately with automatic DDC probing.',
          )}
        />

        <div className="flex flex-wrap items-center gap-1.5">
          {idChips.map((chip) => (
            <span
              key={chip.key}
              className="max-w-full break-all px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
            >
              {chip.label}
            </span>
          ))}
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 max-w-[640px]">
          <div>
            <label
              htmlFor="candidate-display-name"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('devices.display_name', 'Display name')}
            </label>
            <input
              id="candidate-display-name"
              type="text"
              className="dk-input"
              value={draftName}
              onChange={(ev) => onDraftNameChange(ev.target.value)}
            />
          </div>

          <div>
            <label
              htmlFor="candidate-display-id"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('displays.candidate_display_id', 'Display ID (optional)')}
            </label>
            <input
              id="candidate-display-id"
              type="text"
              className="dk-input font-mono"
              placeholder={t(
                'displays.candidate_display_id_placeholder',
                'Auto-generated if empty',
              )}
              value={draftDisplayId}
              onChange={(ev) => onDraftDisplayIdChange(ev.target.value)}
            />
          </div>
        </div>

        {bindError && (
          <div
            role="alert"
            className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]"
          >
            {bindError}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="submit"
            variant="primary"
            loading={bindingBackendId === candidate.backend_id}
            disabled={!canBind || bindingBackendId !== null}
            icon={<Link2 className="h-3.5 w-3.5" />}
          >
            {t('displays.quick_bind', 'One-Click Bind')}
          </Button>
        </div>
      </form>
    </Card>
  );
}
