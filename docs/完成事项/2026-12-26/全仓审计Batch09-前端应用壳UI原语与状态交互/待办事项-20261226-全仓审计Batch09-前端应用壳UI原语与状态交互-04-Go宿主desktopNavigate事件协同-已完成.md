# 20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-04 Go宿主desktopNavigate事件协同
- 系列标识：20261226-全仓审计Batch09-前端应用壳UI原语与状态交互
- 任务编号：20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-04
- 任务类型：实施任务
- 总计划：[20261226-全仓审计Batch09-前端应用壳UI原语与状态交互](【20261226-全仓审计Batch09-前端应用壳UI原语与状态交互】.md)
- 对应需求：R04
- 状态：已完成
- 实际完成时间：2026-12-26
- 当前文件位置：docs/完成事项/2026-12-26/全仓审计Batch09-前端应用壳UI原语与状态交互/待办事项-20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-04-Go宿主desktopNavigate事件协同-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：04；创建/更新时间：2026-12-26 03:22 +0800 / 2026-12-26 03:59 +0800
- 系列占用主会话 ID：80860178-56fd-4a40-adcf-73271f282601；文档操作执行者：b09-step1-close（holder_type: document_executor）
- 实施执行者/会话：b09-t04；独立验证者/会话：b09-step1-verifier（#38）
- 选中范围与硬停止边界：步 1 已完成并本地提交（`5b320b1`）；按 `repo-audit-loop` 规则延迟至 Step 5 终审后统一归档

## 目标与必要背景
修复 Batch-08 跨批移交 `B08-X1`（`P1-1` Go 宿主侧）：`desktop/app/host/host.go:173` 当前将 `lifecycle.navigateWindow` 绑至 `window.SetURL(route)`，用户从托盘点击「设置…」时会触发整页硬刷新并清空前端未保存草稿。本任务以最小改动新增 `EventDesktopNavigate` 事件发射替代 `window.SetURL`，为前端 `NavigationContext` 拦截脏草稿提供宿主侧契约。
- 独立目标：将宿主导航回调切换为发射 `desktop:navigate` 事件并补齐聚焦 Go 单测。
- 交付物：最小协同修改的 `desktop/app/host/host.go` 与增补用例的 `desktop/app/host/lifecycle_test.go`。
- 验收：`TestStartupSettings`、`TestWindowLifecycle`、`TestNavigateWindow` 全部通过 `-race` 且不破坏 `host` 包既有行为与 `activation_darwin.go`。
- 本任务聚焦验证：`cd desktop && go test -race -count=1 ./app/host -run 'Test(StartupSettings|WindowLifecycle|NavigateWindow)'`（macOS arm64 + Go）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K02, I01
- 写入范围：`desktop/app/host/host.go`, `desktop/app/host/lifecycle_test.go`

## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：步 1 并行任务之一，独占 2 个 Go 宿主文件，与前端任务 01/02/03 100% 物理互斥。

## 授权与范围
- 已批准与边界：仅修改下表 2 个文件；严禁修改 `desktop/main.go`、`desktop/api/`、`desktop/app/host/activation_darwin.go`、`desktop/app/host/lifecycle.go`（`lifecycle.go:56` 已有 `l.navigateWindow("/startup/")` 直接复用）、`go.mod`/`desktop/go.mod`；verifier 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `desktop/app/host/host.go` | 新增 `EventDesktopNavigate`、`NavigateEventPayload` 及 `buildNavigateWindowFunc(ctx, emit)`，替换 L173 `window.SetURL(route)`（已核实 `lifecycle.go:56-57` 在 `navigateWindow("/startup/")` 后独立调用 `restore()` 唤醒窗口，不依赖 `SetURL` 副作用） | 托盘点击「设置…」强制整页重载，前端无法拦截未保存草稿 | 仅改导航回调；冷启动极早期监听未挂载前托盘触发属边界（不阻断正常路径，可在注释留痕） |
| `desktop/app/host/lifecycle_test.go` | 新增 `TestNavigateWindowEmitsEventAndRespectsCancel` 聚焦单测 | 缺少事件名、JSON 负载与取消态防护验证 | 纯新增单测，保留既有全部断言 |

## 已有实现与方案
- 复用与新增：复用 `desktop/app/host/host.go` 现有 `EventDesktop*` 常量区与 `native.Event.Emit`；新增纯函数 `buildNavigateWindowFunc(ctx, emit)` 以便无原生窗口单测覆盖；无新增依赖。

## 实施步骤
1. 在 `desktop/app/host/host.go` 常量区新增 `EventDesktopNavigate = "desktop:navigate"`，定义 `NavigateEventPayload` 结构体（`Route string \`json:"route"\``），新增 `buildNavigateWindowFunc(ctx context.Context, emit func(name string, payload any)) func(string)`（当 `ctx != nil && ctx.Err() != nil` 或 `emit == nil` 或 `route == ""` 时安全跳过，否则发射 `EventDesktopNavigate` 与 `NavigateEventPayload{Route: route}`），并将 L173 替换为该函数调用。
2. 在 `desktop/app/host/lifecycle_test.go` 新增聚焦测试，验证正常发射事件名与 payload、取消后不再发射、空 `route` 不发射及 `emit == nil` 不 panic。
3. 停止写入并交付短摘要；由独立 verifier 执行一次聚焦验证。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R04 | 正常路径：`buildNavigateWindowFunc` 对 `"/startup/"` 精确发射 `EventDesktopNavigate` 与 `NavigateEventPayload{Route: "/startup/"}`；既有 `TestStartupSettings*` 与 `TestWindowLifecycle*` 全绿 | 单元测试：`cd desktop && go test -race -count=1 ./app/host -run 'Test(StartupSettings\|WindowLifecycle\|NavigateWindow)'`（独立 verifier） | `go test -race` 退出 0 |
| A02 | R04 | 负向/边界：`ctx` 已取消、空 `route` 或 `emit == nil` 时不发射且无 panic；`host.go` 不再调用 `window.SetURL(route)` | 单元测试 + 静态检查：同上命令并检查 `git diff desktop/app/host/host.go`（独立 verifier） | 无 `window.SetURL` 残留，负向断言全绿 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：b09-t04（#33）完成 2 个 Go 文件最小协同修改（`host.go` 新增 `EventDesktopNavigate`、`NavigateEventPayload`、`buildNavigateWindowFunc` 替代 `window.SetURL(route)`，`lifecycle_test.go` 新增 `TestNavigateWindowEmitsEventAndRespectsCancel` 3 子用例）；本地提交 `5b320b1`（`5b320b1bb44f00d216cacf89982428c1637cdae0`）。
- 独立验证会话与短摘要：b09-step1-verifier（#38）`[PASS]`（0 P0 / 0 P1）：确认无 `window.SetURL` 残留及守卫完备，重跑 `go test -race -count=1 ./app/host/...`（PASS `2.366s`）与 `go vet ./app/host/...` 均退出 0。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：b09-step1-close 短时持锁同步状态后释放
- 验证次数与重跑/修复原因：聚焦 1 次（PASS）；回归 0 次；停止边界、收口与阻塞：步 1 已完成，延迟至 Step 5 统一归档

## 完成与归档
- 收口结论：已完成（本地提交 `5b320b1`，待 Step 5 终审后统一归档）；迁移状态与记录：暂不归档（保留于 `docs/待办事项/`）
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-26/全仓审计Batch09-前端应用壳UI原语与状态交互/待办事项-20261226-全仓审计Batch09-前端应用壳UI原语与状态交互-04-Go宿主desktopNavigate事件协同-已完成.md
