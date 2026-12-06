import { FlaskConical, Play, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import type React from 'react';
import { useMemo, useState } from 'react';
import type { BadgeTone, SelectOption } from '../../components/ui';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  CardHeader,
  EmptyState,
  Select,
} from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type { EventKind, HardwareEvent, RuleDecision, RulesStateResponse } from '../../types/api';
import { formatOptionName, parseUint16Input } from './formatters';

interface AttrRow {
  id: string;
  key: string;
  value: string;
}

let attrRowSeq = 0;
function nextAttrRowId(): string {
  attrRowSeq += 1;
  return `attr-${attrRowSeq}`;
}

const DEFAULT_SOURCES: Record<EventKind, string> = {
  usb_added: 'usb',
  usb_removed: 'usb',
  resume: 'power',
  session_started: 'session',
  timer: 'scheduler',
  custom: 'simulator',
};

function decisionTone(reason: string): BadgeTone {
  switch (reason) {
    case 'ready':
    case 'submitted':
    case 'completed':
      return 'success';
    case 'conflict':
      return 'danger';
    case 'pending':
    case 'cooldown':
    case 'in_flight':
      return 'warning';
    default:
      return 'neutral';
  }
}

export interface SimulatorTabProps {
  state: RulesStateResponse;
}

export function SimulatorTab({ state }: SimulatorTabProps) {
  const { t, toast } = useApp();

  const initialKind: EventKind = state.capabilities.find((c) => c.available)?.kind ?? 'usb_added';

  const [kind, setKind] = useState<EventKind>(initialKind);
  const [source, setSource] = useState(DEFAULT_SOURCES[initialKind]);
  const [name, setName] = useState('');
  const [observedAt, setObservedAt] = useState(() => new Date().toISOString());
  const [vid, setVid] = useState('');
  const [pid, setPid] = useState('');
  const [serial, setSerial] = useState('');
  const [path, setPath] = useState('');
  const [sessionId, setSessionId] = useState('');
  const [extraAttrs, setExtraAttrs] = useState<AttrRow[]>([]);

  const [running, setRunning] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');
  const [decisions, setDecisions] = useState<RuleDecision[] | null>(null);

  const eventOptions: SelectOption[] = useMemo(() => {
    const kinds: EventKind[] = [
      'usb_added',
      'usb_removed',
      'resume',
      'session_started',
      'timer',
      'custom',
    ];
    return kinds.map((k) => {
      const cap = state.capabilities.find((c) => c.kind === k);
      const label = t(`rules.event.${k}`, k);
      return {
        value: k,
        label:
          cap && !cap.available
            ? `${label} (${t('diagnostics.unavailable', 'Unavailable')})`
            : label,
        description: cap?.reason,
      };
    });
  }, [state.capabilities, t]);

  const showUsb = kind === 'usb_added' || kind === 'usb_removed';
  const showSession = kind === 'session_started';
  const showName = kind === 'timer' || kind === 'custom';

  const handleKindChange = (nextKind: string) => {
    const typed = nextKind as EventKind;
    setKind(typed);
    setSource(DEFAULT_SOURCES[typed]);
  };

  const handleRunSimulation = async (ev: React.FormEvent) => {
    ev.preventDefault();
    setErrorMsg('');

    if (!source.trim()) {
      setErrorMsg(t('rules.preview_source_placeholder', 'Event source is required.'));
      return;
    }

    const event: HardwareEvent = {
      id: `sim-${Date.now()}`,
      kind,
      source: source.trim(),
      observed_at: observedAt.trim() || new Date().toISOString(),
    };

    if (name.trim()) {
      event.name = name.trim();
    }

    if (showUsb) {
      const vidRes = parseUint16Input(vid);
      if (vidRes.error) {
        setErrorMsg(t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).'));
        return;
      }
      const pidRes = parseUint16Input(pid);
      if (pidRes.error) {
        setErrorMsg(t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).'));
        return;
      }
      if (
        vidRes.value !== undefined ||
        pidRes.value !== undefined ||
        serial.trim() ||
        path.trim()
      ) {
        event.usb = {
          vendor_id: vidRes.value ?? 0,
          product_id: pidRes.value ?? 0,
          ...(serial.trim() ? { serial: serial.trim() } : {}),
          ...(path.trim() ? { path: path.trim() } : {}),
        };
      }
    }

    const attrs: Record<string, string> = {};
    if (showSession && sessionId.trim()) {
      attrs.session_id = sessionId.trim();
    }
    for (const row of extraAttrs) {
      if (row.key.trim() && row.value.trim()) {
        attrs[row.key.trim()] = row.value.trim();
      }
    }
    if (Object.keys(attrs).length > 0) {
      event.attributes = attrs;
    }

    setRunning(true);
    try {
      const resp = await api.previewRules({
        generation: state.generation,
        event,
      });
      setDecisions(resp.decisions ?? []);
      toast({
        title: t('rules.notice.previewed', 'Simulation completed without switching displays.'),
        tone: 'info',
      });
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setErrorMsg(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title={t('automation.tab.simulator', 'Event Simulator')}
          description={t(
            'automation.simulation_safe',
            'Read-only dry run against active daemon rules. Displays will not switch.',
          )}
          action={
            <Badge tone="accent" size="sm">
              <ShieldCheck className="h-3 w-3" />
              {t('rules.inspect_safe', 'Dry Run Only')}
            </Badge>
          }
        />

        <form onSubmit={(ev) => void handleRunSimulation(ev)} className="space-y-4">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
            <Select
              id="sim-event-kind"
              label={t('rules.when', 'Event Kind')}
              options={eventOptions}
              value={kind}
              onChange={handleKindChange}
            />
            <div>
              <label
                htmlFor="sim-source-input"
                className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
              >
                {t('rules.source', 'Event Source')}
              </label>
              <input
                id="sim-source-input"
                type="text"
                className="dk-input"
                value={source}
                onChange={(ev) => setSource(ev.target.value)}
              />
            </div>

            {showName && (
              <div>
                <label
                  htmlFor="sim-name-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.event_name', 'Event Name')}
                </label>
                <input
                  id="sim-name-input"
                  type="text"
                  className="dk-input"
                  placeholder={t('rules.preview_name_placeholder', 'Optional event or schedule ID')}
                  value={name}
                  onChange={(ev) => setName(ev.target.value)}
                />
              </div>
            )}

            {showSession && (
              <div>
                <label
                  htmlFor="sim-session-id"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('automation.session_id', 'Session ID')}
                </label>
                <input
                  id="sim-session-id"
                  type="text"
                  className="dk-input"
                  placeholder={t('automation.session_placeholder', 'e.g. session-1')}
                  value={sessionId}
                  onChange={(ev) => setSessionId(ev.target.value)}
                />
              </div>
            )}

            <div className="md:col-span-2 grid grid-cols-1 sm:grid-cols-[1fr_auto] gap-2 items-end">
              <div>
                <label
                  htmlFor="sim-observed-at"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.observed_at', 'Observed At (ISO-8601)')}
                </label>
                <input
                  id="sim-observed-at"
                  type="text"
                  className="dk-input font-mono text-[12px]"
                  value={observedAt}
                  onChange={(ev) => setObservedAt(ev.target.value)}
                />
              </div>
              <Button variant="secondary" onClick={() => setObservedAt(new Date().toISOString())}>
                {t('automation.set_now', 'Now')}
              </Button>
            </div>
          </div>

          {showUsb && (
            <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5">
              <div className="mb-2.5 text-[12.5px] font-semibold text-[var(--text-primary)]">
                {t('automation.usb_attributes', 'USB Device Attributes')}
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                <div>
                  <label
                    htmlFor="sim-usb-vid"
                    className="block mb-1 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('automation.usb_vendor_id', 'Vendor ID (VID)')}
                  </label>
                  <input
                    id="sim-usb-vid"
                    type="text"
                    className="dk-input font-mono"
                    placeholder="0x1234"
                    value={vid}
                    onChange={(ev) => setVid(ev.target.value)}
                  />
                </div>
                <div>
                  <label
                    htmlFor="sim-usb-pid"
                    className="block mb-1 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('automation.usb_product_id', 'Product ID (PID)')}
                  </label>
                  <input
                    id="sim-usb-pid"
                    type="text"
                    className="dk-input font-mono"
                    placeholder="0x5678"
                    value={pid}
                    onChange={(ev) => setPid(ev.target.value)}
                  />
                </div>
                <div>
                  <label
                    htmlFor="sim-usb-serial"
                    className="block mb-1 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('automation.usb_serial', 'Serial')}
                  </label>
                  <input
                    id="sim-usb-serial"
                    type="text"
                    className="dk-input font-mono"
                    value={serial}
                    onChange={(ev) => setSerial(ev.target.value)}
                  />
                </div>
                <div>
                  <label
                    htmlFor="sim-usb-path"
                    className="block mb-1 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('automation.usb_path', 'USB Path')}
                  </label>
                  <input
                    id="sim-usb-path"
                    type="text"
                    className="dk-input font-mono"
                    value={path}
                    onChange={(ev) => setPath(ev.target.value)}
                  />
                </div>
              </div>
            </div>
          )}

          {/* 结构化自定义属性行（无手写 JSON） */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-[12.5px] font-medium text-[var(--text-secondary)]">
                {t('automation.extra_attributes', 'Additional Attributes')} (
                {t('common.optional', 'Optional')})
              </span>
              <Button
                size="sm"
                variant="ghost"
                icon={<Plus className="h-3.5 w-3.5" />}
                onClick={() =>
                  setExtraAttrs((prev) => [...prev, { id: nextAttrRowId(), key: '', value: '' }])
                }
              >
                {t('common.add', 'Add')}
              </Button>
            </div>
            {extraAttrs.map((row) => (
              <div key={row.id} className="flex items-center gap-2">
                <input
                  type="text"
                  className="dk-input"
                  placeholder={t('automation.attr_key', 'Key')}
                  value={row.key}
                  onChange={(ev) =>
                    setExtraAttrs((prev) =>
                      prev.map((item) =>
                        item.id === row.id ? { ...item, key: ev.target.value } : item,
                      ),
                    )
                  }
                />
                <input
                  type="text"
                  className="dk-input"
                  placeholder={t('automation.attr_value', 'Value')}
                  value={row.value}
                  onChange={(ev) =>
                    setExtraAttrs((prev) =>
                      prev.map((item) =>
                        item.id === row.id ? { ...item, value: ev.target.value } : item,
                      ),
                    )
                  }
                />
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('common.remove', 'Remove')}
                  icon={<Trash2 className="h-3.5 w-3.5" />}
                  onClick={() => setExtraAttrs((prev) => prev.filter((item) => item.id !== row.id))}
                />
              </div>
            ))}
          </div>

          {errorMsg && (
            <div
              role="alert"
              className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger)]"
            >
              {errorMsg}
            </div>
          )}

          <CardFooter>
            <span className="text-[12px] text-[var(--text-tertiary)]">
              {t('rules.inspect_hint', 'Evaluates against currently active daemon rules.')}
            </span>
            <Button
              type="submit"
              variant="primary"
              loading={running}
              disabled={!state.engine_available}
              icon={<Play className="h-3.5 w-3.5" />}
            >
              {t('automation.run_simulation', 'Run Simulation')}
            </Button>
          </CardFooter>
        </form>
      </Card>

      {/* 模拟匹配结果 */}
      {decisions !== null && (
        <Card>
          <CardHeader
            title={t('rules.decision', 'Simulated Rule Matches')}
            action={
              <Badge tone={decisions.length > 0 ? 'accent' : 'neutral'} size="sm">
                {decisions.length}
              </Badge>
            }
          />
          {decisions.length === 0 ? (
            <EmptyState
              compact
              icon={<FlaskConical className="h-5 w-5" />}
              title={t('rules.preview_empty', 'No rules matched this simulated event.')}
            />
          ) : (
            <div className="space-y-2">
              {decisions.map((dec) => {
                const reasonLabel = t(`rules.reason.${dec.reason}`, dec.reason);
                const targetName = formatOptionName(dec.request?.target_id, state.targets);
                const displayList = dec.display_ids?.length
                  ? dec.display_ids.map((id) => formatOptionName(id, state.displays)).join(', ')
                  : t('rules.all_displays', 'All mapped displays');
                return (
                  <div
                    key={`${dec.rule_id || 'rule'}-${dec.event_id || 'ev'}-${dec.reason}-${dec.request?.target_id || ''}-${displayList}`}
                    className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5"
                  >
                    <div className="space-y-0.5">
                      <div className="text-[13px] font-semibold text-[var(--text-primary)]">
                        {dec.rule_id || t('rules.none', 'None')}
                      </div>
                      <div className="text-[12px] text-[var(--text-secondary)]">
                        {targetName} · {displayList}
                      </div>
                    </div>
                    <Badge tone={decisionTone(dec.reason)} dot>
                      {reasonLabel}
                    </Badge>
                  </div>
                );
              })}
            </div>
          )}
        </Card>
      )}
    </div>
  );
}
