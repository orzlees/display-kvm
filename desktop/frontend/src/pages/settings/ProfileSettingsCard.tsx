import { FilePlus2, FolderOpen, Globe, RefreshCw, Save } from 'lucide-react';
import { Badge, Button, Card, CardHeader } from '../../components/ui';
import { api } from '../../lib/api';
import type { SettingsResponse } from '../../types/api';

export interface ProfileSettingsCardProps {
  settings: SettingsResponse | null;
  profileBusy: boolean;
  onRunProfileAction: (action: () => Promise<SettingsResponse>, successMsg: string) => void;
  t: (k: string, fb?: string) => string;
}

export function ProfileSettingsCard({
  settings,
  profileBusy,
  onRunProfileAction,
  t,
}: ProfileSettingsCardProps) {
  return (
    <Card>
      <CardHeader
        title={t('settings.ui.profile_title', 'Configuration Profile')}
        tooltip={t(
          'settings.ui.profile_hint',
          'Create, open, save as, or reload the complete configuration file.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          settings?.unsaved_document ? (
            <Badge tone="warning" size="sm">
              {t('common.unsaved', 'Unsaved')}
            </Badge>
          ) : settings?.config_path ? (
            <Badge tone="success" size="sm">
              {t('common.active', 'Loaded')}
            </Badge>
          ) : undefined
        }
      />

      <div className="space-y-3">
        <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 flex items-center justify-between gap-2 text-[12px]">
          <span className="text-[var(--text-secondary)] shrink-0">
            <Globe className="inline h-3.5 w-3.5 mr-1.5 align-text-bottom" />
            {t('settings.ui.config_path', 'Path')}
          </span>
          <code data-selectable="true" className="font-mono text-[var(--text-primary)] truncate">
            {settings?.config_path ||
              settings?.active_config_path ||
              t('common.none', 'None (unsaved draft)')}
          </code>
        </div>

        {settings?.document_error && (
          <div className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]">
            {settings.document_error}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            icon={<FilePlus2 className="h-3.5 w-3.5" />}
            onClick={() =>
              onRunProfileAction(
                () => api.newSettingsProfile(),
                t('settings.notice.file_saved', 'New configuration profile created.'),
              )
            }
          >
            {t('settings.ui.profile_new', 'New')}
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            icon={<FolderOpen className="h-3.5 w-3.5" />}
            onClick={() =>
              onRunProfileAction(
                () => api.openSettingsProfile(),
                t('settings.notice.loaded', 'Configuration profile loaded.'),
              )
            }
          >
            {t('settings.ui.profile_open', 'Open…')}
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            icon={<Save className="h-3.5 w-3.5" />}
            onClick={() =>
              onRunProfileAction(
                () => api.saveAsSettingsProfile(),
                t('settings.notice.file_saved', 'Configuration profile saved.'),
              )
            }
          >
            {t('settings.ui.profile_save_as', 'Save As…')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            loading={profileBusy}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
            onClick={() =>
              onRunProfileAction(
                () => api.reloadSettingsProfile(),
                t('settings.notice.read', 'Configuration reloaded from disk.'),
              )
            }
          >
            {t('settings.ui.profile_reload', 'Reload')}
          </Button>
        </div>
      </div>
    </Card>
  );
}
