# 20261225-全仓审计Batch01-数据模型配置与安全底座-05 跨平台锁与winsec加固及POSIX补测
- 系列标识：20261225-全仓审计Batch01-数据模型配置与安全底座
- 任务编号：20261225-全仓审计Batch01-数据模型配置与安全底座-05
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch01-数据模型配置与安全底座](【20261225-全仓审计Batch01-数据模型配置与安全底座】.md)
- 对应需求：R05
- 状态：已完成
- 实际完成时间：2026-12-25 09:59 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-05-跨平台锁与winsec加固及POSIX补测-已完成.md
- 步号：2
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：05；创建/更新时间：2026-12-25 08:45 +0800 / 2026-12-25 09:59 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：待派独立 self；独立验证者/会话：待派独立只读 verifier
- 选中范围与硬停止边界：待双门禁 Plan Review 通过并获确认后执行
## 目标与必要背景
对应 Batch-01 证伪收敛项 **T5**（P1-6、P1-12、P2-d、P2-e、P2-f；明确跳过 P2-i DLL 下沉）。
- 独立目标：加固跨平台锁与 `winsec`（错误码保留、Windows ACL 严格位掩码与错误路径脱敏、`SystemDirectory` 仅缓存成功结果且瞬时失败可重试、`checkSettingsLockDirectories` 显式传 `uid int` 与 `cause` 脱敏），并新建 `lock_unix_test.go`
- 交付物：`internal/settings/{lock_unix.go,lock_windows.go,lock_windows_test.go,lock_unix_test.go(新建)}`、`internal/winsec/{winsec_windows.go,winsec_windows_test.go}`
- 验收：macOS `-race` 单测、Windows/Linux 交叉 `go vet` 及交叉 `go test -c -o /dev/null` 分包通过；明确不执行 P2-i DLL 下沉
- 本任务聚焦验证：`go test -race -count=1 ./internal/settings/... ./internal/winsec/...`、`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings ./internal/winsec`、`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings` 及对应分包交叉 `go test -c -o /dev/null`
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K05, I02, I04
- 写入范围：`internal/settings/lock_unix.go`, `internal/settings/lock_windows.go`, `internal/settings/lock_windows_test.go`, `internal/settings/lock_unix_test.go`, `internal/winsec/winsec_windows.go`, `internal/winsec/winsec_windows_test.go`
## 前置依赖与开始条件
- 前置任务：[20261225-全仓审计Batch01-数据模型配置与安全底座-01](待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-01-模型契约与严格解码-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：依赖前置任务冻结的错误模型契约；与同一步任务零文件重叠，可并行
## 授权与范围
- 已批准与边界：仅修改/新建下表 6 个文件；严禁修改 `document*.go`、`store*.go`、`atomic*.go`、`history*.go`；严禁执行 P2-i DLL 下沉；verifier 只读不改工作区
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/settings/lock_unix.go` | P2-f：`lock_unix.go:37` 保持核验 `env.UID == os.Getuid()`，真正硬编码 `os.Getuid()` 在 L87/L109/L119；**保持跨平台 `checkSettingsLock(file *os.File) error` 单参数签名不变（不碰 `store.go:189`）**，仅给 `checkSettingsLockDirectories(path string, uid int)` 传 `uid`（`acquireSettingsLock` 传 `env.UID`，`checkSettingsLock` L94 传 `os.Getuid()`）；并补进程内 `cause` 不在 `Message` 暴露路径 | UID 校验来源未参数化、错误文本泄漏本机路径 | 不改 `checkSettingsLock` 签名，零外溢风险 |
| `internal/settings/lock_unix_test.go`（新建） | P1-12：隔离覆盖 `privateSettingsDirectory` 与祖先/权限边界 | POSIX 锁目录安全分支缺单测 | 无 |
| `internal/settings/lock_windows.go` | P1-6：`lock_windows.go:131-134` 错误码保留；P2-d：`checkWindowsSettingsACL(file, sid, private, configDirectory, directory bool)` 增 `directory bool` 并设 `RejectUnknownMaskBits: true`，锁文件不传 `AllowAddSubdirectory: true`；`384/387` 行路径移入 `cause` 不入 `Message` | 锁文件 ACL 校验偏松、错误码丢失、路径泄漏 | 无 Windows 真机，依赖交叉 vet 与 `test -c` |
| `internal/settings/lock_windows_test.go` | 更新 `checkWindowsSettingsACL` 新签名调用并补负向用例 | 交叉测试编译失败 | 无 |
| `internal/winsec/winsec_windows.go` | P2-e：`SystemDirectory()` 改用 `sync.Mutex` + `cached string`（或 `atomic.Pointer[string]`）缓存结果，**仅缓存成功结果、瞬时失败可重试**（不用 `sync.Once` 以防一次失败永久固化） | 重复触发 `GetSystemDirectoryW` 系统调用 | 并发安全须经锁或原子指针保障 |
| `internal/winsec/winsec_windows_test.go` | 补 `SystemDirectory` 成功缓存与失败不固化相关用例 | 覆盖不足 | 无 |
## 已有实现与方案
- 复用与新增：复用既有 `winsec.DACLPolicy.RejectUnknownMaskBits` 与 `model.NewError`；`lock_unix_test.go` 使用 `t.TempDir()` 隔离环境不污染真实配置目录。
## 实施步骤
1. 在 `internal/settings/lock_unix.go` 保持 `checkSettingsLock(file *os.File) error` 单参数签名不变（不碰 `store.go:189`），仅给 `checkSettingsLockDirectories(path string, uid int)` 增加 `uid` 参数替换 L109/L119 硬编码（`acquireSettingsLock` 传 `env.UID`，`checkSettingsLock` L94 传 `os.Getuid()`，保留 L37 `env.UID == os.Getuid()` 校验与 L87 既有 `os.Getuid()` 核验），并将路径信息移入 `cause` 不暴露在 `Message` 中。
2. 在 `internal/settings/lock_windows.go` 保留 `131-134` 错误码，给 `checkWindowsSettingsACL(file, sid, private, configDirectory, directory bool)` 增加 `directory bool` 参数并开启 `RejectUnknownMaskBits: true`（仅目录场景按需传 `AllowAddSubdirectory: true`，锁文件禁传），并将 `384/387` 行路径移入 `cause`；同步更新 `lock_windows_test.go`。
3. 在 `internal/winsec/winsec_windows.go` 为 `SystemDirectory` 增加 `sync.Mutex` + `cached string`（或 `atomic.Pointer[string]`）缓存，仅缓存成功结果、瞬时失败可重试，并补充 `winsec_windows_test.go`（不动 DLL 加载分层，明确跳过 P2-i）。
4. 新建 `internal/settings/lock_unix_test.go` 隔离覆盖 `privateSettingsDirectory` 与祖先/权限边界；停止写入并交付独立只读 `verifier` 复验。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R05 | `lock_unix.go` 保持 `checkSettingsLock` 单参数签名不变、`checkSettingsLockDirectories` 接收 `uid int` 替换 L109/L119 硬编码且 `Message` 不暴露路径（保留 `cause`）；新建 `lock_unix_test.go` 覆盖 `privateSettingsDirectory` 合法与祖先/权限负向边界 | 单元测试：`go test -race -count=1 ./internal/settings/... ./internal/winsec/...`（独立 verifier） | macOS `-race` 通过且含新建测试 |
| A02 | R05 | `lock_windows.go` 保留 `131-134` 错误码，`checkWindowsSettingsACL` 冻结 5 参数签名（含 `directory bool`）、`RejectUnknownMaskBits: true` 且锁文件不传 `AllowAddSubdirectory: true`，`384/387` 路径移入 `cause`；`winsec.SystemDirectory` 使用 `sync.Mutex`+`cached string`（或 `atomic.Pointer[string]`）仅缓存成功结果且未执行 P2-i | 静态检查与交叉编译：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings ./internal/winsec`、`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/settings` 及分包 `go test -c -o /dev/null`（独立 verifier） | 交叉 `go vet` 与分包 `go test -c` 均退出 0 |
| A03 | R05 | `lock_windows_test.go` 与 `winsec_windows_test.go` 同步新签名并无编译错误 | 静态检查与单元测试编译：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/settings` 与 `./internal/winsec`（独立 verifier） | 退出 0 且无告警错误 |
## 执行记录、结果与证据
- 实际修改与实施短摘要：已提交本地 commit `2138dea`（`2138dea764af01410b4f2c341aa59d2d86b9479d`，6 文件 `+618/-42`，新建 `internal/settings/lock_unix_test.go`），完成跨平台锁 ACL/UID 加固、错误脱敏与 `winsec.SystemDirectory` 仅成功缓存（未执行 P2-i DLL 下沉）。
- 独立验证会话与短摘要：独立只读 `verifier` 复验通过
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：无持有锁
- 验证次数与重跑/修复原因：聚焦验收通过；停止边界、收口与阻塞：步 2 已收口，按 `repo-audit-loop` 规则延后至 Step 5 刷新最终 `head_commit` 后归档
## 完成与归档
- 收口结论：已完成（本地提交 `2138dea`，待 Step 5 整批外审后归档）；迁移状态与记录：无历史来源
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch01-数据模型配置与安全底座/待办事项-20261225-全仓审计Batch01-数据模型配置与安全底座-05-跨平台锁与winsec加固及POSIX补测-已完成.md
