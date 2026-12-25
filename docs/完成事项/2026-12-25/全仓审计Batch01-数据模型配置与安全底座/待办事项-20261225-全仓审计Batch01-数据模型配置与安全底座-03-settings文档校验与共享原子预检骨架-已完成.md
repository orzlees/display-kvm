# 20261225-全仓审计Batch01-数据模型配置与安全底座-03 settings文档校验与共享原子预检骨架
- 系列标识：20261225-全仓审计Batch01-数据模型配置与安全底座
- 任务编号：20261225-全仓审计Batch01-数据模型配置与安全底座-03
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch01-数据模型配置与安全底座](【20261225-全仓审计Batch01-数据模型配置与安全底座】.md)
- 对应需求：R03
- 状态：已完成
- 实际完成时间：2026-12-25 09:59 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-03-settings文档校验与共享原子预检骨架-已完成.md
- 步号：2
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：03；创建/更新时间：2026-12-25 08:45 +0800 / 2026-12-25 09:59 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：待派独立 self；独立验证者/会话：待派独立只读 verifier
- 选中范围与硬停止边界：待双门禁 Plan Review 通过并获确认后执行
## 目标与必要背景
对应 Batch-01 证伪收敛项 **T3**（P1-1、P1-6、P1-9、P1-11、P2-b、P2-e、P2-g）。
- 独立目标：加固 `internal/settings` 文档严格解码衔接、边界错误码保留、`Hotkeys` 上限、历史步数常量复用、`runtime` 确定性校验，并抽取 `verifyManagedTarget` 与共享原子写临时文件骨架
- 交付物：`internal/settings/{document.go,document_test.go,store.go,atomic.go,store_test.go}`
- 验收：文档两阶段解码与边界行为正确（含 `configuration.version: 2/4` 优先返回 `CodeUnsupportedVersion`），保留 `SaveManagedFile` 外部签名与 `store.go:160` 落盘后重读核验及 `document_test.go:48` 兼容，`writeAtomicTempFile` 冻结签名可直接被同包历史存储复用
- 本任务聚焦验证：`go test -race -count=1 ./internal/settings/...`、`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings`
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K01, K03, K04, K05, I01, I04
- 写入范围：`internal/settings/document.go`, `internal/settings/document_test.go`, `internal/settings/store.go`, `internal/settings/atomic.go`, `internal/settings/store_test.go`
## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch01-数据模型配置与安全底座-01](待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-01-模型契约与严格解码-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：依赖前置任务完成的严格递归 JSON 解码契约；与同一步任务文件完全互斥，可并行
## 授权与范围
- 已批准与边界：仅修改下表 5 个文件；严禁修改 `history*.go`、`lock_*.go` 或 `winsec`；verifier 只读不改工作区
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/settings/document.go` | P1-1 / P1-11：采用两阶段信封解码（阶段 1 用与 `Document:124-135` 9 个顶层字段 `Kind`/`Version`/`Configuration`/`Rules`/`Schedules`/`Runtime`/`Desktop`/`Logging`/`HistoryMaxSteps` 完全一致但 `Configuration` 为 `json.RawMessage` 的包内信封结构执行严格 `model.DecodeJSON`；随后显式校验 `raw := bytes.TrimSpace(env.Configuration)` 非空且 `raw[0] == '{'`，否则返 `CodeInvalidConfig`；再用 `struct{ Version *int }` 轻量探测 `configuration.version`——仅合法非 `3` 整数版本立即返回 `CodeUnsupportedVersion` 定制文案防被 `DisallowUnknownFields` 掩盖为 `CodeInvalidConfig`，缺失/`null`/非整型/溢出仍返 `CodeInvalidConfig`；阶段 2 确认 `version == 3` 后再对 `Configuration` 执行严格 `model.DecodeJSON` 至 `config.Config`）；P1-9：`Hotkeys` 上限 256；P1-11：复用 `model.History*MaxSteps` 删除 `document.go:25-27` 重复常量；P2-b：`runtime` 固定切片顺序遍历且拦首尾空白与 `\x00\r\n` | 常量分叉、废弃/未来字段掩盖 `CodeUnsupportedVersion`、`null`/非对象被误报版本不支持、提示误导、非确定遍历顺序或空白控制字符漏检 | 须保持 `document_test.go:48` 预期错误码不变且不得遗漏 `Document` 任一顶层字段 |
| `internal/settings/document_test.go` | P2-g：改用有序切片子测试；补含废弃/未来字段的 `configuration.version: 2` 与 `4` 必须返回 `CodeUnsupportedVersion`（而非 `CodeInvalidConfig`）用例、`configuration: null` 与 `{"version": null}` 返回 `CodeInvalidConfig` 用例、`Hotkeys` 超限、`runtime` 空白/控制字符与严格键负向用例 | map 遍历顺序不确定，缺版本优先与边界防退化 | 无 |
| `internal/settings/atomic.go` | P1-6：边界系统错误包装 `*model.Error` 保留 `cause` 链与错误码；P2-e / K04：抽 `verifyManagedTarget` 替换丢弃式整文件预读，导出包内共享骨架 `func writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error`（① 禁隐式 `os.MkdirAll`；② 在临时文件创建且非 Windows `tmp.Chmod(perm)` 之后、`tmp.Write(data)` 之前调用 `onTempFile(tmp)`，供 Windows 校验句柄 DACL/重解析点、Unix 校验 `Stat` 权限与非软链，拒绝时零字节落盘即先 `Close` 后 `Remove`；③ 失败路径严格先 `Close` 后 `Remove`；④ 保持 `SaveManagedFile` 外部签名不变与 `ctx.Err()` 留调用方边界） | 错误码丢失、无谓整文件预读浪费内存与 I/O、原子写逻辑跨文件重复 | 须保持私有权限、不跟随软链与同步语义；Windows 句柄未关前禁删除 |
| `internal/settings/store.go` | P1-6：保留底层错误码不覆写 `CodeUnsupportedVersion` 为 `CodeInvalidConfig`；保留 `store.go:160` 落盘后重读快照核验 | 错误码被误掩盖，排障失真 | 不得删除落盘后重读核验 |
| `internal/settings/store_test.go` | 补边界错误码保留、预检替代整文件预读及写后校验防退化用例 | 覆盖不足 | 无 |
## 已有实现与方案
- 复用与新增：直接复用 `model.HistoryMinMaxSteps`、`model.HistoryMaxMaxSteps`、`model.HistoryDefaultMaxSteps`、`config.CurrentVersion` 与 `model.DecodeJSON`；将临时文件创建/写入/同步/打开态钩子/关闭/失败清理/替换共性冻结为包内 `writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error` 供任务 04 复用。
## 实施步骤
1. 在 `internal/settings/document.go` 删除 L25-27 重复历史步数常量并引用 `model.History*MaxSteps`，实现两阶段解码（阶段 1：保留 `Document:124-135` 全部 9 个顶层字段 `Kind`/`Version`/`Configuration`/`Rules`/`Schedules`/`Runtime`/`Desktop`/`Logging`/`HistoryMaxSteps` 且将 `Configuration` 置为 `json.RawMessage` 的包内信封结构经严格 `model.DecodeJSON` 解码；显式校验 `raw := bytes.TrimSpace(env.Configuration)` 非空且 `raw[0] == '{'`，否则立即返回 `CodeInvalidConfig` 避免 `null`/非对象被误报为 `CodeUnsupportedVersion`；随后使用 `struct{ Version *int }` 探测 `configuration.version`，仅合法非 `3` 整数版本立即返回 `CodeUnsupportedVersion` 定制文案，缺失/`null`/非整型/溢出仍返回 `CodeInvalidConfig`；阶段 2：确认 `*version == config.CurrentVersion (3)` 后再经严格 `model.DecodeJSON` 将 `Configuration` 原始字节解码至 `config.Config`），并补 `Hotkeys` 256 上限与 `runtime` 固定切片顺序及首尾空白/`\x00\r\n` 校验。
2. 在 `internal/settings/atomic.go` 抽 `verifyManagedTarget` 替换丢弃式整文件预读，导出冻结签名 `func writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error`（① 内部严禁 `os.MkdirAll`；② 在临时文件创建且非 Windows `tmp.Chmod(perm)` 之后、`tmp.Write(data)` 之前调用 `onTempFile(tmp)`，拒绝时零字节落盘即先 `Close` 后 `Remove`；③ 任何失败路径严格先 `Close` 后 `Remove`；④ `AtomicManagedWrite` 保留 `ctx.Err()` 检查并保持 `SaveManagedFile` 外部签名不变），包装边界系统错误为 `*model.Error` 并保留 `cause` 链。
3. 在 `internal/settings/store.go` 修正边界错误包装不覆写 `CodeUnsupportedVersion`，保留 `store.go:160` 落盘后重读核验。
4. 更新 `document_test.go`（有序切片子测试、含废弃/未来字段的 `configuration.version: 2` 与 `4` 返回 `CodeUnsupportedVersion` 用例、`configuration: null` 与 `{"version": null}` 返回 `CodeInvalidConfig` 用例及新边界用例）及 `store_test.go`，停止写入并由独立只读 `verifier` 执行聚焦测试与 Windows/Linux 交叉 `go vet`。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R03 | `document.go` 复用 `model.History*MaxSteps` 无重复常量；两阶段信封完整保留 `Document` 全部 9 个顶层字段，`configuration: null` 与 `{"version": null}`（及缺失/非整型/溢出）均返回 `CodeInvalidConfig`，含废弃/未来字段的合法整数 `configuration.version: 2` 与 `4` 均优先返回 `CodeUnsupportedVersion`（而非 `CodeInvalidConfig`）且文案不再误导“须通过 Load 迁移”，兼容原有测试预期 | 静态检索与单元测试：`go test -race -count=1 ./internal/settings/...`（独立 verifier） | 无重复常量定义且测试通过（含 `configuration: null` 与 `{"version": null}` 负向用例） |
| A02 | R03 | `configuration`(v3)/`rules`/`schedules`/`hotkeys` 均经严格解码校验，`Hotkeys` 超 256 被拒，`runtime` 按固定切片遍历且拒首尾空白与 `\x00\r\n` | 单元测试：`go test -race -count=1 ./internal/settings/...`（独立 verifier） | 有序切片子测试通过且覆盖负向用例 |
| A03 | R03 | `atomic.go` 使用 `verifyManagedTarget` 替代丢弃式整文件预读并按冻结签名导出 `writeAtomicTempFile`（无 `MkdirAll`、打开态 `onTempFile` 钩子、先 `Close` 后 `Remove`）；`SaveManagedFile` 签名不变；`store.go` 保留 `CodeUnsupportedVersion` 与 `cause` 链及 `store.go:160` 落盘后重读快照核验 | 单元测试、交叉 vet 与 diff 核对：`go test -race -count=1 ./internal/settings/...`、`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings`、`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings`（独立 verifier） | 测试与双平台交叉 `go vet` 均退出 0 且 diff 实证错误链与重读核验保留 |
## 执行记录、结果与证据
- 实际修改与实施短摘要：已提交本地 commit `ad4be2b`（`ad4be2b473c5da283ace11dcba3d92e3deb4951e`，5 文件 `+712/-143`），完成两阶段解码、共享原子写临时文件骨架 `writeAtomicTempFile`、`verifyManagedTarget` 与边界错误码保留。
- 独立验证会话与短摘要：独立只读 `verifier` 复验通过
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：无持有锁
- 验证次数与重跑/修复原因：聚焦验收通过；停止边界、收口与阻塞：步 2 已收口，按 `repo-audit-loop` 规则延后至 Step 5 刷新最终 `head_commit` 后归档
## 完成与归档
- 收口结论：已完成（本地提交 `ad4be2b`，待 Step 5 整批外审后归档）；迁移状态与记录：无历史来源
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-03-settings文档校验与共享原子预检骨架-已完成.md
