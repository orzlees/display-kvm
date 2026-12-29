import { useEffect, useRef } from 'react';

export interface UseDaemonReconnectOptions {
  /** 是否启用连接态跃迁监听（例如等待 bootstrap 完成前传 !loading，避免首屏加载被误判为重连） */
  enabled?: boolean;
  onReconnect?: () => void;
  onDisconnect?: () => void;
  onChange?: (connected: boolean) => void;
}

/**
 * 统一监听守护进程在线/离线状态跃迁：
 * - 首次启用（或 enabled 由 false 变为 true）时仅对齐基线，不触发回调；
 * - 仅在后续 connected 实际发生 false->true / true->false 翻转时分别调用 onReconnect / onDisconnect 及 onChange。
 */
export function useDaemonReconnect(connected: boolean, options: UseDaemonReconnectOptions): void {
  const enabled = options.enabled ?? true;
  const callbacksRef = useRef(options);
  callbacksRef.current = options;

  const prevConnectedRef = useRef<boolean | null>(enabled ? connected : null);
  const prevEnabledRef = useRef<boolean>(enabled);

  useEffect(() => {
    const wasEnabled = prevEnabledRef.current;
    prevEnabledRef.current = enabled;
    if (!enabled) {
      prevConnectedRef.current = null;
      return;
    }
    if (!wasEnabled || prevConnectedRef.current === null) {
      prevConnectedRef.current = connected;
      return;
    }
    const prev = prevConnectedRef.current;
    if (prev === connected) {
      return;
    }
    prevConnectedRef.current = connected;
    if (!prev && connected) {
      callbacksRef.current.onReconnect?.();
    } else if (prev && !connected) {
      callbacksRef.current.onDisconnect?.();
    }
    callbacksRef.current.onChange?.(connected);
  }, [connected, enabled]);
}
