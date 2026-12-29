import { AlertCircle, RotateCcw, Save } from 'lucide-react';
import { Button } from '../../components/ui';

export interface TargetsDraftBarProps {
  saveError: string;
  saving: boolean;
  onDiscard: () => void;
  onSave: () => void;
  t: (k: string, fb?: string) => string;
}

export function TargetsDraftBar({ saveError, saving, onDiscard, onSave, t }: TargetsDraftBarProps) {
  return (
    <div
      data-testid="draft-save-bar"
      className="sticky top-0 z-20 flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-lg)] border border-[var(--warning-border)] bg-[var(--bg-surface)]/95 backdrop-blur-md px-4 py-2.5 shadow-[var(--shadow-md)]"
    >
      <div className="flex items-center gap-2.5 min-w-0">
        <span
          aria-hidden="true"
          className="h-2 w-2 rounded-full bg-[var(--warning-dot)] shrink-0 animate-pulse"
        />
        <div className="min-w-0">
          <div className="text-[13px] font-medium text-[var(--text-primary)]">
            {t(
              'targets.ui.unsaved_bar',
              'You have unsaved changes. Click Save & Apply to update Workbench.',
            )}
          </div>
          {saveError && (
            <div
              role="alert"
              className="text-[12px] text-[var(--danger)] flex items-center gap-1 mt-0.5"
            >
              <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{saveError}</span>
            </div>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 shrink-0">
        <Button
          variant="secondary"
          size="sm"
          disabled={saving}
          icon={<RotateCcw className="h-3.5 w-3.5" />}
          onClick={onDiscard}
        >
          {t('targets.ui.discard', 'Discard')}
        </Button>
        <Button
          variant="primary"
          size="sm"
          loading={saving}
          icon={<Save className="h-3.5 w-3.5" />}
          onClick={onSave}
        >
          {t('targets.ui.save_apply', 'Save & Apply')}
        </Button>
      </div>
    </div>
  );
}
