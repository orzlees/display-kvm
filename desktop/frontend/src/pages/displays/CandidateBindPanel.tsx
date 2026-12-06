import { Link2 } from 'lucide-react';
import { Button, Card, CardHeader } from '../../components/ui';
import type { DisplayCandidateView } from '../../types/api';

export interface CandidateBindPanelProps {
  candidate: DisplayCandidateView;
  draftName: string;
  bindingBackendId: string | null;
  onDraftNameChange: (value: string) => void;
  onQuickBind: (candidate: DisplayCandidateView) => void;
  t: (k: string, fb?: string) => string;
}

export function CandidateBindPanel({
  candidate,
  draftName,
  bindingBackendId,
  onDraftNameChange,
  onQuickBind,
  t,
}: CandidateBindPanelProps) {
  const idChips = [
    candidate.identity.manufacturer,
    candidate.identity.product_code,
    candidate.identity.serial ? `SN ${candidate.identity.serial}` : undefined,
    candidate.identity.path || candidate.backend_id,
  ].filter((chip): chip is string => Boolean(chip));

  return (
    <Card padding="md" data-testid="candidate-bind-panel" className="space-y-4">
      <CardHeader
        className="mb-0"
        title={candidate.name || candidate.backend_id}
        description={t(
          'displays.quick_bind_desc',
          '确认显示名称后点击「一键纳管」，即可立即加入管理并自动探测 DDC 状态。',
        )}
      />

      <div className="flex flex-wrap items-center gap-1.5">
        {idChips.map((chip) => (
          <span
            key={chip}
            className="px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
          >
            {chip}
          </span>
        ))}
      </div>

      <div>
        <label
          htmlFor="candidate-display-name"
          className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
        >
          {t('devices.display_name', '显示器名称')}
        </label>
        <input
          id="candidate-display-name"
          type="text"
          className="dk-input max-w-[360px]"
          value={draftName}
          onChange={(ev) => onDraftNameChange(ev.target.value)}
        />
      </div>

      <div className="flex items-center gap-2">
        <Button
          variant="primary"
          loading={bindingBackendId === candidate.backend_id}
          disabled={bindingBackendId !== null}
          icon={<Link2 className="h-3.5 w-3.5" />}
          onClick={() => onQuickBind(candidate)}
        >
          {t('displays.quick_bind', '一键纳管')}
        </Button>
      </div>
    </Card>
  );
}
