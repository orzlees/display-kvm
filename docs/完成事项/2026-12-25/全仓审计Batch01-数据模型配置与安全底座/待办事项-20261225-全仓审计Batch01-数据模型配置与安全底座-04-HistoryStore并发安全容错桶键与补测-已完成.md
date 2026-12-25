# 20261225-全仓审计Batch01-数据模型配置与安全底座-04 HistoryStore并发安全容错桶键与补测
- 系列标识：20261225-全仓审计Batch01-数据模型配置与安全底座
- 任务编号：20261225-全仓审计Batch01-数据模型配置与安全底座-04
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch01-数据模型配置与安全底座](【20261225-全仓审计Batch01-数据模型配置与安全底座】.md)
- 对应需求：R04
- 状态：已完成
- 实际完成时间：2026-12-25 10:18 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-04-HistoryStore并发安全容错桶键与补测-已完成.md
- 步号：3
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：04；创建/更新时间：2026-12-25 08:45 +0800 / 2026-12-25 10:18 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：待派独立 self；独立验证者/会话：待派独立只读 verifier
- 选中范围与硬停止边界：待双门禁 Plan Review 通过并获确认后执行
## 目标与必要背景
对应 Batch-01 证伪收敛项 **T4**（P1-3、P1-4、P1-5、P1-6、P1-7、P1-8、P1-12、P2-h）。
- 独立目标：加固 `HistoryStore` 索引容错与错误传播、修订核验、空切片摘要归一化、`Latest` 单锁消除 TOCTOU、跨平台目录/文件安全基线与规范桶键，并补齐并发/安全/APFS 单测
- 交付物：`internal/settings/{history.go,history_unix.go,history_windows.go,history_test.go}`
- 验收：损坏与系统错误清晰分流、`Latest` 无 TOCTOU、历史目录与文件符合私有安全基线且只读不建不 `chmod`、桶键稳定不吞软链解析错误、并发/安全/APFS 单测及 Windows/Linux 交叉 `go test -c` 通过
- 本任务聚焦验证：`go test -race -count=1 ./internal/settings/...` 及 Windows/Linux 交叉 `go test -c -o /dev/null ./internal/settings`
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K04, K05, I02, I03, I04
- 写入范围：`internal/settings/history.go`, `internal/settings/history_unix.go`, `internal/settings/history_windows.go`, `internal/settings/history_test.go`
## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch01-数据模型配置与安全底座-01](待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-01-模型契约与严格解码-已完成.md), [20261225-全仓审计Batch01-数据模型配置与安全底座-03](待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-03-settings文档校验与共享原子预检骨架-已完成.md), [20261225-全仓审计Batch01-数据模型配置与安全底座-05](待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-05-跨平台锁与winsec加固及POSIX补测-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：复用前置任务冻结的模型契约、`writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error` 共享原子写临时文件骨架、以及 `checkWindowsSettingsACL(file, sid, private, configDirectory, directory bool)` 5 参数签名与 `lock_unix.go` 安全基线；独占 `history*.go` 文件
## 授权与范围
- 已批准与边界：仅修改下表 4 个文件；只读复用 `atomic.go` 骨架与 `lock_*.go` 安全基线；verifier 只读不改工作区
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/settings/history.go` | P1-3：过滤零值 `CreatedAt`、`TrimSpace` 摘要兜底、`Load` 校 `revisionOf(raw)==matched.Revision`（兼容旧索引 `Revision==""`）、`SummarizeChange` 空切片归一化；P1-4：`readIndexTolerantLocked` 上抛 `CodeIO`/`CodePermissionDenied`/`CodeMessageTooLarge`，仅 JSON/版本损坏重建，清扫孤儿快照前须先通过 `P1-7` 桶目录安全校验且逐项仅删文件名匹配 `validSnapshotFileName` 并经 `os.Lstat` 确认 `Mode().IsRegular()` 的普通文件（跳过软链/子目录，非 `ErrNotExist` 错误上抛不吞）；P1-5：`Latest` 抽 `loadRecordLocked` 单次加锁消除 TOCTOU；P1-6：`history.go:275-276` 保留底层错误码；P1-8：`canonicalHistoryTargetPath` 对 `EvalSymlinks(parent)` 仅当 `errors.Is(err, fs.ErrNotExist)` 时沿父路径向上回溯至最深已存在祖先执行 `EvalSymlinks`，再拼回未创建中间目录段与末级 `leaf`（严禁对 `leaf` 调 `EvalSymlinks`），其余一切错误（权限拒绝、坏软链循环、I/O 错误等）一律包装 `*model.Error` 向上返回不吞；P2-h：抽泛型 `summarizeItemsChange` 并复用 `writeAtomicTempFile` | 损坏/篡改漏检、I/O 错误被静默吞成空索引、孤儿清理误删软链/目录、并发 TOCTOU、桶键分裂 | 须兼容旧索引 `Revision==""` 并避免影响合法历史读取 |
| `internal/settings/history_unix.go` | P1-7：对齐 `settings-locks` 目录/文件安全校验基线（只读缺失不建目录、已有不安全目录绝不 `chmod`）；P1-8：零第三方依赖（`I04`）下 Darwin 规范化边界为软链祖先展开 + `strings.ToLower` 大小写折叠 + 未建目录创建前后稳定（不引入 `golang.org/x/text`；因 Go stdlib `filepath.EvalSymlinks` 仅对软链调 `os.Readlink` 不调 macOS `F_GETPATH`，已建/未建非软链段 NFC/NFD 异形均属零依赖显式边界），末级不跟随软链；K04：删除重复的 `atomicWritePrivateFile` 临时文件写入实现，薄封装复用 `writeAtomicTempFile` 并传入 Unix `onTempFile` 钩子（校验 `Stat` 权限与非软链）及 `perm=0o600` | 软硬链/弱权限风险、APFS 大小写别名分裂桶键与原子写重复 | 需保持目标创建前后桶键稳定及保留 `ctx.Err()` 检查 |
| `internal/settings/history_windows.go` | P1-7：对齐句柄固定与私有 DACL 安全基线（只读缺失不建目录、不弱化修复）；P1-8：对齐 Windows 卷规范键，末级不跟随软链；K04：删除重复的 `atomicWritePrivateFile` 临时文件写入实现，薄封装复用 `writeAtomicTempFile` 并传入 Windows `onTempFile` 钩子（打开态校验句柄 DACL/重解析点） | Windows 下跨路径别名/ACL 绕过风险与原子写重复 | 无 Windows 真机，须通过交叉编译与 `go vet` |
| `internal/settings/history_test.go` | P1-12：补 `-race` 并发、软硬链/弱权限/篡改、摘要空切片归一化与 APFS 别名单测（聚焦大小写别名、软链父目录与未建子目录稳定性，不写失真的已存在非软链目录 NFC/NFD 等值断言） | 核心安全与并发场景缺验证 | 无 |
## 已有实现与方案
- 复用与新增：复用同包冻结的 `writeAtomicTempFile(dir, pattern, dst string, data []byte, perm os.FileMode, onTempFile func(*os.File) error) error`（保留 `history_unsupported.go:15` 桩兼容）与 `settings-locks` 安全校验逻辑；新增泛型辅助 `summarizeItemsChange` 替换重复规则/日程摘要比较代码。
## 实施步骤
1. 在 `internal/settings/history.go` 落实 P1-3、P1-4（含孤儿快照清理安全门禁：`P1-7` 桶目录校验 + `validSnapshotFileName` + `os.Lstat` 普通文件判定 + 非 `ErrNotExist` 错误上抛）、P1-5、P1-6、P1-8（`EvalSymlinks(parent)` 仅 `errors.Is(err, fs.ErrNotExist)` 时向上回溯已存在祖先并拼回未创建中间段与末级 `leaf`，禁对 `leaf` 调 `EvalSymlinks`，其余错误包装 `*model.Error` 上抛）及 P2-h（泛型 `summarizeItemsChange`）。
2. 在 `internal/settings/history_unix.go` 与 `history_windows.go` 落实 P1-7 安全基线、P1-8 平台规范键（Darwin 零依赖边界：软链祖先展开 + `strings.ToLower` 大小写折叠 + 未建目录创建前后稳定，不引 `x/text`，已建/未建非软链段 NFC/NFD 异形均属显式边界；Windows 卷规范且末级不跟随软链），并删除各自重复的 `atomicWritePrivateFile` 临时文件写入实现，薄封装复用 `writeAtomicTempFile` 传入各自平台 `onTempFile` 钩子。
3. 在 `internal/settings/history_test.go` 补齐 `-race` 并发、软硬链/弱权限/正文篡改、旧索引兼容、摘要归一化、APFS 别名单测（聚焦大小写别名、软链父目录与未建子目录稳定性，不写失真的已存在非软链目录 NFC/NFD 等值断言）及系统错误上抛用例。
4. 停止写入并交付修改文件清单、短摘要与风险说明；由独立只读 `verifier` 执行聚焦测试与交叉 `go test -c`。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R04 | `readIndexTolerantLocked` 上抛 `CodeIO`/`CodePermissionDenied`/`CodeMessageTooLarge`，仅 JSON/版本损坏容错重建；清扫孤儿快照前先通过 `P1-7` 桶目录校验，仅删匹配 `validSnapshotFileName` 且 `os.Lstat` 为普通文件（跳过软链/子目录，非 `ErrNotExist` 上抛）；`os.Lstat` 仅吞 `ErrNotExist`；`history.go:275-276` 保留底层错误码 | 单元测试：`go test -race -count=1 ./internal/settings/...`（独立 verifier） | 测试通过且含权限/损坏/孤儿软链或子目录/篡改负向用例 |
| A02 | R04 | 过滤零值 `CreatedAt`、`TrimSpace` 摘要兜底、`Load` 校验修订且兼容旧索引 `Revision==""`、`SummarizeChange` 归一化 `nil` 与 `[]T{}`、`Latest` 经 `loadRecordLocked` 单次加锁消除 TOCTOU | 单元测试与 `-race` 并发测试（独立 verifier） | `-race` 无竞态且覆盖全部边界 |
| A03 | R04 | 历史目录/读写删符合安全基线（只读缺失不建目录、已有不安全目录不 `chmod`、末级不跟随软链）；`canonicalHistoryTargetPath` 仅 `fs.ErrNotExist` 回溯已存在祖先、其余错误上抛、Darwin 零依赖（软链祖先展开 + `strings.ToLower` + 未建目录稳定，不写已建非软链 NFC/NFD 失真断言）且 APFS 大小写/软链父目录/未建子目录与 Windows 桶键稳定 | 单元测试与交叉测试编译：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/settings` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/settings`（独立 verifier） | macOS 实测与双平台交叉测试编译均退出 0 |
| A04 | R04 | 泛型 `summarizeItemsChange` 消除重复摘要比较；`history_unix.go`/`history_windows.go` 删除各自重复的临时文件原子写实现并统一复用 `writeAtomicTempFile` 及平台 `onTempFile` 钩子 | diff 核对与单元测试通过（独立 verifier） | diff 实证复用无重复实现且单测全过 |
## 执行记录、结果与证据
- 实际修改与实施短摘要：已提交本地 commit `429dcc5`（`429dcc5f1a4270ccb335768a956fff44d66e4d0c`，4 文件 `+1399/-219`），完成 `HistoryStore` 索引容错与错误传播、修订核验、空切片摘要归一化、`Latest` 单锁防 TOCTOU、跨平台目录/文件安全基线、规范桶键、泛型摘要函数 `summarizeItemsChange`、复用 `writeAtomicTempFile` 与并发/安全/APFS 补测。
- 独立验证会话与短摘要：独立只读 `verifier` 复验通过
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：无持有锁
- 验证次数与重跑/修复原因：聚焦验收通过；停止边界、收口与阻塞：步 3 已收口，按 `repo-audit-loop` 规则延后至 Step 5 刷新最终 `head_commit` 后归档
## 完成与归档
- 收口结论：已完成（本地提交 `429dcc5`，待 Step 5 整批外审后归档）；迁移状态与记录：无历史来源
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-04-HistoryStore并发安全容错桶键与补测-已完成.md
