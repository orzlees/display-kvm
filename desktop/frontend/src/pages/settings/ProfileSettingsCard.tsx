import { FilePlus2, FolderOpen, Globe, RefreshCw, Save } from 'lucide-react';
import { memo } from 'react';
import { Badge, Button, Card, CardHeader } from '../../components/ui';
import { api } from '../../lib/api';
import type { SettingsResponse } from '../../types/api';

export interface ProfileActionMeta {
  guard?: boolean;
  forceHydrateDrafts?: boolean;
}

export interface ProfileSettingsCardProps {
  settings: SettingsResponse | null;
  profileBusy: boolean;
  onRunProfileAction: (
    action: () => Promise<SettingsResponse>,
    successMsg: string,
    meta?: ProfileActionMeta,
  ) => void;
  t: (k: string, fb?: string) => string;
}

export const ProfileSettingsCard = memo(function ProfileSettingsCard({
  settings,
  profileBusy,
  onRunProfileAction,
  t,
}: ProfileSettingsCardProps) {
  const canPick = settings?.can_pick !== false;
  const canSaveFile = settings?.can_save_file !== false;
  const pickerUnavailable = !canPick || !canSaveFile;
  const displayPath =
    settings?.config_path || settings?.active_config_path || t('common.none', 'None');

  return (
    <Card>
      <CardHeader
        title={t('settings.ui.profile_title', 'Configuration Profile')}
        tooltip={t(
          'settings.ui.profile_hint',
          'Create, open, save, or reload the active settings document.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          settings?.unsaved_document ? (
            <Badge tone="warning" size="sm">
              {t('common.unsaved', 'Unsaved changes')}
            </Badge>
          ) : settings?.config_path ? (
            <Badge tone="success" size="sm">
              {t('common.active', 'Active')}
            </Badge>
          ) : undefined
        }
      />

      <div className="space-y-3">
        <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-1 sm:gap-2 text-[12px]">
          <span className="text-[var(--text-secondary)] shrink-0">
            <Globe className="inline h-3.5 w-3.5 mr-1.5 align-text-bottom" aria-hidden="true" />
            {t('settings.ui.config_path', 'Path')}
          </span>
          <code
            data-selectable="true"
            title={displayPath}
            className="min-w-0 font-mono text-[var(--text-primary)] break-all sm:truncate"
          >
            {displayPath}
          </code>
        </div>

        {settings?.document_error && (
          <div
            role="alert"
            className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]"
          >
            {settings.document_error}
          </div>
        )}

        {pickerUnavailable && (
          <div
            role="alert"
            data-testid="profile-picker-unavailable"
            className="rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)]"
          >
            {t(
              'settings.profile.picker_unavailable',
              'Native file picker is unavailable in this environment.',
            )}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            disabled={profileBusy || !canSaveFile}
            icon={<FilePlus2 className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() =>
              onRunProfileAction(
                () => api.newSettingsProfile(),
                t('settings.profile.new_saved', 'New configuration file created.'),
                { guard: true, forceHydrateDrafts: true },
              )
            }
          >
            {t('settings.ui.profile_new', 'New Profile')}
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            disabled={profileBusy || !canPick}
            icon={<FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() =>
              onRunProfileAction(
                () => api.openSettingsProfile(),
                t(
                  'settings.notice.loaded',
                  'Configuration loaded into the draft. Save to select it for the next service start. The current service is unchanged.',
                ),
                { guard: true, forceHydrateDrafts: true },
              )
            }
          >
            {t('settings.ui.profile_open', 'Open…')}
          </Button>
          <Button
            size="sm"
            variant="secondary"
            loading={profileBusy}
            disabled={profileBusy || !canSaveFile}
            icon={<Save className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() =>
              onRunProfileAction(
                () => api.saveAsSettingsProfile(),
                t('settings.profile.save_as_saved', 'Configuration saved to a new file.'),
              )
            }
          >
            {t('settings.ui.profile_save_as', 'Save As…')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            loading={profileBusy}
            disabled={profileBusy}
            icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={() =>
              onRunProfileAction(
                () => api.reloadSettingsProfile(),
                t('settings.notice.read', 'Settings read again. Unsaved changes were discarded.'),
                { guard: true, forceHydrateDrafts: true },
              )
            }
          >
            {t('settings.ui.profile_reload', 'Reload')}
          </Button>
        </div>
      </div>
    </Card>
  );
});
