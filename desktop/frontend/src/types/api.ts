// 与 desktop/api/*.go、desktop/app/presentation/view.go、desktop/views/startup/backend.go
// 及 internal/{model,config,automation,scheduler,diagnostics,settings,controltools,logging} 严格对齐的类型定义。
// 按业务域拆分至 ./api/*，本文件保留完整 barrel 重导出以兼容既有导入路径。

export * from './api/automation';
export * from './api/common';
export * from './api/diagnostics';
export * from './api/displays';
export * from './api/history';
export * from './api/hotkeys';
export * from './api/logging';
export * from './api/settings';
export * from './api/targets';
export * from './api/workbench';
export * from './update';
