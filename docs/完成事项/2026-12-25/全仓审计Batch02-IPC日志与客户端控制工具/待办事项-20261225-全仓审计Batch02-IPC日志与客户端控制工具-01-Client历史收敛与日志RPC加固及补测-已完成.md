# 20261225-全仓审计Batch02-IPC日志与客户端控制工具-01 Client历史收敛与日志RPC加固及补测
- 系列标识：20261225-全仓审计Batch02-IPC日志与客户端控制工具
- 任务编号：20261225-全仓审计Batch02-IPC日志与客户端控制工具-01
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch02-IPC日志与客户端控制工具](【20261225-全仓审计Batch02-IPC日志与客户端控制工具】.md)
- 对应需求：R01
- 状态：已完成
- 实际完成时间：2026-12-25 12:11 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch02-IPC日志与客户端控制工具/待办事项-20261225-全仓审计Batch02-IPC日志与客户端控制工具-01-Client历史收敛与日志RPC加固及补测-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：01；创建/更新时间：2026-12-25 11:21 +0800 / 2026-12-25 12:14 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：`b02-t01`（swarm worker，源分支提交 `c7fa166`，合入 `main` 提交 `a7fb05e`）；独立验证者/会话：`b02-ver-a`（独立只读 verifier，board `#21`）
- 选中范围与硬停止边界：已选中并完成步 1 实施与本地独立验收收口（Step 4 暂不归档，待 Step 5 外部终审后归档）
## 目标与必要背景
覆盖 Batch-02 组 **G1**（`P1-1`、`P1-7`、`R2-P2-8`）：
- `P1-1`：`internal/client/client.go:299-345` `decodeAndSettleHistoryAction` 的终态判断仅含 `CommitApplied || CommitFailed`，遗漏 `CommitUnknown`，且固定 7 次退避（总 `970ms`）耗尽后未检查 `commit.Phase == CommitApplied` 直接返回 `result, nil` 假成功。
- `R2-P2-8`：`internal/client/client.go:137-253,272` 多个管理客户端方法重复同构编解码校验样板，且裸返 `json.Marshal` 标准库错误。
- `P1-7`：全包 `*_test.go` 中 `LoggingState`/`UpdateLogging`/`CleanLogs` 覆盖为 0%，`history_client_test.go` 缺 `CommitUnknown`、轮询超时/取消、非终态耗尽与脏 `resp.Data` 负向断言。
- 独立目标：完成 `internal/client` 历史动作结算收敛修复、管理 RPC 泛型编解码助手抽取，以及日志管理 RPC 与历史负向单测补齐
- 交付物：更新后的 `internal/client/client.go`、`internal/client/history_client_test.go` 及新建的 `internal/client/logging_client_test.go`
- 验收：本包聚焦 `-race` 单测全过且覆盖 `CommitUnknown`/超时/取消/非终态耗尽、脏 `resp.Data`、`HistoryList` 空切片归一化与三项日志 RPC 完整正/负向路径
- 本任务聚焦验证：在 macOS 本机执行 `go test -race -count=1 ./internal/client`（单一指定环境）
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K01, I03
- 写入范围：`internal/client/client.go`, `internal/client/history_client_test.go`, `internal/client/logging_client_test.go`
## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：与步 1 其余 4 组任务物理写集零交集，可并行实施
## 授权与范围
- 已批准与边界：仅限修改上述 3 个 `internal/client/` 文件；禁改 `internal/model/`、`internal/ipc/` 及其他包；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/client/client.go` | 修复 `decodeAndSettleHistoryAction`（`P1-1`）并提取 `callManagementJSON`（`R2-P2-8`） | 持续存在 `CommitUnknown`/超时假成功及重复样板、裸返 `json.Marshal` 错 | 若误改 `CommitApplied` 非致命诊断语义或 `HistoryList` `nil -> []` 会影响既有调用方 |
| `internal/client/history_client_test.go` | 补 `CommitUnknown`、轮询超时/取消、非终态耗尽与脏 `resp.Data` 负向用例（`P1-7`） | 结算缺陷缺少回归保护 | 低 |
| `internal/client/logging_client_test.go`（新建） | 补 `LoggingState`/`UpdateLogging`/`CleanLogs` 正/负向单测（`P1-7`） | 3 项日志 RPC 保持 0% 单测覆盖 | 低 |
## 已有实现与方案
- 复用与新增：复用 `ipc.PublicError`、`model.DefaultRequestTimeout` 与现有 `c.Management` 调用链；新增包内泛型助手 `callManagementJSON[T interface{ Validate() error }]` 收敛重复编解码校验与 `json.Marshal` 错误包装。
## 实施步骤
1. 修改 `internal/client/client.go`：
   - 在 `decodeAndSettleHistoryAction` 将 `model.CommitUnknown` 纳入终态 `break`；若 `ctx` 无 deadline 则派发兜底 `model.DefaultRequestTimeout` 的 `pollCtx`，按退避轮询至终态（`CommitApplied`/`CommitFailed`/`CommitUnknown`）；超时或取消返回 `ipc.PublicError(pollCtx.Err())`；`CommitFailed`/`CommitUnknown` 返回 `commit.Error`（若为 nil 则包装 `*model.Error`）；`CommitApplied` 即使附带非致命诊断 `commit.Error` 仍返回 `result, nil`；更新 `EffectiveGeneration`。
   - 提取包内泛型助手 `callManagementJSON[T interface{ Validate() error }]`，统一收敛 `LoggingState`/`UpdateLogging`/`CleanLogs` 等管理方法与 `HistoryRestore` 的 JSON 编解码、错误包装（不裸返 `json.Marshal` 错误）与响应校验；**仅在 `payload != nil` 时执行 `json.Marshal`（失败包装 `model.CodeInvalidRequest`）**，确保 `CleanLogs(ctx, nil)` 维持 `Data == nil` 线缆零差异；`HistoryList` 保留 `Items == nil -> []` 归一化。
2. 扩充 `internal/client/history_client_test.go`：补 `CommitUnknown`（含带/不带 `commit.Error`）、轮询超时、外部取消、持续非终态直至 `pollCtx` 到期、`CommitApplied` 带非致命诊断、以及脏 `resp.Data` 断言。
3. 新建 `internal/client/logging_client_test.go`：覆盖 `LoggingState`、`UpdateLogging`、`CleanLogs` 成功路径、请求校验失败、非法/缺失响应载荷与服务端错误透传。
4. 停止写入并交付修改文件清单、短摘要与自查结果。
5. 由独立只读 `verifier` 核对 `diff` 与契约，执行本任务聚焦单测；失败按同编号修复重测。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R01 | `decodeAndSettleHistoryAction` 将 `CommitUnknown` 视为终态，无期限 `ctx` 兜底 `model.DefaultRequestTimeout`，超时/取消返回 `ipc.PublicError(pollCtx.Err())`，`CommitApplied` 附非致命诊断仍返回 `result, nil` | 聚焦单测：`go test -race -count=1 ./internal/client`（独立只读 verifier） | 新增负向用例全部 PASS 且退出 0 |
| A02 | R01 | 泛型助手 `callManagementJSON` 覆盖重复编解码且不裸返 `json.Marshal` 错，`HistoryList` 保留 `Items == nil -> []` 归一化 | 聚焦单测 + `diff` 静态检查：`go test -race -count=1 ./internal/client`（独立只读 verifier） | `client.go` 消除重复样板且单测 PASS |
| A03 | R01 | `LoggingState`/`UpdateLogging`/`CleanLogs` 具备完整正/负向单测，历史回退具备脏 `resp.Data` 与超时/取消负向边界用例 | 聚焦单测：`go test -race -count=1 -v -run 'TestClientLogging\|TestClientHistory' ./internal/client`（独立只读 verifier） | 日志 RPC 与历史负向用例全部 PASS |
## 执行记录、结果与证据
- 实际修改与实施短摘要：已本地提交至 `main` `a7fb05e`（`a7fb05eecef025a010244fd6d19e0522141afc3f`，源分支 `swarm-b02-t01-7bbebbdd` / `c7fa166`；3 files changed, `+788/-112`）：`internal/client/client.go` 新增 `historyPollTimeout = model.DefaultRequestTimeout` 与泛型助手 `callManagementJSON[T interface{ Validate() error }]`（仅 `payload != nil` 时 `json.Marshal` 且失败包装 `model.CodeInvalidRequest`，保留 `CleanLogs(ctx, nil)` `Data == nil` 线缆契约与 `HistoryList` `Items == nil -> []` 归一化），并将原 `decodeAndSettleHistoryAction` 重构为 `settleHistoryAction`（纳入 `CommitUnknown` 为终态、无 deadline 兜底 `historyPollTimeout`、退避轮询与超时/取消返 `ipc.PublicError(pollCtx.Err())`、`CommitApplied` 附非致命 `commit.Error` 仍返 `result, nil`、`CommitFailed`/`CommitUnknown` 缺 `Error` 兜底 `CodeIO`）；`internal/client/history_client_test.go`（`+406`）补齐 `CommitUnknown`/超时/取消/非终态耗尽/非致命诊断/脏 `resp.Data` 断言；新建 `internal/client/logging_client_test.go`（275 行）补齐 `LoggingState`/`UpdateLogging`/`CleanLogs` 正负向单测（实施自查仅作参考，不作验收证据）。
- 独立验证会话与短摘要：`b02-ver-a`（board `#21`）`[PASS]`，未发现 P0/P1/P2：`git show --stat a7fb05e` 核验仅含授权 3 文件；代码核验 `client.go:137-335`、`history_client_test.go:202-579`、`logging_client_test.go:1-275` 均符合 K01/I03。实测全部 exit 0：`go test -race -count=1 ./internal/client ./internal/controltools ./cmd/displaykvm ./internal/ipc`（`4.94s`）、`go test -race -count=1 -v -run 'TestClientLogging|TestClientHistory' ./internal/client`（`2.76s`）、本机与 `GOOS=windows`/`GOOS=linux`（`GOARCH=amd64 CGO_ENABLED=0`）`go vet` 及交叉 `go test -c -o /dev/null`。`not measured`：`golangci-lint`（本机未装，未安装）；Windows/Linux 真机运行时单测（仅交叉 `vet` 与 `test -c`）。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：聚焦 1 次通过；回归 1 次通过（见任务 06，`HEAD=baf0b51`）；停止边界、收口与阻塞：步 1 已收口，无阻塞
## 完成与归档
- 收口结论：已收口（本地独立验收通过，待 Step 5 外部 Diff 终审后统一归档）；迁移状态与记录：无历史来源
- 初次归档路径：未归档（Step 4 延后至 Step 5 归档）
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch02-IPC日志与客户端控制工具/待办事项-20261225-全仓审计Batch02-IPC日志与客户端控制工具-01-Client历史收敛与日志RPC加固及补测-已完成.md
