import { FlaskConical } from 'lucide-react';
import { useMemo } from 'react';
import { Badge, Button, Card, CardHeader, EmptyState } from '../../components/ui';
import type { TranslateFn } from '../../context/I18nContext';
import type { RuleDecision } from '../../types/api';
import { decisionTone, filterAndSortDecisions } from './simulatorHelpers';

export interface SimulatorDecisionListProps {
  decisions: RuleDecision[];
  decisionFilter: string;
  onDecisionFilterChange: (value: string) => void;
  visibleLimit: number;
  onShowMore: () => void;
  displayMap: Map<string, string>;
  targetMap: Map<string, string>;
  t: TranslateFn;
}

export function SimulatorDecisionList({
  decisions,
  decisionFilter,
  onDecisionFilterChange,
  visibleLimit,
  onShowMore,
  displayMap,
  targetMap,
  t,
}: SimulatorDecisionListProps) {
  // 先过滤与排序再按 visibleLimit 截断，保留真实匹配总数
  const filteredDecisions = useMemo(
    () => filterAndSortDecisions(decisions, decisionFilter, targetMap),
    [decisions, decisionFilter, targetMap],
  );

  const visibleDecisions = useMemo(
    () => filteredDecisions.slice(0, visibleLimit),
    [filteredDecisions, visibleLimit],
  );

  return (
    <Card>
      <CardHeader
        title={t('rules.decision', 'Simulated Rule Matches')}
        action={
          <Badge
            tone={filteredDecisions.length > 0 ? 'accent' : 'neutral'}
            size="sm"
            className="tabular-nums"
          >
            {filteredDecisions.length}
          </Badge>
        }
      />

      {decisions.length > 0 && (
        <div className="mb-3">
          <input
            type="search"
            className="dk-input"
            aria-label={t('common.search', 'Search…')}
            placeholder={t('common.search', 'Search…')}
            value={decisionFilter}
            onChange={(ev) => onDecisionFilterChange(ev.target.value)}
          />
        </div>
      )}

      {decisions.length === 0 ? (
        <EmptyState
          compact
          icon={<FlaskConical className="h-5 w-5" aria-hidden="true" />}
          title={t('rules.preview_empty', 'No rules matched this simulated event.')}
        />
      ) : filteredDecisions.length === 0 ? (
        <EmptyState
          compact
          icon={<FlaskConical className="h-5 w-5" aria-hidden="true" />}
          title={t(
            'rules.records.empty_filtered',
            'No execution records match the current filter.',
          )}
        />
      ) : (
        <div className="space-y-2">
          {visibleDecisions.map(({ dec, rowKey }) => {
            const reasonLabel = t(`rules.reason.${dec.reason}`, dec.reason);
            const targetId = dec.request?.target_id;
            const targetName = targetId ? (targetMap.get(targetId) ?? targetId) : '—';
            const displayList = dec.display_ids?.length
              ? dec.display_ids.map((id) => displayMap.get(id) ?? id).join(', ')
              : t('rules.all_displays', 'All displays in target');
            return (
              <div
                key={rowKey}
                className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5"
              >
                <div className="min-w-0 flex-1 space-y-0.5">
                  <div className="min-w-0 break-all text-[13px] font-semibold text-[var(--text-primary)]">
                    {dec.rule_id || t('rules.none', 'None')}
                  </div>
                  <div className="min-w-0 break-words text-[12px] text-[var(--text-secondary)]">
                    {targetName} · {displayList}
                  </div>
                </div>
                <Badge tone={decisionTone(dec.reason)} dot>
                  {reasonLabel}
                </Badge>
              </div>
            );
          })}

          {filteredDecisions.length > visibleDecisions.length && (
            <div className="flex justify-center pt-1">
              <Button
                type="button"
                variant="secondary"
                size="sm"
                className="tabular-nums"
                data-testid="simulator-show-more"
                onClick={onShowMore}
              >
                {t(
                  'automation.list_truncated',
                  { shown: visibleDecisions.length, total: filteredDecisions.length },
                  `Showing ${visibleDecisions.length} of ${filteredDecisions.length} items — show more`,
                )}
              </Button>
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
