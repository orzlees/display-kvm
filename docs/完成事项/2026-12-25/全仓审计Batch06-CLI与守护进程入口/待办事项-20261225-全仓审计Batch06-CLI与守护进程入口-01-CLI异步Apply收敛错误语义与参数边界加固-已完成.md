# 20261225-全仓审计Batch06-CLI与守护进程入口-01 CLI异步Apply收敛错误语义与参数边界加固
- 系列标识：20261225-全仓审计Batch06-CLI与守护进程入口
- 任务编号：20261225-全仓审计Batch06-CLI与守护进程入口-01
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch06-CLI与守护进程入口](【20261225-全仓审计Batch06-CLI与守护进程入口】.md)
- 对应需求：R01
- 状态：已完成
- 实际完成时间：2026-12-25
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch06-CLI与守护进程入口/待办事项-20261225-全仓审计Batch06-CLI与守护进程入口-01-CLI异步Apply收敛错误语义与参数边界加固-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：01；创建/更新时间：2026-12-25 19:55 +0800 / 2026-12-25 21:13 +0800
- 系列占用主会话 ID：无；文档操作执行者：b06-archive（holder_type: document_executor）
- 实施执行者/会话：b06-t01（`8c89afd`、`c981452`）、b06-p2-fix（`aa2ce86`，Stage B P2-1/P2-2）；独立验证者/会话：b06-w1-ver（`#31`/`#35`）、b06-t04-t05-ver（`#39`）、b06-p2-ver（`#47`）
- 选中范围与硬停止边界：Batch-06 全量选中（01..05），已通过本地独立验收、Stage B 终审与末轮 P2 复验，执行 Step 5 终审归档。

## 目标与必要背景
修复 `internal/cli` 已实锤缺陷：`B06-P0-1`（`management.go:156-169,211-231`）、`B06-P1-1` CLI 侧（`calibration.go:52-58`）、`B06-P1-2`（`commands.go:97-108`）、`B06-P1-3`（`cli.go:208-214,310-318,387-393`）、`B06-P1-8` CLI 侧（`cli.go:288-300`）、`B06-P1-10` CLI 异步替身测试（`management_test.go:17-51`、`rules_test.go:161-195`、`schedules_test.go:70-135`）、`B06-P2-1`（`settings.go:21-24`、`cli.go:247-249`）、`B06-P2-3`（`settings.go:21-74`、`commands.go:213-247`）、`B06-P2-6`（`cli.go:310-325`）。
- 独立目标：完成 `internal/cli` 异步 `Apply` 只读终态轮询收敛、校准 `lg_input_alt` 读回拦截、状态降级边界、后置日志参数预初始化与哨兵错误码映射、缺子命令 `command` 字段、`config` 互斥 `--config-dir`、`parseFailure` 分类错误保留及配套负向/异步替身单测。
- 交付物：`internal/cli` 5 个生产文件与 8 个单测文件加固（按需要最小修改）。
- 验收：本任务全部验收项在本包聚焦测试与静态检查内通过，保留 `TestApplyNeverResendsSavedFailedUnknownOrInFlightCommit` 等既有防重发契约。
- 本任务聚焦验证：`go test -race -count=1 ./internal/cli && go vet ./internal/cli`（macOS arm64 单一环境）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K01, I01, I03, I04
- 写入范围：`internal/cli/cli.go`, `internal/cli/management.go`, `internal/cli/commands.go`, `internal/cli/calibration.go`, `internal/cli/settings.go`, `internal/cli/management_test.go`, `internal/cli/rules_test.go`, `internal/cli/schedules_test.go`, `internal/cli/cli_test.go`, `internal/cli/logging_test.go`, `internal/cli/calibration_test.go`, `internal/cli/status_settool_test.go`, `internal/cli/unified_settings_test.go`

## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：位于步 1，与任务 02、03 物理写集 100% 互斥，可安全并行实施；严禁触碰 `cmd/displaykvmd/**` 与 `internal/cli/switch.go`。

## 授权与范围
- 已批准与边界：仅限上述写入范围文件；严禁修改 `internal/model/**`、`internal/config/**`、`internal/settings/**`、`internal/logging/**`、`internal/client/**`、`cmd/displaykvmd/**`、`internal/cli/switch.go`、`go.mod`。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/cli/management.go` | L156-169, L211-231：新增 `awaitCommitTerminal` 在 `Apply` 返非终态后退避只读轮询 `ManagementCommitStatus`（`B06-P0-1`） | 在线 `rules/schedules/calibrate apply --confirm` 100% 假失败 | 严禁重发 `Apply`；发送前预检返非 `accepted` 时不得轮询 |
| `internal/cli/calibration.go` | L52-58：拒绝 `lg_input_alt` 搭配 `basis=="readback"` 或非空 `Observation`（`B06-P1-1`） | 非法硬件依据被接受并传入 `Prepare` | 仅拒绝 `lg_input_alt`+不可靠读回，不影响 `vcp` 或 `manual` |
| `internal/cli/commands.go` | L97-121, L213-247：`status` 仅 `CodeUnsupportedOperation` 平滑降级（`B06-P1-2`），且 `ManagementRuleRecords`（L112-121）遇非 `CodeUnsupportedOperation`/`CodeBackendUnavailable` 错误（含取消/超时）透传 `failure(recErr)` 并保留基础 `data`；`checkConfig` 拒绝 `--config-dir`（`B06-P2-3`） | 超时/不可用伪装 `ExitOK(0)`；`--config-dir` 被静默忽略 | 旧版不支持管理接口后台仍保持 `ExitOK(0)` 降级 |
| `internal/cli/cli.go` | L75-106, L208-214, L247-249, L288-325, L387-393：在 `runner` 新增 `logFlagErr *model.Error` 记录 `cliLogLevelFlag`/`cliLogDirFlag` 校验失败（`CodeInvalidConfig`，`Field: "log-level"/"log-dir"`），由 `parseFailure` 在 `flag.ErrHelp` 后优先返回（绕开标准库 `flag.Parse` `%v` 抹除错误链）；`parse(fs, args)` 副作用前触发 `ensureLogger`（`B06-P1-3`），`ensureLogger` 使用同一辅助函数覆盖 `Reconfigure`（L289-290）与 `New`（L295-298）两处 `logging.ErrUnsafePath`/`ErrInvalidConfig` 哨兵映射（`B06-P1-8`）、缺子命令返 `"event"`（`B06-P2-1`）、`parseFailure` 保留 `*model.Error`（`B06-P2-6`） | 后置非法 `--log-dir` 抹除已落盘回执、非法日志参数误落 `CodeInvalidRequest`、前置+后置组合 `Reconfigure` 路径错误码与退出码失真 | 未显式传 `--log-level`/`--log-dir` 时仍零文件创建 |
| `internal/cli/settings.go` | L21-74：缺子命令返 `"config"`（`B06-P2-1`）；离线 `config new/set-tool` 拒绝 `--config-dir`（`B06-P2-3`） | JSON `command` 与其余子命令不一致、忽略误传参数 | 低风险 |
| `internal/cli/{management,rules,schedules,cli,logging,calibration,status_settool,unified_settings}_test.go` | 异步 `Apply` 替身改为两步演进并补全部正/负向边界单测（`B06-P1-10`） | 异步回归再次被同步替身掩盖 | 仅使用确定性通道/可控短退避，避免脆性睡眠 |

## 已有实现与方案
- 复用与新增：参照 `internal/client/client.go:265-320`（`settleHistoryAction`）的退避只读轮询与终态判定模式实现 `awaitCommitTerminal`（因 `cli.Client` 为接口不包含 `HistoryUndo` 私有方法，在 `internal/cli/management.go` 内复用 `managementCall` + `reconnectCommitQuery`）；直接消费 `internal/logging/config.go:44,47` 导出哨兵 `ErrUnsafePath`/`ErrInvalidConfig`；参考 `internal/cli/loginstart.go:40-42` 的 `--config-dir` 互斥校验。

## 实施步骤
1. 在 `internal/cli/management.go` 实现 `awaitCommitTerminal`（`K01`），仅在 `Apply` 返回非终态时退避只读轮询，中断/超时保留最后已知 `CommitStatus` 与原 `CommitID`；确保 `Apply` 发送前预检仍单次返回不轮询。
2. 在 `internal/cli/calibration.go` 拒绝 `lg_input_alt` + `basis=="readback"` 或非空 `Observation`。
3. 在 `internal/cli/commands.go` 修正 `status` 降级条件为 `model.CodeOf(snapErr) == model.CodeUnsupportedOperation`（保留基础 `result.data`），在 `ManagementRuleRecords`（L112-121）遇 `recErr != nil && model.CodeOf(recErr) != model.CodeUnsupportedOperation && model.CodeOf(recErr) != model.CodeBackendUnavailable`（或 `ctx.Err() != nil`）时返回含基础 `data` 的 `failure(recErr)`，并在 `checkConfig` 校验 `r.directory != ""`。
4. 在 `internal/cli/cli.go` 与 `internal/cli/settings.go` 完成日志参数预初始化与边界修复：在 `runner` 新增 `logFlagErr *model.Error`，`cliLogLevelFlag.Set` 与 `cliLogDirFlag.Set` 校验失败时构造并保存 `model.NewError(model.CodeInvalidConfig, ...)`（`Field` 设为 `"log-level"`/`"log-dir"`）；在 `cli.go:310-318` 的 `parse(fs, args)` 完成 `fs.Parse(args)` 与无多余位置参数校验后，通过 `fs.Lookup("log-dir")` 提取 `cliLogDirFlag.r` 并调用 `r.ensureLogger()`（`parseFailure` 仅在 `errors.Is(err, flag.ErrHelp)` 之后优先返回 `failure(r.logFlagErr)`，随后透传 `*model.Error`，绕开标准库 `flag.Parse` `%v` 抹链），零扩文件覆盖全部 12 个命令文件（含 `loginstart.go:35`）且严守 `flag`/`--` 边界与两级 JSON `Envelope.Command`；在 `ensureLogger` 中抽取同一包内辅助函数覆盖 `r.logManager.Reconfigure`（L289-290）与 `logging.New`（L295-298）两处哨兵错误码映射（`ErrUnsafePath`/`os.ErrPermission` → `CodePermissionDenied`、`ErrInvalidConfig` → `CodeInvalidConfig`、其余 `CodeIO`），确保前置+后置组合参数同样精准分类；同时修复缺子命令 `command` 字段、`config` 互斥 `--config-dir`。
5. 修正 `management_test.go`、`rules_test.go`、`schedules_test.go` 替身改为模拟 `CommitApplying -> CommitApplied`，并补充全部负向边界单测。
6. 停止写入并交付修改文件清单、短摘要与自查结果。
7. 独立只读 `verifier` 核对 `diff` 与契约并执行本任务聚焦验证；失败按同编号修复重测。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R01 | `rules/schedules/calibrate apply --confirm` 遇 `CommitApplying`（第 3 次 `CommitStatus` 返 `CommitApplied`）返回 `ExitOK(0)`、`ok==true`、`Apply` 仅调用 1 次；负向：`CommitApplying` 轮询超时/断连保留原 `CommitID` 与最后已知状态且绝不重发 `Apply`；发送前预检返 `CommitApplying` 仍单次返回不轮询 | 单元测试（`go test -race -count=1 ./internal/cli`） | 退出码 0，用例全部 PASS |
| A02 | R01 | `calibrate begin` 收到 `lg_input_alt` 搭配 `basis=="readback"` 或非空 `Observation` 返回非零失败 | 单元测试（`go test -race -count=1 ./internal/cli`） | 退出码 0，负向用例 PASS |
| A03 | R01 | `status` 注入 `CodeUnsupportedOperation` 保持 `ExitOK(0)` 平滑降级；负向：注入 `CodeTimeout` 返 `ExitTimeout(124)`、注入 `CodeBackendUnavailable` 返 `ExitFailure(1)` 且保留基础 `data`；`ManagementRuleRecords` 遇超时/取消亦返回含基础 `data` 的对应非零退出码 | 单元测试（`go test -race -count=1 ./internal/cli`） | 退出码 0，断言全部 PASS |
| A04 | R01 | 离线 `config new --file <tmp> --log-dir <symlink_or_unsafe>` 与 `startup configure --config <cfg> --log-dir <symlink_or_unsafe>`（后置 `--log-dir`）及前置合法 `--log-level info` + 后置不安全 `--log-dir <symlink_or_unsafe>`（命中 `Reconfigure`）均在写磁盘/登录项前即失败返回 `CodePermissionDenied`/`ExitFailure(1)`、保留精确两级 JSON `command`（`"config new"`/`"startup configure"`）且 `<tmp>` 不存在；前置及后置 `--log-level verbose` 与 `--log-dir "   "` 均返 `ExitUsage(2)`、`error.code == "invalid_config"`、`error.field` 为 `"log-level"`/`"log-dir"` 且 `<tmp>` 不存在 | 单元测试（`go test -race -count=1 ./internal/cli`） | 退出码 0，无半边落盘副作用 |
| A05 | R01 | 缺子命令 `--json config` / `--json event` 的 `command` 为 `"config"` / `"event"`；`--config-dir DIR config check/new/set-tool` 返回 `ExitUsage(2)`；多余位置参数保留 `"命令不接受额外的位置参数"` 文案 | 单元测试 + 静态检查（`go test -race -count=1 ./internal/cli && go vet ./internal/cli`） | 退出码 0，0 告警 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：`b06-t01` 完成主提交 `8c89afd`（13 文件 `+584/-35`，落地 `K01` `awaitCommitTerminal`、`lg_input_alt+readback` 拦截、`status` 降级收敛、`logFlagErr`+`parse` 副作用前预初始化与 `classifyCLILogError`、缺子命令 `command`、`config` 拒 `--config-dir`、`parseFailure` 保留错误与异步替身/边界单测）及回归修复 `c981452`（2 文件 `+22/-3`，移除在线 `event emit` 误插的 `--config-dir` 拒绝并补 `TestEmitAllowsAndForwardsConfigDir`）；`b06-p2-fix` 完成末轮 Stage B P2 提交 `aa2ce86` 中的 `P2-1`（`internal/cli/commands.go` 跨重载 `expected_generation` 平滑降级忽略 `LastRecord` 及 `status_settool_test.go` 3 组新用例）与 `P2-2`（`internal/cli/cli.go` `cliLogDirFlag.Set` 前置 `!filepath.IsAbs` 校验与 `finish()` `r.logFlagErr == nil` 守卫及 `logging_test.go` 零临时日志断言）。
- 独立验证会话与短摘要：`b06-w1-ver` `#31` 首验检出 `event emit` 误拒 `--config-dir` P1 回归，修复合入 `c981452` 后 `#35` `[PASS]`（`gofmt -l` exit 0、`go vet ./internal/cli` exit 0 `0.282s`、`go test -race -count=1 ./internal/cli` exit 0 `1.992s`）；`b06-t04-t05-ver` `#39` 整批回归与 30x `-race` `[PASS]`；`b06-p2-ver` `#47` `[PASS]` 复验 `aa2ce86`（`unix-go-test.sh --mode macos --race` exit 0 `36s`，其中 `internal/cli` `2.291s`，三平台 `CGO_ENABLED=0` 交叉 `go vet`/`go test -c` 全 exit 0）。未测项（`not measured`）：`golangci-lint`（未安装）、Windows/Linux 真机运行态。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：聚焦 2 次（首验 `#31` 检出 `event emit` 回归 → 修复 `c981452` 复验 `#35` `[PASS]`）；Stage B 末轮 P2 复验 1 次（`aa2ce86` `#47` `[PASS]`）；停止边界、收口与阻塞：已收口通过

## 完成与归档
- 收口结论：已完成（已通过 Stage B 终审与末轮 P2 复验）；迁移状态与记录：由 Step 5 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch06-CLI与守护进程入口/待办事项-20261225-全仓审计Batch06-CLI与守护进程入口-01-CLI异步Apply收敛错误语义与参数边界加固-已完成.md
