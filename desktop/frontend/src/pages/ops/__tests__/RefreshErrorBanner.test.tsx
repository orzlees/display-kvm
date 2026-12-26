import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { RefreshErrorBanner } from '../RefreshErrorBanner';

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('RefreshErrorBanner', () => {
  it('renders role=alert, testId, wrapping message classes, and triggers retry', () => {
    const onRetry = vi.fn();
    render(
      <RefreshErrorBanner
        testId="automation-stale-banner"
        message="very-long-unbroken-error-detail-string-for-narrow-viewport-check"
        retryLabel="Retry refresh"
        onRetry={onRetry}
      />,
    );

    const banner = screen.getByTestId('automation-stale-banner');
    expect(banner.getAttribute('role')).toBe('alert');
    expect(banner.innerHTML).toContain('min-w-0');
    expect(banner.innerHTML).toContain('break-words');

    fireEvent.click(screen.getByRole('button', { name: 'Retry refresh' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('disables retry button when retrying=true', () => {
    const onRetry = vi.fn();
    render(
      <RefreshErrorBanner
        testId="diagnostics-stale-banner"
        message="Stale diagnostics"
        retryLabel="Retry"
        retrying
        onRetry={onRetry}
      />,
    );

    const retryBtn = screen.getByRole('button', { name: 'Retry' });
    expect((retryBtn as HTMLButtonElement).disabled).toBe(true);
    expect(retryBtn.getAttribute('aria-busy')).toBe('true');
    fireEvent.click(retryBtn);
    expect(onRetry).not.toHaveBeenCalled();
  });

  it('copies text via clipboard, resets label after timeout, and clears timer on unmount', async () => {
    vi.useFakeTimers();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });
    const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout');

    const { unmount } = render(
      <RefreshErrorBanner
        testId="settings-stale-banner"
        message="Stale settings"
        copyText="HTTP 503 Service Unavailable"
        copyLabel="Copy error"
        copiedLabel="Copied!"
        retryLabel="Retry"
        onRetry={vi.fn()}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy error' }));
    });
    expect(writeText).toHaveBeenCalledWith('HTTP 503 Service Unavailable');
    expect(screen.getByRole('button', { name: 'Copied!' })).toBeTruthy();

    // 卸载前应有 1 个待触发定时器，卸载时必须清理
    expect(vi.getTimerCount()).toBe(1);
    unmount();
    expect(clearTimeoutSpy).toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });

  it('degrades gracefully when clipboard copy throws or fails', async () => {
    vi.useFakeTimers();
    const writeText = vi.fn().mockRejectedValue(new Error('Clipboard denied'));
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    render(
      <RefreshErrorBanner
        testId="automation-stale-banner"
        message="Refresh failed"
        copyText="err-detail"
        copyLabel="Copy"
        copiedLabel="Copied"
        copyFailedLabel="Copy failed"
        retryLabel="Retry"
        onRetry={vi.fn()}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    });

    expect(writeText).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('button', { name: 'Copy failed' })).toBeTruthy();

    act(() => {
      vi.advanceTimersByTime(2000);
    });
    expect(screen.getByRole('button', { name: 'Copy' })).toBeTruthy();
  });
});
