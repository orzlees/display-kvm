// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ToastItem } from '../../../context/ToastContext';
import {
  Button,
  Card,
  CardHeader,
  ConfirmModal,
  ErrorState,
  InfoTooltip,
  Modal,
  PageSkeleton,
  RemoteUpdateBanner,
  SegmentedControl,
  Select,
  Slider,
  Switch,
  ToastViewport,
  Tooltip,
} from '../index';

function dispatchComposingKeyDown(target: EventTarget, key: string) {
  const ev = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
  Object.defineProperty(ev, 'isComposing', { value: true });
  act(() => {
    target.dispatchEvent(ev);
  });
  return ev;
}

function ControlledSegmented() {
  const [val, setVal] = useState<'a' | 'b' | 'c'>('a');
  return (
    <SegmentedControl
      ariaLabel="Mode"
      value={val}
      onChange={setVal}
      options={[
        { value: 'a', label: 'Alpha' },
        { value: 'b', label: 'Beta' },
        { value: 'c', label: 'Gamma' },
      ]}
    />
  );
}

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

  it('uses solid accent tokens for primary Button', () => {
    render(<Button variant="primary">Apply</Button>);
    const btn = screen.getByRole('button', { name: 'Apply' });
    expect(btn.className).toContain('--accent-solid');
    expect(btn.className).toContain('--accent-solid-hover');
  });

  it('keeps Modal focus when parent passes a new inline onClose and disables ConfirmModal close while loading', () => {
    const outerOnClose = vi.fn();
    const { rerender } = render(
      <div>
        <button type="button" data-testid="opener">
          Open
        </button>
        <Modal open={true} onClose={() => outerOnClose('first')} title="Settings">
          <input data-testid="modal-input" />
        </Modal>
      </div>,
    );

    const input = screen.getByTestId('modal-input');
    input.focus();
    expect(document.activeElement).toBe(input);

    // 父组件重渲染传入新内联回调，不应抢回焦点或覆盖 prevFocused
    rerender(
      <div>
        <button type="button" data-testid="opener">
          Open
        </button>
        <Modal open={true} onClose={() => outerOnClose('second')} title="Settings">
          <input data-testid="modal-input" />
        </Modal>
      </div>,
    );
    expect(document.activeElement).toBe(input);

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(outerOnClose).toHaveBeenCalledWith('second');

    cleanup();

    const onConfirmClose = vi.fn();
    render(
      <ConfirmModal
        open={true}
        onClose={onConfirmClose}
        onConfirm={vi.fn()}
        title="Stop daemon"
        cancelLabel="Cancel"
        closeLabel="Close dialog"
        loading={true}
      />,
    );
    const closeBtn = screen.getByRole('button', { name: 'Close dialog' }) as HTMLButtonElement;
    const cancelBtn = screen.getByRole('button', { name: 'Cancel' }) as HTMLButtonElement;
    expect(closeBtn.disabled).toBe(true);
    expect(cancelBtn.disabled).toBe(true);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onConfirmClose).not.toHaveBeenCalled();

    cleanup();

    // closeDisabled={true} 且 loading={false} 时，页脚取消按钮须同步禁用且点击不触发 onClose
    const onCloseDisabled = vi.fn();
    render(
      <ConfirmModal
        open={true}
        onClose={onCloseDisabled}
        onConfirm={vi.fn()}
        title="Locked dialog"
        cancelLabel="Cancel"
        closeLabel="Close dialog"
        loading={false}
        closeDisabled={true}
      />,
    );
    const lockedCloseBtn = screen.getByRole('button', {
      name: 'Close dialog',
    }) as HTMLButtonElement;
    const lockedCancelBtn = screen.getByRole('button', { name: 'Cancel' }) as HTMLButtonElement;
    expect(lockedCloseBtn.disabled).toBe(true);
    expect(lockedCancelBtn.disabled).toBe(true);
    fireEvent.click(lockedCancelBtn);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onCloseDisabled).not.toHaveBeenCalled();
  });

  it('renders Select in body portal with viewport flip, outside-click, resize/scroll/Tab close, Escape isolation, IME guard, and ARIA links', () => {
    const onChange = vi.fn();
    const onModalClose = vi.fn();
    const options = [
      { value: 'hdmi-1', label: 'HDMI 1' },
      { value: 'dp-1', label: 'DisplayPort 1' },
    ];

    const { container } = render(
      <Modal open={true} onClose={onModalClose} title="Input Selector" closeLabel="Close modal">
        <Select
          options={options}
          value="hdmi-1"
          onChange={onChange}
          label="Source"
          error="Invalid source"
          searchable={true}
          searchPlaceholder="Filter…"
        />
        <button type="button">Next field</button>
      </Modal>,
    );

    const trigger = screen.getByRole('combobox');
    expect(trigger.getAttribute('aria-invalid')).toBe('true');
    const errorId = trigger.getAttribute('aria-describedby');
    expect(errorId).toBeTruthy();
    expect(document.getElementById(errorId ?? '')?.textContent).toBe('Invalid source');

    // 触发器贴近视口底部时应向上翻转
    vi.spyOn(trigger, 'getBoundingClientRect').mockReturnValue({
      x: 40,
      y: 720,
      top: 720,
      bottom: 754,
      left: 40,
      right: 260,
      width: 220,
      height: 34,
      toJSON: () => ({}),
    });

    fireEvent.click(trigger);
    const listbox = screen.getByRole('listbox');
    expect(container.contains(listbox)).toBe(false);
    expect(document.body.contains(listbox)).toBe(true);
    expect(listbox.getAttribute('data-side')).toBe('top');
    expect(screen.getAllByRole('option')[0].getAttribute('tabindex')).toBe('-1');

    // 点击 listbox 内部不应关闭；滚动 listbox 内部不应关闭
    fireEvent.mouseDown(listbox);
    fireEvent.scroll(listbox);
    expect(screen.queryByRole('listbox')).not.toBeNull();

    // IME 组合态下 Enter 不选择、Escape 不关闭
    const searchInput = screen.getByPlaceholderText('Filter…');
    searchInput.focus();
    dispatchComposingKeyDown(searchInput, 'Enter');
    expect(onChange).not.toHaveBeenCalled();
    dispatchComposingKeyDown(searchInput, 'Escape');
    expect(screen.queryByRole('listbox')).not.toBeNull();
    expect(onModalClose).not.toHaveBeenCalled();

    // 非组合态 Escape 仅关闭下拉并还焦点至触发器，不关闭外层 Modal
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    expect(screen.queryByRole('listbox')).toBeNull();
    expect(document.activeElement).toBe(trigger);
    expect(onModalClose).not.toHaveBeenCalled();

    // 重新展开后：非组合态 Tab 若焦点在 listbox 内，应同步还焦点至触发器且不阻断默认 Tab 流转
    fireEvent.click(trigger);
    const searchAgain = screen.getByPlaceholderText('Filter…');
    searchAgain.focus();
    const tabEv = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
    act(() => {
      searchAgain.dispatchEvent(tabEv);
    });
    expect(tabEv.defaultPrevented).toBe(false);
    expect(document.activeElement).toBe(trigger);
    expect(screen.queryByRole('listbox')).toBeNull();

    // 外部 scroll 与 window resize 自动收起
    fireEvent.click(trigger);
    expect(screen.queryByRole('listbox')).not.toBeNull();
    fireEvent.scroll(document);
    expect(screen.queryByRole('listbox')).toBeNull();

    fireEvent.click(trigger);
    expect(screen.queryByRole('listbox')).not.toBeNull();
    fireEvent.resize(window);
    expect(screen.queryByRole('listbox')).toBeNull();

    // 点击外部关闭；点击选项触发 onChange 并关闭
    fireEvent.click(trigger);
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole('listbox')).toBeNull();

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('option', { name: 'DisplayPort 1' }));
    expect(onChange).toHaveBeenCalledWith('dp-1');
    expect(screen.queryByRole('listbox')).toBeNull();
  });

  it('supports roving tabIndex and focus follow in SegmentedControl', () => {
    render(<ControlledSegmented />);
    const alpha = screen.getByRole('radio', { name: 'Alpha' });
    const beta = screen.getByRole('radio', { name: 'Beta' });
    expect(alpha.getAttribute('tabindex')).toBe('0');
    expect(beta.getAttribute('tabindex')).toBe('-1');

    alpha.focus();
    fireEvent.keyDown(alpha, { key: 'ArrowRight' });
    expect(document.activeElement).toBe(beta);
    expect(beta.getAttribute('tabindex')).toBe('0');
    expect(alpha.getAttribute('tabindex')).toBe('-1');
  });

  it('commits Slider on PageUp/PageDown and dirty blur, but skips clean Tab blur, pointercancel, and disabled transition', () => {
    const onCommit = vi.fn();
    const { rerender } = render(
      <Slider value={50} min={0} max={100} onChange={vi.fn()} onCommit={onCommit} />,
    );
    const range = screen.getByRole('slider');

    // Tab 空过焦点（未触发 onChange）绝不误写
    fireEvent.focus(range);
    fireEvent.blur(range);
    expect(onCommit).toHaveBeenCalledTimes(0);

    // 键盘翻页提交
    fireEvent.keyUp(range, { key: 'PageUp' });
    fireEvent.keyUp(range, { key: 'PageDown' });
    expect(onCommit).toHaveBeenCalledTimes(2);

    // onChange 后失焦提交最新输入值一次（而非旧受控 props 值），且再次失焦幂等不重复提交
    fireEvent.change(range, { target: { value: '65' } });
    fireEvent.blur(range);
    fireEvent.blur(range);
    expect(onCommit).toHaveBeenCalledTimes(3);
    expect(onCommit).toHaveBeenLastCalledWith(65);

    // 连续同帧 onChange 未等父组件重渲染即失焦，仍应精确提交最后一次数值
    fireEvent.change(range, { target: { value: '72' } });
    fireEvent.blur(range);
    expect(onCommit).toHaveBeenCalledTimes(4);
    expect(onCommit).toHaveBeenLastCalledWith(72);

    // onChange 后触发 pointercancel：仅清脏标记，不提交，后续失焦也不提交
    fireEvent.change(range, { target: { value: '70' } });
    fireEvent(range, new Event('pointercancel', { bubbles: true }));
    fireEvent.blur(range);
    expect(onCommit).toHaveBeenCalledTimes(4);

    // onChange 后 disabled 变为 true：同步复位脏标记，即使随后重新启用失焦也不残余误写
    fireEvent.change(range, { target: { value: '80' } });
    rerender(
      <Slider value={80} min={0} max={100} disabled onChange={vi.fn()} onCommit={onCommit} />,
    );
    fireEvent.blur(range);
    rerender(
      <Slider
        value={80}
        min={0}
        max={100}
        disabled={false}
        onChange={vi.fn()}
        onCommit={onCommit}
      />,
    );
    fireEvent.blur(range);
    expect(onCommit).toHaveBeenCalledTimes(4);
  });

  it('makes interactive Card keyboard accessible and wraps CardHeader actions', () => {
    const onCardClick = vi.fn();
    const onInnerClick = vi.fn();
    render(
      <Card interactive={true} onClick={onCardClick} data-testid="interactive-card">
        <CardHeader
          title="Display Card"
          action={
            <button type="button" onClick={onInnerClick}>
              Action
            </button>
          }
        />
      </Card>,
    );

    const card = screen.getByTestId('interactive-card');
    expect(card.getAttribute('role')).toBe('button');
    expect(card.getAttribute('tabindex')).toBe('0');

    fireEvent.keyDown(card, { key: 'Enter' });
    fireEvent.keyDown(card, { key: ' ' });
    expect(onCardClick).toHaveBeenCalledTimes(2);

    // 子按钮按键不应被卡片劫持
    const innerBtn = screen.getByRole('button', { name: 'Action' });
    fireEvent.keyDown(innerBtn, { key: 'Enter' });
    expect(onCardClick).toHaveBeenCalledTimes(2);

    const actionWrap = innerBtn.parentElement;
    expect(actionWrap?.className).toContain('flex-wrap');
  });

  it('splits Switch description out of label and expands InfoTooltip hit area to 24px', () => {
    render(
      <div>
        <Switch
          checked={true}
          onChange={vi.fn()}
          label="Auto sync"
          description="Sync display state automatically"
        />
        <InfoTooltip content="More detail" label="Detail tip" />
      </div>,
    );

    const sw = screen.getByRole('switch');
    expect(sw.getAttribute('aria-labelledby')).toBeTruthy();
    const descId = sw.getAttribute('aria-describedby');
    expect(descId).toBeTruthy();
    const descEl = document.getElementById(descId ?? '');
    expect(descEl?.textContent).toBe('Sync display state automatically');
    expect(descEl?.closest('label')).toBeNull();

    const tipTrigger = screen.getByTestId('info-tooltip-trigger');
    expect(tipTrigger.className).toContain('h-6');
    expect(tipTrigger.className).toContain('w-6');
  });

  it('reports clipboard copy success and rejection honestly in ErrorState and triggers RemoteUpdateBanner callbacks', async () => {
    const writeText = vi
      .fn()
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('denied'));
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    const onKeep = vi.fn();
    const onReload = vi.fn();
    render(
      <div>
        <ErrorState
          title="Request failed"
          description="HTTP 502"
          copyText="err=502"
          copyLabel="Copy details"
          copiedLabel="Copied"
          copyFailedLabel="Copy failed"
        />
        <RemoteUpdateBanner
          message="Remote settings changed"
          keepLabel="Keep draft"
          reloadLabel="Reload"
          onKeep={onKeep}
          onReload={onReload}
        />
      </div>,
    );

    expect(screen.getByTestId('error-state').className).toContain('select-text');

    const copyBtn = screen.getByRole('button', { name: 'Copy details' });
    fireEvent.click(copyBtn);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Copied' })).toBeTruthy();
    });
    expect(writeText).toHaveBeenCalledWith('err=502');

    // reject 时必须显示失败提示而非假报“已复制”
    fireEvent.click(screen.getByRole('button', { name: 'Copied' }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Copy failed' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Keep draft' }));
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    expect(onKeep).toHaveBeenCalledTimes(1);
    expect(onReload).toHaveBeenCalledTimes(1);
  });
});
