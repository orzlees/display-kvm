import { ChevronDown, ChevronRight, Save, Wrench } from 'lucide-react';
import { Button, Card, CardFooter, Skeleton } from '../../components/ui';
import type { RuntimeSettingsResponse } from '../../types/api';

export interface RuntimePathsCardProps {
  open: boolean;
  loading: boolean;
  saving: boolean;
  runtimeState: RuntimeSettingsResponse | null;
  toolPath: string;
  busctlPath: string;
  udevadmPath: string;
  onToggleOpen: () => void;
  onToolPathChange: (val: string) => void;
  onBusctlPathChange: (val: string) => void;
  onUdevadmPathChange: (val: string) => void;
  onSave: () => void;
  t: (k: string, fb?: string) => string;
}

export function RuntimePathsCard({
  open,
  loading,
  saving,
  runtimeState,
  toolPath,
  busctlPath,
  udevadmPath,
  onToggleOpen,
  onToolPathChange,
  onBusctlPathChange,
  onUdevadmPathChange,
  onSave,
  t,
}: RuntimePathsCardProps) {
  return (
    <Card>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggleOpen}
        className="w-full flex items-center justify-between gap-3 text-left cursor-pointer"
      >
        <div className="flex items-center gap-2.5 min-w-0">
          <Wrench className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
          <div className="min-w-0">
            <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">
              {t('settings.ui.runtime_title', 'Advanced: Runtime Tool Paths')}
            </h3>
            <p className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
              {t(
                'settings.ui.runtime_hint',
                'Optional absolute paths for display control and OS helper tools.',
              )}
            </p>
          </div>
        </div>
        {open ? (
          <ChevronDown className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
        ) : (
          <ChevronRight className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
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
              <Skeleton width="40%" height={14} />
              <Skeleton width="100%" height={34} />
            </div>
          ) : (
            <>
              <div>
                <label
                  htmlFor="runtime-tool-path"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.ui.tool_path', 'Display Control Tool Path')}
                </label>
                <input
                  id="runtime-tool-path"
                  type="text"
                  className="dk-input font-mono text-[12px]"
                  placeholder="/opt/homebrew/bin/m1ddc"
                  value={toolPath}
                  onChange={(ev) => onToolPathChange(ev.target.value)}
                />
              </div>

              <div>
                <label
                  htmlFor="runtime-busctl-path"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.ui.busctl_path', 'busctl Path (Linux)')}
                </label>
                <input
                  id="runtime-busctl-path"
                  type="text"
                  className="dk-input font-mono text-[12px]"
                  placeholder="/usr/bin/busctl"
                  value={busctlPath}
                  onChange={(ev) => onBusctlPathChange(ev.target.value)}
                />
              </div>

              <div>
                <label
                  htmlFor="runtime-udevadm-path"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.ui.udevadm_path', 'udevadm Path (Linux)')}
                </label>
                <input
                  id="runtime-udevadm-path"
                  type="text"
                  className="dk-input font-mono text-[12px]"
                  placeholder="/usr/bin/udevadm"
                  value={udevadmPath}
                  onChange={(ev) => onUdevadmPathChange(ev.target.value)}
                />
              </div>

              <CardFooter>
                <span className="text-[11.5px] text-[var(--text-tertiary)]">
                  {runtimeState?.path ||
                    t('common.optional', 'Saved via dedicated runtime endpoint')}
                </span>
                <Button
                  size="sm"
                  variant="primary"
                  loading={saving}
                  icon={<Save className="h-3.5 w-3.5" />}
                  onClick={onSave}
                >
                  {t('common.save', 'Save Runtime Paths')}
                </Button>
              </CardFooter>
            </>
          )}
        </div>
      )}
    </Card>
  );
}
