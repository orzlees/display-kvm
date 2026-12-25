import { X } from 'lucide-react';
import type React from 'react';
import { useEffect, useId, useRef } from 'react';
import { Button } from './Button';

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: React.ReactNode;
  description?: React.ReactNode;
  children?: React.ReactNode;
  footer?: React.ReactNode;
  size?: 'sm' | 'md' | 'lg';
  closeOnBackdrop?: boolean;
  closeLabel?: string;
  closeDisabled?: boolean;
}

const SIZE_CLASSES: Record<NonNullable<ModalProps['size']>, string> = {
  sm: 'max-w-[400px]',
  md: 'max-w-[520px]',
  lg: 'max-w-[680px]',
};

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ');

function getFocusableElements(container: HTMLElement): HTMLElement[] {
  const nodes = Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR));
  return nodes.filter((el) => {
    if (el.hasAttribute('disabled') || el.getAttribute('aria-hidden') === 'true') {
      return false;
    }
    if (el.closest('[hidden], [aria-hidden="true"]')) {
      return false;
    }
    return true;
  });
}

export function Modal({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  size = 'md',
  closeOnBackdrop = true,
  closeLabel = 'Close',
  closeDisabled = false,
}: ModalProps) {
  const titleId = useId();
  const descId = useId();
  const dialogRef = useRef<HTMLDivElement>(null);
  // 稳定关闭回调与禁用态引用，避免父组件内联回调触发 effect 重跑抢夺焦点并覆盖 prevFocused
  const onCloseRef = useRef(onClose);
  const closeDisabledRef = useRef(closeDisabled);
  onCloseRef.current = onClose;
  closeDisabledRef.current = closeDisabled;

  useEffect(() => {
    if (!open) return;
    const prevFocused = document.activeElement as HTMLElement | null;
    const dialog = dialogRef.current;

    const focusables = dialog ? getFocusableElements(dialog) : [];
    if (focusables.length > 0) {
      focusables[0].focus();
    } else {
      dialog?.focus();
    }

    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        if (ev.isComposing) return;
        ev.stopPropagation();
        if (!closeDisabledRef.current) {
          onCloseRef.current();
        }
        return;
      }
      if (ev.key === 'Tab' && dialog) {
        const currentFocusables = getFocusableElements(dialog);
        if (currentFocusables.length === 0) {
          ev.preventDefault();
          dialog.focus();
          return;
        }
        const first = currentFocusables[0];
        const last = currentFocusables[currentFocusables.length - 1];
        const active = document.activeElement as HTMLElement | null;

        if (ev.shiftKey) {
          if (!active || active === first || active === dialog || !dialog.contains(active)) {
            ev.preventDefault();
            last.focus();
          }
        } else if (!active || active === last || !dialog.contains(active)) {
          ev.preventDefault();
          first.focus();
        }
      }
    };

    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('keydown', onKeyDown);
      if (prevFocused?.isConnected) {
        prevFocused.focus?.();
      }
    };
  }, [open]);

  if (!open) return null;

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: 点击遮罩空白处关闭弹窗，键盘交互由 Escape 与 Focus Trap 监听处理
    <div
      className="dk-modal-backdrop fixed inset-0 z-50 flex items-center justify-center p-4 bg-[var(--bg-overlay)] backdrop-blur-[3px]"
      onMouseDown={(ev) => {
        if (closeOnBackdrop && !closeDisabledRef.current && ev.target === ev.currentTarget) {
          onCloseRef.current();
        }
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title ? titleId : undefined}
        aria-describedby={description ? descId : undefined}
        tabIndex={-1}
        className={[
          'dk-modal-panel w-full rounded-[var(--radius-lg)] border border-[var(--border-default)]',
          'bg-[var(--bg-surface-elevated)] shadow-[var(--shadow-lg)] overflow-hidden outline-none',
          SIZE_CLASSES[size],
        ].join(' ')}
      >
        {(title || description) && (
          <div className="flex items-start justify-between gap-3 px-5 pt-4 pb-3 border-b border-[var(--border-subtle)]">
            <div className="min-w-0 flex-1">
              {title && (
                <h2
                  id={titleId}
                  className="text-[15px] font-semibold tracking-[-0.01em] text-[var(--text-primary)]"
                >
                  {title}
                </h2>
              )}
              {description && (
                <p id={descId} className="mt-1 text-[12.5px] text-[var(--text-secondary)]">
                  {description}
                </p>
              )}
            </div>
            <button
              type="button"
              onClick={() => {
                if (!closeDisabledRef.current) {
                  onCloseRef.current();
                }
              }}
              disabled={closeDisabled}
              aria-label={closeLabel}
              className="p-1 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          </div>
        )}

        {children && <div className="px-5 py-4 max-h-[70vh] overflow-y-auto">{children}</div>}

        {footer && (
          <div className="flex items-center justify-end gap-2 px-5 py-3 bg-[var(--bg-surface-subtle)] border-t border-[var(--border-subtle)]">
            {footer}
          </div>
        )}
      </div>
    </div>
  );
}

export interface ConfirmModalProps {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void;
  title: React.ReactNode;
  description?: React.ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  closeLabel?: string;
  danger?: boolean;
  loading?: boolean;
  closeDisabled?: boolean;
  children?: React.ReactNode;
}

export function ConfirmModal({
  open,
  onClose,
  onConfirm,
  title,
  description,
  confirmLabel = 'Confirm',
  cancelLabel = 'Cancel',
  closeLabel,
  danger = false,
  loading = false,
  closeDisabled = false,
  children,
}: ConfirmModalProps) {
  const effectiveCloseDisabled = loading || closeDisabled;

  return (
    <Modal
      open={open}
      onClose={effectiveCloseDisabled ? () => {} : onClose}
      title={title}
      description={description}
      closeLabel={closeLabel ?? cancelLabel}
      closeDisabled={effectiveCloseDisabled}
      size="sm"
      closeOnBackdrop={!effectiveCloseDisabled}
      footer={
        <>
          <Button
            variant="secondary"
            onClick={() => {
              if (!effectiveCloseDisabled) {
                onClose();
              }
            }}
            disabled={effectiveCloseDisabled}
          >
            {cancelLabel}
          </Button>
          <Button variant={danger ? 'danger' : 'primary'} onClick={onConfirm} loading={loading}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      {children}
    </Modal>
  );
}
