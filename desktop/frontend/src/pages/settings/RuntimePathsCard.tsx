import { ChevronDown, ChevronRight, FolderOpen, Save, Undo2, Wrench } from 'lucide-react';
import { memo } from 'react';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  ErrorState,
  InfoTooltip,
  Skeleton,
} from '../../components/ui';
import type { RuntimeSettingsResponse, RuntimeToolField } from '../../types/api';
import { stopImeComposingKeyEvent } from './validation';

export interface RuntimeValidationErrors {
  toolPath?: string;
  busctlPath?: string;
  udevadmPath?: string;
}

export interface RuntimePathsCardProps {
  open: boolean;
  loading: boolean;
  error: string;
  saving: boolean;
  pickingField: RuntimeToolField | null;
  platform: string;
  runtimeState: RuntimeSettingsResponse | null;
  toolPath: string;
  busctlPath: string;
  udevadmPath: string;
  validationErrors: RuntimeValidationErrors;
  dirty: boolean;
  onToggleOpen: () => void;
  onRetryLoad: () => void;
  onToolPathChange: (val: string) => void;
  onBusctlPathChange: (val: string) => void;
  onUdevadmPathChange: (val: string) => void;
  onPickTool: (field: RuntimeToolField) => void;
  onDiscard: () => void;
  onSave: () => void;
  t: (k: string, fb?: string) => string;
}

function toolPathPlaceholder(platform: string, t: (k: string, fb?: string) => string): string {
  switch (platform) {
    case 'linux':
      return '/usr/bin/ddcutil';
    case 'windows':
      return t(
        'settings.ui.tool_path_windows_hint',
        'Windows uses native DXVA2 by default (leave empty)',
      );
    default:
      return '/opt/homebrew/bin/m1ddc';
  }
}

export const RuntimePathsCard = memo(function RuntimePathsCard({
  open,
  loading,
  error,
  saving,
  pickingField,
  platform,
  runtimeState,
  toolPath,
  busctlPath,
  udevadmPath,
  validationErrors,
  dirty,
  onToggleOpen,
  onRetryLoad,
  onToolPathChange,
  onBusctlPathChange,
  onUdevadmPathChange,
  onPickTool,
  onDiscard,
  onSave,
  t,
}: RuntimePathsCardProps) {
  const effectivePlatform = runtimeState?.platform || platform;
  const isLinux = effectivePlatform === 'linux';
  const hasValidationErrors = Object.values(validationErrors).some(Boolean);
  const canPick = runtimeState?.can_pick !== false;
  const anyBusy = saving || pickingField !== null;

  return (
    <Card>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggleOpen}
        className="w-full flex items-center justify-between gap-3 text-left cursor-pointer"
      >
        <div className="flex items-center gap-2.5 min-w-0">
          <Wrench className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" aria-hidden="true" />
          <div className="min-w-0">
            <div className="flex items-center gap-2 flex-wrap">
              <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">
                {t('settings.ui.runtime_title', 'Advanced: Runtime Tool Paths')}
              </h3>
              {dirty && (
                <Badge tone="warning" size="sm">
                  {t('common.unsaved', 'Unsaved changes')}
                </Badge>
              )}
            </div>
            <p className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
              {t(
                'settings.ui.runtime_hint',
                'Optional absolute paths to platform control binaries.',
              )}
            </p>
          </div>
        </div>
        {open ? (
          <ChevronDown
            className="h-4 w-4 text-[var(--text-tertiary)] shrink-0"
            aria-hidden="true"
          />
        ) : (
          <ChevronRight
            className="h-4 w-4 text-[var(--text-tertiary)] shrink-0"
            aria-hidden="true"
          />
        )}
      </button>

      {open && (
        <div className="mt-4 pt-4 border-t border-[var(--border-subtle)] space-y-3.5">
          {loading ? (
            <div
              className="space-y-3"
              role="status"
              aria-busy="true"
              aria-label={t('common.loading', 'Loading…')}
            >
              <Skeleton width="45%" height={14} />
              <Skeleton width="100%" height={34} />
              {isLinux && (
                <>
                  <Skeleton width="40%" height={14} />
                  <Skeleton width="100%" height={34} />
                </>
              )}
            </div>
          ) : error && !runtimeState ? (
            <ErrorState
              compact
              title={t('common.error_load_failed', 'Failed to load data')}
              description={error}
              retryLabel={t('common.retry', 'Retry')}
              onRetry={onRetryLoad}
            />
          ) : (
            <>
              <div>
                <div className="flex items-center gap-1.5 mb-1.5">
                  <label
                    htmlFor="runtime-tool-path"
                    className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('settings.ui.tool_path', 'Display control tool path')}
                  </label>
                  <InfoTooltip
                    content={t(
                      'settings.ui.tool_path_tooltip',
                      'Leave empty to use bundled/platform defaults (PATH is not searched), or select an absolute executable path.',
                    )}
                    label={t('common.more_info', 'More information')}
                  />
                </div>
                <div className="flex items-center gap-2">
                  <input
                    id="runtime-tool-path"
                    type="text"
                    aria-invalid={validationErrors.toolPath ? true : undefined}
                    aria-describedby={
                      validationErrors.toolPath ? 'runtime-tool-path-error' : undefined
                    }
                    className="dk-input font-mono text-[12px] flex-1 min-w-0"
                    placeholder={toolPathPlaceholder(effectivePlatform, t)}
                    value={toolPath}
                    disabled={anyBusy}
                    onKeyDown={stopImeComposingKeyEvent}
                    onChange={(ev) => onToolPathChange(ev.target.value)}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    data-testid="pick-runtime-tool_path"
                    loading={pickingField === 'tool_path'}
                    disabled={anyBusy || !canPick}
                    icon={<FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />}
                    onClick={() => onPickTool('tool_path')}
                  >
                    {t('settings.ui.browse_tool', 'Browse…')}
                  </Button>
                </div>
                {validationErrors.toolPath && (
                  <p
                    id="runtime-tool-path-error"
                    role="alert"
                    className="mt-1 text-[11.5px] text-[var(--danger)]"
                  >
                    {validationErrors.toolPath}
                  </p>
                )}
              </div>

              {isLinux && (
                <>
                  <div>
                    <div className="flex items-center gap-1.5 mb-1.5">
                      <label
                        htmlFor="runtime-busctl-path"
                        className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                      >
                        {t('settings.ui.busctl_path', 'busctl path (Linux)')}
                      </label>
                      <InfoTooltip
                        content={t(
                          'settings.ui.busctl_path_tooltip',
                          'Linux systemd-logind D-Bus helper used to monitor resume and session events.',
                        )}
                        label={t('common.more_info', 'More information')}
                      />
                    </div>
                    <div className="flex items-center gap-2">
                      <input
                        id="runtime-busctl-path"
                        type="text"
                        aria-invalid={validationErrors.busctlPath ? true : undefined}
                        aria-describedby={
                          validationErrors.busctlPath ? 'runtime-busctl-path-error' : undefined
                        }
                        className="dk-input font-mono text-[12px] flex-1 min-w-0"
                        placeholder="/usr/bin/busctl"
                        value={busctlPath}
                        disabled={anyBusy}
                        onKeyDown={stopImeComposingKeyEvent}
                        onChange={(ev) => onBusctlPathChange(ev.target.value)}
                      />
                      <Button
                        size="sm"
                        variant="secondary"
                        data-testid="pick-runtime-busctl_path"
                        loading={pickingField === 'busctl_path'}
                        disabled={anyBusy || !canPick}
                        icon={<FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />}
                        onClick={() => onPickTool('busctl_path')}
                      >
                        {t('settings.ui.browse_tool', 'Browse…')}
                      </Button>
                    </div>
                    {validationErrors.busctlPath && (
                      <p
                        id="runtime-busctl-path-error"
                        role="alert"
                        className="mt-1 text-[11.5px] text-[var(--danger)]"
                      >
                        {validationErrors.busctlPath}
                      </p>
                    )}
                  </div>

                  <div>
                    <div className="flex items-center gap-1.5 mb-1.5">
                      <label
                        htmlFor="runtime-udevadm-path"
                        className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                      >
                        {t('settings.ui.udevadm_path', 'udevadm path (Linux)')}
                      </label>
                      <InfoTooltip
                        content={t(
                          'settings.ui.udevadm_path_tooltip',
                          'Linux udev helper used to watch USB dock hotplug events.',
                        )}
                        label={t('common.more_info', 'More information')}
                      />
                    </div>
                    <div className="flex items-center gap-2">
                      <input
                        id="runtime-udevadm-path"
                        type="text"
                        aria-invalid={validationErrors.udevadmPath ? true : undefined}
                        aria-describedby={
                          validationErrors.udevadmPath ? 'runtime-udevadm-path-error' : undefined
                        }
                        className="dk-input font-mono text-[12px] flex-1 min-w-0"
                        placeholder="/usr/bin/udevadm"
                        value={udevadmPath}
                        disabled={anyBusy}
                        onKeyDown={stopImeComposingKeyEvent}
                        onChange={(ev) => onUdevadmPathChange(ev.target.value)}
                      />
                      <Button
                        size="sm"
                        variant="secondary"
                        data-testid="pick-runtime-udevadm_path"
                        loading={pickingField === 'udevadm_path'}
                        disabled={anyBusy || !canPick}
                        icon={<FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />}
                        onClick={() => onPickTool('udevadm_path')}
                      >
                        {t('settings.ui.browse_tool', 'Browse…')}
                      </Button>
                    </div>
                    {validationErrors.udevadmPath && (
                      <p
                        id="runtime-udevadm-path-error"
                        role="alert"
                        className="mt-1 text-[11.5px] text-[var(--danger)]"
                      >
                        {validationErrors.udevadmPath}
                      </p>
                    )}
                  </div>
                </>
              )}

              <CardFooter className="flex-wrap">
                <span
                  title={runtimeState?.path || undefined}
                  className="min-w-0 text-[11.5px] text-[var(--text-tertiary)] break-all sm:truncate"
                >
                  {runtimeState?.path ||
                    t(
                      'settings.runtime.footer_hint',
                      'Leave blank to auto-detect from system PATH or standard install locations.',
                    )}
                </span>
                <div className="flex items-center gap-2">
                  {dirty && (
                    <Button
                      size="sm"
                      variant="ghost"
                      data-testid="runtime-discard"
                      disabled={anyBusy}
                      icon={<Undo2 className="h-3.5 w-3.5" aria-hidden="true" />}
                      onClick={onDiscard}
                    >
                      {t('common.reset', 'Reset')}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="primary"
                    loading={saving}
                    disabled={!dirty || hasValidationErrors || anyBusy}
                    icon={<Save className="h-3.5 w-3.5" aria-hidden="true" />}
                    onClick={onSave}
                  >
                    {t('common.save', 'Save')}
                  </Button>
                </div>
              </CardFooter>
            </>
          )}
        </div>
      )}
    </Card>
  );
});
