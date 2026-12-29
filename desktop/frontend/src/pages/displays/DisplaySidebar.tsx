import { ArrowLeftRight, Layers, Link2 } from 'lucide-react';
import { useMemo } from 'react';
import { Badge, Button, Card } from '../../components/ui';
import type {
  DisplayCandidateView,
  DisplayDiagnosticSnapshot,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
} from '../../types/api';
import {
  buildRebindLookupContext,
  ddcBadgeInfo,
  defaultCandidateName,
  getDisplayCandidatePlans,
  getDisplayCurrentBackendId,
  type OnboardDraftItem,
  resolveDisplayDiag,
  type SelectionKind,
} from './helpers';

export interface DisplaySidebarProps {
  state: DisplaysStateResponse | null;
  displays: DisplayItemView[];
  unclaimedCandidates: DisplayCandidateView[];
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>;
  probing: boolean;
  selection: SelectionKind;
  canBind: boolean;
  bindingBackendId: string | null;
  batchBinding: boolean;
  rebindingDisplayId: DisplayID | null;
  sidebarSwapDisplayId: DisplayID | null;
  batchPanelOpen: boolean;
  batchDrafts: Record<string, { displayId?: string; name?: string }>;
  batchError: string;
  onSelect: (next: SelectionKind) => void;
  onQuickBind: (candidate: DisplayCandidateView) => void;
  onToggleSwap: (displayId: DisplayID | null) => void;
  onRebindExisting: (display: DisplayItemView, candidate: DisplayCandidateView) => void;
  onToggleBatchPanel: (open: boolean) => void;
  onBatchDraftChange: (backendId: string, patch: { displayId?: string; name?: string }) => void;
  onBatchOnboard: (items: OnboardDraftItem[]) => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function DisplaySidebar({
  state,
  displays,
  unclaimedCandidates,
  diagnostics,
  probing,
  selection,
  canBind,
  bindingBackendId,
  batchBinding,
  rebindingDisplayId,
  sidebarSwapDisplayId,
  batchPanelOpen,
  batchDrafts,
  batchError,
  onSelect,
  onQuickBind,
  onToggleSwap,
  onRebindExisting,
  onToggleBatchPanel,
  onBatchDraftChange,
  onBatchOnboard,
  t,
}: DisplaySidebarProps) {
  const lookupCtx = useMemo(() => (state ? buildRebindLookupContext(state) : null), [state]);

  const handleBatchSubmit = (ev: React.FormEvent) => {
    ev.preventDefault();
    const items: OnboardDraftItem[] = unclaimedCandidates.map((cand) => {
      const draft = batchDrafts[cand.backend_id];
      return {
        backend_id: cand.backend_id,
        display_id: draft?.displayId ?? '',
        name: draft?.name ?? defaultCandidateName(cand),
      };
    });
    onBatchOnboard(items);
  };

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
            {t(
              'displays.empty_desc',
              'Run a hardware scan to discover connected monitors and bind them in one click.',
            )}
          </div>
        ) : (
          <div className="space-y-1.5">
            {displays.map((disp) => {
              const isSelected = selection?.type === 'display' && selection.id === disp.id;
              const badge = ddcBadgeInfo(disp, diagnostics, probing, t);
              const diag = resolveDisplayDiag(disp, diagnostics);
              // 双屏路径互换入口放行在线 'matched' 屏（K03），复用顶层预建索引避免列表循环内重复建表
              const currentBackendId =
                state && lookupCtx
                  ? getDisplayCurrentBackendId(disp, state, lookupCtx.uniqueCandidateByPath)
                  : undefined;
              const swapCandidates =
                state && lookupCtx
                  ? getDisplayCandidatePlans(disp, state, lookupCtx).filter(
                      (entry) => entry.candidate.backend_id !== currentBackendId,
                    )
                  : [];
              const hasSwapOption =
                state !== null &&
                swapCandidates.some((entry) => entry.plan?.kind === 'swap') &&
                Boolean(currentBackendId);
              const showSwapEntry =
                hasSwapOption ||
                (disp.match_status !== 'matched' && swapCandidates.length > 0 && canBind);
              const swapOpen = sidebarSwapDisplayId === disp.id;
              const isRebinding = rebindingDisplayId === disp.id;

              return (
                <div key={disp.id} className="space-y-1">
                  <button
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
                        ? `${t('displays.current_input_prefix', 'Current Input: ')}${diag.currentInputLabel}`
                        : diag.probed
                          ? t(
                              'displays.current_input_unreadable',
                              'Current Input: Unreadable (switching may still work)',
                            )
                          : t('displays.current_input_pending', 'Current Input: Pending probe')}
                    </div>
                  </button>

                  {showSwapEntry && (
                    <div className="px-1">
                      <Button
                        variant="ghost"
                        size="sm"
                        fullWidth
                        data-testid={`swap-toggle-${disp.id}`}
                        disabled={!canBind || rebindingDisplayId !== null}
                        icon={<ArrowLeftRight className="h-3.5 w-3.5" />}
                        onClick={() => {
                          onSelect({ type: 'display', id: disp.id });
                          onToggleSwap(swapOpen ? null : disp.id);
                        }}
                      >
                        {t('displays.swap_or_rebind', 'Swap / Rebind Path')}
                      </Button>

                      {swapOpen && (
                        <div
                          data-testid={`sidebar-swap-panel-${disp.id}`}
                          className="mt-1.5 space-y-1.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-2"
                        >
                          {swapCandidates.map(({ candidate, ownerId, plan }) => (
                            <div
                              key={candidate.backend_id}
                              className="flex items-center justify-between gap-2 text-[11.5px]"
                            >
                              <span className="min-w-0 flex-1 truncate font-mono text-[var(--text-secondary)]">
                                {defaultCandidateName(candidate)}
                                {ownerId ? ` (${ownerId})` : ''}
                              </span>
                              <Button
                                variant={plan?.kind === 'swap' ? 'secondary' : 'primary'}
                                size="sm"
                                loading={isRebinding}
                                disabled={!canBind || !plan || rebindingDisplayId !== null}
                                onClick={() => onRebindExisting(disp, candidate)}
                              >
                                {plan?.kind === 'swap'
                                  ? t('displays.swap_action', 'Swap')
                                  : plan?.kind === 'rebind'
                                    ? t('displays.rebind_action', 'Rebind')
                                    : t('displays.bind_unavailable', 'Unavailable')}
                              </Button>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* 未纳管物理显示器：支持一键纳管与零勾选框批量纳管 */}
      {unclaimedCandidates.length > 0 && (
        <Card padding="sm" data-testid="unbound-candidates-card" className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2 px-1.5 py-1">
            <div className="flex items-center gap-2">
              <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                {t('displays.candidates', 'Unbound Displays')}
              </span>
              <Badge tone="accent" size="sm">
                {unclaimedCandidates.length}
              </Badge>
            </div>
            <Button
              variant="ghost"
              size="sm"
              data-testid="toggle-batch-onboard"
              disabled={!canBind || batchBinding}
              icon={<Layers className="h-3.5 w-3.5" />}
              onClick={() => onToggleBatchPanel(!batchPanelOpen)}
            >
              {batchPanelOpen
                ? t('displays.batch_hide', 'Hide Batch')
                : t('displays.batch_onboard', 'Batch Onboard')}
            </Button>
          </div>

          {batchPanelOpen && (
            <form
              data-testid="batch-onboard-panel"
              onSubmit={handleBatchSubmit}
              className="space-y-2.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-2.5"
            >
              <div className="space-y-2">
                {unclaimedCandidates.map((cand) => {
                  const draft = batchDrafts[cand.backend_id];
                  return (
                    <div key={cand.backend_id} className="space-y-1">
                      <div className="text-[11px] font-mono text-[var(--text-tertiary)] break-all">
                        {cand.backend_id}
                      </div>
                      <input
                        type="text"
                        aria-label={`${t('displays.batch_display_id', 'Display ID')} ${cand.backend_id}`}
                        className="dk-input text-[12px] font-mono"
                        placeholder={t('displays.batch_display_id_placeholder', 'New display ID')}
                        value={draft?.displayId ?? ''}
                        onChange={(ev) =>
                          onBatchDraftChange(cand.backend_id, { displayId: ev.target.value })
                        }
                      />
                      <input
                        type="text"
                        aria-label={`${t('devices.display_name', 'Display name')} ${cand.backend_id}`}
                        className="dk-input text-[12px]"
                        placeholder={defaultCandidateName(cand)}
                        value={draft?.name ?? defaultCandidateName(cand)}
                        onChange={(ev) =>
                          onBatchDraftChange(cand.backend_id, { name: ev.target.value })
                        }
                      />
                    </div>
                  );
                })}
              </div>

              {batchError && (
                <div
                  role="alert"
                  className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-2.5 py-1.5 text-[11.5px] text-[var(--danger)]"
                >
                  {batchError}
                </div>
              )}

              <Button
                type="submit"
                variant="primary"
                size="sm"
                fullWidth
                loading={batchBinding}
                disabled={!canBind || batchBinding}
                icon={<Link2 className="h-3.5 w-3.5" />}
              >
                {t('displays.batch_submit', 'Bind All Listed')}
              </Button>
            </form>
          )}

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
                      {defaultCandidateName(cand)}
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
                    disabled={!canBind || bindingBackendId !== null}
                    icon={<Link2 className="h-3.5 w-3.5" />}
                    onClick={() => onQuickBind(cand)}
                  >
                    {t('displays.quick_bind', 'One-Click Bind')}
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
