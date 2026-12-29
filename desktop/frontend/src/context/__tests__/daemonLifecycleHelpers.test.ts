import { describe, expect, it } from 'vitest';
import type { AppView, DaemonStopResponse, WorkbenchResponse } from '../../types/api';
import {
  extractStopDaemonOutcome,
  extractThemeUpdate,
  inferInitialPlatform,
  isViewStale,
  normalizeServerPlatform,
} from '../daemonLifecycleHelpers';

function makeView(overrides: Partial<AppView> = {}): AppView {
  return {
    connected: false,
    connecting: false,
    busy: false,
    generation: 2,
    revision: 5,
    connectionMessage: 'Daemon stopped',
    message: '',
    selection: { kind: 'display', displayID: '', groupID: '', targetID: '', generation: 2 },
    canSwitch: false,
    blockedReason: '',
    displays: [],
    groups: [],
    targets: [],
    results: [],
    requestID: '',
    attemptTarget: '',
    summary: '',
    appearance: 'system',
    trayMessage: '',
    unconfiguredCount: 0,
    ...overrides,
  };
}

function makeWorkbench(viewOverrides: Partial<AppView> = {}): WorkbenchResponse {
  return {
    view: makeView(viewOverrides),
    groups: [],
    displays: [],
    unconfigured_count: 0,
    start_commands: [],
  };
}

describe('extractStopDaemonOutcome', () => {
  it('returns warning outcome when stopped is explicitly false', () => {
    const customMsg = extractStopDaemonOutcome({ stopped: false, message: 'busy' }, {});
    expect(customMsg).toEqual({ stopped: false, warningMessage: 'busy' });

    const catalogFallback = extractStopDaemonOutcome(
      { stopped: false },
      { 'error.internal': 'Internal catalog error' },
    );
    expect(catalogFallback).toEqual({ stopped: false, warningMessage: 'Internal catalog error' });
  });

  it('extracts inline state workbench and normalizes offline daemon flags', () => {
    const wb = makeWorkbench({ connected: true, connecting: true, busy: true });
    const outcome = extractStopDaemonOutcome(
      {
        stopped: true,
        state: wb,
        daemon: { connected: true, connecting: true, busy: true, message: 'Stopped cleanly' },
      },
      { 'workbench.daemon_stopped': 'Stopped!' },
    );

    expect(outcome).toEqual({
      stopped: true,
      returnedWorkbench: wb,
      nextDaemon: {
        connected: false,
        connecting: false,
        busy: false,
        message: 'Stopped cleanly',
      },
      toastMessage: 'Stopped!',
      toastTone: 'success',
    });
  });

  it('supports flat WorkbenchResponse payload and already_stopped info toast', () => {
    const flatResp: DaemonStopResponse = {
      ...makeWorkbench({ connected: false, connectionMessage: 'Already down' }),
      already_stopped: true,
    };
    const outcome = extractStopDaemonOutcome(flatResp, {
      'workbench.daemon_already_stopped': 'Already offline',
    });

    expect(outcome.stopped).toBe(true);
    if (outcome.stopped) {
      expect(outcome.returnedWorkbench?.view.connectionMessage).toBe('Already down');
      expect(outcome.nextDaemon.connected).toBe(false);
      expect(outcome.nextDaemon.message).toBe('Already down');
      expect(outcome.toastMessage).toBe('Already offline');
      expect(outcome.toastTone).toBe('info');
    }
  });

  it('infers stopped=false when flat response has connected view and stopped field is omitted', () => {
    const flatStillConnected: DaemonStopResponse = makeWorkbench({ connected: true });
    const outcome = extractStopDaemonOutcome(flatStillConnected, {});
    expect(outcome.stopped).toBe(false);
  });

  it('handles minimal stop response without inline workbench', () => {
    const outcome = extractStopDaemonOutcome(
      { stopped: true },
      { 'nav.daemon_disconnected': 'Offline now' },
    );
    expect(outcome.stopped).toBe(true);
    if (outcome.stopped) {
      expect(outcome.returnedWorkbench).toBeNull();
      expect(outcome.nextDaemon.message).toBe('Offline now');
      expect(outcome.toastTone).toBe('success');
    }
  });
});

describe('isViewStale', () => {
  it('compares generation first and then revision within same generation', () => {
    expect(
      isViewStale(
        makeView({ generation: 1, revision: 99 }),
        makeView({ generation: 2, revision: 1 }),
      ),
    ).toBe(true);
    expect(
      isViewStale(
        makeView({ generation: 2, revision: 4 }),
        makeView({ generation: 2, revision: 5 }),
      ),
    ).toBe(true);
    expect(
      isViewStale(
        makeView({ generation: 2, revision: 5 }),
        makeView({ generation: 2, revision: 5 }),
      ),
    ).toBe(false);
    expect(
      isViewStale(
        makeView({ generation: 3, revision: 0 }),
        makeView({ generation: 2, revision: 9 }),
      ),
    ).toBe(false);
    expect(isViewStale(undefined, makeView())).toBe(false);
  });
});

describe('extractThemeUpdate & platform normalization', () => {
  it('preserves explicit systemDark and avoids clobbering matchMedia for non-system themes', () => {
    expect(extractThemeUpdate({ preference: 'system', effective: 'dark' })).toEqual({
      systemDark: true,
      preference: 'system',
    });
    expect(extractThemeUpdate({ preference: 'dark', effective: 'dark' })).toEqual({
      systemDark: undefined,
      preference: 'dark',
    });
    expect(extractThemeUpdate({ theme: 'light', systemDark: false })).toEqual({
      systemDark: false,
      preference: 'light',
    });
  });

  it('infers initial platform and ignores unknown placeholder from server', () => {
    expect(inferInitialPlatform({ userAgentData: { platform: 'macOS' } })).toBe('darwin');
    expect(inferInitialPlatform({ platform: 'Win32' })).toBe('windows');
    expect(inferInitialPlatform({ userAgent: 'Mozilla/5.0 (X11; Linux x86_64)' })).toBe('linux');
    expect(inferInitialPlatform(null)).toBe('unknown');

    expect(normalizeServerPlatform('  Darwin ')).toBe('darwin');
    expect(normalizeServerPlatform('unknown')).toBeNull();
    expect(normalizeServerPlatform('')).toBeNull();
  });
});
