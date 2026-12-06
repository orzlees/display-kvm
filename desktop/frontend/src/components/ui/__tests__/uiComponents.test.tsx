// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ToastItem } from '../../../context/ToastContext';
import { ErrorState, InfoTooltip, Modal, PageSkeleton, ToastViewport, Tooltip } from '../index';

describe('UI Components Accessibility & Micro-interactions', () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('shows Tooltip on hover and focus, closes on Escape, and flips to avoid viewport overflow', () => {
    vi.useFakeTimers();

    const { rerender } = render(
      <InfoTooltip content="Detailed hardware guidance" label="Hardware info" side="top" />,
    );

    const trigger = screen.getByTestId('info-tooltip-trigger');
    expect(screen.queryByRole('tooltip')).toBeNull();

    // 鼠标悬停展示，离开后关闭
    fireEvent.mouseEnter(trigger);
    act(() => {
      vi.advanceTimersByTime(150);
    });
    expect(screen.getByRole('tooltip').textContent).toBe('Detailed hardware guidance');

    fireEvent.mouseLeave(trigger);
    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(screen.queryByRole('tooltip')).toBeNull();

    // 键盘聚焦立即展示，按 Escape 关闭
    fireEvent.focus(trigger);
    const tip = screen.getByRole('tooltip');
    expect(tip.textContent).toBe('Detailed hardware guidance');
    expect(trigger.getAttribute('aria-describedby')).toBe(tip.id);

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('tooltip')).toBeNull();

    // 触发元素紧贴视口顶部时，side="top" 自动翻转为 bottom 防止溢出
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 12,
      y: 4,
      top: 4,
      bottom: 24,
      left: 12,
      right: 32,
      width: 20,
      height: 20,
      toJSON: () => ({}),
    });

    rerender(
      <Tooltip content="Overflow test" side="top" delayMs={0}>
        <button type="button">Trigger</button>
      </Tooltip>,
    );

    fireEvent.focus(screen.getByRole('button', { name: 'Trigger' }));
    const flipped = screen.getByRole('tooltip');
    expect(flipped.getAttribute('data-side')).toBe('bottom');
  });

  it('traps Tab and Shift+Tab focus inside Modal and restores focus on close', () => {
    const onClose = vi.fn();
    const { rerender } = render(
      <div>
        <button type="button" data-testid="opener">
          Open Dialog
        </button>
        <Modal open={false} onClose={onClose} title="Confirm Action" closeLabel="Close">
          <input data-testid="modal-input" />
          <button type="button" data-testid="modal-action">
            Save
          </button>
        </Modal>
      </div>,
    );

    const opener = screen.getByTestId('opener');
    opener.focus();
    expect(document.activeElement).toBe(opener);

    rerender(
      <div>
        <button type="button" data-testid="opener">
          Open Dialog
        </button>
        <Modal open={true} onClose={onClose} title="Confirm Action" closeLabel="Close">
          <input data-testid="modal-input" />
          <button type="button" data-testid="modal-action">
            Save
          </button>
        </Modal>
      </div>,
    );

    const closeBtn = screen.getByRole('button', { name: 'Close' });
    const actionBtn = screen.getByTestId('modal-action');

    // 打开后自动聚焦弹窗内首个可聚焦元素
    expect(document.activeElement).toBe(closeBtn);

    // 首个元素按 Shift+Tab 循环至最后一个元素
    fireEvent.keyDown(document, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(actionBtn);

    // 最后一个元素按 Tab 循环回首个元素
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(document.activeElement).toBe(closeBtn);

    // Escape 触发关闭回调
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);

    // 关闭后焦点还原至触发前元素
    rerender(
      <div>
        <button type="button" data-testid="opener">
          Open Dialog
        </button>
        <Modal open={false} onClose={onClose} title="Confirm Action" closeLabel="Close">
          <input data-testid="modal-input" />
          <button type="button" data-testid="modal-action">
            Save
          </button>
        </Modal>
      </div>,
    );
    expect(document.activeElement).toBe(opener);
  });

  it('pauses Toast countdown on hover, holds item if parent removes early, and resumes remaining time on leave', () => {
    vi.useFakeTimers();
    const onDismiss = vi.fn();
    const toastItem: ToastItem = {
      id: 'toast-1',
      title: 'Configuration saved',
      tone: 'success',
      duration: 3000,
    };

    const { rerender } = render(
      <ToastViewport toasts={[toastItem]} onDismiss={onDismiss} dismissLabel="Close" />,
    );

    const toastNode = screen.getByRole('status');
    expect(toastNode.getAttribute('data-toast-paused')).toBe('false');

    // 经过 1000ms 后鼠标悬停暂停（剩余 2000ms）
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    fireEvent.mouseEnter(toastNode);
    expect(toastNode.getAttribute('data-toast-paused')).toBe('true');

    // 模拟上游 ToastProvider 按原 duration 提前移除该项，以及悬停超过 5000ms
    rerender(<ToastViewport toasts={[]} onDismiss={onDismiss} dismissLabel="Close" />);
    act(() => {
      vi.advanceTimersByTime(5000);
    });
    expect(onDismiss).not.toHaveBeenCalled();
    expect(screen.getByText('Configuration saved')).toBeTruthy();

    // 鼠标移开恢复倒计时：推进 1999ms 仍在，推进至 2000ms 触发 onDismiss 与退出态
    fireEvent.mouseLeave(screen.getByRole('status'));
    expect(screen.getByRole('status').getAttribute('data-toast-paused')).toBe('false');

    act(() => {
      vi.advanceTimersByTime(1999);
    });
    expect(onDismiss).not.toHaveBeenCalled();

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(onDismiss).toHaveBeenCalledWith('toast-1');
    expect(screen.getByRole('status').getAttribute('data-toast-exiting')).toBe('true');

    // 退出动画完成后卸载 DOM
    act(() => {
      vi.advanceTimersByTime(160);
    });
    expect(screen.queryByText('Configuration saved')).toBeNull();
  });

  it('renders accessible PageSkeleton and interactive ErrorState retry button', () => {
    const onRetry = vi.fn();
    render(
      <div>
        <PageSkeleton variant="split" label="Loading displays" />
        <ErrorState
          title="Load failed"
          description="Daemon timed out"
          retryLabel="Try Again"
          onRetry={onRetry}
        />
      </div>,
    );

    const skeleton = screen.getByTestId('page-skeleton');
    expect(skeleton.getAttribute('role')).toBe('status');
    expect(skeleton.getAttribute('aria-busy')).toBe('true');
    expect(skeleton.getAttribute('aria-label')).toBe('Loading displays');

    const alert = screen.getByRole('alert');
    expect(alert.textContent).toContain('Load failed');
    expect(alert.textContent).toContain('Daemon timed out');

    fireEvent.click(screen.getByRole('button', { name: 'Try Again' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
