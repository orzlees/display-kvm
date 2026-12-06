import { Button, Modal } from '../components/ui';
import { useI18n } from './I18nContext';
import { useNavigationGuardUI } from './NavigationContext';

/**
 * 全局未保存草稿切页防误丢确认弹窗：
 * 仅订阅 NavigationGuardUIContext，在无待拦截切页时不渲染任何 DOM，
 * 避免对业务页面与隔离 Context 产生额外重渲染。
 */
export function UnsavedDraftGuardModal() {
  const { pendingGuard, savingBeforeLeave, cancelPendingGuard, discardAndProceed, saveAndProceed } =
    useNavigationGuardUI();
  const { t } = useI18n();

  if (!pendingGuard) return null;

  return (
    <Modal
      open
      onClose={cancelPendingGuard}
      closeOnBackdrop={!savingBeforeLeave}
      title={t('guard.unsaved.title', 'Unsaved Changes')}
      description={t(
        'guard.unsaved.desc',
        'You have unsaved changes on this page. Save before leaving or discard them?',
      )}
      closeLabel={t('common.close', 'Close')}
      size="sm"
      footer={
        <>
          <Button
            size="sm"
            variant="secondary"
            data-testid="draft-guard-cancel"
            disabled={savingBeforeLeave}
            onClick={cancelPendingGuard}
          >
            {t('guard.unsaved.stay', 'Stay on Page')}
          </Button>
          <Button
            size="sm"
            variant="danger"
            data-testid="draft-guard-discard"
            disabled={savingBeforeLeave}
            onClick={discardAndProceed}
          >
            {t('guard.unsaved.discard_leave', 'Discard & Leave')}
          </Button>
          <Button
            size="sm"
            variant="primary"
            data-testid="draft-guard-save"
            loading={savingBeforeLeave}
            disabled={!pendingGuard.canSaveAll || savingBeforeLeave}
            onClick={() => void saveAndProceed()}
          >
            {t('guard.unsaved.save_leave', 'Save & Leave')}
          </Button>
        </>
      }
    >
      <div data-testid="unsaved-draft-guard-modal" className="space-y-2 text-[12.5px]">
        {pendingGuard.dirtyLabels.length > 0 && (
          <ul className="list-disc pl-5 space-y-1 text-[var(--text-secondary)]">
            {pendingGuard.dirtyLabels.map((label) => (
              <li key={label}>{label}</li>
            ))}
          </ul>
        )}
        {!pendingGuard.canSaveAll && (
          <p role="alert" className="text-[12px] text-[var(--danger)]">
            {t(
              'guard.unsaved.fix_errors',
              'Some fields contain validation errors. Fix them before saving, or discard your changes.',
            )}
          </p>
        )}
      </div>
    </Modal>
  );
}
