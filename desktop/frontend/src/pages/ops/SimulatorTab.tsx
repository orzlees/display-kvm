import { Play, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import type React from 'react';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { Badge, Button, Card, CardFooter, CardHeader, Select } from '../../components/ui';
import { useI18n, useToastActions } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type { EventKind, RuleDecision, RulesStateResponse } from '../../types/api';
import { SimulatorDecisionList } from './SimulatorDecisionList';
import {
  type AttrRow,
  buildSimulationEvent,
  DEFAULT_SOURCES,
  ERROR_FIELD_SELECTOR,
  PAGE_STEP,
  type SimErrorField,
} from './simulatorHelpers';

export interface SimulatorTabProps {
  state: RulesStateResponse;
  isActive?: boolean;
}

export function SimulatorTab({ state, isActive = true }: SimulatorTabProps) {
  const { t } = useI18n();
  const { toast } = useToastActions();

  const initialKind: EventKind = state.capabilities.find((c) => c.available)?.kind ?? 'usb_added';

  const [kind, setKind] = useState<EventKind>(initialKind);
  const [source, setSource] = useState(DEFAULT_SOURCES[initialKind]);
  const [name, setName] = useState('');
  const [observedAt, setObservedAt] = useState(() => new Date().toISOString());
  const [isObservedAtManuallyEdited, setIsObservedAtManuallyEdited] = useState(false);
  const [vid, setVid] = useState('');
  const [pid, setPid] = useState('');
  const [serial, setSerial] = useState('');
  const [path, setPath] = useState('');
  const [sessionId, setSessionId] = useState('');
  const [extraAttrs, setExtraAttrs] = useState<AttrRow[]>([]);

  const [running, setRunning] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');
  const [errorField, setErrorField] = useState<SimErrorField | null>(null);
  const [decisions, setDecisions] = useState<RuleDecision[] | null>(null);
  const [decisionFilter, setDecisionFilter] = useState('');
  const [visibleLimit, setVisibleLimit] = useState(PAGE_STEP);

  const attrRowSeqRef = useRef(0);
  const mountedRef = useRef(true);
  const simSeqRef = useRef(0);
  const prevIsActiveRef = useRef(isActive);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      simSeqRef.current += 1;
    };
  }, []);

  // D-X-2：切回模拟器 Tab 且未手动编辑时间戳时自动刷新 observedAt；手改后暂停覆盖直至点 Now
  useEffect(() => {
    const wasActive = prevIsActiveRef.current;
    prevIsActiveRef.current = isActive;
    if (!wasActive && isActive && !isObservedAtManuallyEdited) {
      setObservedAt(new Date().toISOString());
    }
  }, [isActive, isObservedAtManuallyEdited]);

  useEffect(() => {
    if (!errorField) return;
    const el = document.querySelector<HTMLElement>(ERROR_FIELD_SELECTOR[errorField]);
    el?.focus();
  }, [errorField]);

  const nextAttrRowId = () => {
    attrRowSeqRef.current += 1;
    return `attr-${attrRowSeqRef.current}`;
  };

  const displayMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const d of state.displays) {
      map.set(d.id, d.name || d.id);
    }
    return map;
  }, [state.displays]);

  const targetMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const tg of state.targets) {
      map.set(tg.id, tg.name || tg.id);
    }
    return map;
  }, [state.targets]);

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
    if (errorField) {
      setErrorField(null);
      setErrorMsg('');
    }
  };

  const handleFormKeyDown = (ev: React.KeyboardEvent<HTMLFormElement>) => {
    if (ev.key === 'Enter' && (ev.nativeEvent.isComposing || ev.nativeEvent.keyCode === 229)) {
      ev.preventDefault();
    }
  };

  const handleRunSimulation = async (ev: React.FormEvent) => {
    ev.preventDefault();
    setErrorMsg('');
    setErrorField(null);

    const built = buildSimulationEvent(
      { kind, source, name, observedAt, vid, pid, serial, path, sessionId, extraAttrs },
      t,
    );
    if (!built.ok) {
      setErrorField(built.field);
      setErrorMsg(built.error);
      return;
    }

    const seq = simSeqRef.current + 1;
    simSeqRef.current = seq;
    setRunning(true);
    try {
      const resp = await api.previewRules({
        generation: state.generation,
        event: built.event,
      });
      if (!mountedRef.current || seq !== simSeqRef.current) return;
      setDecisions(resp.decisions ?? []);
      setVisibleLimit(PAGE_STEP);
      if (!isObservedAtManuallyEdited) {
        setObservedAt(new Date().toISOString());
      }
      toast({
        title: t(
          'rules.notice.previewed',
          'Results from the current engine were read. No event or switch was submitted.',
        ),
        tone: 'info',
      });
    } catch (err) {
      if (!mountedRef.current || seq !== simSeqRef.current) return;
      const msg = err instanceof ApiError ? err.message : String(err);
      setErrorMsg(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      if (mountedRef.current && seq === simSeqRef.current) {
        setRunning(false);
      }
    }
  };

  const errorId = 'sim-form-error';

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title={t('automation.tab.simulator', 'Simulator')}
          description={t(
            'automation.simulation_safe',
            'Dry run only — no monitor input will be switched.',
          )}
          action={
            <Badge tone="accent" size="sm">
              <ShieldCheck className="h-3 w-3" aria-hidden="true" />
              {t('rules.inspect_safe', 'Dry Run Only')}
            </Badge>
          }
        />

        <form
          onSubmit={(ev) => void handleRunSimulation(ev)}
          onKeyDown={handleFormKeyDown}
          className="space-y-4"
        >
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
                aria-invalid={errorField === 'source' || undefined}
                aria-describedby={errorField === 'source' ? errorId : undefined}
                value={source}
                onChange={(ev) => {
                  setSource(ev.target.value);
                  if (errorField === 'source') setErrorField(null);
                }}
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
                  className="dk-input font-mono text-[12px] tabular-nums"
                  aria-invalid={errorField === 'observedAt' || undefined}
                  aria-describedby={errorField === 'observedAt' ? errorId : undefined}
                  value={observedAt}
                  onChange={(ev) => {
                    setObservedAt(ev.target.value);
                    setIsObservedAtManuallyEdited(true);
                    if (errorField === 'observedAt') setErrorField(null);
                  }}
                />
              </div>
              <Button
                type="button"
                variant="secondary"
                onClick={() => {
                  setObservedAt(new Date().toISOString());
                  setIsObservedAtManuallyEdited(false);
                  if (errorField === 'observedAt') setErrorField(null);
                }}
              >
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
                    aria-invalid={errorField === 'vid' || undefined}
                    aria-describedby={errorField === 'vid' ? errorId : undefined}
                    value={vid}
                    onChange={(ev) => {
                      setVid(ev.target.value);
                      if (errorField === 'vid') setErrorField(null);
                    }}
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
                    aria-invalid={errorField === 'pid' || undefined}
                    aria-describedby={errorField === 'pid' ? errorId : undefined}
                    value={pid}
                    onChange={(ev) => {
                      setPid(ev.target.value);
                      if (errorField === 'pid') setErrorField(null);
                    }}
                  />
                </div>
                <div>
                  <label
                    htmlFor="sim-usb-serial"
                    className="block mb-1 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('automation.usb_serial', 'Serial Number')}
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
                type="button"
                size="sm"
                variant="ghost"
                icon={<Plus className="h-3.5 w-3.5" aria-hidden="true" />}
                onClick={() =>
                  setExtraAttrs((prev) => [...prev, { id: nextAttrRowId(), key: '', value: '' }])
                }
              >
                {t('common.add', 'Add')}
              </Button>
            </div>
            {extraAttrs.map((row, idx) => (
              <div key={row.id} className="flex items-center gap-2">
                <input
                  type="text"
                  data-sim-attr-input={idx === 0 ? 'first' : undefined}
                  className="dk-input min-w-0"
                  placeholder={t('automation.attr_key', 'Key')}
                  aria-label={t(
                    'simulator.attr_key_aria',
                    { index: idx + 1 },
                    `Attribute key ${idx + 1}`,
                  )}
                  aria-invalid={errorField === 'extraAttrs' || undefined}
                  aria-describedby={errorField === 'extraAttrs' ? errorId : undefined}
                  value={row.key}
                  onChange={(ev) => {
                    setExtraAttrs((prev) =>
                      prev.map((item) =>
                        item.id === row.id ? { ...item, key: ev.target.value } : item,
                      ),
                    );
                    if (errorField === 'extraAttrs') setErrorField(null);
                  }}
                />
                <input
                  type="text"
                  className="dk-input min-w-0"
                  placeholder={t('automation.attr_value', 'Value')}
                  aria-label={t(
                    'simulator.attr_value_aria',
                    { index: idx + 1 },
                    `Attribute value ${idx + 1}`,
                  )}
                  aria-invalid={errorField === 'extraAttrs' || undefined}
                  aria-describedby={errorField === 'extraAttrs' ? errorId : undefined}
                  value={row.value}
                  onChange={(ev) => {
                    setExtraAttrs((prev) =>
                      prev.map((item) =>
                        item.id === row.id ? { ...item, value: ev.target.value } : item,
                      ),
                    );
                    if (errorField === 'extraAttrs') setErrorField(null);
                  }}
                />
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  aria-label={t('common.remove', 'Remove')}
                  icon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
                  onClick={() => setExtraAttrs((prev) => prev.filter((item) => item.id !== row.id))}
                />
              </div>
            ))}
          </div>

          {errorMsg && (
            <div
              id={errorId}
              role="alert"
              tabIndex={-1}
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
              icon={<Play className="h-3.5 w-3.5" aria-hidden="true" />}
            >
              {t('automation.run_simulation', 'Simulate Event')}
            </Button>
          </CardFooter>
        </form>
      </Card>

      {/* 模拟匹配结果 */}
      {decisions !== null && (
        <SimulatorDecisionList
          decisions={decisions}
          decisionFilter={decisionFilter}
          onDecisionFilterChange={(next) => {
            setDecisionFilter(next);
            setVisibleLimit(PAGE_STEP);
          }}
          visibleLimit={visibleLimit}
          onShowMore={() => setVisibleLimit((prev) => prev + PAGE_STEP)}
          displayMap={displayMap}
          targetMap={targetMap}
          t={t}
        />
      )}
    </div>
  );
}
