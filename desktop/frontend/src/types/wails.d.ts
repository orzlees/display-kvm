// 本地声明 Wails v3.1.0 内置托管的 /wails/runtime.js 最小运行面，
// 不安装 @wailsio/runtime 依赖包，确保浏览器开发模式与 Vitest 单测零耦合。

export interface WailsEvent<T = unknown> {
  name: string;
  data: T;
  sender?: string;
}

export interface WailsEventsRuntime {
  On<T = unknown>(
    eventName: string,
    callback: (event: WailsEvent<T>) => void,
  ): () => void;
  Off?(eventName: string, ...additionalEventNames: string[]): void;
  Emit?(name: string, data?: unknown): Promise<boolean> | void;
}

export interface WailsRuntimeGlobal {
  Events?: WailsEventsRuntime;
  Window?: {
    Minimise?: () => Promise<void>;
    ToggleMaximise?: () => Promise<void>;
    Close?: () => Promise<void>;
  };
  System?: {
    IsDarkMode?: () => Promise<boolean>;
  };
}

declare global {
  interface Window {
    wails?: WailsRuntimeGlobal;
    _wails?: {
      environment?: {
        OS?: string;
        Arch?: string;
        Debug?: boolean;
      };
      flags?: Record<string, unknown>;
      invoke?: (msg: unknown) => void;
    };
  }
}

export {};
