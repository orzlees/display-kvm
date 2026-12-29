import { Check, Copy, Play, Power, Settings, Terminal, WifiOff } from 'lucide-react';
import { Badge, Button, Card } from '../../components/ui';
import type { DaemonStatus } from '../../types/api';

export interface DaemonOfflineCardProps {
  daemon: DaemonStatus;
  startingDaemon: boolean;
  reconnecting: boolean;
  copiedCmd: boolean;
  copiedDiagnostic?: boolean;
  startCommands: string[];
  diagnosticCopyText?: string;
  onStartDaemon: () => void;
  onReconnect: () => void;
  onOpenSettings: () => void;
  onCopyCommand: (cmd: string) => void;
  onCopyDiagnostic?: (text: string) => void;
  t: (k: string, fb?: string) => string;
}

export function DaemonOfflineCard({
  daemon,
  startingDaemon,
  reconnecting,
  copiedCmd,
  copiedDiagnostic = false,
  startCommands,
  diagnosticCopyText,
  onStartDaemon,
  onReconnect,
  onOpenSettings,
  onCopyCommand,
  onCopyDiagnostic,
  t,
}: DaemonOfflineCardProps) {
  const hasStartCommands = startCommands.length > 0;
  const combinedStartCommands = startCommands.join('\n');
  const resolvedDiagnosticCopy = diagnosticCopyText || daemon.diagnostic?.detail || '';
  const handleCopyDetail = onCopyDiagnostic ?? onCopyCommand;
  return (
    <Card padding="lg" data-testid="daemon-offline-card" className="space-y-5">
      <div className="flex items-start gap-4">
        <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-[var(--radius-md)] bg-[var(--danger-soft)] border border-[var(--danger-border)] text-[var(--danger)]">
          <WifiOff className="h-5 w-5" aria-hidden="true" />
        </div>
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex items-center gap-2 flex-wrap">
            <h2 className="text-[15px] font-semibold text-[var(--text-primary)]">
              {t('workbench.offline_title', 'Daemon Service Offline')}
            </h2>
            <Badge tone="danger" dot size="sm">
              {t('nav.daemon_disconnected', 'Service Offline')}
            </Badge>
          </div>
          <p className="text-[13px] text-[var(--text-secondary)] leading-relaxed">
            {daemon.message ||
              t(
                'workbench.offline_desc',
                'Start displaykvmd in one click to read display status and switch inputs.',
              )}
          </p>
          {daemon.diagnostic?.detail && (
            <div className="flex flex-wrap items-start gap-2 pt-0.5">
              <p
                data-selectable="true"
                className="min-w-0 flex-1 text-[12px] font-mono text-[var(--text-tertiary)] break-all"
              >
                {daemon.diagnostic.detail}
              </p>
              {resolvedDiagnosticCopy && (
                <Button
                  variant="ghost"
                  size="sm"
                  data-testid="copy-diagnostic-btn"
                  icon={
                    copiedDiagnostic ? (
                      <Check className="h-3.5 w-3.5 text-[var(--success)]" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )
                  }
                  onClick={() => handleCopyDetail(resolvedDiagnosticCopy)}
                >
                  {copiedDiagnostic
                    ? t('common.copied', 'Copied')
                    : t('common.copy_details', 'Copy details')}
                </Button>
              )}
            </div>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2.5">
        <Button
          variant="primary"
          data-testid="start-daemon-primary"
          loading={startingDaemon || daemon.connecting}
          icon={<Play className="h-3.5 w-3.5" />}
          onClick={onStartDaemon}
        >
          {t('workbench.start_daemon', 'Start Background Service')}
        </Button>
        <Button
          variant="secondary"
          loading={reconnecting}
          icon={<Power className="h-3.5 w-3.5" />}
          onClick={onReconnect}
        >
          {t('workbench.reconnect', 'Reconnect')}
        </Button>
        <Button
          variant="ghost"
          icon={<Settings className="h-3.5 w-3.5" />}
          onClick={onOpenSettings}
        >
          {t('workbench.open_autostart', 'Configure Autostart')}
        </Button>
      </div>

      <details
        data-testid="manual-start-details"
        className="rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] px-3.5 py-2.5"
      >
        <summary className="cursor-pointer select-none text-[12.5px] font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)] inline-flex items-center gap-1.5">
          <Terminal className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
          <span>{t('workbench.manual_start_advanced', 'Manual terminal command (Advanced)')}</span>
        </summary>
        <div className="mt-3 space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12px] text-[var(--text-tertiary)]">
              {t('workbench.start_command', 'Start Command')}
            </span>
            <Button
              variant="ghost"
              size="sm"
              disabled={!hasStartCommands}
              icon={
                copiedCmd ? (
                  <Check className="h-3.5 w-3.5 text-[var(--success)]" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )
              }
              onClick={() => {
                if (hasStartCommands) {
                  onCopyCommand(combinedStartCommands);
                }
              }}
            >
              {copiedCmd ? t('common.copied', 'Copied') : t('common.copy', 'Copy')}
            </Button>
          </div>
          {startCommands.map((cmd) => (
            <pre
              key={cmd}
              data-selectable="true"
              className="m-0 overflow-x-auto rounded-[var(--radius-sm)] bg-[var(--bg-surface)] border border-[var(--border-default)] px-3 py-2 text-[12px] font-mono text-[var(--text-primary)]"
            >
              <code>{cmd}</code>
            </pre>
          ))}
        </div>
      </details>
    </Card>
  );
}
