import { AlertTriangle, History, RefreshCw } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { BadgeTone, SelectOption } from '../../components/ui';
import { Badge, Button, Card, CardHeader, EmptyState, Select } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type { AutomationRecord, NamedOption } from '../../types/api';
import { formatTimestamp } from './formatters';

const PAGE_STEP = 100;

type OutcomeFilter = 'all' | 'success' | 'warning' | 'danger';

function cmpStr(a: string, b: string): number {
  if (a === b) return 0;
  return a < b ? -1 : 1;
}

function outcomeTone(record: AutomationRecord): BadgeTone {
  if (record.error) return 'danger';
  switch (record.decision.reason) {
    case 'ready':
    case 'submitted':
    case 'completed':
      return 'success';
    case 'conflict':
      return 'danger';
    case 'pending':
    case 'in_flight':
    case 'cooldown':
    case 'state_unknown':
      return 'warning';
    default:
      return 'neutral';
  }
}

export interface RecordsTabProps {
  records: AutomationRecord[];
  engineAvailable: boolean;
  recordsError?: string;
  targets: NamedOption[];
  displays: NamedOption[];
  onRecordsUpdated: (records: AutomationRecord[], engineAvailable: boolean) => void;
}

export function RecordsTab({
  records,
  engineAvailable,
  recordsError,
  targets,
  displays,
  onRecordsUpdated,
}: RecordsTabProps) {
  const { t, locale, toast } = useApp();
  const [refreshing, setRefreshing] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState<OutcomeFilter>('all');
  const [visibleLimit, setVisibleLimit] = useState(PAGE_STEP);

  const mountedRef = useRef(true);
  const refreshSeqRef = useRef(0);
  const refreshAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      refreshSeqRef.current += 1;
      refreshAbortRef.current?.abort();
    };
  }, []);

  const displayMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const d of displays) {
      map.set(d.id, d.name || d.id);
    }
    return map;
  }, [displays]);

  const targetMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const tg of targets) {
      map.set(tg.id, tg.name || tg.id);
    }
    return map;
  }, [targets]);

  const outcomeOptions: SelectOption[] = useMemo(
    () => [
      { value: 'all', label: t('common.all', 'All') },
      { value: 'success', label: t('rules.reason.completed', 'Execution finished') },
      { value: 'warning', label: t('app.result.waiting', 'Waiting') },
      { value: 'danger', label: t('app.result.failed', 'Failed') },
    ],
    [t],
  );

  // 先过滤与按时间倒序排序，再按 visibleLimit 截断，确保搜索不会漏掉 100 条之后的记录
  const filteredRecords = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const keyed = records.map((rec, order) => ({
      rec,
      order,
      rowKey: `${rec.at}-${rec.event?.id || rec.trigger}-${rec.decision.rule_id || 'none'}-${rec.decision.reason}-${order}`,
    }));
    const matched = keyed.filter(({ rec }) => {
      const tone = outcomeTone(rec);
      if (outcomeFilter !== 'all' && tone !== outcomeFilter) {
        return false;
      }
      if (!q) return true;
      const targetId = rec.decision.request?.target_id ?? '';
      const targetName = targetId ? (targetMap.get(targetId) ?? targetId) : '';
      const hay = [
        rec.decision.rule_id ?? '',
        rec.decision.reason ?? '',
        rec.event?.kind ?? '',
        rec.event?.source ?? '',
        rec.event?.name ?? '',
        rec.trigger ?? '',
        targetId,
        targetName,
        rec.error?.message ?? '',
      ]
        .join(' ')
        .toLowerCase();
      return hay.includes(q);
    });

    return [...matched].sort((a, b) => {
      const ta = Date.parse(a.rec.at);
      const tb = Date.parse(b.rec.at);
      const aNaN = Number.isNaN(ta);
      const bNaN = Number.isNaN(tb);
      if (aNaN !== bNaN) return aNaN ? 1 : -1;
      if (!aNaN && tb !== ta) return tb - ta;
      if (b.order !== a.order) return b.order - a.order;
      const ruleCmp = cmpStr(a.rec.decision.rule_id ?? '', b.rec.decision.rule_id ?? '');
      if (ruleCmp !== 0) return ruleCmp;
      return cmpStr(a.rec.event?.id ?? '', b.rec.event?.id ?? '');
    });
  }, [records, searchQuery, outcomeFilter, targetMap]);

  const visibleRecords = useMemo(
    () => filteredRecords.slice(0, visibleLimit),
    [filteredRecords, visibleLimit],
  );

  const hasMore = filteredRecords.length > visibleRecords.length;
  const hasActiveFilter = searchQuery.trim() !== '' || outcomeFilter !== 'all';

  const handleSearchChange = (value: string) => {
    setSearchQuery(value);
    setVisibleLimit(PAGE_STEP);
  };

  const handleOutcomeChange = (value: string) => {
    setOutcomeFilter(value as OutcomeFilter);
    setVisibleLimit(PAGE_STEP);
  };

  const handleRefresh = async () => {
    refreshAbortRef.current?.abort();
    const controller = new AbortController();
    refreshAbortRef.current = controller;
    const seq = refreshSeqRef.current + 1;
    refreshSeqRef.current = seq;
    setRefreshing(true);
    try {
      const resp = await api.getRuleRecords(controller.signal);
      if (!mountedRef.current || seq !== refreshSeqRef.current) return;
      onRecordsUpdated(resp.records ?? [], resp.engine_available);
    } catch (err) {
      if (controller.signal.aborted || !mountedRef.current || seq !== refreshSeqRef.current) return;
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      if (mountedRef.current && seq === refreshSeqRef.current) {
        setRefreshing(false);
      }
    }
  };

  return (
    <Card>
      <CardHeader
        title={t('rules.records_title', 'Execution Records')}
        description={t(
          'rules.records_source',
          'Timeline of recent automation rule evaluations and switch decisions.',
        )}
        action={
          <Button
            size="sm"
            variant="secondary"
            aria-busy={refreshing || undefined}
            icon={
              <RefreshCw
                className={refreshing ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'}
                aria-hidden="true"
              />
            }
            onClick={() => void handleRefresh()}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        }
      />

      {recordsError && (
        <div
          role="alert"
          className="mb-3 flex items-center gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12.5px] text-[var(--warning)]"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
          <span className="min-w-0 break-words">{recordsError}</span>
        </div>
      )}

      {engineAvailable && records.length > 0 && (
        <div className="mb-3 grid grid-cols-1 sm:grid-cols-[1fr_180px] gap-2.5 items-end">
          <input
            type="search"
            className="dk-input"
            aria-label={t('common.search', 'Search…')}
            placeholder={t('common.search', 'Search…')}
            value={searchQuery}
            onChange={(ev) => handleSearchChange(ev.target.value)}
          />
          <Select
            id="records-outcome-filter"
            label={t('common.status', 'Status')}
            options={outcomeOptions}
            value={outcomeFilter}
            onChange={handleOutcomeChange}
          />
        </div>
      )}

      {!engineAvailable ? (
        <EmptyState
          compact
          icon={<History className="h-5 w-5" aria-hidden="true" />}
          title={t(
            'rules.records.stopped',
            'The rule engine is not running. No execution records are available.',
          )}
          description={t(
            'rules.connected_stopped',
            'Daemon connected, but the automation rule engine is currently stopped.',
          )}
        />
      ) : records.length === 0 ? (
        <EmptyState
          compact
          icon={<History className="h-5 w-5" aria-hidden="true" />}
          title={t('automation.empty_records', 'No execution records yet')}
          description={t(
            'rules.records.empty',
            'No execution records yet. Checking rules does not create execution records.',
          )}
        />
      ) : filteredRecords.length === 0 && hasActiveFilter ? (
        <EmptyState
          compact
          icon={<History className="h-5 w-5" aria-hidden="true" />}
          title={t(
            'rules.records.empty_filtered',
            'No execution records match the current filter.',
          )}
        />
      ) : (
        <div className="space-y-3">
          <div className="overflow-x-auto">
            <table className="w-full text-left border-collapse text-[12.5px]">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] text-[11.5px] uppercase tracking-wide text-[var(--text-tertiary)]">
                  <th className="py-2 pr-3 font-medium">{t('automation.col.time', 'Time')}</th>
                  <th className="py-2 pr-3 font-medium">
                    {t('automation.col.source', 'Trigger Source')}
                  </th>
                  <th className="py-2 pr-3 font-medium">
                    {t('automation.col.decision', 'Rule & Target')}
                  </th>
                  <th className="py-2 font-medium">{t('common.status', 'Status')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)]">
                {visibleRecords.map(({ rec, rowKey }) => {
                  const reasonLabel = t(`rules.reason.${rec.decision.reason}`, rec.decision.reason);
                  const triggerLabel = rec.event
                    ? `${t(`rules.event.${rec.event.kind}`, rec.event.kind)} · ${rec.event.source}`
                    : rec.trigger;
                  const targetId = rec.decision.request?.target_id;
                  const targetLabel = targetId ? (targetMap.get(targetId) ?? targetId) : '';
                  const displaySummary = rec.decision.display_ids?.length
                    ? rec.decision.display_ids.map((id) => displayMap.get(id) ?? id).join(', ')
                    : rec.result?.displays?.length
                      ? rec.result.displays
                          .map(
                            (d) => `${displayMap.get(d.display_id) ?? d.display_id} (${d.state})`,
                          )
                          .join(', ')
                      : t('rules.no_display_action', 'No display action');

                  return (
                    <tr key={rowKey} className="align-top">
                      <td className="py-2.5 pr-3 whitespace-nowrap font-mono text-[11.5px] text-[var(--text-secondary)] tabular-nums">
                        {formatTimestamp(rec.at, locale)}
                      </td>
                      <td className="py-2.5 pr-3 min-w-0">
                        <div className="min-w-0 break-words font-medium text-[var(--text-primary)]">
                          {triggerLabel}
                        </div>
                        {rec.event?.name && (
                          <div className="min-w-0 break-all text-[11.5px] text-[var(--text-tertiary)]">
                            {rec.event.name}
                          </div>
                        )}
                      </td>
                      <td className="py-2.5 pr-3 min-w-0">
                        <div className="min-w-0 break-all font-medium text-[var(--text-primary)]">
                          {rec.decision.rule_id || t('rules.none', 'None')}
                          {targetLabel && (
                            <span className="font-normal text-[var(--text-secondary)]">
                              {' '}
                              → {targetLabel}
                            </span>
                          )}
                        </div>
                        <div className="min-w-0 break-words text-[11.5px] text-[var(--text-tertiary)]">
                          {displaySummary}
                        </div>
                      </td>
                      <td className="py-2.5">
                        <div className="flex flex-col items-start gap-1">
                          <Badge tone={outcomeTone(rec)} dot size="sm">
                            {reasonLabel}
                          </Badge>
                          {rec.error && (
                            <span className="min-w-0 break-words text-[11.5px] text-[var(--danger)]">
                              {rec.error.message}
                            </span>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {hasMore && (
            <div className="flex justify-center pt-1">
              <Button
                type="button"
                variant="secondary"
                size="sm"
                className="tabular-nums"
                data-testid="records-show-more"
                onClick={() => setVisibleLimit((prev) => prev + PAGE_STEP)}
              >
                {t(
                  'automation.list_truncated',
                  { shown: visibleRecords.length, total: filteredRecords.length },
                  `Showing ${visibleRecords.length} of ${filteredRecords.length} items — show more`,
                )}
              </Button>
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
