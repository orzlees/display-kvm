# 20261206-日志重构体验与工程化升级-06 前端Biome工程化与死代码Context拆分
- 系列标识：20261206-日志重构体验与工程化升级
- 任务编号：20261206-日志重构体验与工程化升级-06
- 任务类型：实施任务
- 总计划：[日志重构体验与工程化升级](【20261206-日志重构体验与工程化升级】.md)
- 对应需求：R06
- 状态：已完成
- 实际完成时间：2026-12-07
- 当前文件位置：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-06-前端Biome工程化与死代码Context拆分-已完成.md
- 步号：3
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：06；创建/更新时间：2026-12-06T23:12:26+08:00 / 2026-12-07T00:26:09+08:00
- 系列占用主会话 ID：d5630ce2-7038-4860-9c89-50eac885a8c8；文档操作执行者：direct_session（d5630ce2-7038-4860-9c89-50eac885a8c8，holder_type=direct_session）
- 实施执行者/会话：swarm worker `fe-biome-06`（`9136ab34-0628-4ef6-ab2b-998993b16137`，workspace=share）；独立验证者/会话：swarm worker `verifier-06`（`2872facf-1d49-4d7c-8eed-a4c325781cac`，只读 workspace=inherit）
- 选中范围与硬停止边界：已选中（本轮选中 03–14；步 3 与 03 并行实施并分别独立聚焦验证）

## 目标与必要背景
当前前端（`desktop/frontend/`）缺少统一的 lint 与 format 门禁，存在零引用死代码组件（`DisplaysCommitModal.tsx`、`TargetsCommitModal.tsx`），且 `AppContext.tsx` 将 Toast、主题、语言、守护进程状态与工作台数据混在单一 Context 中导致任意 Toast 触发全应用重渲染；`lib/api.ts` 与 `types/api.ts` 也随功能增长变得臃肿。按与用户确认的方案，前端引入单一轻量开发依赖 Biome，清理死代码并完成 Context / API / 类型层解耦，为后续超大页面组件拆分与 UI 升级奠定干净底座。

- 独立目标：在 `desktop/frontend/` 引入 Biome（lint + format）、彻底删除零引用死代码组件，并完成 `AppContext.tsx`、`lib/api.ts` 与 `types/api.ts` 的模块化拆分与重渲染隔离验证。
- 交付物：`desktop/frontend/biome.json`、更新后的 `package.json`/`package-lock.json`、删除 2 个死代码文件、拆分后的 `src/context/`、`src/lib/api/`、`src/types/api/` 模块与聚焦单元测试。
- 验收：仅新增 `@biomejs/biome` 单一开发依赖，`npm run lint` / `npm run format:check`（Biome）与 `npm run typecheck` 全绿；`DisplaysCommitModal.tsx` 与 `TargetsCommitModal.tsx` 彻底移除且全仓零残留引用；`AppContext.tsx` 拆分为独立职责 Context（Toast 变更不触发无关消费组件重渲染，经单元测试验证）；`lib/api.ts` 与 `types/api.ts` 按业务域清晰拆分并保持既有导出路径兼容。
- 本任务聚焦验证：在 `desktop/frontend` 执行 `npm run lint`、`npm run typecheck` 与 `npx vitest run` 聚焦测试（含新增 Toast 渲染隔离与 API 客户端单测）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 写入范围：`desktop/frontend/package.json`、`desktop/frontend/package-lock.json`、`desktop/frontend/biome.json`、`desktop/frontend/src/context/`、`desktop/frontend/src/lib/`、`desktop/frontend/src/types/`、`desktop/frontend/src/pages/core/DisplaysCommitModal.tsx`（删除）、`desktop/frontend/src/pages/core/TargetsCommitModal.tsx`（删除），以及因 Biome 规则或 Context 拆分的必要导入适配。

## 前置依赖与开始条件
- 前置任务：[20261206-日志重构体验与工程化升级-02](待办事项-20261206-日志重构体验与工程化升级-02-日志配置模型与双端热生效接入-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：日志系统已于步 1–2 完成；本任务位于 `desktop/frontend/`，与步 3 另一任务（Go Windows 安全底座）文件范围与工具链完全独立，可同一步并行实施与独立验证。

## 授权与范围
- 已批准与边界：用户已在 `/grill-me` 明确确认前端允许新增单一开发依赖 `@biomejs/biome`；实际实施需待用户选中本任务授权后执行，不得新增除 Biome 外的其他第三方依赖，不改 Go 代码或 `.github/workflows/`；`verifier` 只读不改工作区。

| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `desktop/frontend/package.json`、`package-lock.json`、`biome.json` | 引入单一轻量 devDependency `@biomejs/biome`，配置统一 lint/format 规则与 `lint`/`format` npm 脚本 | 缺少前端静态代码质量与格式门禁 | 仅开发依赖，不进入生产打包产物 |
| `desktop/frontend/src/pages/core/DisplaysCommitModal.tsx`、`TargetsCommitModal.tsx` | 删除历史两阶段提交遗留的零引用死代码组件 | 死代码误导维护与增加扫描噪音 | 删除前全仓核查确认零引用 |
| `desktop/frontend/src/context/AppContext.tsx` 及拆分新 Context | 拆分为 `ToastContext`、`I18nThemeContext`（或分立 `LocaleContext`/`ThemeContext`）、`DaemonContext` 等独立 Provider/Hook，保留兼容聚合导出或清晰消费 Hook，避免 Toast 变更导致全页重渲染 | 每次弹出/消失 Toast 都触发全应用重渲染 | 需确保所有页面与单测 Provider 包装无缝兼容 |
| `desktop/frontend/src/lib/api.ts`、`src/types/api.ts` 及子模块 | 按领域拆分（如 `workbench`/`displays`/`targets`/`automation`/`hotkeys`/`diagnostics`/`settings`/`logging`），通过入口 barrel 保留兼容导出 | 单文件过长难检索与扩展日志/历史新接口 | 保留原导入路径兼容，零破坏调用方 |

## 已有实现与方案
- 复用与新增：仅新增 `@biomejs/biome` 一个 `devDependencies` 包（不引入 ESLint/Prettier 多包体系）；复用现有 Vitest + `@testing-library/react` 编写 Context 渲染次数断言测试。

## 实施步骤
1. 在 `desktop/frontend` 安装 `@biomejs/biome`（单一 devDependency），新增 `biome.json` 与 `lint` / `format` 脚本，修复既有代码中的 Biome 告警。
2. 核查确认 `DisplaysCommitModal.tsx` 与 `TargetsCommitModal.tsx` 全仓零引用后删除。
3. 拆分 `AppContext.tsx`，将 Toast 等高频局部状态与语言/主题/守护进程/工作台状态解耦，编写渲染计数单元测试验证触发 Toast 不引起无关子组件重渲染。
4. 按业务域拆分 `src/lib/api.ts` 与 `src/types/api.ts` 并保持原路径重导出兼容；运行聚焦测试与类型检查自查。
5. 停止写入并交付文件变更清单、短摘要与建议验证范围；由独立只读 `verifier` 运行 Biome 静态检查、`tsc --noEmit` 与 Vitest 聚焦单元测试；通过后仅暂存本任务文件执行本地 `git commit`。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R06 | `package.json` 仅新增 `@biomejs/biome` 一个开发依赖，`npm run lint`（Biome lint + format 校验）与 `npm run typecheck` 零错误通过 | 静态检查：`cd desktop/frontend && npm run lint && npm run typecheck` 及核对 `git diff desktop/frontend/package.json`（独立只读 verifier） | 两条命令退出码均为 0 且仅新增单一 devDependency |
| A02 | R06 | `DisplaysCommitModal.tsx` 与 `TargetsCommitModal.tsx` 已删除，全仓无残留 import 或字符串引用 | 静态检查：核对文件不存在及全仓搜索 `DisplaysCommitModal|TargetsCommitModal`（独立只读 verifier） | 搜索零命中 |
| A03 | R06 | `AppContext` 已按职责拆分，触发/关闭 Toast 时不触发仅订阅其他状态的组件重渲染；`lib/api.ts` 与 `types/api.ts` 完成按域拆分且全套前端聚焦单元测试通过 | 单元测试：`cd desktop/frontend && npx vitest run`（含新增 Context 重渲染隔离单测）（独立只读 verifier） | 全部单元测试通过，Toast 重渲染计数断言为 0 次额外渲染 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：`fe-biome-06` 在 `desktop/frontend` 引入单一 devDependency `@biomejs/biome`（`^2.6.10`）与 `biome.json`/`lint`/`format:check` 脚本并清零全量 Biome 告警；删除 `DisplaysCommitModal.tsx` 与 `TargetsCommitModal.tsx`；将 `AppContext.tsx` 拆分为 `ToastContext`（State/Actions 分离）、`NavigationContext`/`ThemeContext`/`I18nContext`/`DaemonContext`（保留 `AppProvider`/`useApp` 兼容）；按域拆分 `src/lib/api/`（10 文件，覆盖 `/api/v1/logging` 6 端点）与 `src/types/api/`（9 文件）并保留 barrel 重导出；补齐重渲染隔离与 API 单测。
- 独立验证会话与短摘要：`verifier-06`（`2872facf-1d49-4d7c-8eed-a4c325781cac`，`#9` 终审 `[accepted]`）核验 A01–A03 全部通过：`npm run lint`（82 文件零错零警告）、`npm run format:check`、`npm run typecheck` 全绿；死代码全仓（非 docs）检索零命中；`npx vitest run` 11 文件 42 用例全绿（含 Toast 渲染隔离 0 次额外渲染断言）。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：由主协调 `direct_session`（`d5630ce2-7038-4860-9c89-50eac885a8c8`）锁内归档并即时释放。
- 验证次数与重跑/修复原因：聚焦 1 次（首轮通过）；回归 0 次；停止边界、收口与阻塞：步 3 按步收口归档，无阻塞。

## 完成与归档
- 收口结论：已验收通过并按步收口归档（2026-12-07）；迁移状态与记录：已迁至 `docs/完成事项/2026-12-07/日志重构体验与工程化升级/`
- 初次归档路径：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-06-前端Biome工程化与死代码Context拆分-已完成.md
- 全系列最终归档路径：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-06-前端Biome工程化与死代码Context拆分-已完成.md
