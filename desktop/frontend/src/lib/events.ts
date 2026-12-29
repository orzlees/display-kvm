import type {
  AppView,
  HotkeyStatus,
  HotkeysPausedEventPayload,
  I18nCatalog,
  NavigateEventPayload,
  SettingsHistoryEventPayload,
  ThemeEventPayload,
  UpdateViewResponse,
  WorkbenchResponse,
} from '../types/api';

export const DESKTOP_EVENTS = {
  STATE: 'desktop:state',
  LANGUAGE: 'desktop:language',
  THEME: 'desktop:theme',
  HOTKEYS: 'desktop:hotkeys',
  HOTKEYS_PAUSED: 'desktop:hotkeys:paused',
  UPDATE: 'desktop:update',
  NAVIGATE: 'desktop:navigate',
  SETTINGS_HISTORY: 'settings:history',
  READY: 'ready',
} as const;

export type ResyncReason = 'overflow' | 'history' | 'ready' | 'reconnect';

export interface DesktopEventHandlers {
  onState?: (payload: WorkbenchResponse | AppView) => void;
  onLanguage?: (catalog: I18nCatalog) => void;
  onTheme?: (payload: ThemeEventPayload) => void;
  onHotkeys?: (statuses: HotkeyStatus[]) => void;
  onHotkeysPaused?: (payload: HotkeysPausedEventPayload) => void;
  onUpdate?: (payload: UpdateViewResponse) => void;
  onNavigate?: (payload: NavigateEventPayload) => void;
  onResync?: (reason: ResyncReason, revision?: number) => void;
  onFocusSync?: () => void;
}

const WAILS_PROBE_TIMEOUT_MS = 1500;

let wailsProbePromise: Promise<boolean> | null = null;

function isLikelyWailsHost(): boolean {
  return (
    Boolean(window._wails) ||
    window.location.protocol === 'wails:' ||
    window.location.hostname === 'wails.localhost'
  );
}

/**
 * 探测并按需加载 Wails v3 内置的 /wails/runtime.js：
 * - 在 Wails 原生 WebView 中，HEAD /wails/runtime.js 返回 JavaScript，注入后提供 window.wails.Events；
 * - 探测带 1500ms 超时，任何瞬态失败（网络错误/超时/非 JS/脚本加载失败）都会清理缓存以便后续重探；
 * - 在普通浏览器开发模式或 Vitest 中直接返回 false，避免干扰 fetch mock。
 */
export function ensureWailsRuntime(): Promise<boolean> {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return Promise.resolve(false);
  }
  if (window.wails?.Events?.On) {
    return Promise.resolve(true);
  }
  if (wailsProbePromise) {
    return wailsProbePromise;
  }
  if (!isLikelyWailsHost()) {
    return Promise.resolve(false);
  }

  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
  const timer = controller
    ? window.setTimeout(() => controller.abort(), WAILS_PROBE_TIMEOUT_MS)
    : undefined;

  const current = fetch('/wails/runtime.js', {
    method: 'HEAD',
    cache: 'no-store',
    signal: controller?.signal,
  })
    .then((res) => {
      const ct = (res.headers.get('content-type') || '').toLowerCase();
      if (!res.ok || !ct.includes('javascript')) {
        return false;
      }
      return new Promise<boolean>((resolve) => {
        const script = document.createElement('script');
        script.type = 'module';
        script.src = '/wails/runtime.js';
        script.onload = () => resolve(Boolean(window.wails?.Events?.On));
        script.onerror = () => {
          script.remove();
          resolve(false);
        };
        document.head.appendChild(script);
      });
    })
    .catch(() => false)
    .then((loaded) => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
      }
      // 探测失败时清除缓存，防止瞬态故障将运行时探测永久锁死为 false。
      if (!loaded && wailsProbePromise === current) {
        wailsProbePromise = null;
      }
      return loaded;
    });

  wailsProbePromise = current;
  return current;
}

function parseJSON<T>(raw: string): T | null {
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

function normalizeNavigatePayload(raw: unknown): NavigateEventPayload | null {
  if (!raw || typeof raw !== 'object') {
    return null;
  }
  const route = (raw as { route?: unknown }).route;
  if (typeof route !== 'string' || !route.trim()) {
    return null;
  }
  return { route };
}

function emitHistoryResync(
  raw: SettingsHistoryEventPayload | null | undefined,
  onResync: DesktopEventHandlers['onResync'],
): void {
  if (!onResync) return;
  const reason: ResyncReason = raw?.action === 'resync' ? 'overflow' : 'history';
  const revision = typeof raw?.revision === 'number' ? raw.revision : undefined;
  onResync(reason, revision);
}

function hasSSEHandlers(handlers: DesktopEventHandlers): boolean {
  return Boolean(
    handlers.onState ||
      handlers.onLanguage ||
      handlers.onTheme ||
      handlers.onHotkeys ||
      handlers.onHotkeysPaused ||
      handlers.onUpdate ||
      handlers.onResync,
  );
}

function safeCallOff(offs: Array<() => void>): void {
  for (const off of offs) {
    try {
      off();
    } catch {
      // ignore unsubscribe errors from torn-down runtime
    }
  }
}

/**
 * 仅订阅宿主导航事件 desktop:navigate（Wails 原生通道 + window CustomEvent）。
 * 严禁在此创建或回退 EventSource，确保全局 SSE 连接数至多为 1。
 */
export function subscribeNavigateEvent(
  onNavigate: (payload: NavigateEventPayload) => void,
): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }

  let disposed = false;
  const cleanups: Array<() => void> = [];

  const onWindowNavigate = (ev: Event) => {
    const custom = ev as CustomEvent<unknown>;
    const payload = normalizeNavigatePayload(custom.detail);
    if (payload) {
      onNavigate(payload);
    }
  };
  window.addEventListener(DESKTOP_EVENTS.NAVIGATE, onWindowNavigate);
  cleanups.push(() => window.removeEventListener(DESKTOP_EVENTS.NAVIGATE, onWindowNavigate));

  const attachWailsNavigate = (): boolean => {
    const events = window.wails?.Events;
    if (!events?.On) {
      return false;
    }
    const off = events.On<NavigateEventPayload>(DESKTOP_EVENTS.NAVIGATE, (ev) => {
      const payload = normalizeNavigatePayload(ev?.data);
      if (payload) {
        onNavigate(payload);
      }
    });
    cleanups.push(() => safeCallOff([off]));
    return true;
  };

  if (!attachWailsNavigate()) {
    void ensureWailsRuntime().then((loaded) => {
      if (disposed || !loaded) return;
      attachWailsNavigate();
    });
  }

  return () => {
    disposed = true;
    for (const fn of cleanups) {
      fn();
    }
  };
}

/**
 * 订阅桌面实时事件流：
 * 1. 优先使用 Wails 原生事件总线 window.wails.Events.On(...)；
 * 2. 仅当 handlers 包含任一 SSE 回调时才在浏览器回退模式下建立 SSE GET /api/v1/events；
 * 3. 同时监听宿主 ExecJS 派发的 window CustomEvent 与窗口 focus 兜底同步。
 */
export function subscribeDesktopEvents(handlers: DesktopEventHandlers): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }

  let disposed = false;
  const cleanups: Array<() => void> = [];
  let eventSource: EventSource | null = null;
  const needsSSE = hasSSEHandlers(handlers);

  const onWindowLanguage = (ev: Event) => {
    const custom = ev as CustomEvent<I18nCatalog>;
    if (custom.detail && handlers.onLanguage) {
      handlers.onLanguage(custom.detail);
    }
  };
  window.addEventListener(DESKTOP_EVENTS.LANGUAGE, onWindowLanguage);
  cleanups.push(() => window.removeEventListener(DESKTOP_EVENTS.LANGUAGE, onWindowLanguage));

  if (handlers.onNavigate) {
    const onWindowNavigate = (ev: Event) => {
      const custom = ev as CustomEvent<unknown>;
      const payload = normalizeNavigatePayload(custom.detail);
      if (payload) {
        handlers.onNavigate?.(payload);
      }
    };
    window.addEventListener(DESKTOP_EVENTS.NAVIGATE, onWindowNavigate);
    cleanups.push(() => window.removeEventListener(DESKTOP_EVENTS.NAVIGATE, onWindowNavigate));
  }

  const onFocus = () => {
    handlers.onFocusSync?.();
  };
  window.addEventListener('focus', onFocus);
  cleanups.push(() => window.removeEventListener('focus', onFocus));

  const attachWails = (): boolean => {
    const events = window.wails?.Events;
    if (!events?.On) {
      return false;
    }
    const offs: Array<() => void> = [];
    if (handlers.onState) {
      offs.push(
        events.On<WorkbenchResponse | AppView>(DESKTOP_EVENTS.STATE, (ev) => {
          if (ev?.data) handlers.onState?.(ev.data);
        }),
      );
    }
    if (handlers.onLanguage) {
      offs.push(
        events.On<I18nCatalog>(DESKTOP_EVENTS.LANGUAGE, (ev) => {
          if (ev?.data) handlers.onLanguage?.(ev.data);
        }),
      );
    }
    if (handlers.onTheme) {
      offs.push(
        events.On<ThemeEventPayload>(DESKTOP_EVENTS.THEME, (ev) => {
          if (ev?.data) handlers.onTheme?.(ev.data);
        }),
      );
    }
    if (handlers.onHotkeys) {
      offs.push(
        events.On<HotkeyStatus[]>(DESKTOP_EVENTS.HOTKEYS, (ev) => {
          if (Array.isArray(ev?.data)) handlers.onHotkeys?.(ev.data);
        }),
      );
    }
    if (handlers.onHotkeysPaused) {
      offs.push(
        events.On<HotkeysPausedEventPayload>(DESKTOP_EVENTS.HOTKEYS_PAUSED, (ev) => {
          if (ev?.data && typeof ev.data.paused === 'boolean') {
            handlers.onHotkeysPaused?.(ev.data);
          }
        }),
      );
    }
    if (handlers.onUpdate) {
      offs.push(
        events.On<UpdateViewResponse>(DESKTOP_EVENTS.UPDATE, (ev) => {
          if (ev?.data) handlers.onUpdate?.(ev.data);
        }),
      );
    }
    if (handlers.onNavigate) {
      offs.push(
        events.On<NavigateEventPayload>(DESKTOP_EVENTS.NAVIGATE, (ev) => {
          const payload = normalizeNavigatePayload(ev?.data);
          if (payload) handlers.onNavigate?.(payload);
        }),
      );
    }
    if (handlers.onResync) {
      offs.push(
        events.On<SettingsHistoryEventPayload>(DESKTOP_EVENTS.SETTINGS_HISTORY, (ev) => {
          emitHistoryResync(ev?.data, handlers.onResync);
        }),
      );
    }
    cleanups.push(() => safeCallOff(offs));
    return true;
  };

  const attachSSE = () => {
    if (!needsSSE || typeof EventSource === 'undefined' || disposed) {
      return;
    }
    try {
      const es = new EventSource('/api/v1/events');
      eventSource = es;
      let hadError = false;

      es.addEventListener(DESKTOP_EVENTS.STATE, (ev) => {
        const parsed = parseJSON<WorkbenchResponse | AppView>((ev as MessageEvent).data);
        if (parsed) handlers.onState?.(parsed);
      });
      es.addEventListener(DESKTOP_EVENTS.LANGUAGE, (ev) => {
        const parsed = parseJSON<I18nCatalog>((ev as MessageEvent).data);
        if (parsed) handlers.onLanguage?.(parsed);
      });
      es.addEventListener(DESKTOP_EVENTS.THEME, (ev) => {
        const parsed = parseJSON<ThemeEventPayload>((ev as MessageEvent).data);
        if (parsed) handlers.onTheme?.(parsed);
      });
      es.addEventListener(DESKTOP_EVENTS.HOTKEYS, (ev) => {
        const parsed = parseJSON<HotkeyStatus[]>((ev as MessageEvent).data);
        if (Array.isArray(parsed)) handlers.onHotkeys?.(parsed);
      });
      es.addEventListener(DESKTOP_EVENTS.HOTKEYS_PAUSED, (ev) => {
        const parsed = parseJSON<HotkeysPausedEventPayload>((ev as MessageEvent).data);
        if (parsed && typeof parsed.paused === 'boolean') {
          handlers.onHotkeysPaused?.(parsed);
        }
      });
      es.addEventListener(DESKTOP_EVENTS.UPDATE, (ev) => {
        const parsed = parseJSON<UpdateViewResponse>((ev as MessageEvent).data);
        if (parsed) handlers.onUpdate?.(parsed);
      });
      es.addEventListener(DESKTOP_EVENTS.SETTINGS_HISTORY, (ev) => {
        const parsed = parseJSON<SettingsHistoryEventPayload>((ev as MessageEvent).data);
        emitHistoryResync(parsed, handlers.onResync);
      });
      es.addEventListener(DESKTOP_EVENTS.READY, (ev) => {
        const raw = (ev as MessageEvent).data;
        const parsed = typeof raw === 'string' ? parseJSON<{ revision?: number }>(raw) : null;
        const revision = typeof parsed?.revision === 'number' ? parsed.revision : undefined;
        const reason: ResyncReason = hadError ? 'reconnect' : 'ready';
        hadError = false;
        handlers.onResync?.(reason, revision);
      });
      es.onerror = () => {
        if (disposed) return;
        // 单次断线周期内仅广播一次 reconnect 通知，待下次 ready 帧复位。
        if (!hadError) {
          hadError = true;
          handlers.onResync?.('reconnect');
        }
      };
    } catch {
      // SSE 不可用时仍保留窗口 focus 兜底同步，不阻断页面交互。
    }
  };

  if (!attachWails()) {
    void ensureWailsRuntime().then((loaded) => {
      if (disposed) return;
      if (!loaded || !attachWails()) {
        attachSSE();
      }
    });
  }

  return () => {
    disposed = true;
    if (eventSource) {
      eventSource.close();
      eventSource = null;
    }
    for (const fn of cleanups) {
      fn();
    }
  };
}
