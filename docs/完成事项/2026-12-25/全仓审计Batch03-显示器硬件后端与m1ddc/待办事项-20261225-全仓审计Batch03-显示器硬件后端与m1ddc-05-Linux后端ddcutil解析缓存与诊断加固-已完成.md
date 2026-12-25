# 20261225-全仓审计Batch03-显示器硬件后端与m1ddc-05 Linux后端ddcutil解析缓存与诊断加固
- 系列标识：20261225-全仓审计Batch03-显示器硬件后端与m1ddc
- 任务编号：20261225-全仓审计Batch03-显示器硬件后端与m1ddc-05
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc](【20261225-全仓审计Batch03-显示器硬件后端与m1ddc】.md)
- 对应需求：R05
- 状态：已完成
- 实际完成时间：2026-12-25 14:00 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-05-Linux后端ddcutil解析缓存与诊断加固-已完成.md
- 步号：2
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：05；创建/更新时间：2026-12-25 13:09 +0800 / 2026-12-25 14:00 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：`b03-t05`（swarm worker，分支 `swarm-b03-t05-917ad188`）；独立验证者/会话：`b03-ver-b`（独立只读 verifier，board `#73`）
- 选中范围与硬停止边界：Batch-03 步 2 已完成并本地提交（`a32c892`，原分支提交 `b744c5d`，基线 `4601062`）；Step 4 暂不归档（延后至 Step 5 外部终审后归档）
## 目标与必要背景
覆盖 Batch-03 组 **G5**（`B03-06`、`B03-08` linux、`B03-09` linux、`B03-10` linux 日志单测、`B03-11` linux、`B03-14` linux、`B03-17`、`B03-21`、`B03-22` linux、`B03-23` linux、`B03-24` linux）：
- `B03-06`：`linux/parse.go:129-136` 空型号段打断整机枚举；`parse.go:204-214` 对 `C` 格式 `maximum == 0` 返回非 nil `*MaxValue == 0`；`parse.go:203-230` 未支持 7 字段 `CNC x<mh> x<ml> x<sh> x<sl>`。
- `B03-17`：`linux/backend.go:88-98` 每次 `Enumerate` 均派生 `--version`；需仅在 `os.Stat(b.toolPath)` 成功且为常规文件时按 `(toolPath, ModTime, Size)` 缓存（兼容 `linux/backend_test.go:63,336` 夹具路径）。
- `B03-21`：`linux/backend.go:246` `permissionDiagnostic` 硬编码双空格 `\.  Error = ` 且未覆盖 `--bus` 读写时 `Error opening /dev/i2c-N: Permission denied`。
- `B03-24`（linux）：`linux/backend.go:132,156,186,213` 4 处手写 `strings.TrimPrefix(..., "i2c-")` 抽 `busFromBackendID`。
- `B03-08`/`B03-09`/`B03-11`/`B03-14`/`B03-23`（linux）：接入 `internal/backend/cmdrun`（`ForceCLocale: true`，保留原导出类型零破坏），区分读写操作（仅写阶段附提交不确定提示且严格 `Retryable=false`，仅只读瞬时 `CodeTransport` 置 `Retryable=true`），补路径脱敏摘要、`slog.Warn` `"cause"`（截断至 `4096B`）与 `invalidOutput` 日志。
- `B03-22`/`B03-10`（linux）：补 `SetVCP` 非空 `stdout` 负向用例与新建 `linux/logging_test.go`。
- 独立目标：完成 Linux `ddcutil` 后端解析、版本缓存、权限诊断、统一总线校验、接入 `cmdrun` 与日志/负向单测加固
- 交付物：更新后的 `linux/backend.go`、`linux/parse.go`、`linux/runner.go`、`linux/backend_test.go`、`linux/parse_test.go`、`linux/runner_test.go` 及新建的 `linux/logging_test.go`
- 验收：`go test -race -count=1 ./internal/backend/linux` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet`/`go test -c` 全过
- 本任务聚焦验证：在 macOS 本机执行 `go test -race -count=1 ./internal/backend/linux && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/linux && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/linux`（单一指定环境与交叉编译）
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K01, K02, I01, I03
- 写入范围：`internal/backend/linux/backend.go`, `internal/backend/linux/parse.go`, `internal/backend/linux/runner.go`, `internal/backend/linux/backend_test.go`, `internal/backend/linux/parse_test.go`, `internal/backend/linux/runner_test.go`, `internal/backend/linux/logging_test.go`
## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc-01](待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-01-公共子进程限流与诊断共享包-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：须待步 1 任务 01（`internal/backend/cmdrun`）完成后执行；与步 2 任务 04 物理写集 100% 互斥，可并行实施
## 授权与范围
- 已批准与边界：仅限修改上述 7 个 `internal/backend/linux/` 文件；严禁触碰 `internal/backend/darwin/`、`internal/backend/windows/`、`internal/backend/cmdrun/`、`go.mod`、`third_party/m1ddc/`；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/backend/linux/backend.go` | `os.Stat` 保护的 `--version` 缓存（`B03-17`）、`permissionDiagnostic` 放宽空格并覆盖 `--bus`（`B03-21`）、`busFromBackendID` 统一校验（`B03-24`）、读写区分提示与只读 `Retryable`（`B03-08`/`14`）、`cmdrun` 路径脱敏摘要与 `slog.Warn` `"cause"`/`invalidOutput` 日志（`B03-09`/`11`） | 重复派生 `--version`、权限错漏判为传输错、只读无重试标记、日志缺根因 | 夹具路径 `os.Stat` 失败必须自然回退执行 `--version` 以保既有测试 |
| `internal/backend/linux/parse.go` | 在 `finish()`（L52-77）完成空型号回退总线名（兼容 `Monitor` 早于 `I2C bus` 字段顺序）、`C` 格式仅 `maximum>0` 置 `MaxValue`、支持 7 字段 `CNC`（`B03-06`）；`invalidOutput` 接入 `cmdrun.TruncateDiag`（`B03-11`） | 空名显示器打断枚举、`MaxValue=0` 不一致、CNC 解析失败与日志膨胀 | 保留 3 段冒号与 3 位大写厂商码校验 |
| `internal/backend/linux/runner.go` | 委托 `internal/backend/cmdrun.ExecRunner`（`ForceCLocale: true`, `ToolLabel: "ddcutil"`）并保留原导出签名零破坏包装（`B03-23`） | 继续维护重复执行器实现 | 保持 `LC_ALL=C`/`LANG=C` 与公开签名 100% 兼容 |
| `internal/backend/linux/backend_test.go` | 补 `SetVCP` 非空 `stdout`（`B03-22`）、真实临时文件 `--version` 缓存命中与变更失效、单/多空格与 `--bus` 权限识别、读写提示与 `Retryable` 区分、`busFromBackendID` 非法 ID 拒绝 | 缺乏关键正/负向回归防护 | 兼容 L63、L336 夹具路径调用次数断言 |
| `internal/backend/linux/parse_test.go` | 补空型号回退（含 `Monitor` 早于 `I2C bus` 顺序）、`C` 格式 `max=0` -> `MaxValue==nil`、7 字段 `CNC` 解析及异常 `CNC` 拒绝 | 解析边界无保护 | 低 |
| `internal/backend/linux/runner_test.go` | 验证委托 `cmdrun` 后的 `LC_ALL=C`/`LANG=C`、输出上限与 `ctx.Err()` 兼容行为；移除/改写 L186-209 直接引用未导出 `commandCapture`/`captureWriter` 的白盒用例（该并发精确预算断言已由 `cmdrun/runner_test.go` 承接） | 删除重复 `commandCapture` 后 `linux/runner_test.go` 编译失败 | 低 |
| `internal/backend/linux/logging_test.go`（新建） | 断言 `slog.Warn` 含截断 `"cause"`、`invalidOutput` 出口留痕与公共消息路径脱敏（`B03-09`/`10`/`11`） | 日志回归缺防护 | 低 |
## 已有实现与方案
- 复用与新增：复用 `internal/backend/cmdrun` 公共 `ExecRunner`（`ForceCLocale: true`）与诊断工具（`TruncateDiag`、`SummarizeCommandError`）；`linux/backend.go` 内置并发安全（`sync.Mutex`）的 `(toolPath, modTime, size)` 版本缓存与 `busFromBackendID` 校验函数。
## 实施步骤
1. 修改 `internal/backend/linux/runner.go`：接入 `cmdrun.ExecRunner`（`ToolLabel: "ddcutil"`, `ForceCLocale: true`），保留全部原导出符号与语义不变。
2. 修改 `internal/backend/linux/parse.go`：
   - `parseDisplays`（L52-77, L129-136）：允许 `Monitor` 型号段为空，并在 `finish()` 闭包（L52-77）中当 `block.name == ""` 时回退 `strings.TrimPrefix(block.bus, "/dev/")`（兼容 `Monitor` 早于 `I2C bus` 出现的字段顺序）；保留 3 段冒号与 3 位大写厂商码校验。
   - `parseVCP`（L203-230）：`C` 格式仅在 `maximum > 0` 时设置 `MaxValue`；新增 7 字段 `CNC`（`VCP <HEX> CNC x<mh> x<ml> x<sh> x<sl>`）解析——**`mh/ml/sh/sl` 逐项按单字节正则 `^x([0-9a-fA-F]{1,2})$`（`uint8`）校验（禁复用 L20 的 4 位 `inputValue`）**，计算 `Value = uint16(sh)<<8 | uint16(sl)` 且**强制保持 `MaxValue = nil`**（含 `mh/ml` 为 `xff xff` 场景），拒绝非法十六进制、超单字节（如 `x100`）与错误字段数。
   - `invalidOutput`（L248-254）：**仅在 `fmt.Errorf("... %w", ..., cause)` 之前对 `output.Stdout`/`output.Stderr` 调 `cmdrun.TruncateDiag(4096)`**，严禁截断重建 `cause` 破坏 `%w` 错误链。
3. 修改 `internal/backend/linux/backend.go`：
   - 增加 `sync.Mutex` 保护的 `--version` 缓存，仅当 `os.Stat(b.toolPath)` 成功且 `info.Mode().IsRegular()` 时按 `(toolPath, info.ModTime(), info.Size())` 命中，且**仅在 `checkDDCUtilVersion(version.Stdout) == nil` 后写入缓存**（避免异常瞬态输出被误缓存）；stat 失败回退正常执行 `--version`。
   - 新增 `busFromBackendID(backendID string) (string, error)` 统一校验 `"i2c-"` 前缀与合法十进制总线号，替换 L132、L156、L186、L213 四处手写 `TrimPrefix`（**必须保持在 `validateDevice` 之后调用**，兼容 `linux/backend_test.go:144-146` `TestBackendRejectsStaleOrInjectedDeviceWithoutWrite` 向 `SetInput` 传入 `"i2c-7;rm -rf /"` 期望 `CodeNotFound` 的既有断言）。
   - 放宽 `permissionDiagnostic`（L246）为 `\.\s+Error\s*=` 并补充匹配 `/dev/i2c-[0-9]+.*\b(EACCES|EPERM|Permission denied|Operation not permitted)\b`。
   - `SetInput`（L153-155）与 `SetVCP`（L210-212）：新增包内 `withoutRetry(err)`，在写前 `validateDevice` 失败返回时克隆 `*model.Error` 并强制置 `Retryable = false`（保留 `Field` 与 `errors.Unwrap` 原链）。
   - `run`（L250-305）：区分读写操作，仅写阶段（**含 L261 `ctx.Err() != nil` 取消分支与 L304**）附加“提交结果可能不确定 / 命令错误不能证明输入切换未发送”类提示且严格 `Retryable=false`，仅只读阶段真实瞬时 `CodeTransport` 置 `Retryable=true`；公共 `Message` 接入 `cmdrun.SummarizeCommandError`（传 `cmdrun.LinuxSummaryOptions`）；**在 `fmt.Errorf("... %w", ..., err)` 之前仅对 `output.Stdout`/`output.Stderr` 调 `cmdrun.TruncateDiag(4096)`**，保 `%w` 错误链与 `linux/backend_test.go:235-241` `errors.Is` 断言。
   - 全部 `slog.Warn` 补 `"cause", cmdrun.TruncateDiag(...)`（仅格式化日志字段）并补 `invalidOutput` 出口 `slog.Warn`。
4. 更新 `linux/backend_test.go`（补 `detect --brief` 瞬时失败下 `Enumerate`/`ReadInput`/`GetVCP` `Retryable==true` 而 `SetInput`/`SetVCP` `Retryable==false` 且 `errors.Is` 成立、`ctx.Err()` 只读分支不含 `"提交结果可能不确定"`、直接针对 `busFromBackendID` 的非法 ID 单测并保留 L144-146 `CodeNotFound` 断言）、`linux/parse_test.go`（补 `CNC` `xff xff` -> `MaxValue==nil` 及拒绝 `x100`）、`linux/runner_test.go`（移除或改写 L186-209 对未导出 `commandCapture`/`captureWriter` 的直接依赖，防止委托 `cmdrun` 删除重复类型后编译失败）并新建 `linux/logging_test.go`。
5. 停止写入并交付修改文件清单、短摘要、风险与建议验证范围。
6. 由独立只读 `verifier` 核对 `diff` 与契约，执行一次本任务聚焦验证；失败按同编号修复重测。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R05 | `parseDisplays` 空型号回退总线名；`parseVCP` `C` 格式 `maximum==0` 返回 `MaxValue==nil`，7 字段 `CNC` 逐字节校验（拒 `x100`）、`Value=sh<<8\|sl` 且强制 `MaxValue==nil`（含 `xff xff`）；`busFromBackendID` 拒绝非法 ID | 聚焦单测：`go test -race -count=1 ./internal/backend/linux`（独立只读 verifier） | 全部用例 PASS 且退出 0 |
| A02 | R05 | `--version` 缓存在常规文件 stat 成功时命中、文件变动失效、夹具路径 stat 失败回退（既有 L63/L336 断言仍通过）；`permissionDiagnostic` 兼容单/多空格与 `--bus` 权限错；仅只读瞬时 `CodeTransport` 置 `Retryable=true`（写阶段含写前 `validateDevice` 严格 `false` 且保留 `errors.Is`）；只读 `ctx.Err()` 不含 `"提交结果可能不确定"`；补齐 `SetVCP` 非空 `stdout` 负向用例与 `logging_test.go` | 聚焦单测：`go test -race -count=1 -v -run 'TestLogging\|Test.*Permission\|Test.*Version\|Test.*SetVCP\|Test.*Retry' ./internal/backend/linux`（独立只读 verifier） | 全部正/负向与日志用例 PASS 且退出 0 |
| A03 | R05 | Linux `amd64` 交叉静态检查与测试编译通过，且未越界改动其他后端或 `go.mod` | 静态检查：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/linux && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/linux`（独立只读 verifier） | 两条命令退出 0（Linux 真机运行态标 `not measured`） |
## 执行记录、结果与证据
- 实际修改与实施短摘要：`main` 提交 `a32c892`（源分支 `swarm-b03-t05-917ad188` `b744c5d`，board `#69`），精确修改 7 文件（+650/-145）：`internal/backend/linux/{backend.go,parse.go,runner.go,backend_test.go,parse_test.go,runner_test.go,logging_test.go}`；落实委托 `cmdrun.ExecRunner`（`ToolLabel: "ddcutil"`, `ForceCLocale: true`）零破坏包装并移除私有 `commandCapture`/`captureWriter` 白盒单测、`parseDisplays` 空型号在 `finish()` 回退总线名、`parseVCP` `C` 格式 `maximum==0 -> MaxValue=nil` 及 7 字段 `CNC` 单字节校验（`MaxValue=nil`，拒 `x100`）、`sync.Mutex` 保护的 `versionCache`（仅常规文件 stat 成功且校验通过后写入）、`busFromBackendID` 替换 4 处 `TrimPrefix`（保持 `validateDevice` 之后）、`permissionDiagnostic` 放宽空格与 `/dev/i2c-N` 权限识别、`withoutRetry` 与写阶段不确定提示（含 `ctx.Err()`）、`cmdrun.LinuxSummaryOptions`、双流 `TruncateDiag(4096)` 保 `%w` 链、新建 `logging_test.go`。
- 独立验证会话与短摘要：`b03-ver-b`（board `#73`）独立只读验收 `[PASS]`；实测 `go test -race -count=1 ./internal/backend/linux` PASS（5.443s）、定向 `-v` 单测 PASS、`go vet ./internal/backend/linux/...` PASS、Windows `amd64` 与 Linux `amd64` `CGO_ENABLED=0` `go vet` & `go test -c -o /dev/null` 全 PASS（exit 0），`gofmt` 干净；非阻断 P2 记录：`linux/backend.go:136-138` 与 `parse.go:279` 在 `Enumerate` 解析格式错误时各记 1 条 `slog.Warn`（无语义影响，留待 Step 5 终审评估）；`not measured`：`golangci-lint`（本机未装，未擅自安装）、Linux 真机 `ddcutil` 与物理外接屏 I2C 运行态。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：已按 Batch-03 文档更新锁完成同步并释放
- 验证次数与重跑/修复原因：聚焦 1 次通过；回归 1 次通过（任务 06 `#75`）；停止边界、收口与阻塞：步 2 已验收收口（无阻塞，P0=0/P1=0/P2=1 非阻断）
## 完成与归档
- 收口结论：已验收收口（Step 4 暂不归档，待 Step 5 外部终审）；迁移状态与记录：无历史来源
- 初次归档路径：未归档（Step 4 延后至 Step 5 外部终审后归档）
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-05-Linux后端ddcutil解析缓存与诊断加固-已完成.md
