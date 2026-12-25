import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  type ToastItem,
  ToastProvider,
  useToastActions,
  useToastState,
} from '../../../context/ToastContext';
import { ToastViewport } from '../Toast';

function ConnectedViewport() {
  const { toasts } = useToastState();
  const { dismissToast } = useToastActions();
  return <ToastViewport toasts={toasts} onDismiss={dismissToast} dismissLabel="Close" />;
}

function ToastTrigger() {
  const { toast } = useToastActions();
  return (
    <div>
      <button
        type="button"
        data-testid="emit-danger"
        onClick={() =>
          toast({
            tone: 'danger',
            title: 'Sync failed',
            description: 'Timeout after 5s',
          })
        }
      >
        Danger
      </button>
      <button
        type="button"
        data-testid="emit-info"
        onClick={() =>
          toast({
            tone: 'info',
            title: 'Info notice',
          })
        }
      >
        Info
      </button>
      <button
        type="button"
        data-testid="emit-dedup-id"
        onClick={() =>
          toast({
            id: 'custom-dedup',
            tone: 'warning',
            title: 'Rate limited',
            duration: 1000,
          })
        }
      >
        DedupById
      </button>
    </div>
  );
}

function HeadlessToastProbe() {
  const { toasts } = useToastState();
  const { toast } = useToastActions();
  return (
    <div>
      <span data-testid="headless-count">{toasts.length}</span>
      <button
        type="button"
        data-testid="headless-emit"
        onClick={() =>
          toast({
            id: 'headless-err',
            tone: 'danger',
            title: 'Offline',
            duration: 1500,
          })
        }
      >
        Emit
      </button>
    </div>
  );
}

describe('Toast & ToastContext', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('mounts ToastViewport standalone without ToastProvider and renders persistent live regions without role conflicts', () => {
    const onDismiss = vi.fn();
    const { rerender } = render(<ToastViewport toasts={[]} onDismiss={onDismiss} />);

    const polite = document.querySelector('[aria-live="polite"]');
    const assertive = document.querySelector('[aria-live="assertive"]');
    expect(polite).toBeTruthy();
    expect(assertive).toBeTruthy();
    expect(polite?.getAttribute('role')).toBeNull();
    expect(assertive?.getAttribute('role')).toBeNull();
    expect(document.querySelector('[role="alert"]')).toBeNull();

    const infoItem: ToastItem = {
      id: 'info-1',
      title: 'Saved locally',
      tone: 'success',
      duration: 0,
    };
    const dangerItem: ToastItem = {
      id: 'danger-1',
      title: 'Write failed',
      tone: 'danger',
      duration: 0,
    };
    rerender(<ToastViewport toasts={[infoItem, dangerItem]} onDismiss={onDismiss} />);

    const statusNode = screen.getByRole('status');
    expect(polite?.contains(statusNode)).toBe(true);
    expect(polite?.contains(screen.getByText('Write failed'))).toBe(false);
    expect(assertive?.contains(screen.getByText('Write failed'))).toBe(true);
    expect(polite?.querySelector('[role="alert"]')).toBeNull();
    expect(assertive?.querySelector('[role="alert"]')).toBeNull();
  });

  it('plays exit animation on natural expiration without hover and supports hover pause/resume', () => {
    const onDismiss = vi.fn();
    const item: ToastItem = {
      id: 't-expire',
      title: 'Auto close item',
      tone: 'info',
      duration: 2000,
    };

    render(<ToastViewport toasts={[item]} onDismiss={onDismiss} dismissLabel="Close" />);
    const node = screen.getByRole('status');

    act(() => {
      vi.advanceTimersByTime(500);
    });
    fireEvent.mouseEnter(node);
    expect(node.getAttribute('data-toast-paused')).toBe('true');

    // 悬停超过原 duration 也不应提前退出
    act(() => {
      vi.advanceTimersByTime(3000);
    });
    expect(onDismiss).not.toHaveBeenCalled();

    // 移开后仅需等待剩余 1500ms
    fireEvent.mouseLeave(node);
    act(() => {
      vi.advanceTimersByTime(1499);
    });
    expect(onDismiss).not.toHaveBeenCalled();

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(onDismiss).toHaveBeenCalledWith('t-expire');
    expect(screen.getByRole('status').getAttribute('data-toast-exiting')).toBe('true');

    act(() => {
      vi.advanceTimersByTime(160);
    });
    expect(screen.queryByText('Auto close item')).toBeNull();
  });

  it('deduplicates repeated danger toasts, increments count badge, uses longer defaults, and revives during exit animation', () => {
    render(
      <ToastProvider>
        <ToastTrigger />
        <ConnectedViewport />
      </ToastProvider>,
    );

    // 默认 info 4500ms、danger 6500ms
    fireEvent.click(screen.getByTestId('emit-info'));
    act(() => {
      vi.advanceTimersByTime(4499);
    });
    expect(screen.getByRole('status').getAttribute('data-toast-exiting')).toBe('false');
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByRole('status').getAttribute('data-toast-exiting')).toBe('true');

    fireEvent.click(screen.getByTestId('emit-danger'));
    fireEvent.click(screen.getByTestId('emit-danger'));
    expect(screen.getAllByText('Sync failed')).toHaveLength(1);
    expect(screen.getByTestId('toast-count-badge').textContent).toBe('×2');

    act(() => {
      vi.advanceTimersByTime(6499);
    });
    expect(screen.getByText('Sync failed')).toBeTruthy();

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(
      document.querySelector('[data-toast-exiting="true"]')?.textContent?.includes('Sync failed'),
    ).toBe(true);

    // 退出 160ms 窗口中途再次触发同 id 警告，应取消退出句柄并满额复活
    fireEvent.click(screen.getByTestId('emit-dedup-id'));
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    const exitingWarning = document.querySelector('[data-toast-id="custom-dedup"]');
    expect(exitingWarning?.getAttribute('data-toast-exiting')).toBe('true');

    // 在 80ms 时复活（旧条目已通过 onDismiss 从 Provider 移除，因此新建 count=1 但 updatedAt 严格递增并取消退出句柄）
    act(() => {
      vi.advanceTimersByTime(80);
    });
    fireEvent.click(screen.getByTestId('emit-dedup-id'));
    const revivedWarning = document.querySelector('[data-toast-id="custom-dedup"]');
    expect(revivedWarning?.getAttribute('data-toast-exiting')).toBe('false');

    // 越过原退出动画结束点（+80ms）仍未卸载，且满额重启 1000ms
    act(() => {
      vi.advanceTimersByTime(80);
    });
    expect(
      document.querySelector('[data-toast-id="custom-dedup"]')?.getAttribute('data-toast-exiting'),
    ).toBe('false');

    act(() => {
      vi.advanceTimersByTime(919);
    });
    expect(
      document.querySelector('[data-toast-id="custom-dedup"]')?.getAttribute('data-toast-exiting'),
    ).toBe('false');

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(
      document.querySelector('[data-toast-id="custom-dedup"]')?.getAttribute('data-toast-exiting'),
    ).toBe('true');
  });

  it('renders action button and copyText button with explicit success and failure feedback', async () => {
    const onRetry = vi.fn();
    const writeText = vi
      .fn()
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('denied'));
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    const item: ToastItem = {
      id: 'toast-act',
      title: 'Export failed',
      description: 'Permission denied',
      tone: 'danger',
      duration: 0,
      action: { label: 'Retry', onClick: onRetry },
      copyText: 'ERR_EXPORT_403',
      copyLabel: 'Copy details',
      copiedLabel: 'Copied!',
      copyFailedLabel: 'Copy failed!',
    };

    render(<ToastViewport toasts={[item]} onDismiss={vi.fn()} />);

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(onRetry).toHaveBeenCalledTimes(1);

    // 首次复制成功
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy details' }));
    });
    expect(writeText).toHaveBeenCalledWith('ERR_EXPORT_403');
    const copiedBtn = screen.getByRole('button', { name: 'Copied!' });
    expect(copiedBtn.getAttribute('data-copy-state')).toBe('copied');

    // 复位后二次复制 reject，应给出明确失败反馈而非假报成功
    act(() => {
      vi.advanceTimersByTime(2000);
    });
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy details' }));
    });
    const failedBtn = screen.getByRole('button', { name: 'Copy failed!' });
    expect(failedBtn.getAttribute('data-copy-state')).toBe('failed');
  });

  it('keeps fallback auto-cleanup when no ToastViewport is mounted and resets timer on dedup', () => {
    render(
      <ToastProvider>
        <HeadlessToastProbe />
      </ToastProvider>,
    );

    fireEvent.click(screen.getByTestId('headless-emit'));
    expect(screen.getByTestId('headless-count').textContent).toBe('1');

    act(() => {
      vi.advanceTimersByTime(1000);
    });
    // 同 id 去重应先 clearTimeout 再满额重设 1500ms
    fireEvent.click(screen.getByTestId('headless-emit'));
    act(() => {
      vi.advanceTimersByTime(1499);
    });
    expect(screen.getByTestId('headless-count').textContent).toBe('1');

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByTestId('headless-count').textContent).toBe('0');
  });

  it('keeps persistent toast (duration: 0) mounted across hover/focus interactions and keeps timed toast paused while focused after mouseLeave', () => {
    const onDismiss = vi.fn();
    const persistentItem: ToastItem = {
      id: 'toast-persist',
      title: 'Persistent warning',
      tone: 'warning',
      duration: 0,
      action: { label: 'Inspect', onClick: vi.fn() },
    };
    const timedItem: ToastItem = {
      id: 'toast-timed-focus',
      title: 'Timed notice',
      tone: 'info',
      duration: 2000,
      action: { label: 'Undo', onClick: vi.fn() },
    };

    render(
      <ToastViewport
        toasts={[persistentItem, timedItem]}
        onDismiss={onDismiss}
        dismissLabel="Close"
      />,
    );

    // 先验证普通 Toast 按钮持焦时 mouseLeave 仍保持 paused="true" 不提前消失
    const timedCard = document.querySelector('[data-toast-id="toast-timed-focus"]') as HTMLElement;
    const undoBtn = screen.getByRole('button', { name: 'Undo' });
    fireEvent.mouseEnter(timedCard);
    fireEvent.focus(undoBtn);
    expect(timedCard.getAttribute('data-toast-paused')).toBe('true');

    fireEvent.mouseLeave(timedCard);
    expect(timedCard.getAttribute('data-toast-paused')).toBe('true');

    // 同步验证常驻 Toast 经悬停/聚焦交互后推进 5000ms 仍不被卸载
    const persistCard = document.querySelector('[data-toast-id="toast-persist"]') as HTMLElement;
    const inspectBtn = screen.getByRole('button', { name: 'Inspect' });
    fireEvent.mouseEnter(persistCard);
    fireEvent.mouseLeave(persistCard);
    fireEvent.focus(inspectBtn);
    fireEvent.blur(inspectBtn, { relatedTarget: null });
    act(() => {
      vi.advanceTimersByTime(5000);
    });
    expect(onDismiss).not.toHaveBeenCalledWith('toast-persist');
    expect(document.querySelector('[data-toast-id="toast-persist"]')).toBeTruthy();
    expect(persistCard.getAttribute('data-toast-paused')).toBe('false');

    // 普通 Toast 因按钮仍持焦，推进 5000ms 依然不被卸载且处于暂停态
    expect(onDismiss).not.toHaveBeenCalledWith('toast-timed-focus');
    expect(timedCard.getAttribute('data-toast-exiting')).toBe('false');
    expect(timedCard.getAttribute('data-toast-paused')).toBe('true');

    // 真正失焦后才恢复计时并在剩余 2000ms 后退出
    fireEvent.blur(undoBtn, { relatedTarget: null });
    expect(timedCard.getAttribute('data-toast-paused')).toBe('false');
    act(() => {
      vi.advanceTimersByTime(1999);
    });
    expect(onDismiss).not.toHaveBeenCalledWith('toast-timed-focus');
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(onDismiss).toHaveBeenCalledWith('toast-timed-focus');
  });

  it('resets paused state when a paused timed toast is revived as persistent (duration: 0)', () => {
    const onDismiss = vi.fn();
    const { rerender } = render(
      <ToastViewport
        toasts={[
          {
            id: 'toast-upgrade',
            title: 'Temporary error',
            tone: 'danger',
            duration: 1500,
            updatedAt: 1,
          },
        ]}
        onDismiss={onDismiss}
      />,
    );

    const card = document.querySelector('[data-toast-id="toast-upgrade"]') as HTMLElement;
    fireEvent.mouseEnter(card);
    expect(card.getAttribute('data-toast-paused')).toBe('true');

    // 同 id 去重复活为常驻条目：暂停态须立即复位且移出鼠标后不触发退出
    rerender(
      <ToastViewport
        toasts={[
          {
            id: 'toast-upgrade',
            title: 'Persistent error',
            tone: 'danger',
            duration: 0,
            updatedAt: 2,
          },
        ]}
        onDismiss={onDismiss}
      />,
    );
    expect(card.getAttribute('data-toast-paused')).toBe('false');
    fireEvent.mouseLeave(card);
    act(() => {
      vi.advanceTimersByTime(5000);
    });
    expect(onDismiss).not.toHaveBeenCalled();
    expect(document.querySelector('[data-toast-id="toast-upgrade"]')).toBeTruthy();
  });
});
