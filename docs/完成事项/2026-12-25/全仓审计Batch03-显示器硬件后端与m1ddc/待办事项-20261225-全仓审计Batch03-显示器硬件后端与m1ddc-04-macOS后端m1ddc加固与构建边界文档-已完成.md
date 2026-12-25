# 20261225-全仓审计Batch03-显示器硬件后端与m1ddc-04 macOS后端m1ddc加固与构建边界文档
- 系列标识：20261225-全仓审计Batch03-显示器硬件后端与m1ddc
- 任务编号：20261225-全仓审计Batch03-显示器硬件后端与m1ddc-04
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc](【20261225-全仓审计Batch03-显示器硬件后端与m1ddc】.md)
- 对应需求：R04
- 状态：已完成
- 实际完成时间：2026-12-25 14:00 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-04-macOS后端m1ddc加固与构建边界文档-已完成.md
- 步号：2
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：04；创建/更新时间：2026-12-25 13:09 +0800 / 2026-12-25 14:00 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：`b03-t04`（swarm worker，分支 `swarm-b03-t04-c95d02c4`）；独立验证者/会话：`b03-ver-b`（独立只读 verifier，board `#73`）
- 选中范围与硬停止边界：Batch-03 步 2 已完成并本地提交（`67f557c`，原分支提交 `8ff9e02`，基线 `4601062`）；Step 4 暂不归档（延后至 Step 5 外部终审后归档）
## 目标与必要背景
覆盖 Batch-03 组 **G4**（`B03-03`、`B03-04`、`B03-08` darwin、`B03-09` darwin、`B03-10` darwin 日志单测、`B03-11` darwin、`B03-14` darwin、`B03-15`、`B03-16`、`B03-18`、`B03-22` darwin、`B03-23` darwin、`B03-24` darwin）：
- `B03-03`：`darwin/backend.go:185-217` 对 `get=0, max=0` 返回 `Value=0, MaxValue=nil, err=nil`（导致前端虚假渲染控件）；需不改 `upstream/`，拒绝保留零值离散码（`0x60/0x8D/0xD6/0xF3`，保留 `0xE9` PBP=0 合法）及连续码（`0x10/0x12/0x16/0x18/0x1A/0x62`）在 `max` 成功返回 `0` 时的 `get==0 && max==0`。
- `B03-04`：`darwin/backend.go:296-322` `displayLine` 使用 `(.+)` 拒绝空名 `[1]  (<UUID>)`；`third_party/m1ddc/README.md:14-26` 需补充 `-ftrivial-auto-var-init=zero -DMAX_DISPLAYS=16` 构建契约。
- `B03-16`：`third_party/m1ddc/README.md` 记录上游 `i2c.m:6-15,35-42,55` `getBytesUsed` 尾零截断边界。
- `B03-18`：`darwin/backend.go:199-216` 对非连续 VCP 码无条件额外派生一次 `m1ddc max`；需仅对连续特性查询 `max` 并同步更新 `darwin/backend_test.go:543-545`（6→5）。
- `B03-15`：`darwin/backend.go:350-355` `MaxCommandOutputBytes` 校验在 `ctx.Err()` 合并之前，需将 `if ctx.Err() != nil` 提前。
- `B03-08`/`B03-14`/`B03-09`/`B03-11`/`B03-23`（darwin）：接入 `internal/backend/cmdrun`（保留原导出类型零破坏），区分读写操作（仅写阶段附提交不确定提示且严格 `Retryable=false`，仅只读瞬时 `CodeTransport` 置 `Retryable=true`），补 `slog.Warn` `"cause"`（截断至 `4096B`）与 `invalidOutput` 日志，改用 `cmdrun.SummarizeCommandError`/`FirstNonEmptyLineBounded`。
- `B03-24`（darwin）：`darwin/backend.go:246-277` 裸十六进制魔数提取具名常量。
- `B03-22`/`B03-10`（darwin）：补 `GetVCP` `max` 取消、`SetVCP` 回执不匹配负向用例与新建 `darwin/logging_test.go`。
- 独立目标：完成 macOS `darwin` 后端加固、接入 `cmdrun`、补齐负向/日志单测及更新 `third_party/m1ddc/README.md` 构建边界文档
- 交付物：更新后的 `darwin/backend.go`、`darwin/runner.go`、`darwin/backend_test.go`、`darwin/runner_test.go`、`third_party/m1ddc/README.md` 及新建的 `darwin/logging_test.go`
- 验收：`go test -race -count=1 ./internal/backend/darwin ./packaging/notices` 与 `go vet ./internal/backend/darwin` 全过，且 `third_party/m1ddc/upstream/` 与 `SOURCE.json` 零字节改动
- 本任务聚焦验证：在 macOS 本机执行 `go test -race -count=1 ./internal/backend/darwin ./packaging/notices && go vet ./internal/backend/darwin`（单一指定环境）
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K01, K02, I01, I02, I03
- 写入范围：`internal/backend/darwin/backend.go`, `internal/backend/darwin/runner.go`, `internal/backend/darwin/backend_test.go`, `internal/backend/darwin/runner_test.go`, `internal/backend/darwin/logging_test.go`, `third_party/m1ddc/README.md`
## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc-01](待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-01-公共子进程限流与诊断共享包-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：须待步 1 任务 01（`internal/backend/cmdrun`）完成后执行；与步 2 任务 05 物理写集 100% 互斥，可并行实施
## 授权与范围
- 已批准与边界：仅限修改上述 6 个文件；**严禁修改 `third_party/m1ddc/upstream/**` 与 `third_party/m1ddc/SOURCE.json`**；严禁触碰 `internal/backend/linux/`、`internal/backend/windows/`、`internal/backend/cmdrun/`、`go.mod`；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/backend/darwin/backend.go` | 具名 VCP 常量（`B03-24`）、`GetVCP` 零值防护与跳过非连续 `max`（`B03-03`/`18`）、空名/`(null)` 规范化（`B03-04`）、`ctx.Err()` 提前（`B03-15`）、读写区分提示与只读 `Retryable`（`B03-08`/`14`）、`slog.Warn` `"cause"` 与 `invalidOutput` 日志及有界摘要脱敏（`B03-09`/`11`） | 虚假零值控件、无名显示器枚举失败、冗余 I2C 读取、写失败误标可重试与诊断缺口 | 须保留 `0xE9` PBP=0 合法并维持 `InputScheme` 零静默互退 |
| `internal/backend/darwin/runner.go` | 委托 `internal/backend/cmdrun.ExecRunner` 并保留 `CommandOutput`/`CommandRunner`/`ExecRunner`/`MaxCommandOutputBytes` 原导出签名零破坏包装（`B03-23`） | 继续维护重复执行器实现 | 保持公开接口 100% 向后兼容 |
| `internal/backend/darwin/backend_test.go` | 更新 L543-545（6→5），适配 L407-409 直接调用 `summarizeCommandError`/`maxPublicErrorSummaryRunes`（保留薄包装或切至 `cmdrun`），补零值拒绝/`0xE9=0` 放行、空名/`(null)` 规范化、`ctx.Err()` 优先于超限、读写提示与 `Retryable` 区分、`GetVCP` `max` 取消与 `SetVCP` 回执不匹配（`B03-22`） | 新边界与负向回归缺防护 | 低 |
| `internal/backend/darwin/runner_test.go` | 验证委托 `cmdrun` 后的输出预算、绝对路径与 `ctx.Err()` 兼容行为 | 包装层退化风险 | 低 |
| `internal/backend/darwin/logging_test.go`（新建） | 断言 `slog.Warn` 含截断 `"cause"`、`invalidOutput` 出口留痕与公共消息路径脱敏（`B03-09`/`10`/`11`） | 日志回归缺防护 | 低 |
| `third_party/m1ddc/README.md` | 增补 `-ftrivial-auto-var-init=zero -DMAX_DISPLAYS=16` 编译契约（`B03-04`）及 `i2c.m` `getBytesUsed` 尾零截断边界（`B03-16`） | 构建与维护者易遗漏上游已知缺陷边界 | 不被 `packaging/notices` SHA-256 锁定，不影响 `SOURCE.json` |
## 已有实现与方案
- 复用与新增：复用 `internal/backend/cmdrun` 公共 `ExecRunner` 与诊断工具（`TruncateDiag`、`SummarizeCommandError`、`FirstNonEmptyLineBounded`）；`darwin/backend.go` 内部抽具名 VCP 常量与 `isContinuousVCP(code uint8)`、`isReservedZeroDiscreteVCP(code uint8)` 供 `B03-03`/`B03-18`/`B03-24` 共同复用。
## 实施步骤
1. 修改 `internal/backend/darwin/runner.go`：接入 `cmdrun.ExecRunner`（`ToolLabel: "m1ddc"`, `ForceCLocale: false`），保留全部既有导出符号与语义不变。
2. 修改 `internal/backend/darwin/backend.go`：
   - 提取具名 VCP 常量（`vcpRedGain=0x16` 等）及 `isContinuousVCP`（`0x10/0x12/0x16/0x18/0x1A/0x62`）、`isReservedZeroDiscreteVCP`（`0x60/0x8D/0xD6/0xF3`，不含 `0xE9`）。
   - `GetVCP`（L185-217）：非连续码跳过 `m1ddc max` 直接置 `MaxValue=nil`；保留零值离散码 `value==0` 返回 `CodeTransport`（`invalidOutput`）；连续码当 `max` 成功返回 `0` 且 `value==0` 时返回 `CodeTransport`。
   - `parseDisplays`（L296-322）：`displayLine` 改为 `(.*)`，将 `strings.TrimSpace(parts[2])` 为 `""` 或 `"(null)"` 规范化为 `"Unknown Display"`。
   - `run`（L344-385）：将 `if ctx.Err() != nil` 提前至 `MaxCommandOutputBytes` 校验之前；增加读写区分参数，仅写阶段附加提交不确定提示且严格 `Retryable=false`，仅只读阶段真实瞬时 `CodeTransport` 置 `Retryable=true`；摘要改调 `cmdrun.SummarizeCommandError` 并传 `cmdrun.DarwinSummaryOptions`（保留 `darwin/backend.go:395-400` 既定 `stdout` 优先与 `"Writing "` 回退语义）；**在 `fmt.Errorf("... %w", ..., err)` 之前仅对 `output.Stdout`/`output.Stderr` 调 `cmdrun.TruncateDiag(4096)`**（严禁截断重建 `err` 破坏 `%w` 错误链与 `errors.Is`）。
   - `SetInput`（L137-139）与 `SetVCP`（L228-230）：新增包内 `withoutRetry(err)`，在写前 `validateDevice` 失败返回时克隆 `*model.Error` 并强制置 `Retryable = false`（保留 `Field` 与 `errors.Unwrap` 原链），确保写接口所有失败出口 `Retryable == false`。
   - 全部 `slog.Warn` 补 `"cause", cmdrun.TruncateDiag(...)`（仅格式化日志字段，不改返回错误链）并补 `invalidOutput` 出口 `slog.Warn`（同样仅截断 `output.Stdout`/`output.Stderr` 保 `%w` 链）。
3. 更新 `third_party/m1ddc/README.md`：记录 `-ftrivial-auto-var-init=zero -DMAX_DISPLAYS=16` 编译参数契约与上游 `i2c.m:6-15,35-42,55` `getBytesUsed` 尾零截断边界（如亮度 `0x10` 写 `168`/`0xA8` 等致校验和为 `0x00`），重申严禁修改 `upstream/` 与 `SOURCE.json`。
4. 更新 `darwin/backend_test.go`（含 L407-409 适配 `summarizeCommandError`/`maxPublicErrorSummaryRunes` 调用、L543-545 由 6 改 5、同一 `display list` 瞬时失败下 `Enumerate`/`ReadInput`/`GetVCP` `Retryable==true` 而 `SetInput`/`SetVCP` `Retryable==false` 且 `errors.Is` 成立、以及 `B03-22` 两条负向用例）、`darwin/runner_test.go` 并新建 `darwin/logging_test.go`。
5. 停止写入并交付修改文件清单、短摘要、风险与建议验证范围。
6. 由独立只读 `verifier` 核对 `diff` 与契约，执行一次本任务聚焦验证；失败按同编号修复重测。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R04 | `GetVCP` 拒保留零值离散码（保留 `0xE9=0` 合法）与连续码 `get==0 && max==0`，非连续码跳过 `max`（单测断言 5 次调用）；`parseDisplays` 规范化 `""`/`"(null)"` 为 `"Unknown Display"` | 聚焦单测：`go test -race -count=1 ./internal/backend/darwin`（独立只读 verifier） | 全部用例 PASS 且退出 0 |
| A02 | R04 | `ctx.Err()` 优先于输出超限；仅只读瞬时 `CodeTransport` 置 `Retryable=true`（写阶段严格 `false`）；仅写阶段附提交不确定提示；`slog.Warn` 记录截断 `"cause"` 与 `invalidOutput`；补齐 `GetVCP` `max` 取消与 `SetVCP` 回执不匹配负向用例 | 聚焦单测：`go test -race -count=1 -v -run 'TestLogging\|Test.*Cancel\|Test.*Receipt\|Test.*Retry' ./internal/backend/darwin`（独立只读 verifier） | 全部正/负向与日志用例 PASS 且退出 0 |
| A03 | R04 | `third_party/m1ddc/README.md` 记录编译宏与 `getBytesUsed` 尾零边界；`upstream/` 与 `SOURCE.json` 零字节改动且通过 SHA-256 核验 | 封印与静态检查：`go test -race -count=1 ./packaging/notices && go vet ./internal/backend/darwin` 与 `git diff --name-only third_party/m1ddc/` 核对（独立只读 verifier） | 全部退出 0 且仅 `third_party/m1ddc/README.md` 变更 |
## 执行记录、结果与证据
- 实际修改与实施短摘要：`main` 提交 `67f557c`（源分支 `swarm-b03-t04-c95d02c4` `8ff9e02`，board `#70`），精确修改 6 文件（+661/-201）：`internal/backend/darwin/{backend.go,runner.go,backend_test.go,runner_test.go,logging_test.go}` 与 `third_party/m1ddc/README.md`；`third_party/m1ddc/upstream/` 与 `SOURCE.json` 零字节改动。落实委托 `cmdrun.ExecRunner`（`ToolLabel: "m1ddc"`, `ForceCLocale: false`）零破坏包装、具名 VCP 常量、`GetVCP` 跳过非连续码 `max`（单测 6→5）并拒保留零值离散码（保留 `0xE9=0`）与连续码 `0/0`、`parseDisplays` 空名/`"(null)"` 规范化、`ctx.Err()` 提前至输出上限前、仅写阶段附不确定提示且严格 `Retryable=false`（含 `withoutRetry`）、`cmdrun.DarwinSummaryOptions` 与双流 `TruncateDiag(4096)`、全量 `slog.Warn` 补截断 `"cause"` 与 `invalidOutputError` 留痕、新建 `logging_test.go` 及 `README.md` 补构建契约与 `getBytesUsed` 尾零边界。
- 独立验证会话与短摘要：`b03-ver-b`（board `#73`）独立只读验收 `[PASS]`；实测 `go test -race -count=1 ./internal/backend/darwin ./internal/backend/linux ./packaging/notices` PASS（`darwin` 4.423s，`packaging/notices` 3.602s，SHA-256 封印核验通过）、定向 `-v` 单测 PASS、`go vet ./internal/backend/darwin/...` PASS、Windows `amd64` 与 Linux `amd64` `CGO_ENABLED=0` `go vet` & `go test -c -o /dev/null` 全 PASS（exit 0），`gofmt` 干净；非阻断 P2 记录：`darwin/backend.go:221-222` `GetVCP` 查 `max` 遇取消沿用既有返回 `observation, maxErr`（留待 Step 5 终审评估）；`not measured`：`golangci-lint`（本机未装，未擅自安装）、物理外接屏及 macOS `m1ddc` 硬件实机运行态。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：已按 Batch-03 文档更新锁完成同步并释放
- 验证次数与重跑/修复原因：聚焦 1 次通过；回归 1 次通过（任务 06 `#75`）；停止边界、收口与阻塞：步 2 已验收收口（无阻塞，P0=0/P1=0/P2=1 非阻断）
## 完成与归档
- 收口结论：已验收收口（Step 4 暂不归档，待 Step 5 外部终审）；迁移状态与记录：无历史来源
- 初次归档路径：未归档（Step 4 延后至 Step 5 外部终审后归档）
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-04-macOS后端m1ddc加固与构建边界文档-已完成.md
