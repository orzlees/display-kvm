import type {
  AppView,
  BootstrapResponse,
  DaemonStatus,
  DaemonStopResponse,
  ThemeEventPayload,
  ThemePreference,
  WorkbenchResponse,
} from '../types/api';

export const DEFAULT_DAEMON: DaemonStatus = {
  connected: false,
  connecting: false,
  busy: false,
  message: '',
};

export const FALLBACK_MESSAGES = {
  daemonStarted: 'Background service started',
  daemonStopped: 'Background service stopped',
  daemonAlreadyStopped: 'Background service is already stopped',
  daemonDisconnected: 'Service Offline',
  internalError: 'The operation could not be completed. Check the diagnostic details.',
  retry: 'Retry',
} as const;

export interface NavigatorPlatformLike {
  userAgentData?: { platform?: string };
  platform?: string;
  userAgent?: string;
}

export type StopDaemonOutcome =
  | {
      stopped: false;
      warningMessage: string;
    }
  | {
      stopped: true;
      returnedWorkbench: WorkbenchResponse | null;
      nextDaemon: DaemonStatus;
      toastMessage: string;
      toastTone: 'info' | 'success';
    };

export interface ExtractedThemeUpdate {
  systemDark?: boolean;
  preference?: ThemePreference;
}

export function isWorkbenchResponse(payload: unknown): payload is WorkbenchResponse {
  return (
    typeof payload === 'object' &&
    payload !== null &&
    'view' in payload &&
    Boolean((payload as { view?: unknown }).view)
  );
}

/**
 * 在 bootstrap 返回前依据 navigator 推断初始平台，避免 macOS 首帧标题栏安全区从 38px 跳变至 52px；
 * bootstrap 返回后始终以服务端下发的 platform 无条件覆盖并同步至 ThemeContext。
 */
export function inferInitialPlatform(nav?: NavigatorPlatformLike | null): string {
  const target =
    nav !== undefined
      ? nav
      : typeof navigator !== 'undefined'
        ? (navigator as NavigatorPlatformLike)
        : null;
  if (!target) return 'unknown';
  const raw = (
    target.userAgentData?.platform ||
    target.platform ||
    target.userAgent ||
    ''
  ).toLowerCase();
  if (raw.includes('mac') || raw.includes('darwin')) return 'darwin';
  if (raw.includes('win')) return 'windows';
  if (raw.includes('linux')) return 'linux';
  return 'unknown';
}

export function normalizeServerPlatform(nextPlatform: string | undefined): string | null {
  const normalized = (nextPlatform || '').trim().toLowerCase() || 'unknown';
  // 忽略 unknown 占位值，保留既有有效推断平台避免与 dataset.platform 脱节
  return normalized === 'unknown' ? null : normalized;
}

export function isViewStale(nextView: AppView | undefined, prevView: AppView | undefined): boolean {
  if (!nextView || !prevView) return false;
  if (typeof nextView.generation === 'number' && typeof prevView.generation === 'number') {
    if (nextView.generation < prevView.generation) {
      return true;
    }
    if (
      nextView.generation === prevView.generation &&
      typeof nextView.revision === 'number' &&
      typeof prevView.revision === 'number' &&
      nextView.revision < prevView.revision
    ) {
      return true;
    }
  }
  return false;
}

/**
 * 解析宿主主题推送事件：原样透传 systemDark/effective，缺字段时不覆写既有 matchMedia 值。
 */
export function extractThemeUpdate(payload: ThemeEventPayload): ExtractedThemeUpdate {
  const systemDark = typeof payload.systemDark === 'boolean' ? payload.systemDark : undefined;
  const effective =
    payload.effective === 'light' || payload.effective === 'dark' ? payload.effective : undefined;
  const preference = payload.preference ?? payload.theme;
  const resolvedSystemDark =
    systemDark !== undefined
      ? systemDark
      : preference === 'system' && effective !== undefined
        ? effective === 'dark'
        : undefined;
  return {
    systemDark: resolvedSystemDark,
    preference,
  };
}

export function extractDaemonFromWorkbench(wb: WorkbenchResponse): DaemonStatus {
  return {
    connected: wb.view.connected,
    connecting: wb.view.connecting,
    busy: wb.view.busy,
    message: wb.view.connectionMessage,
    diagnostic: wb.view.connectionDiagnostic,
  };
}

export function deriveDaemonStatus(
  workbench: WorkbenchResponse | null,
  bootstrapData: BootstrapResponse | null,
): DaemonStatus {
  if (workbench?.view) {
    return extractDaemonFromWorkbench(workbench);
  }
  return bootstrapData?.daemon || DEFAULT_DAEMON;
}

/**
 * 解析 stopDaemon 接口多种返回形态（内联 state、平铺 WorkbenchResponse、仅 daemon 状态或已停止），
 * 输出标准化停服结果与收敛后的离线状态。
 */
export function extractStopDaemonOutcome(
  resp: DaemonStopResponse | undefined | null,
  messages: Record<string, string>,
): StopDaemonOutcome {
  const returnedWorkbench: WorkbenchResponse | null =
    resp?.state && isWorkbenchResponse(resp.state)
      ? resp.state
      : resp && isWorkbenchResponse(resp)
        ? resp
        : null;

  const isStopped =
    typeof resp?.stopped === 'boolean'
      ? resp.stopped
      : returnedWorkbench?.view
        ? !returnedWorkbench.view.connected
        : resp?.daemon
          ? !resp.daemon.connected
          : true;

  if (!isStopped) {
    return {
      stopped: false,
      warningMessage:
        resp?.message || messages['error.internal'] || FALLBACK_MESSAGES.internalError,
    };
  }

  const offlineMessage =
    resp?.daemon?.message ||
    resp?.message ||
    returnedWorkbench?.view?.connectionMessage ||
    messages['nav.daemon_disconnected'] ||
    FALLBACK_MESSAGES.daemonDisconnected;

  const nextDaemon: DaemonStatus = resp?.daemon
    ? { ...resp.daemon, connected: false, connecting: false, busy: false }
    : {
        connected: false,
        connecting: false,
        busy: false,
        message: offlineMessage,
        diagnostic: returnedWorkbench?.view?.connectionDiagnostic,
      };

  const toastMessage = resp?.already_stopped
    ? messages['workbench.daemon_already_stopped'] || FALLBACK_MESSAGES.daemonAlreadyStopped
    : messages['workbench.daemon_stopped'] || FALLBACK_MESSAGES.daemonStopped;

  return {
    stopped: true,
    returnedWorkbench,
    nextDaemon,
    toastMessage,
    toastTone: resp?.already_stopped ? 'info' : 'success',
  };
}

export function forceOfflineWorkbench(wb: WorkbenchResponse): WorkbenchResponse {
  return {
    ...wb,
    view: {
      ...wb.view,
      connected: false,
      connecting: false,
      busy: false,
    },
  };
}

export function applyOfflineDaemonToWorkbench(
  prev: WorkbenchResponse | null,
  nextDaemon: DaemonStatus,
): WorkbenchResponse | null {
  if (!prev) return prev;
  return {
    ...prev,
    view: {
      ...prev.view,
      connected: false,
      connecting: false,
      busy: false,
      connectionMessage: nextDaemon.message,
      connectionDiagnostic: nextDaemon.diagnostic,
    },
  };
}

export function applyDaemonStatusToBootstrap(
  prev: BootstrapResponse | null,
  nextDaemon: DaemonStatus,
): BootstrapResponse | null {
  if (!prev) return prev;
  return {
    ...prev,
    daemon: nextDaemon,
  };
}
