# 20261225-全仓审计Batch03-显示器硬件后端与m1ddc-02 Windows核心DDC扫描与重试语义
- 系列标识：20261225-全仓审计Batch03-显示器硬件后端与m1ddc
- 任务编号：20261225-全仓审计Batch03-显示器硬件后端与m1ddc-02
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc](【20261225-全仓审计Batch03-显示器硬件后端与m1ddc】.md)
- 对应需求：R02
- 状态：已完成
- 实际完成时间：2026-12-25 14:00 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-02-Windows核心DDC扫描与重试语义-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：02；创建/更新时间：2026-12-25 13:09 +0800 / 2026-12-25 14:00 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：`b03-t02`（swarm worker，分支 `swarm-b03-t02-025c041a`）；独立验证者/会话：`b03-ver-a`（独立只读 verifier，board `#72`）
- 选中范围与硬停止边界：Batch-03 步 1 已完成并本地提交（`caebf32` + 格式修正 `9a40d23`，原分支提交 `ae04fea`，基线 `4601062`）；Step 4 暂不归档（延后至 Step 5 外部终审后归档）
## 目标与必要背景
覆盖 Batch-03 组 **G2**（`B03-01`、`B03-02`、`B03-05` Capabilities 日志/Reason、`B03-07`、`B03-08` Win、`B03-10` `-race` 并发单测、`B03-13`、`B03-19` `winProcedures`、`B03-20`）：
- `B03-01`：`internal/backend/windows/backend.go:197-200` `ReadInput` 仅判 `value > 65535`，未拒绝 `value == 0`（会放行预览切走后在 `previewRestore` 自拒）；`GetVCP` 仍须允许 `0`。
- `B03-02`：`internal/backend/windows/native.go:296-327,370-375,416-435` 未单屏隔离 `0xC0262581`（无 `0x6E` 从机）、`0xC0262587`（无效能力串）、`0xC0262589`（无效命令码）与空能力串 `"\x00"`（`length==1`），且 `parseNativeCapabilities` 强拒无根括号与逗号。须仅在 `nativeCapabilityFailure` 中单屏降级为 `UnavailableReason`（**勿**将 `0xC0262589` 放宽进全局 `nativeUnsupported`），并将 `native_windows.go:375` 与 `native.go:297` 的 `length < 2` 放宽至 `length < 1`。
- `B03-05`（Capabilities 出口）：`internal/backend/windows/backend.go:174-179` 失败出口缺 `slog.Warn` 且返回空 `UnavailableReason`。
- `B03-07`：`internal/backend/windows/backend.go:366,416-448` `withDevice` 全量重扫机上全部屏并逐屏打开句柄，无关屏瞬时错误会连坐目标屏；`native.go:215,265,285` 单次 `GetPhysicalMonitors` 最多调用 3 次 `targetForMonitor`。
- `B03-08`（Win）与 `B03-20`：`native.go:368`（`nativeInvalid`）与 `native.go:377-400`（`nativeError`）当前均返回 `Retryable=false`，`windows/backend.go:472-497` `transportError` 丢弃内层 `Retryable`/`Field` 且拼接 `cause.Error()` 致重复前缀；`windows/backend.go:366-372,455-470` 中 `withDevice` 与写后 `defer` 的 `monitors.close()` 由读写共用。**关键安全护栏**：`nativeInvalid` 保持 `Retryable=false`，`nativeError` 仅对真实瞬时 Win32 `CodeTransport` 置 `Retryable=true`，`withDevice`/`scanMonitors`/`transportError` 贯通 `readonly bool` 且 `readonly=false`（`SetInput`/`SetVCP`）与 `monitors.close()` **强制清除 `Retryable=false`**，防写阶段或 LG 初始化/关闭路径泄漏重试标志。
- `B03-13`：`windows/backend.go:154-161,382-384` `Capabilities` 仅当 `binding.lgEDIDHash != ""` 且 `lgEDIDHash`/`lgRoute` 与当前扫描一致时才追加 `ProtocolLGInputAlt`。
- `B03-19`（`winProcedures`）：`native_windows.go:107-126` 改 `sync.Mutex` 仅缓存成功绑定，不再永久缓存首次失败。
- `B03-10`（并发单测）：`windows/backend_test.go` 补充 `-race` 并发交错测试。
- 独立目标：完成 Windows 核心后端、DXVA2/MCCS 原生适配与核心单测加固，严守只读重试语义与零静默互退
- 交付物：更新后的 `backend.go`、`native.go`、`native_windows.go`、`backend_test.go`、`native_test.go`、`native_windows_test.go`、`logging_test.go`
- 验收：本机 `go test -race -count=1 ./internal/backend/windows` 与 Windows `amd64`/`arm64` 交叉 `go vet`/`go test -c` 全过且新增正/负向用例全部通过
- 本任务聚焦验证：在 macOS 本机执行 `go test -race -count=1 ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows`（单一指定环境与交叉编译）
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K02, K03, I01, I03
- 写入范围：`internal/backend/windows/backend.go`, `internal/backend/windows/native.go`, `internal/backend/windows/native_windows.go`, `internal/backend/windows/backend_test.go`, `internal/backend/windows/native_test.go`, `internal/backend/windows/native_windows_test.go`, `internal/backend/windows/logging_test.go`
## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：与步 1 任务 01、03 物理写集 100% 互斥（严格不触碰 `adl_*.go`、`native_lg_windows.go`、`nvidia*.go`、`nvapi_*.go`、`lg_test.go`），可并行实施
## 授权与范围
- 已批准与边界：仅限修改上述 7 个 `internal/backend/windows/` 文件；严禁触碰任务 03 负责的 `adl_abi.go`、`adl_windows_amd64.go`、`native_lg_windows.go`、`nvidia.go`、`nvapi_windows_amd64.go`、`lg_test.go`、`nvidia_test.go` 及其他包；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/backend/windows/backend.go` | 修复 `ReadInput` 拒 0（`B03-01`）、`Capabilities` 失败日志与非空 `UnavailableReason`（`B03-05`）、`scanMonitors(ctx, targetLogicalID)` 先做全量唯一性核验再过滤目标（`B03-07`）、仅只读瞬时 `CodeTransport` 置 `Retryable=true` 且写阶段严格 `false`（`B03-08`）、`LG` 能力与绑定一致性校验（`B03-13`）、`transportError` 保留 `Field`/`Retryable` 并去重复前缀（`B03-20`） | 预览自拒、无关屏连坐、误宣称 LG 可写、日志前缀重复与无法区分瞬时只读重试 | `targetLogicalID` 过滤前必须先完成全量 `logicalIDs` 唯一性检查以免漏检重复逻辑屏 |
| `internal/backend/windows/native.go` | `nativeCapabilityFailure` 单屏隔离 `0xC0262581`/`0xC0262587`/`0xC0262589` 与 `"\x00"`（`length < 1`）（`B03-02`）；`parseNativeCapabilities` 兼容无根括号与逗号；合并冗余 `targetForMonitor` 并将打开后复核放 `monitorCapabilities` 与可选 `nativeLGAPI` 块外层（`B03-07`）；`nativeError` 去重复前缀（`B03-20`） | 单屏非标准能力串阻断整机枚举且冗余调用 `QueryDisplayConfig` | 严禁把 `0xC0262589` 加入全局 `nativeUnsupported`；须保持 `TestNativeAdapterRejectsTargetChangedDuringPhysicalOpen` 通过 |
| `internal/backend/windows/native_windows.go` | `capabilities` 长度校验放宽至 `length < 1`（`B03-02`）；`winProcedures` 由 `sync.Once` 改为 `sync.Mutex` 仅缓存成功绑定（`B03-19`） | 空能力串 `"\x00"` 在 Win32 层被拒且瞬时加载失败永久固化 | `winCallbackOnce` 保留独立 `sync.Once` 避免耗尽 callback 槽位 |
| `internal/backend/windows/backend_test.go` | 补 `ReadInput` 拒 `0`、`GetVCP` 允 `0`、`LG` 绑定不一致不宣称能力、只读 `Retryable=true` vs 写阶段 `Retryable=false`、`targetLogicalID` 跳过非目标及 `-race` 并发交错测试 | 关键语义缺乏回归保护 | 低 |
| `internal/backend/windows/native_test.go` | 补能力错误码单屏隔离、`"\x00"` 与无根括号/逗号能力串解析、重复前缀消除；按合并后打开次数调整 `native_test.go:153` 断言并保留 `native_test.go:188-199` 保护 | 与 `B03-02`/`B03-07` 新行为不对齐或漏测 | 须兼容 `native_test.go:201` 既有能力拒假阳性测试 |
| `internal/backend/windows/native_windows_test.go` | 补 `capabilities` `length==1` 与 `winProcedures` 失败不缓存语义（静态或可跨平台测部分） | 缺乏 `B03-02`/`B03-19` 单测覆盖 | 仅 Windows 执行，本机须过交叉 `go test -c` |
| `internal/backend/windows/logging_test.go` | 补 `Capabilities` 失败出口 `slog.Warn` 与脱敏日志断言（`B03-05`） | 失败出口缺日志无保护 | 低 |
## 已有实现与方案
- 复用与新增：复用 `model.Error` 既有 `Retryable`/`Field` 字段与 `internal/backend/windows/backend.go:472-497` `operationError`/`transportError`；新增包内 `scanMonitors(ctx, targetLogicalID)` 供 `Enumerate`（传 `""`）与 `withDevice`（传 `binding.key.logicalID`）共用；参考 `internal/winsec/winsec_windows.go:40-64` 仅缓存成功的 `sync.Mutex` 模式改造 `winProcedures`。
## 实施步骤
1. 修改 `internal/backend/windows/backend.go`：
   - `ReadInput`（L197-200）：将 `if value > 65535` 改为 `if value == 0 || value > 65535` 返回 `CodeTransport`；保持 `GetVCP` 允许 `0`。
   - `Capabilities`（L154-179）：**先执行** `checkErr := lg.checkLGInput(ctx, monitor)`（勿因 `binding.lgEDIDHash == ""` 提前跳过，防静默吞掉 `monitor.lgIdentityErr` 中的 `Errno(5)` 等真实权限故障）；仅当 `checkErr == nil` 且（`binding.lgEDIDHash == ""` 或 `monitor.physical.lgEDIDHash != binding.lgEDIDHash || monitor.physical.lgRoute != binding.lgRoute`）时覆写 `checkErr = lgUnsupported(...)` 并跳过追加 `ProtocolLGInputAlt`。失败出口补 `slog.Warn` 并返回非空 `UnavailableReason`（无标准诊断时填具体原因）。
   - `scanMonitors(ctx, targetLogicalID, readonly)`（原 L366, L416-448）：先遍历完成全量 `logicalMonitors` 的 `logical.ID` 非空与唯一性核验，再在 `targetLogicalID != ""` 时跳过非目标逻辑屏的 `GetPhysicalMonitors`；`withDevice` 增加 `readonly bool` 参数并透传至 `scanMonitors`（`Enumerate`/`Capabilities`/`ReadInput`/`GetVCP` 传 `true`，`SetInput`/`SetVCP` 传 `false`）。
   - `transportError`/`operationError`（L472-497）与 `monitors.close()`（L455-470）：引入 `readonly bool` 参数；当 `readonly == true` 且非 `invalidOutput`/`nativeInvalid`/取消/超时/权限/不支持的真实瞬时 `CodeTransport` 时，统一按 `if readonly && code == model.CodeTransport { err.Retryable = classified == nil || classified.Retryable }` 赋值（既确保 `nativeInvalid` 与 L434 `ownershipErr` 保持 `Retryable=false`，又使未包装 `*model.Error` 的注入 `Transport` 原始传输错与 `nativeTransport` 的只读重试行为一致，`Field` 一并保留）；**当 `readonly == false` 或位于 `monitors.close()` 中时，强制返回 `Retryable = false`**（严防 `nativeError` 在写阶段、写后清理或 LG 写通路泄漏 `Retryable=true`）。若 `errors.As(cause, &classified)` 成立，外层拼接 `classified.Message` 消除重复 `code:` 前缀。
2. 修改 `internal/backend/windows/native.go` 与 `internal/backend/windows/native_windows.go`：
   - 仅在 `nativeCapabilityFailure`（`native.go:320-327`）将 `0xC0262581`、`0xC0262587`、`0xC0262589` 单屏降级为 `UnavailableReason`（**严禁**放宽 `nativeUnsupported`）；`native.go:297` 与 `native_windows.go:375` `length < 2` 放宽至 `length < 1`；`parseNativeCapabilities`（`native.go:416-435`）允许 `"\x00"`（`len==1 && data[0]==0`）并兼容无根括号与逗号分隔。
   - `native.go:215,265,285` 合并冗余 `targetForMonitor`，将单次打开后的目标复核放在 `monitorCapabilities` 与可选 `nativeLGAPI` 块**之后的外层**，且复核时除比对 `target.Path` 外一并比对 `lgRouteForTarget(afterTarget) == lgRouteForTarget(target)`。
   - `native.go:368` `nativeInvalid` 严格保持 `Retryable = false`；`native.go:377-400` `nativeError` 仅当 `code == model.CodeTransport`（真实 Win32 瞬时传输错误，排除取消/超时/权限/失联/不支持）时置 `Retryable = true`，且在 `errors.As(cause, &classified)` 时拼接 `classified.Message` 避免多层重复前缀，并在生成公共 `Message` 时私有调用 `redactWindowsSystemPath(detail)` 剥离 Windows 盘符/UNC 系统绝对路径（覆盖 `native_windows.go:155-158` `proc.Find()`），原始未脱敏 `cause` 仍传入 `model.NewError(code, msg, cause)` 保留 `errors.Is(err, syscall.Errno(126/127))`。
   - `native_windows.go:107-126` `winProcedures` 改 `sync.Mutex` 仅缓存成功绑定（`winCallbackOnce` 维持独立 `sync.Once`）。
3. 更新 `backend_test.go`、`native_test.go`（同步调 L153 并保留 L188-199 断言，新增 `probeErr` 含 `C:\Windows\System32\dxva2.dll` 包裹 `syscall.Errno(126)` 的脱敏与 `errors.Is` 断言）、`native_windows_test.go` 与 `logging_test.go`，覆盖全部正/负向与 `-race` 并发用例。
4. 停止写入并交付修改文件清单、短摘要、风险与建议验证范围。
5. 由独立只读 `verifier` 核对 `diff` 与契约，执行一次本任务聚焦验证；失败按同编号修复重测。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R02 | `ReadInput` 拒绝 `0` 返回 `CodeTransport` 且 `GetVCP` 仍允许 `0`；`Capabilities` 仅在 `lgEDIDHash` 非空且一致时追加 `ProtocolLGInputAlt` 并记录失败 `slog.Warn` | 聚焦单测：`go test -race -count=1 ./internal/backend/windows`（独立只读 verifier） | 全部用例 PASS（含 `TestWindowsBackendStructuredLoggingLevels` 及全部既有 `windows` 核心单测）且退出 0 |
| A02 | R02 | 仅 `nativeCapabilityFailure` 单屏隔离 `0xC0262581`/`0xC0262587`/`0xC0262589` 与 `"\x00"`（`SetVCP`/`GetVCP` 不误判 `0xC0262589` 为不支持）；`scanMonitors` 在跳过非目标逻辑屏前完成全量逻辑 ID 唯一性核验；`TestNativeAdapterRejectsTargetChangedDuringPhysicalOpen` 通过 | 聚焦单测：`go test -race -count=1 ./internal/backend/windows`（独立只读 verifier） | 全部用例 PASS 且退出 0 |
| A03 | R02 | `nativeInvalid` 维持 `Retryable=false`，`nativeError` 仅瞬时 `CodeTransport` 置 `Retryable=true` 且 `readonly=false`（`SetInput`/`SetVCP`）与 `monitors.close()` 强制清零 `Retryable=false`；公共 `Message` 剥离 Windows 盘符/UNC 路径且保留 `errors.Is(err, syscall.Errno(126))`；消除重复 `code:` 前缀；并发 `-race` 单测与 Windows `amd64`/`arm64` 交叉 `go vet`/`go test -c` 全过 | 聚焦单测与交叉编译：`go test -race -count=1 ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows`（独立只读 verifier） | 全部命令退出 0（Win 真机运行态标 `not measured`） |
## 执行记录、结果与证据
- 实际修改与实施短摘要：`main` 提交 `caebf32`（源分支 `swarm-b03-t02-025c041a` `ae04fea`，board `#67`）及 `9a40d23`（`gofmt native.go`，+3/-1），精确修改 7 文件（+615/-80 + `gofmt`）：`internal/backend/windows/{backend.go,native.go,native_windows.go,backend_test.go,native_test.go,native_windows_test.go,logging_test.go}`；落实 `ReadInput` 拒 `0`/`GetVCP` 允 `0`、`nativeCapabilityFailure` 单屏隔离 `0xC0262581/87/89` 与 `length<1`、`parseNativeCapabilities` 兼容 `"\x00"`/无根括号/逗号、`scanMonitors` 全量唯一性检查后按目标过滤、`targetForMonitor` 合并并外层复核 `Path`/`lgRoute`、`Capabilities` LG 绑定一致性与失败 `slog.Warn`、`readonly` 贯通重试语义（写/`monitors.close()`/`ownershipErr`/`nativeInvalid` 强制 `false`）、系统/UNC 路径脱敏（保 `\\.\`/`\\?\` 与 `errors.Is`）、去重复前缀及 `winProcedures` 仅成功缓存与 `-race` 并发单测。
- 独立验证会话与短摘要：`b03-ver-a`（board `#72`）独立只读验收 `[PASS]`；实测 `go test -race -count=1 ./internal/backend/windows` PASS（1.331s）、`go vet ./internal/backend/windows/...` PASS、Windows `amd64`/`arm64` 与 Linux `amd64` `CGO_ENABLED=0` `go vet` & `go test -c -o /dev/null` 全 PASS（exit 0）；非阻断 P2 记录：`native.go:589` `gofmt` 已在 `9a40d23` 修正，`native.go:477-513` 无根括号能力串外层分区名段未做 `nativeCapabilityEnd` 控制字符扫描（`vcp(...)` 内全校验，留待 Step 5 终审评估）；`not measured`：`golangci-lint`（本机未装，未擅自安装）、Windows 真机运行态与物理外接屏 DDC 行为。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：已按 Batch-03 文档更新锁完成同步并释放
- 验证次数与重跑/修复原因：聚焦 1 次通过（`9a40d23` 仅 `gofmt` 换行）；回归 1 次通过（任务 06 `#75`）；停止边界、收口与阻塞：步 1 已验收收口（无阻塞，P0=0/P1=0/P2=1 非阻断）
## 完成与归档
- 收口结论：已验收收口（Step 4 暂不归档，待 Step 5 外部终审）；迁移状态与记录：无历史来源
- 初次归档路径：未归档（Step 4 延后至 Step 5 外部终审后归档）
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-02-Windows核心DDC扫描与重试语义-已完成.md
