# 20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-04 显示器批量重绑匹配状态预览隔离与提交自愈
- 系列标识：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥
- 任务编号：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-04
- 任务类型：实施任务
- 总计划：[【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】](【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】.md)
- 对应需求：R04
- 状态：已完成
- 实际完成时间：2026-12-25
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-04-显示器批量重绑匹配状态预览隔离与提交自愈-已完成.md
- 步号：2
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：04；创建/更新时间：2026-12-25 21:40 +0800 / 2026-12-25 23:20 +0800
- 系列占用主会话 ID：无；文档操作执行者：b07-archive（holder_type: document_executor）
- 实施执行者/会话：b07-t04（`a98e2af`）、b07-sb-fix（`321ea0d`，Stage B R1 P2-4 `displays_calibration.go` 及 `displays_vcp.go` 建议）；独立验证者/会话：b07-w2-t06-ver（`#120`/`#124`）、b07-sb-ver（`#132`）
- 选中范围与硬停止边界：Batch-07 全量选中（01..06），已通过本地独立验收、Stage B R2 Carbon 终审（`P0=0, P1=0, P2=0`）与 `b07-sb-ver` `#132` `[PASS]` 复验，执行 Step 5 终审归档。

## 目标与必要背景
依托步 1 冻结的 `K03`/`K04`，本任务闭环 `desktop/api/displays*.go` 显示器管理域的全部实锤缺陷：
1. **双屏物理路径互换原子批量重绑（`B07A-P1-1` / 跨批线索-1）**：新增 `POST /api/v1/displays/bind-batch`，在克隆配置副本中验证批次一对一唯一且不抢占非参与屏后清空参与屏旧路径占位并逐项委托 `identity.Bind` + `cfg.Validate()` + `commitConfigOneClick`（零修改封板 `internal/identity`）。
2. **修复首屏与热重载后假 `"missing"` 及已连接 `0` 设备误判（`B07A-P1-2`）**：维护 `devicesLoaded bool`，在 `loadSnapshot` 与 `applySyncedServiceStateLocked` 调用任务 01 暴露的 `m.service.DevicesSnapshotState()`，只要 `ok == true`（后台已连接，含真实枚举为 `0` 台显示器）即同步回填并置 `devicesLoaded=true`，`scan` 成功后置 `devicesLoaded=true`，`view()` 仅在 `devicesLoaded` 为真时调 `identity.Resolve`，否则（未连接且未扫描）保持 `"unconfirmed"`。
3. **`Prepare`/`Apply` 与一键保存确定性拒绝自愈（`B07A-P0-2`）**：`prepareCommit` 与 `commitConfigOneClick`（`bind`/`quick-bind`/`bind-batch`/`schemes`）均接入 `K03` `OnRejected`（按 `commitID` 归属核对清理 `m.commit` 与 `applyAttempted`），在非传输未决拒绝（含 `ApplyCommit` 遭 `app.ErrBusy` 或后台 `CodeBackendUnavailable{Retryable:true}` 拒绝）、发包前中止或 `CommitFailed` 终态时立即释放本地锁，而在 `Apply` 发出后遇传输未决或 `CommitApplying` 10s 超时返 `504` 时保持 `m.commit` 受保护；两阶段 `handleDisplaysCommitApply` 传入 `commitApplyOptions.OnRejected` 核对 `commitID` 后恢复 `m.applyAttempted = false`、`m.commitKnown = true` 与 `m.commit.Phase = model.CommitAccepted`（保留已受理预备单供稍后重试 `Apply`）；`handleDisplaysCommitQuery` 在同代活连接查得后台仍处 `Phase == model.CommitAccepted`（确认 `Apply` 在达后台前超时未被消费）时同步复位 `m.applyAttempted = false` 与 `m.commitKnown = true`（而 `CommitUnknown`/`CommitApplying`/`CommitApplied`/`CommitFailed` 绝不重开 `CanApply`，守护既有 `desktop/tests/devices` 契约），并在 `!m.applyAttempted` 且同代活连接确认后台返回 `CommitUnknown && Kind == ""` 时清除孤儿提交状态解锁页面。
4. **活跃预览互斥与本地忙错误隔离（`B07A-P1-5` / Batch-05 `S-Q-2`）**：在 `probeDisplay`/`handleDisplayInspect`/`handleDisplaysProbeAll` 命中 `isTransientBusyOrUnavailable` 时不覆写已有健康 `m.diagnostics[id]` 缓存；在 `handleDisplayTrialAction(!stop)` 命中确定性前置拒绝（`app.ErrBusy`/`CodeBackendUnavailable`/`CodeInvalidRequest`）时不置 `m.trialUncertain = true` 并透传正确状态码。
5. **并发门禁对齐、`m.observed` 回收、VCP `0x60` 同步与去重（`B07A-P1-6`, `B07A-P1-8`, `B07A-P2-2`, `B07A-P2-3`）**：`quick-bind` 与 `schemes` 增删补 `hasOpenTrialLocked()` 拦截；`calibration/cancel` 纳入 `m.opMu.TryLock()`；`clearTrialLocked()` 与 `handleDisplayTrialStart` 重置 `m.observed`；`handleDisplayVCPSet` 在 `code == 0x60` 且写入成功时更新/失效 `m.diagnostics[displayID]` 并调用 `s.BroadcastState()`；提取 `applySyncedServiceStateLocked` 统一 `syncAfterSave` 与 `handleDisplaysCommitApply`。

- 独立目标：完成 `displays*.go` 5 个生产文件加固并补齐双屏互换、首屏 `match_status`、预览隔离、`Prepare` 自愈与试切门禁聚焦单测。
- 交付物：5 个生产文件与 2 个单测文件加固。
- 验收：全部新增与既有显示器 API 契约及 `desktop/tests/devices` 聚焦测试在 `-race` 下 100% 通过。
- 本任务聚焦验证：`cd desktop && go test -race -count=1 -run 'TestDisplays|TestUXOverhaul' ./api && go test -race -count=1 ./tests/devices && go vet ./api`（macOS arm64 单一环境）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K01, K03, K04, I01, I02, I03, I04
- 写入范围：`desktop/api/displays.go`, `desktop/api/displays_calibration.go`, `desktop/api/displays_probe.go`, `desktop/api/displays_trial.go`, `desktop/api/displays_vcp.go`, `desktop/api/ux_overhaul_test.go`, `desktop/api/displays_hardening_test.go`

## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01](待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-01-跨进程配置协同RPC与历史桶文件锁基础设施-已完成.md), [20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-02](待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-02-核心HTTP安全错误映射SSE回拉与诊断边界加固-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：依赖步 1 任务 01 的 `DevicesSnapshotState()`（`K01`）与任务 02 冻结的 `K03`/`K04`；与步 2 同行任务 03/05 精确写集 100% 物理互斥，可安全并行。

## 授权与范围
- 已批准与边界：仅在步 1 验收完成后修改下表 7 个文件；严禁触碰 `internal/identity/**`、`desktop/tests/**` 或其他 `desktop/api` 文件；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `desktop/api/displays.go` | 注册 `POST /api/v1/displays/bind-batch`；引入 `devicesLoaded` 并通过 `DevicesSnapshotState()` 同步回填；提取 `applySyncedServiceStateLocked` | 首屏与换代误标全屏 `"missing"`，或已连 `0` 台物理显示器永久误显 `"unconfirmed"` | 已连接且 `0` 台物理显示器（`ok == true`）须置 `devicesLoaded=true` 如实输出 `"missing"` |
| `desktop/api/displays_calibration.go` | 实现 `handleDisplaysBatchBind`；`quick-bind`/`bind-batch` 设备快照补查优先调 `m.service.DevicesSnapshotState()`，回退 `DiagnoseBackend` 写回 `m.devices` 时在 `m.mu` 内同步置 `m.devicesLoaded = true`；`prepareCommit` 与 `commitConfigOneClick` 均接入 `K03` `BeforePrepare`/`BeforeApply`/`OnRejected`（按 `commitID` 归属清理 `m.commit` 与 `applyAttempted`，`CommitApplying` `504` 超时保留 `m.commit`）；两阶段 `handleDisplaysCommitApply` 接入 `commitApplyOptions.OnRejected` 核对 `commitID` 恢复 `m.applyAttempted = false`、`m.commitKnown = true` 与 `m.commit.Phase = model.CommitAccepted`；`handleDisplaysCommitQuery` 在同代查得 `Phase == model.CommitAccepted` 时同步复位 `m.applyAttempted = false` 与 `m.commitKnown = true`（更新原 L481 注释，`CommitUnknown`/`CommitApplying`/`CommitApplied`/`CommitFailed` 严禁重开 `CanApply`）并保留 `!m.applyAttempted` 同代孤儿 `CommitUnknown` 解锁；`quick-bind` 补 `hasOpenTrialLocked()`；`calibration/cancel` 加 `opMu`；复用 `applySyncedServiceStateLocked` | 双屏互换死锁、补查后提交失败留 `m.devices` 与 `devicesLoaded` 不一致、`Prepare`/`Apply` 或一键保存确定性拒绝或未达后台超时永久锁死页面、校准取消竞态 | `applyAttempted==true` 且未收到后台确定性拒绝或同代 `CommitAccepted` 权威查询确认前（含 `CommitUnknown`/`CommitApplying`/`CommitApplied`/`CommitFailed`）绝不可自动清空 `m.commit` 或重新开放 `CanApply` |
| `desktop/api/displays_probe.go` | `scan` 置 `devicesLoaded=true`；`probeDisplay`/`handleDisplayInspect`/`handleDisplaysProbeAll` 识别 `isTransientBusyOrUnavailable` 保护健康缓存 | 活跃 5s 预览期误将健康 DDC 缓存覆写为 `"error"` | 真实硬件 `CodeTransport` 与 VCP `result.Error` 须继续如实记 `"error"` |
| `desktop/api/displays_trial.go` | `clearTrialLocked()` 与 `handleDisplayTrialStart` 清空 `m.observed`；`handleDisplayTrialAction(!stop)` 区分确定性前置拒绝与传输未决错，防误锁 `trialUncertain` | `m.observed` 跨会话无界增长、预览互斥锁死试切会话 | 真实 `CodeTimeout`/`CodeTransport` 仍须置 `trialUncertain=true` |
| `desktop/api/displays_vcp.go` | `handleDisplaySchemeUpsert`/`Delete` 补 `hasOpenTrialLocked()`；`handleDisplayVCPSet` 在 `code==0x60` 成功时同步更新/失效 `m.diagnostics[displayID]` 并 `BroadcastState()` | 试切期可篡改方案、切输入源后缓存陈旧 | 非 `0x60` VCP 写（亮度/音量）不误触输入源缓存 |
| `desktop/api/ux_overhaul_test.go`, `desktop/api/displays_hardening_test.go` | 补齐首屏/换代 `match_status` 断言、双屏路径互换 `bind-batch`（含抢占第三屏 409 负向）、`Prepare` 拒绝自愈、预览互斥保护健康缓存与试切、VCP `0x60` 联动、`m.observed` 回收单测 | 显示器状态机与安全门禁缺乏负向保护 | 无 |

## 已有实现与方案
- 复用与新增：
  - `bindDisplaysBatch` 请求体：`{generation?, confirmed: true, bindings: [{display_id, name?, backend_id}]}`；校验 `confirmed=true`、`len(bindings)>0`、无重复 `display_id` 与无重复 `backend_id`、每个目标 `backend_id` 在本次 `devices` 中存在且物理 `Path` 唯一非空、不抢占任何未参与本批的其他逻辑屏已保存路径；在克隆 `cfg.Displays` 中对参与屏清空 `Binding = nil` 与 `Identity.Path = ""` 后逐项调用 `identity.Bind` 复用全部核心身份校验规则，保留原有 `DisplayID`（可选更新非空 `Name`）使 `Targets`/`Groups`/`Rules`/`Schedules` 引用零断裂。
  - `handleDisplayVCPSet` 对 `req.Code == 0x60` 且 `result.Error == nil`：若 `result.Observation != nil && result.Observation.Value > 0` 则更新 `m.diagnostics[displayID]` 当前输入值与端口名，否则若 `*req.Value > 0` 同步失效旧读回或标记待重探，并触发 `s.BroadcastState()`。

## 实施步骤
1. 修改 `desktop/api/displays.go`：注册 `POST /api/v1/displays/bind-batch`；添加 `devicesLoaded bool`，在 `loadSnapshot` 与 `applySyncedServiceStateLocked` 换代后通过 `if devs, ok := m.service.DevicesSnapshotState(); ok { m.devices, m.devicesLoaded = devs, true }` 同步回填（否则置 `m.devicesLoaded = false`），在 `view()` 仅当 `m.devicesLoaded` 为真时调用 `identity.Resolve`；提取 `applySyncedServiceStateLocked` 供 `syncAfterSave` 与 `handleDisplaysCommitApply` 共用。
2. 修改 `desktop/api/displays_calibration.go`：实现 `handleDisplaysBatchBind`（含 `opMu`、`ensureReadyForEdit`、设备快照补查优先 `DevicesSnapshotState()` 且回退 `DiagnoseBackend` 写回 `m.devices` 时同步置 `m.devicesLoaded = true`、`bindDisplaysBatch`、`commitConfigOneClick` 与 `BroadcastState`，`handleDisplaysQuickBind` 同步补查逻辑并置 `m.devicesLoaded = true`）；在 `prepareCommit` 与 `commitConfigOneClick` 均配置 `K03` `OnRejected` 按 `commitID` 归属清理 `m.commit`/`applyAttempted`（`commitConfigOneClick` 同步配置 `BeforePrepare`/`BeforeApply`，并在 `CommitApplying` `504` 超时保持 `m.commit` 受保护）；在两阶段 `handleDisplaysCommitApply` 传入 `commitApplyOptions.OnRejected`，按 `commitID` 归属恢复 `m.applyAttempted = false`、`m.commitKnown = true` 与 `m.commit.Phase = model.CommitAccepted`（保留原已受理预备单拷贝）；在 `handleDisplaysCommitQuery` 中当后台权威返回同代 `copyCommit.Phase == model.CommitAccepted && response.Generation == m.generation && (copyCommit.PreparedGeneration == "" || copyCommit.PreparedGeneration == m.generation)` 时同步复位 `m.applyAttempted = false` 并置 `m.commitKnown = true`（`CommitUnknown`/`CommitApplying`/`CommitApplied`/`CommitFailed` 一律 `m.commitKnown = false` 且不复位 `applyAttempted`，保护既有两阶段 `CommitFailed` 测试契约），并保留 `!m.applyAttempted && copyCommit.Phase == model.CommitUnknown && copyCommit.Kind == "" && response.Generation == m.generation` 自动清理孤儿 `m.commit`；在 `handleDisplaysQuickBind` 补 `hasOpenTrialLocked()`；在 `handleDisplayCalibrationCancel` 加 `m.opMu.TryLock()`。
3. 修改 `desktop/api/displays_probe.go`：`handleDisplaysScan` 置 `m.devicesLoaded = true`；`probeDisplay` 在 `DiagnoseDisplay` 或 `ReadVCP` 命中 `isTransientBusyOrUnavailable` 时返回 `(nil, nil, err)`；`handleDisplaysProbeAll` 遇瞬态忙错保留该屏既有健康缓存不覆写。
4. 修改 `desktop/api/displays_trial.go` 与 `displays_vcp.go`：在 `clearTrialLocked()` 与 `handleDisplayTrialStart` 重置 `m.observed = make(map[string]bool)`；在 `handleDisplayTrialAction(!stop)` 仅对 `isAmbiguousTransportErr(err)` 置 `m.trialUncertain = true`，其余确定性拒绝用 `s.writeError(w, 0, err)` 透传；在 `handleDisplaySchemeUpsert`/`Delete` 补 `hasOpenTrialLocked()`；在 `handleDisplayVCPSet` 处理 `code == 0x60` 缓存联动与广播。
5. 更新 `ux_overhaul_test.go` 并新增 `displays_hardening_test.go` 覆盖全部正/负向用例，停止写入并交由独立只读 `verifier` 核验。

## 验收标准与验证方法
<!-- 提示：中高复杂度实施任务至少含 1 条负向/边界/异常或回归防护聚焦用例 -->
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R04 | 双屏物理路径对调（A↔B）调用 `POST /api/v1/displays/bind-batch` 一次成功，双屏 `match_status == "matched"` 且原有 `DisplayID` 与目标映射完好；抢占未参与第三屏路径或重复 `backend_id` 返回 `409`/`400` 原子拒绝 | 单元测试：`cd desktop && go test -race -count=1 -run 'TestDisplaysBatchBind' ./api`（独立 `verifier`） | 双屏互换正向与抢占第三屏负向单测全绿 |
| A02 | R04 | 未连接/离线且未 `scan` 时 `GET /api/v1/displays` 返回 `match_status == "unconfirmed"`；已连接且 `fakeClient.devices` 非空返回 `"matched"`；已连接且 `fakeClient.devices` 为空切片（`0` 台物理显示器）时首屏 `GET /api/v1/displays` 与热重载后均返回 `match_status == "missing"` 而非 `"unconfirmed"`；`quick-bind`/`bind-batch` 回退 `DiagnoseBackend` 补查写回 `m.devices` 后即便提交失败，视图 `match_status` 与 `CanBind` 仍保持与 `devicesLoaded == true` 一致 | 单元测试：`cd desktop && go test -race -count=1 -run 'TestUXOverhaul\|TestDisplaysMatchStatus' ./api`（独立 `verifier`） | `match_status` 三态、已连 `0` 设备与补查状态一致性单测全绿 |
| A03 | R04 | `Prepare` 与一键保存（`bind-batch`）遇 `app.ErrBusy`、`CodeInvalidConfig`、`ApplyCommit` 阶段注入 `app.ErrBusy`/`CodeBackendUnavailable{Retryable:true}` 或 `CommitFailed` 终态时直接返回真实错误码（含 `409 retryable:true`）且 `m.commit` 归零可立即再次保存；一键保存停留在 `CommitApplying` 超时返 `504` 时 `m.commit` 保持非空受保护；两阶段 `Prepare` 后 `Apply` 遇 `app.ErrBusy` 返回 `409 retryable:true` 且恢复 `applyAttempted=false`/`commitKnown=true`/`CommitAccepted`，随后重试 `Apply` 返 `200`；两阶段 `Apply` 遇 `CodeTimeout`（包未达后台）返 `503`（直接重放 `Apply` 返 `409`），调用 `commit/query` 返回同代 `CommitAccepted` 后复位 `applyAttempted=false`/`commitKnown=true` 可正常继续 `Apply`（而 `CommitFailed`/`CommitUnknown`/`CommitApplied` 绝不重开 `Apply`）；`Prepare` 超时后同代 `commit/query` 返回 `CommitUnknown(Kind=="")` 自动清除孤儿锁死；`Apply` 断连后仍严禁重放 | 单元测试 + 聚焦契约测：`cd desktop && go test -race -count=1 -run 'TestDisplaysPrepareRecovery' ./api && go test -race -count=1 ./tests/devices`（独立 `verifier`） | `Prepare`/`Apply`/一键保存自愈单测与 `desktop/tests/devices` 全绿 |
| A04 | R04 | 活跃 5s 预览期并发 `probe-all(force=true)`/`inspect`/`trial/step` 不覆写健康 DDC 缓存、不置 `trialUncertain`；试切期 `quick-bind`/`schemes` 返回 `409`；新试切清空旧 `m.observed`；VCP `0x60` 写后同步更新缓存 | 单元测试 + 静态检查：`cd desktop && go test -race -count=1 -run 'TestDisplays' ./api && go vet ./api`（独立 `verifier`） | 显示器全部聚焦 `-race` 单测与 `go vet` 均 exit 0 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：已合入 `a98e2af`（7 文件 `+1317/-60`）与 Stage B R1 返修 `321ea0d`（`displays_calibration.go:166` 仅非空 `Binding.Path` 覆盖 `occupied`、`displays_vcp.go:94-110` 未 probe 屏 `0x60` 带观测写初始化缓存，并补 `displays_calibration.go:698-704` 线索 1 前置守卫单测）：新增 `POST /api/v1/displays/bind-batch` 原子双屏互换、`devicesLoaded` + `DevicesSnapshotState()`、活跃预览/忙错保护健康 DDC 缓存与试切会话、`OnRejected` 自愈与同代孤儿 `CommitUnknown` 解锁、`quick-bind`/`schemes` 试切门禁、`calibration/cancel` `opMu` 互斥、`m.observed` 回收、VCP `0x60` 同步广播。
- 独立验证会话与短摘要：`b07-w2-t06-ver` `#120` `[PASS]`（聚焦 `-race` `api` `1.468s`、`tests/devices` `1.240s`、`go vet` exit 0）；Stage B R1 返修 `321ea0d` 经 `b07-sb-ver` `#132` `[PASS]`（`unix-go-test.sh --mode macos --race` `41s`，`queryCalls==0` 守卫验证与空 `Binding.Path` owner `third` 断言全过）。`not measured`：`golangci-lint`、物理 DDC/CI 外接显示器、Windows/Linux 真机运行态、前端 UI/E2E。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：聚焦 2 次（`#120` `[PASS]`、`#132` `[PASS]`）；回归 1 次（`#124` `[PASS]`）；停止边界、收口与阻塞：已通过 Stage B R2 Carbon 终审收口

## 完成与归档
- 收口结论：已完成（已通过 Stage B R2 Carbon 终审 `P0=0, P1=0, P2=0` 与 `b07-sb-ver` `#132` `[PASS]`）；迁移状态与记录：由 Step 5 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-04-显示器批量重绑匹配状态预览隔离与提交自愈-已完成.md
