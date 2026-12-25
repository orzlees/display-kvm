# 20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-03 Toast通知双定时器LiveRegion与重试复制
- 系列标识：20261226-全仓审计Batch09-前端应用壳UI原语与状态交互
- 任务编号：20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-03
- 任务类型：实施任务
- 总计划：[20261226-全仓审计Batch09-前端应用壳UI原语与状态交互](【20261226-全仓审计Batch09-前端应用壳UI原语与状态交互】.md)
- 对应需求：R03
- 状态：已完成
- 实际完成时间：2026-12-26
- 当前文件位置：docs/完成事项/2026-12-26/全仓审计Batch09-前端应用壳UI原语与状态交互/待办事项-20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-03-Toast通知双定时器LiveRegion与重试复制-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：03；创建/更新时间：2026-12-26 03:22 +0800 / 2026-12-26 03:59 +0800
- 系列占用主会话 ID：80860178-56fd-4a40-adcf-73271f282601；文档操作执行者：b09-step1-close（holder_type: document_executor）
- 实施执行者/会话：b09-t03；独立验证者/会话：b09-step1-verifier（#38）
- 选中范围与硬停止边界：步 1 已完成并本地提交（`5217343`）；按 `repo-audit-loop` 规则延迟至 Step 5 终审后统一归档

## 目标与必要背景
解决 Toast 通知双定时器竞态丢退出动画、`entries.length === 0` 时卸载 `aria-live` 容器且嵌套 `role="alert"`、缺少同类错误去重、默认时长过短，以及缺乏可选 `action?` 重试按钮与 `copyText?` 一键复制按钮的问题；同时保持无 `ToastViewport` 挂载场景下的兜底定时清理，确保 `AppContext.isolation.test.tsx:314-323` 零破坏。覆盖审计项：`P1-6`（Toast 侧）、`P1-16`、`建议-3`（Toast 侧）。
- 独立目标：完成 `ToastContext.tsx`、`Toast.tsx` 加固并新增独立 `Toast.test.tsx` 单测。
- 交付物：加固后的 `ToastContext.tsx`、`Toast.tsx` 与新建 `Toast.test.tsx`。
- 验收：悬停暂停/恢复、自然到期退出动画、常驻分离双 `aria-live`、同类错误去重、`action?`/`copyText?` 及无 `ToastViewport` 兜底清理全部通过验证。
- 本任务聚焦验证：`cd desktop/frontend && npx vitest run src/components/ui/__tests__/Toast.test.tsx src/context/__tests__/AppContext.isolation.test.tsx && npx tsc --noEmit && npx biome check src/context/ToastContext.tsx src/components/ui/Toast.tsx src/components/ui/__tests__/Toast.test.tsx`（macOS arm64 + jsdom）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K04, I01
- 写入范围：`desktop/frontend/src/context/ToastContext.tsx`, `desktop/frontend/src/components/ui/Toast.tsx`, `desktop/frontend/src/components/ui/__tests__/Toast.test.tsx`

## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：步 1 并行任务之一，新建独立 `Toast.test.tsx`，与任务 01/02/04 100% 物理互斥（不修改既有 `uiComponents.test.tsx` 与 `AppContext.isolation.test.tsx`）。

## 授权与范围
- 已批准与边界：仅修改/创建下表 3 个文件；严禁修改 `uiComponents.test.tsx`、`AppContext.isolation.test.tsx`、`global.css` 及任何 `pages/` 文件；verifier 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `desktop/frontend/src/context/ToastContext.tsx` | 增加可选 `action?`、`copyText?`、同类错误去重（更新时间戳/计数不堆叠）、按 tone 合理默认时长（如 danger `6500ms`、info/success `4500ms`）与非抛错可选 `useToastViewportRegistration` Hook（引用计数控制兜底定时清理） | 无动作重试、重复报错刷屏、与 `ToastViewport` 双定时器竞态 | 保留 `useToastActions`/`useToastState` 原签名；无 `ToastProvider` 挂载 `<ToastViewport>` 时静默跳过注册；有 Provider 无 `ToastViewport` 时维持 `duration` 兜底清理，兼容 `AppContext.isolation.test.tsx:314-323` |
| `desktop/frontend/src/components/ui/Toast.tsx` | 常驻分离 `aria-live="polite"` 与 `aria-live="assertive"` 外层容器（不随空列表卸载、外层不设 `role="status"`、不嵌套 `role="alert"`）、非 danger 条目保留 `role="status"`、单一定时器驱动退出动画 `dk-toast-exit`、渲染可选 `action` 与 `copyText` 按钮及 `select-text` | 读屏漏报、未悬停到期硬删丢退出动效、无法复制报错 | 须保持 `data-toast-paused`/`data-toast-exiting`、`role="status"` 与悬停暂停语义兼容 `uiComponents.test.tsx:139-184` |
| `desktop/frontend/src/components/ui/__tests__/Toast.test.tsx` | 独立新建 Toast 聚焦测试（不与任务 02 争写 `uiComponents.test.tsx`） | 新行为缺乏单测防护 | 纯新增测试 |

## 已有实现与方案
- 复用与新增：复用现有 `ToastStateContext`/`ToastActionsContext` 分离架构；`Toast.tsx` 内直接渲染轻量 `<button>`（不依赖任务 02 修改的 `Button.tsx`）保证步 1 并行零耦合；无新增依赖。

## 实施步骤
1. 更新 `ToastContext.tsx`：扩展 `ToastInput`/`ToastItem` 可选字段（`action?`、`copyText?`、`count?`、`updatedAt?`），实现同类错误去重（命中同 `id` 递增单调 `updatedAt`/`count`，无 Viewport 兜底模式下先 `clearTimeout` 再满额重设），并导出非抛错 `useToastViewportRegistration()`（无 `ToastProvider` 时安全 no-op；有 Provider 且 `viewportCount === 0` 时保留 `duration` 兜底自动移除，否则交由 `ToastViewport` 单一定时器管理）。
2. 更新 `Toast.tsx`：常驻两个独立 `aria-live` 区域（`polite` 承载 info/success/warning，`assertive` 承载 danger；外层不设 `role="status"`，非 danger 条目保留 `role="status"`，danger 条目独立置于 `assertive` 不嵌套进 `polite`），通过可选 Hook 注册 viewport，监听 `updatedAt` 取消在途倒计时与退出句柄、复位 `exiting=false` 并满额重置 `duration`；非悬停到期先置 `data-toast-exiting="true"` 播放 `160ms` 退出后再 `onDismiss`；渲染 `action` 按钮、`copyText` 复制按钮（`await` `writeText` 并反馈成败，禁静默假报成功）及 `select-text`。
3. 新建 `Toast.test.tsx` 覆盖无 `<ToastProvider>` 独立挂载 `<ToastViewport>`（兼容 `uiComponents.test.tsx:150` `getByRole('status')`）、悬停暂停/恢复、自然到期退出动效、退出窗口中途去重复活、空列表常驻双 `aria-live`、同类去重、`action`/`copyText`（含 reject 失败反馈）与无 viewport 兜底清理；停止写入交独立 verifier 验收。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R03 | 正常路径：无 `<ToastProvider>` 独立挂载 `<ToastViewport>` 不抛错且非 danger 条目可经 `getByRole('status')` 定位；`action` 与 `copyText` 按钮可用；有 Provider 无 `ToastViewport` 挂载时 `TimedToastPanel` 仍按 `duration` 自动移除 | 单元测试：`npx vitest run src/components/ui/__tests__/Toast.test.tsx src/context/__tests__/AppContext.isolation.test.tsx`（独立 verifier） | Vitest 退出 0 |
| A02 | R03 | 负向/边界：空列表时 `polite` 与 `assertive` `aria-live` 容器仍常驻 DOM、外层无重复 `role="status"` 且 `polite` 内无嵌套 `role="alert"`；未悬停自然到期先进入 `data-toast-exiting="true"` 再卸载；退出动画中途触发同类去重可取消退出句柄并满额复活展示；`copyText` 剪贴板 reject 时给出失败反馈；悬停暂停超过原 `duration` 后移开仍按剩余时间退出 | 单元测试：`npx vitest run src/components/ui/__tests__/Toast.test.tsx`（独立 verifier） | Vitest 负向/边界断言全绿 |
| A03 | R03 | 改动文件零 TypeScript 错误与零 Biome 违例 | 静态检查：`npx tsc --noEmit && npx biome check <3个改动文件>`（独立 verifier） | `tsc` 与 `biome` 退出 0 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：b09-t03（#35）完成 3 文件加固与新建 `Toast.test.tsx`（非抛错可选 `useToastViewportRegistration()` 引用计数消除双定时器竞态、保留无 Viewport 兜底清理及去重重设、同 `id`/同类 `danger` 去重单调递增 `updatedAt`/`count` 并在退出窗口复活、双常驻分离 `aria-live="polite"|"assertive"`、可选 `action`/`copyText` 成败反馈）；本地提交 `5217343`（`52173431f1c51c0df608afb63f13186222fb2d37`）。
- 独立验证会话与短摘要：b09-step1-verifier（#38）`[PASS]`（0 P0 / 0 P1）：独立核验 `ToastContext.tsx`/`Toast.tsx` 源码并重跑 `vitest`（`Toast` 5 + `AppContext.isolation` 3）、`tsc --noEmit`、`biome check` 全部退出 0。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：b09-step1-close 短时持锁同步状态后释放
- 验证次数与重跑/修复原因：聚焦 1 次（PASS）；回归 0 次；停止边界、收口与阻塞：步 1 已完成，延迟至 Step 5 统一归档

## 完成与归档
- 收口结论：已完成（本地提交 `5217343`，待 Step 5 终审后统一归档）；迁移状态与记录：暂不归档（保留于 `docs/待办事项/`）
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-26/全仓审计Batch09-前端应用壳UI原语与状态交互/待办事项-20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-03-Toast通知双定时器LiveRegion与重试复制-已完成.md
