import { AlertTriangle, History, RefreshCw } from 'lucide-react';
import { useState } from 'react';
import type { BadgeTone } from '../../components/ui';
import { Badge, Button, Card, CardHeader, EmptyState } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type { AutomationRecord, NamedOption } from '../../types/api';
import { formatOptionName, formatTimestamp } from './formatters';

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

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      const resp = await api.getRuleRecords();
      onRecordsUpdated(resp.records ?? [], resp.engine_available);
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setRefreshing(false);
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
            loading={refreshing}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
            onClick={() => void handleRefresh()}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        }
      />

      {recordsError && (
        <div className="mb-3 flex items-center gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12.5px] text-[var(--warning)]">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>{recordsError}</span>
        </div>
      )}

      {!engineAvailable ? (
        <EmptyState
          compact
          icon={<History className="h-5 w-5" />}
          title={t('rules.records.stopped', 'Rule engine is not running')}
          description={t(
            'rules.records.empty',
            'No execution records are available while the engine is stopped.',
          )}
        />
      ) : records.length === 0 ? (
        <EmptyState
          compact
          icon={<History className="h-5 w-5" />}
          title={t('automation.empty_records', 'No execution records yet')}
          description={t(
            'rules.records.empty',
            'Event simulations are dry runs and do not create execution records.',
          )}
        />
      ) : (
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
                <th className="py-2 font-medium">{t('common.status', 'Outcome')}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-subtle)]">
              {records.map((rec) => {
                const reasonLabel = t(`rules.reason.${rec.decision.reason}`, rec.decision.reason);
                const triggerLabel = rec.event
                  ? `${t(`rules.event.${rec.event.kind}`, rec.event.kind)} · ${rec.event.source}`
                  : rec.trigger;
                const displaySummary = rec.decision.display_ids?.length
                  ? rec.decision.display_ids.map((id) => formatOptionName(id, displays)).join(', ')
                  : rec.result?.displays?.length
                    ? rec.result.displays
                        .map((d) => `${formatOptionName(d.display_id, displays)} (${d.state})`)
                        .join(', ')
                    : t('rules.no_display_action', 'No display action');

                return (
                  <tr
                    key={`${rec.at}-${rec.event?.id || rec.trigger}-${rec.decision.rule_id || 'none'}-${rec.decision.reason}`}
                    className="align-top"
                  >
                    <td className="py-2.5 pr-3 whitespace-nowrap font-mono text-[11.5px] text-[var(--text-secondary)] tabular-nums">
                      {formatTimestamp(rec.at, locale)}
                    </td>
                    <td className="py-2.5 pr-3">
                      <div className="font-medium text-[var(--text-primary)]">{triggerLabel}</div>
                      {rec.event?.name && (
                        <div className="text-[11.5px] text-[var(--text-tertiary)]">
                          {rec.event.name}
                        </div>
                      )}
                    </td>
                    <td className="py-2.5 pr-3">
                      <div className="font-medium text-[var(--text-primary)]">
                        {rec.decision.rule_id || t('rules.none', 'None')}
                        {rec.decision.request?.target_id && (
                          <span className="font-normal text-[var(--text-secondary)]">
                            {' '}
                            → {formatOptionName(rec.decision.request.target_id, targets)}
                          </span>
                        )}
                      </div>
                      <div className="text-[11.5px] text-[var(--text-tertiary)]">
                        {displaySummary}
                      </div>
                    </td>
                    <td className="py-2.5">
                      <div className="flex flex-col items-start gap-1">
                        <Badge tone={outcomeTone(rec)} dot size="sm">
                          {reasonLabel}
                        </Badge>
                        {rec.error && (
                          <span className="text-[11.5px] text-[var(--danger)]">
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
      )}
    </Card>
  );
}
