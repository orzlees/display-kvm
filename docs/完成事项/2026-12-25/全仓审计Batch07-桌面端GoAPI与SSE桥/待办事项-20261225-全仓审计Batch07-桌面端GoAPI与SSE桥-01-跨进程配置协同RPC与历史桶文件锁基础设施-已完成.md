# 20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01 跨进程配置协同RPC与历史桶文件锁基础设施
- 系列标识：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥
- 任务编号：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01
- 任务类型：实施任务
- 总计划：[【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】](【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】.md)
- 对应需求：R01
- 状态：已完成
- 实际完成时间：2026-12-25
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01-跨进程配置协同RPC与历史桶文件锁基础设施-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：01；创建/更新时间：2026-12-25 21:40 +0800 / 2026-12-25 22:58 +0800
- 系列占用主会话 ID：无；文档操作执行者：b07-archive（holder_type: document_executor）
- 实施执行者/会话：b07-t01（`9720de9`）、b07-sb-fix（`321ea0d`，Stage B R1 P2-3 `history_windows.go`）；独立验证者/会话：b07-w1-ver（`#112`）、b07-w2-t06-ver（`#120`/`#124`）、b07-sb-ver（`#132`）
- 选中范围与硬停止边界：Batch-07 全量选中（01..06），已通过本地独立验收、Stage B R2 Carbon 终审（`P0=0, P1=0, P2=0`）与 `b07-sb-ver` `#132` `[PASS]` 复验，执行 Step 5 终审归档。

## 目标与必要背景
经源码核实（`internal/settings/store.go:41-49`、`cmd/displaykvmd/main.go:138-145`、`cmd/displaykvmd/settings.go:84-103`、`runtime_history.go:210-222`），`displaykvmd` 启动即全生命周期排他持有 `settings.json` 的 `settings.Writer` 文件锁并一次性绑定 `activeRuntime` 工具路径，尚未提供更新 `Document.Desktop`/`Runtime` 的管理 IPC 动作（`B07A-P0-1`/`B07B-P0-1`）；`internal/settings.HistoryStore` 仅有进程内 `sync.Mutex`，跨进程共用历史桶存在竞态（`B07A-P1-4` + Batch-06 移交）；`cmd/displaykvmd/{runtime_preview,runtime_management}.go` 的瞬态互斥 `CodeBackendUnavailable` 未置 `Retryable=true`；且 `desktop/app/management.go` 的 `DevicesSnapshot()` 无法区分“未连接”与“已连接但枚举为 `0` 台显示器”。本任务建立受控、零第三方依赖、100% 向后兼容的底层基础设施。

- 独立目标：完成 `ManagementSettingsSet` 全链路实现（含在线 `Runtime` 变更强校 `ValidateForService == activeRuntime`）、`HistoryStore` 非阻塞退避跨进程桶锁（只读 `create=false` 零建文件）、`cmd/displaykvmd` 瞬态互斥 `Retryable=true`、`desktop/app` `DevicesSnapshotState()` 及正向与并发负向聚焦单测。
- 交付物：`internal/model/management.go`、`cmd/displaykvmd/{settings,runtime_management,runtime_preview}.go`、`desktop/app/management.go`、`internal/settings/history*.go` 及对应 4 份聚焦测试文件。
- 验收：`ManagementSettingsSet` 两层校验与在线 `Runtime` 异路径拒绝/等价放行、历史快照/裁剪矩阵、`HistoryStore` 跨进程非阻塞退避锁（含只读零创建与取消响应）、瞬态互斥 `Retryable=true`、`Service.UpdateSettings` 与 `DevicesSnapshotState()` 全部在 `-race` 单测与 `go vet` 下通过，零破坏既有动作与公开签名。
- 本任务聚焦验证：`go test -race -count=1 ./internal/model ./internal/settings ./cmd/displaykvmd`、`go vet ./internal/model ./internal/settings ./cmd/displaykvmd`、`GOOS=windows GOARCH=amd64 go vet ./internal/settings` 与 `cd desktop && go test -race -count=1 ./app && go vet ./app`（macOS arm64 单一环境）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K01, K02, K04, I01, I02, I04
- 写入范围：`internal/model/management.go`, `internal/model/contracts_test.go`, `internal/settings/history.go`, `internal/settings/history_unix.go`, `internal/settings/history_windows.go`, `internal/settings/history_unsupported.go`, `internal/settings/history_test.go`, `cmd/displaykvmd/settings.go`, `cmd/displaykvmd/runtime_management.go`, `cmd/displaykvmd/runtime_preview.go`, `cmd/displaykvmd/settings_product_test.go`, `desktop/app/management.go`, `desktop/app/management_test.go`

## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：位于步 1，仅触碰 `internal/model`、`internal/settings`、`cmd/displaykvmd`、`desktop/app`，与步 1 同行任务 02（仅改 `desktop/api`）写集 100% 物理互斥，可并行执行。

## 授权与范围
- 已批准与边界：仅在获得 Batch-07 双门禁放行且被选做后修改下表 13 个文件；严禁修改 `desktop/api/**`、`internal/winsec/**`、`internal/settings/store.go`、`internal/settings/lock_*.go`、`go.mod`、`desktop/go.mod`、`desktop/go.sum`；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/model/management.go` | 声明 `ManagementSettingsSet` 动作、JSON 4 字段同形 `ManagementHotkeyBinding`、`ManagementSettingsUpdateRequest`（线协议/语法校验）与 `ManagementSettingsUpdateResult` | 在线无法经 IPC 更新 `Desktop`/`Runtime` 配置 | 仅纯增量新动作，不影响既有动作校验与序列化 |
| `internal/model/contracts_test.go` | 补齐 `ManagementSettingsSet` 正/负向契约单测（空补丁拒绝、非法主题/语言/步数/热键/路径拒绝、合法组合与热键 4 字段 JSON 往返通过） | 线协议边界缺乏回归保护 | 无 |
| `internal/settings/history.go`, `internal/settings/history_unix.go`, `internal/settings/history_windows.go`, `internal/settings/history_unsupported.go` | 实现非阻塞退避 `.history.lock` 跨进程排他锁（Unix `LOCK_EX\|LOCK_NB`、Windows 复用 `pinWindowsHistoryDirectories` + `historyWindowsTempFileACLPolicy` + `winsec.TryLockFileExclusive`，禁调 `checkSettingsLock`），写方法 `create=true`（`ctx` 上限 `3s`），只读方法 `create=false`（内置 `2s` 超时且零创建目录/锁文件），孤儿清扫仅清 `*.json` | 跨进程 `index.json` 覆写竞态、Unix 阻塞无视 `ctx.Done()`、只读路径污染只读介质、Windows 复用 `settings-locks` 报错 | 须确保零修改封板 `internal/winsec` 且 Win/Linux/macOS 交叉检查全过 |
| `internal/settings/history_test.go` | 新增双 `HistoryStore` 实例并发写/读/删 `-race` 单测、只读无锁桶零创建 `.history.lock` 断言、已取消 `ctx` `<50ms` 快速返回断言与锁文件防误删断言 | 无法验证跨进程历史锁真实互斥与只读无写盘边界 | 无 |
| `cmd/displaykvmd/settings.go`, `cmd/displaykvmd/runtime_management.go`, `cmd/displaykvmd/runtime_preview.go` | 路由并实现 `updateSettings`（`settingsMu` 内应用补丁、`candidateDoc.Validate()`、检测 `Runtime` 变更且 `toolResolver` 非零时强校 `ValidateForService(toolResolver) == activeRuntime` 拒绝异路径/不存在路径、按显式字段 `Language`/`Theme`/`!slices.EqualFunc(Hotkeys, ...)`（含 `nil` vs `[]` 等价及 `Action.DisplayIDs` 切片比较）/`Runtime` 判定真实内容变更并用 `EffectiveHistoryMaxSteps()` 单独判步数变更以防幂等或空切片误写快照）；并在 `runtime_preview.go`（L50 已有活动预览、L162 `ensureNoActivePreview`）与 `runtime_management.go`（L200 `m.applying`）瞬态互斥点显式置 `Retryable = true` | 后台无法承接在线保存、幂等重试或 `nil` vs `[]` 挤占历史步数配额、在线改异 `Runtime` 致 `reload()` 自杀与在线回退瘫痪、前端靠中文文案猜 `409` 易误伤 `503` 契约 | 非瞬态 `CodeBackendUnavailable`（如 `runtime_preview.go:45` 关停、L206 运行代更换）保持 `Retryable=false`；严守 `settingsMu` 不反向获取 `m.mu` |
| `cmd/displaykvmd/settings_product_test.go` | 补齐真实 `settings.Writer` 锁下 `ManagementSettingsSet` 正向保存、幂等无差异请求不写重复快照、仅改步数不写快照仅裁剪、组合改写先快照后裁剪、在线等价 `activeRuntime` 放行 `200`、在线异路径/不存在路径拒 `CodeInvalidConfig` 且后续 `history/undo` 与 `reload()` 100% 正常、热键非法引用拒绝与落盘失败回滚单测 | 后台协同保存、幂等去重与 `activeRuntime` 守卫缺少端到端测试 | 无 |
| `desktop/app/management.go`, `desktop/app/management_test.go` | 暴露 `(*Service).UpdateSettings(ctx, req)` 与 `(*Service).DevicesSnapshotState() ([]model.Device, bool)`（保留 `DevicesSnapshot()` 签名零破坏），补齐正/负向、`ErrBusy` 与已连 `0` 设备返回 `([], true)`/未连返回 `(nil, false)` 单测 | `desktop/api` 无法调用后台 `settings_set` 且无法区分未连接与已连接 `0` 台显示器 | 复用既有 `s.Management` `busy` 门禁，零破坏既有方法 |

## 已有实现与方案
- 复用与新增：
  - `ManagementSettingsSet` 对齐 `cmd/displaykvmd/settings.go` `ManagementLoggingSet` 与 `runtime_history.go:123-168` `ManagementHistorySetConfig` 的 `settingsMu` + `recordPreSaveSnapshotLocked` + `m.saveSettings` + `rollbackPreSaveSnapshotLocked` 范式；应用补丁后按显式字段判定真实内容变更：`contentChanged := candidate.Desktop.Language != current.Desktop.Language || candidate.Desktop.Theme != current.Desktop.Theme || !slices.EqualFunc(candidate.Desktop.Hotkeys, current.Desktop.Hotkeys, hotkeyBindingEqual) || candidate.Runtime != current.Runtime`（因 `HotkeyBinding.Action.DisplayIDs` 为切片不可直接 `==`，`hotkeyBindingEqual` 逐字段并用 `slices.Equal` 比较 `DisplayIDs`，自动把 `nil` 与 `[]` 判等），步数变更单独以 `candidate.EffectiveHistoryMaxSteps() != current.EffectiveHistoryMaxSteps()` 判定（完全无变更直接幂等返回当前结果，绝不写入无差异重复快照）；在线检测到 `Runtime` 变更且 `m.opts.toolResolver != (controltools.Resolver{})` 时，按 `reloadUnifiedSettings` 同源逻辑执行 `ValidateForService(m.opts.toolResolver)` 并比对 `active := controltools.Paths{ToolPath: m.opts.toolPath, BusctlPath: m.opts.busctlPath, UdevadmPath: m.opts.udevadmPath}`，不一致即返 `CodeInvalidConfig` 提示先停止后台服务后再修改工具路径并重启，保证落盘文档始终满足 `activeRuntime` 不变量。
  - `HistoryStore` 跨进程桶锁统一实现 `acquireHistoryLock(ctx, bucketDir, create)`：以 `10ms -> 50ms` 指数退避轮询调用平台 `tryLockHistoryFileFn(bucketDir, create)`，每轮 `select` 监听 `ctx.Done()` 与 `time.After(wait)`；Unix 用 `syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)`（`create=true` 时核验 `0600`+单链接+`O_NOFOLLOW`），Windows 复用 `pinWindowsHistoryDirectories` + `historyWindowsTempFileACLPolicy` + `winsec.TryLockFileExclusive`；`create=false` 且桶目录或 `.history.lock` 不存在时返回 `(noop, nil)` 零创建；孤儿清扫仅匹配 `.json` 后缀跳过 `.history.lock`。
  - `desktop/app/management.go` 新增 `DevicesSnapshotState() ([]model.Device, bool)` 在 `s.mu` 内判断 `!s.connected` 返 `(nil, false)`，已连接返 `(append([]model.Device(nil), s.devices...), true)`。

## 实施步骤
1. 在 `internal/model/management.go` 增量定义 `ManagementSettingsSet`、4 字段同形 `ManagementHotkeyBinding`、`ManagementSettingsUpdateRequest`（完成线协议与语法边界校验）与 `ManagementSettingsUpdateResult`，更新 `ManagementRequest.Validate()` 并在 `contracts_test.go` 补齐正/负向与 JSON 往返单测。
2. 在 `internal/settings/history_{unix,windows,unsupported}.go` 与 `history.go` 实现 `acquireHistoryLock(ctx, bucketDir, create)`（写路径 `create=true` 上限 `3s`，只读路径 `create=false` 内置 `2s` 超时零建文件，Unix `LOCK_NB`、Windows 复用 `pinWindowsHistoryDirectories`+`TryLockFileExclusive`，孤儿清扫跳过 `.history.lock`）；在 `history_test.go` 补齐并发 `-race`、只读零建锁文件、已取消 `ctx` `<50ms` 返回与防误删单测。
3. 在 `cmd/displaykvmd/runtime_management.go` 与 `settings.go` 接入 `ManagementSettingsSet`（实现 `K01` 两层校验、`Runtime` 变更强校 `ValidateForService == activeRuntime`、按显式字段+`slices.EqualFunc` 判定真实内容变更与 `EffectiveHistoryMaxSteps()` 单独判步数变更及快照/裁剪矩阵），在 `cmd/displaykvmd/runtime_preview.go`（L50、L162）与 `runtime_management.go`（L200）对瞬态互斥错误置 `Retryable = true`（保持非瞬态不可用 `Retryable = false`）；在 `settings_product_test.go` 补齐全部正/负向、幂等与空热键 `[]` 对 `nil` 不写重复快照及 `reload()`/`history/undo` 健康断言单测。
4. 在 `desktop/app/management.go` 新增 `(*Service).UpdateSettings(ctx, req)` 与 `(*Service).DevicesSnapshotState() ([]model.Device, bool)`，在 `management_test.go` 补齐对应正/负向与 `0` 设备/未连接态单测。
5. 停止写入并交付修改文件、短摘要、风险与建议验证范围；由独立只读 `verifier` 核对 `K01`/`K02`/`K04`/`I01` 与 diff 并执行本任务聚焦验证（含 `GOOS=windows GOARCH=amd64 go vet ./internal/settings`）。

## 验收标准与验证方法
<!-- 提示：中高复杂度实施任务至少含 1 条负向/边界/异常或回归防护聚焦用例 -->
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R01 | `ManagementSettingsSet` 正向组合、`ManagementHotkeyBinding` 4 字段同形 JSON 与空补丁/非法语言/主题/热键/步数/控制字符路径负向校验全部通过 | 单元测试：`go test -race -count=1 ./internal/model`（独立 `verifier`） | `internal/model` 全绿且新增测试通过 |
| A02 | R01 | `HistoryStore` 跨实例并发 `Record`/`List`/`Delete`/`Prune` 在 `-race` 下零损坏；已有只读桶（无 `.history.lock`）调用 `List`/`Load`/`Latest` 成功且零生成 `.history.lock`；持锁期已取消 `ctx` 在 `<50ms` 内返回取消错误；`.history.lock` 不被孤儿清扫误删 | 单元测试 + 跨平台静态检查：`go test -race -count=1 ./internal/settings` 与 `GOOS=windows GOARCH=amd64 go vet ./internal/settings`（独立 `verifier`） | `-race` 与 Win 交叉 `go vet` 均 exit 0 |
| A03 | R01 | `cmd/displaykvmd` 持真实 `settings.Writer` 排他锁受理 `ManagementSettingsSet`：① 语言/主题/热键/等价 `activeRuntime` 路径返成功并按矩阵记录历史与裁剪（幂等无差异及初始空热键提交 `[]` 均不写重复快照，仅改步数不写快照仅裁剪）；② 在线提交不存在路径或异于 `activeRuntime` 的工具路径返 `CodeInvalidConfig`、磁盘与历史零污染且后续在线 `history/undo` 与 `m.reload()` 100% 正常；③ 热键非法引用拒绝且保存失败回滚预存快照；④ 预览/落盘瞬态互斥错误带 `Retryable == true`、非瞬态不可用保持 `Retryable == false` | 聚焦集成单元测试：`go test -race -count=1 -run 'Test.*Settings\|Test.*Preview' ./cmd/displaykvmd`（独立 `verifier`） | `cmd/displaykvmd` 聚焦单测全绿 |
| A04 | R01 | `desktop/app` `Service.UpdateSettings` 正确透传请求与结果并在 `s.busy` 期间返回 `ErrBusy`；`DevicesSnapshotState()` 在未连接时返回 `(nil, false)`、已连接且 `0` 台设备时返回 `([], true)`、已连接且 `N` 台设备时返回副本与 `true` | 单元测试：`cd desktop && go test -race -count=1 ./app && go vet ./app`（独立 `verifier`） | `desktop/app` `-race` 与 `go vet` 均 exit 0 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：已合入 `9720de9`（13 文件 `+1251/-28`，冻结 `K01`/`K02`/`K04`）与 Stage B R1 返修 `321ea0d`（`internal/settings/history_windows.go` `lockedFile` 提升至 `defer` 作用域防句柄泄漏）：新增 `ManagementSettingsSet`（`settings_set`）含在线 `Runtime` 强校 `ValidateForService == activeRuntime` 与 `slices.EqualFunc` 判变；`HistoryStore` 全 6 方法接入 `.history.lock` 非阻塞退避锁（只读 `create=false`）；瞬态互斥显式置 `Retryable=true`；`desktop/app` 暴露 `UpdateSettings` 与 `DevicesSnapshotState()`。
- 独立验证会话与短摘要：`b07-w1-ver` `#112` `[PASS]`（`gofmt -l` 0 告警；`go vet` & `-race` `./internal/model ./internal/settings ./cmd/displaykvmd` `9.80s`、`cd desktop && go vet ./app && go test -race ./app`；Win/Linux `amd64` 交叉 `go vet`/`go test -c` 全 exit 0）；Stage B R1 返修 `321ea0d` 经 `b07-sb-ver` `#132` `[PASS]`（`unix-go-test.sh --mode macos --race` `41s`、`windows/amd64`、`windows/arm64`、`linux/amd64` `./internal/settings` 交叉全 exit 0）。`not measured`：`golangci-lint`（未安装）、Windows/Linux 真机运行态（含 Win32 排他锁实机运行）。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：聚焦 2 次（`#112` `[PASS]`、`#132` `[PASS]`）；回归 1 次（`#124` `[PASS]`）；停止边界、收口与阻塞：已通过 Stage B R2 Carbon 终审收口

## 完成与归档
- 收口结论：已完成（已通过 Stage B R2 Carbon 终审 `P0=0, P1=0, P2=0` 与 `b07-sb-ver` `#132` `[PASS]`）；迁移状态与记录：由 Step 5 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01-跨进程配置协同RPC与历史桶文件锁基础设施-已完成.md
