import type {
  AppView,
  HotkeyStatus,
  I18nCatalog,
  ThemeEventPayload,
  WorkbenchResponse,
} from '../types/api';

export const DESKTOP_EVENTS = {
  STATE: 'desktop:state',
  LANGUAGE: 'desktop:language',
  THEME: 'desktop:theme',
  HOTKEYS: 'desktop:hotkeys',
} as const;

export interface DesktopEventHandlers {
  onState?: (payload: WorkbenchResponse | AppView) => void;
  onLanguage?: (catalog: I18nCatalog) => void;
  onTheme?: (payload: ThemeEventPayload) => void;
  onHotkeys?: (statuses: HotkeyStatus[]) => void;
  onFocusSync?: () => void;
}

let wailsProbePromise: Promise<boolean> | null = null;

/**
 * 探测并按需加载 Wails v3 内置的 /wails/runtime.js：
 * - 在 Wails 原生 WebView 中，HEAD /wails/runtime.js 返回 JavaScript，注入后提供 window.wails.Events；
 * - 在普通浏览器开发模式或 Vitest 中，/wails/runtime.js 不存在或为非 JS，静默降级至 SSE。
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
  // 仅在原生 Wails 宿主来源或已存在 window._wails 时探测，避免在单元测试中干扰 fetch mock。
  const isLikelyWailsHost =
    Boolean(window._wails) ||
    window.location.protocol === 'wails:' ||
    window.location.hostname === 'wails.localhost';

  if (!isLikelyWailsHost) {
    wailsProbePromise = Promise.resolve(false);
    return wailsProbePromise;
  }

  wailsProbePromise = fetch('/wails/runtime.js', { method: 'HEAD', cache: 'no-store' })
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
        script.onerror = () => resolve(false);
        document.head.appendChild(script);
      });
    })
    .catch(() => false);

  return wailsProbePromise;
}

function parseJSON<T>(raw: string): T | null {
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

/**
 * 订阅桌面实时事件流：
 * 1. 优先使用 Wails 原生事件总线 window.wails.Events.On(...)；
 * 2. 浏览器开发模式下自动回退至 SSE GET /api/v1/events；
 * 3. 同时监听宿主 ExecJS 派发的 window CustomEvent("desktop:language") 与窗口 focus 兜底同步。
 */
export function subscribeDesktopEvents(handlers: DesktopEventHandlers): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }

  let disposed = false;
  const cleanups: Array<() => void> = [];
  let eventSource: EventSource | null = null;

  const onWindowLanguage = (ev: Event) => {
    const custom = ev as CustomEvent<I18nCatalog>;
    if (custom.detail && handlers.onLanguage) {
      handlers.onLanguage(custom.detail);
    }
  };
  window.addEventListener(DESKTOP_EVENTS.LANGUAGE, onWindowLanguage);
  cleanups.push(() => window.removeEventListener(DESKTOP_EVENTS.LANGUAGE, onWindowLanguage));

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
    cleanups.push(() => {
      for (const off of offs) {
        try {
          off();
        } catch {
          // ignore
        }
      }
    });
    return true;
  };

  const attachSSE = () => {
    if (typeof EventSource === 'undefined' || disposed) {
      return;
    }
    try {
      const es = new EventSource('/api/v1/events');
      eventSource = es;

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
