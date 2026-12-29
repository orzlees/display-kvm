import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Info,
  Loader2,
} from 'lucide-react';
import type React from 'react';
import { useMemo, useState } from 'react';
import { Badge, Card, CardHeader, SegmentedControl, Switch } from '../../components/ui';
import type { TranslateFn } from '../../context/AppContext';
import type { UpdateInlineNotice } from '../../hooks/useUpdateState';
import {
  normalizeUpdateCheckInterval,
  UPDATE_KNOWN_TOPOLOGIES,
  type UpdateCheckIntervalDays,
  type UpdateViewResponse,
} from '../../types/update';
import { formatTimestamp } from '../ops/formatters';

type NoticeTone = UpdateInlineNotice['tone'];

const TONE_CLASS: Record<NoticeTone, string> = {
  danger: 'border-[var(--danger-border)] bg-[var(--danger-soft)] text-[var(--danger)]',
  warning: 'border-[var(--warning-border)] bg-[var(--warning-soft)] text-[var(--warning)]',
  success: 'border-[var(--success-border)] bg-[var(--success-soft)] text-[var(--success)]',
  info: 'border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent)]',
};

const PREF_SWITCHES = [
  [
    'auto_check',
    'update-auto-check',
    'settings.update.auto_check_label',
    'settings.update.auto_check_desc',
  ],
  [
    'auto_install',
    'update-auto-install',
    'settings.update.auto_install_label',
    'settings.update.auto_install_desc',
  ],
  [
    'include_prerelease',
    'update-include-prerelease',
    'settings.update.include_prerelease_label',
    'settings.update.include_prerelease_desc',
  ],
] as const;

export function trCode(
  known: ReadonlySet<string>,
  prefix: string,
  code: string | undefined,
  t: TranslateFn,
  unknownFallback?: string,
): string | null {
  if (!code) return null;
  if (known.has(code)) {
    return t(`${prefix}${code}`, code);
  }
  return unknownFallback ?? null;
}

export function Callout({
  tone,
  role = 'status',
  testId,
  dataTone,
  spinning,
  action,
  children,
}: {
  tone: NoticeTone;
  role?: 'status' | 'alert';
  testId: string;
  dataTone?: string;
  spinning?: boolean;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  const Icon = spinning
    ? Loader2
    : tone === 'success'
      ? CheckCircle2
      : tone === 'danger' || tone === 'warning'
        ? AlertTriangle
        : Info;
  const iconCls = spinning ? 'h-4 w-4 animate-spin shrink-0 mt-0.5' : 'h-3.5 w-3.5 shrink-0 mt-0.5';
  return (
    <div
      data-testid={testId}
      data-notice-tone={dataTone}
      role={role}
      className={`flex flex-wrap items-start justify-between gap-2 rounded-[var(--radius-sm)] border px-3 py-2 text-[12px] ${TONE_CLASS[tone]}`}
    >
      <div className="flex items-start gap-2 min-w-0 flex-1">
        <Icon className={iconCls} aria-hidden="true" />
        <div className="min-w-0 space-y-0.5">{children}</div>
      </div>
      {action}
    </div>
  );
}

export function ReleaseNotes({ notes, t }: { notes: string; t: TranslateFn }) {
  const [open, setOpen] = useState(false);
  const Icon = open ? ChevronDown : ChevronRight;
  const toggleLabel = open
    ? t('settings.update.action.hide_notes', 'Hide Release Notes')
    : t('settings.update.action.show_notes', 'Show Release Notes');
  return (
    <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70">
      <button
        type="button"
        data-testid="update-release-notes-toggle"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
        className="flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left text-[12.5px] font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
      >
        <span className="inline-flex items-center gap-1.5">
          <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{toggleLabel}</span>
        </span>
        <span className="text-[11px] text-[var(--text-tertiary)]">
          {t('settings.update.release_notes_title', 'Release Notes')}
        </span>
      </button>
      {open && (
        <pre
          data-testid="update-release-notes-body"
          data-selectable="true"
          className="m-0 border-t border-[var(--border-subtle)] px-3.5 py-3 text-[12px] leading-relaxed text-[var(--text-primary)] whitespace-pre-wrap break-words font-sans max-h-[260px] overflow-y-auto"
        >
          {notes}
        </pre>
      )}
    </div>
  );
}

function buildMetadataRows(
  view: UpdateViewResponse,
  t: TranslateFn,
): Array<[string, string, string, boolean]> {
  const sourceLabel =
    view.manager_source === 'daemon'
      ? t('settings.update.source.daemon', 'Managed by Daemon')
      : t('settings.update.source.desktop_offline', 'Desktop Offline Fallback');
  const topo =
    trCode(
      UPDATE_KNOWN_TOPOLOGIES,
      'settings.update.topology.',
      view.topology,
      t,
      view.topology ? t('common.unknown', 'Unknown') : undefined,
    ) ?? '—';
  const rows: Array<[string, string, string, boolean]> = [
    [
      t('settings.update.desktop_version', 'Desktop Version'),
      view.desktop_version,
      'update-desktop-version',
      true,
    ],
  ];
  if (view.daemon_version) {
    rows.push([
      t('settings.update.daemon_version', 'Daemon Version'),
      view.daemon_version,
      'update-daemon-version',
      true,
    ]);
  }
  rows.push(
    [
      t('settings.update.source_label', 'Manager Source'),
      sourceLabel,
      'update-manager-source',
      false,
    ],
    [t('settings.update.topology_label', 'Topology'), topo, 'update-topology', false],
  );
  return rows;
}

export function MetadataGrid({
  view,
  locale,
  t,
}: {
  view: UpdateViewResponse;
  locale: string;
  t: TranslateFn;
}) {
  const rows = buildMetadataRows(view, t);
  const lastChecked = view.state.last_checked_at
    ? formatTimestamp(view.state.last_checked_at, locale)
    : null;
  const nextCheck = view.state.next_allowed_check_at
    ? formatTimestamp(view.state.next_allowed_check_at, locale)
    : null;

  return (
    <>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3 text-[12.5px]">
        {rows.map(([label, val, testId, mono]) => (
          <div key={testId} className="flex items-center justify-between gap-2">
            <span className="text-[var(--text-secondary)]">{label}</span>
            {mono ? (
              <code data-testid={testId} className="font-mono text-[var(--text-primary)]">
                {val}
              </code>
            ) : (
              <span data-testid={testId} className="text-[var(--text-primary)]">
                {val}
              </span>
            )}
          </div>
        ))}
        {view.state.target_version && (
          <div className="flex items-center justify-between gap-2 sm:col-span-2 pt-1.5 border-t border-[var(--border-subtle)]">
            <span className="text-[var(--text-secondary)]">
              {t('settings.update.target_version', 'Target Version')}
            </span>
            <span className="inline-flex items-center gap-1.5">
              <code
                data-testid="update-target-version"
                className="font-mono font-medium text-[var(--text-primary)]"
              >
                {view.state.target_version}
              </code>
              {view.state.target_prerelease && (
                <Badge tone="warning" size="sm">
                  {t('settings.update.prerelease_tag', 'Prerelease')}
                </Badge>
              )}
            </span>
          </div>
        )}
      </div>
      {(lastChecked || nextCheck) && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11.5px] text-[var(--text-tertiary)]">
          {lastChecked && <span>{t('settings.update.last_checked', { time: lastChecked })}</span>}
          {nextCheck && <span>{t('settings.update.next_allowed_check', { time: nextCheck })}</span>}
        </div>
      )}
    </>
  );
}

export function PreferencesCard({
  view,
  disabled,
  onChangeConfig,
  t,
}: {
  view: UpdateViewResponse | null;
  disabled: boolean;
  onChangeConfig: (patch: {
    auto_check?: boolean;
    auto_install?: boolean;
    include_prerelease?: boolean;
    check_interval_days?: UpdateCheckIntervalDays;
  }) => void;
  t: TranslateFn;
}) {
  const intervalValue = String(normalizeUpdateCheckInterval(view?.config?.check_interval_days));
  const intervalOptions = useMemo(
    () => [
      { value: '1', label: t('settings.update.interval_1d', 'Daily') },
      { value: '7', label: t('settings.update.interval_7d', 'Weekly') },
      { value: '15', label: t('settings.update.interval_15d', 'Every 15 days') },
    ],
    [t],
  );
  const showEffectiveHint = Boolean(view?.config.auto_install && !view.effective_auto_install);

  return (
    <Card data-testid="update-preferences-card">
      <CardHeader
        title={t('settings.update.prefs_title', 'Update Preferences')}
        description={t('settings.update.prefs_desc', 'Configure automatic update behavior.')}
      />
      <div className="space-y-3.5">
        {PREF_SWITCHES.map(([field, id, labelKey, descKey]) => (
          <div key={field} className="space-y-2.5">
            <Switch
              id={id}
              data-testid={id}
              label={t(labelKey)}
              description={t(descKey)}
              checked={Boolean(view?.config?.[field])}
              disabled={disabled || !view}
              onChange={(checked) => onChangeConfig({ [field]: checked })}
            />
            {field === 'auto_install' && showEffectiveHint && (
              <Callout tone="warning" testId="update-effective-auto-install-notice">
                <span>{t('settings.update.effective_auto_install_off')}</span>
              </Callout>
            )}
          </div>
        ))}
        <div className="flex flex-wrap items-center justify-between gap-3 pt-1 border-t border-[var(--border-subtle)]">
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--text-primary)]">
              {t('settings.update.interval_label', 'Check Interval')}
            </div>
            <div className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
              {t('settings.update.interval_desc', 'Minimum interval between automatic checks.')}
            </div>
          </div>
          <SegmentedControl
            ariaLabel={t('settings.update.interval_label', 'Check Interval')}
            options={intervalOptions}
            value={intervalValue}
            disabled={disabled || !view}
            onChange={(val) =>
              onChangeConfig({ check_interval_days: Number(val) as UpdateCheckIntervalDays })
            }
          />
        </div>
      </div>
    </Card>
  );
}
