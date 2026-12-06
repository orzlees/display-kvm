import { AlertTriangle, RefreshCw } from 'lucide-react';
import type { BadgeTone } from '../../components/ui';
import { Badge, Button, Card } from '../../components/ui';
import type { DisplayItemView } from '../../types/api';
import type { ResolvedDisplayDiag } from './helpers';

export interface DisplayDetailHeaderProps {
  display: DisplayItemView;
  badge: { tone: BadgeTone; label: string; detail?: string };
  diag: ResolvedDisplayDiag;
  probing: boolean;
  onReprobeAll: () => void;
  t: (k: string, fb?: string) => string;
}

export function DisplayDetailHeader({
  display,
  badge,
  diag,
  probing,
  onReprobeAll,
  t,
}: DisplayDetailHeaderProps) {
  const idChips = [
    display.identity.manufacturer,
    display.identity.product_code,
    display.identity.serial ? `SN ${display.identity.serial}` : undefined,
    display.binding?.path || display.identity.path,
  ].filter(Boolean);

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
                {t('displays.current_input_prefix', '当前输入：')}
                <span className="text-[var(--accent)]">{diag.currentInputLabel}</span>
              </span>
            ) : (
              <span className="text-[var(--text-secondary)]">
                {diag.probed
                  ? t('displays.current_input_unreadable', '当前输入：无法读回（仍可尝试切换）')
                  : t('displays.current_input_pending', '当前输入：待探测')}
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
                  key={chip}
                  className="px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
                >
                  {chip}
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
          {t('displays.reprobe', '重新探测')}
        </Button>
      </div>

      {display.match_status === 'ambiguous' && (
        <div className="rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)] flex items-start gap-2">
          <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
          <span>
            {display.diagnostic?.message ||
              t(
                'displays.ambiguous_hint',
                '检测到多台相同型号的显示器，请扫描后选择对应的物理设备重新绑定。',
              )}
          </span>
        </div>
      )}
    </Card>
  );
}
