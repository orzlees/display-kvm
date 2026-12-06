import { Link2 } from 'lucide-react';
import { Badge, Button, Card } from '../../components/ui';
import type {
  DisplayCandidateView,
  DisplayDiagnosticSnapshot,
  DisplayID,
  DisplayItemView,
} from '../../types/api';
import { ddcBadgeInfo, resolveDisplayDiag, type SelectionKind } from './helpers';

export interface DisplaySidebarProps {
  displays: DisplayItemView[];
  unclaimedCandidates: DisplayCandidateView[];
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>;
  probing: boolean;
  selection: SelectionKind;
  bindingBackendId: string | null;
  onSelect: (next: SelectionKind) => void;
  onQuickBind: (candidate: DisplayCandidateView) => void;
  t: (k: string, fb?: string) => string;
}

export function DisplaySidebar({
  displays,
  unclaimedCandidates,
  diagnostics,
  probing,
  selection,
  bindingBackendId,
  onSelect,
  onQuickBind,
  t,
}: DisplaySidebarProps) {
  return (
    <div className="space-y-4">
      <Card padding="sm" className="space-y-2">
        <div className="flex items-center justify-between px-1.5 py-1">
          <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
            {t('displays.configured', 'Configured Displays')}
          </span>
          <Badge tone="neutral" size="sm">
            {displays.length}
          </Badge>
        </div>

        {displays.length === 0 ? (
          <div className="px-2 py-4 text-center text-[12.5px] text-[var(--text-tertiary)]">
            {t('displays.empty_desc', '点击右上角「扫描显示器」发现并一键纳管物理显示器。')}
          </div>
        ) : (
          <div className="space-y-1.5">
            {displays.map((disp) => {
              const isSelected = selection?.type === 'display' && selection.id === disp.id;
              const badge = ddcBadgeInfo(disp, diagnostics, probing, t);
              const diag = resolveDisplayDiag(disp, diagnostics);
              return (
                <button
                  key={disp.id}
                  type="button"
                  data-display-item={disp.id}
                  onClick={() => onSelect({ type: 'display', id: disp.id })}
                  className={[
                    'w-full text-left px-3 py-2.5 rounded-[var(--radius-md)] border transition-colors cursor-pointer space-y-1.5',
                    isSelected
                      ? 'bg-[var(--accent-soft)]/50 border-[var(--accent)] shadow-[var(--shadow-xs)]'
                      : 'bg-[var(--bg-surface)] border-transparent hover:bg-[var(--bg-surface-hover)] hover:border-[var(--border-subtle)]',
                  ].join(' ')}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[13px] font-semibold text-[var(--text-primary)] truncate">
                      {disp.name}
                    </span>
                    <Badge tone={badge.tone} dot size="sm">
                      {badge.label}
                    </Badge>
                  </div>
                  <div className="text-[11.5px] text-[var(--text-secondary)] truncate">
                    {diag.currentInputLabel
                      ? `${t('displays.current_input_prefix', '当前输入：')}${diag.currentInputLabel}`
                      : diag.probed
                        ? t(
                            'displays.current_input_unreadable',
                            '当前输入：无法读回（仍可尝试切换）',
                          )
                        : t('displays.current_input_pending', '当前输入：待探测')}
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </Card>

      {/* 未纳管物理显示器：直接一键纳管（0 勾选框，0 弹窗） */}
      {unclaimedCandidates.length > 0 && (
        <Card padding="sm" data-testid="unbound-candidates-card" className="space-y-2">
          <div className="flex items-center justify-between px-1.5 py-1">
            <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
              {t('displays.candidates', '发现未纳管显示器')}
            </span>
            <Badge tone="accent" size="sm">
              {unclaimedCandidates.length}
            </Badge>
          </div>

          <div className="space-y-2">
            {unclaimedCandidates.map((cand) => {
              const isSelected =
                selection?.type === 'candidate' && selection.backendId === cand.backend_id;
              const busy = bindingBackendId === cand.backend_id;
              return (
                <div
                  key={cand.backend_id}
                  data-candidate-item={cand.backend_id}
                  className={[
                    'rounded-[var(--radius-md)] border p-2.5 space-y-2 transition-colors',
                    isSelected
                      ? 'bg-[var(--accent-soft)]/40 border-[var(--accent)]'
                      : 'bg-[var(--bg-surface-subtle)] border-[var(--border-subtle)]',
                  ].join(' ')}
                >
                  <button
                    type="button"
                    onClick={() => onSelect({ type: 'candidate', backendId: cand.backend_id })}
                    className="w-full text-left cursor-pointer"
                  >
                    <div className="text-[13px] font-medium text-[var(--text-primary)] truncate">
                      {cand.name || cand.backend_id}
                    </div>
                    <div className="text-[11px] font-mono text-[var(--text-tertiary)] truncate mt-0.5">
                      {[cand.identity.manufacturer, cand.identity.serial, cand.backend_id]
                        .filter(Boolean)
                        .join(' · ')}
                    </div>
                  </button>
                  <Button
                    variant="primary"
                    size="sm"
                    fullWidth
                    loading={busy}
                    disabled={bindingBackendId !== null}
                    icon={<Link2 className="h-3.5 w-3.5" />}
                    onClick={() => onQuickBind(cand)}
                  >
                    {t('displays.quick_bind', '一键纳管')}
                  </Button>
                </div>
              );
            })}
          </div>
        </Card>
      )}
    </div>
  );
}
