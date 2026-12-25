# 20261225-全仓审计Batch06-CLI与守护进程入口-05 整批末尾回归与RuntimeGate确认
- 系列标识：20261225-全仓审计Batch06-CLI与守护进程入口
- 任务编号：20261225-全仓审计Batch06-CLI与守护进程入口-05
- 任务类型：末尾回归确认任务（纯验证）
- 总计划：[20261225-全仓审计Batch06-CLI与守护进程入口](【20261225-全仓审计Batch06-CLI与守护进程入口】.md)
- 对应需求：R05
- 状态：已完成
- 实际完成时间：2026-12-25
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch06-CLI与守护进程入口/待办事项-20261225-全仓审计Batch06-CLI与守护进程入口-05-整批末尾回归与RuntimeGate确认-已完成.md
- 步号：3
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：05；创建/更新时间：2026-12-25 19:55 +0800 / 2026-12-25 21:13 +0800
- 系列占用主会话 ID：无；文档操作执行者：b06-archive（holder_type: document_executor）
- 实施执行者/会话：不适用（纯验证）；独立验证者/会话：b06-t04-t05-ver（`#39`）、b06-p2-ver（`#47`）
- 选中范围与硬停止边界：Batch-06 全量选中（01..05），已通过本地独立验收、Stage B 终审与末轮 P2 复验，执行 Step 5 终审归档。

## 目标与必要背景
在 Batch-06 全部 4 个实施任务完成后执行整批全仓 `-race` 回归、跨平台交叉静态检查与编译验证、Overlay `stack:backend-service` Runtime Gate 实测及 30x 定向竞态压力复验，并如实记录 `golangci-lint` 与 Win/Linux 真机 `not measured` 留痕。
- 独立目标：完成 Batch-06 整批只读末尾回归与 Runtime Gate 确认。
- 交付物：客观命令输出、退出码、竞态统计与 `not measured` 留痕摘要。
- 验收：全部可执行检查退出 0、`gofmt -l` 为空、`go.mod` 零改动零第三方依赖、跨批移交边界完整。
- 本任务聚焦验证：全仓 `bash build/ci/unix-go-test.sh --mode macos --race`、Windows (`amd64`/`arm64`) 与 Linux (`amd64`) `CGO_ENABLED=0` 交叉 `go vet`/`go test -c -o /dev/null`、30x 定向竞态复验与静态卫生核验。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；前置未完成则直接报阻塞。
- 引用契约与不变量：I01, I03, I04
- 写入范围：无

## 前置依赖与开始条件
- 前置任务：步序表中位于其前的全部任务
- 外部前提：无
- 必需交付物与调度依据：纯验证末尾回归，位于步序表最后一步且唯一，前置 01..04 全部已完成。

## 授权与范围
- 已批准与边界：仅执行只读验证命令，严禁修改任何工作区文件（临时产物仅限 `/tmp/`）。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/cli`, `cmd/displaykvmd`, `go.mod`（只读） | 全量回归、跨平台交叉验证与依赖/格式核验 | 缺少整批发布前动态验证门禁 | 无（纯只读） |

## 已有实现与方案
- 复用与新增：直接复用仓库既有 CI 入口 `build/ci/unix-go-test.sh --mode macos --race`。

## 实施步骤
1. 核对前置 01..04 均已完成，且 `git diff --name-only <base_commit>..HEAD` 未越界触碰已封板包与 `go.mod`。
2. 执行 `bash build/ci/unix-go-test.sh --mode macos --race` 确认全仓 macOS arm64 `-race` 与 `go vet` 通过。
3. 执行交叉验证：`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./internal/cli ./cmd/displaykvmd`、`CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go vet ./internal/cli ./cmd/displaykvmd`、`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./internal/cli ./cmd/displaykvmd` 及对应三目标 `go test -c -o /dev/null ./internal/cli ./cmd/displaykvmd`。
4. 执行 30x 定向竞态复验：针对本批新增的异步 `apply` 集成、双屏预览并发防冲突、历史并发读写回退、`EventResume` 自愈 `SkipGuaranteed` 与 256 提交回收单测执行 `go test -race -count=30 -run '<新增测试正则>' ./internal/cli ./cmd/displaykvmd`（核对 0 失败、0 竞态）。
5. 核验 Overlay `stack:backend-service` Runtime Gate（确认无 10s 超时堆积、无未脱敏路径泄露、无越界 `go.mod` 变更、`gofmt -l internal/cli cmd/displaykvmd` 输出为空）；检查 `golangci-lint`（未安装则标 `not measured`）与 Win/Linux 真机运行态（标 `not measured`）。
6. 回报全部客观命令输出与结论（不改工作区文件）。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R05 | `bash build/ci/unix-go-test.sh --mode macos --race` 退出 0；`go.mod` 零改动且零第三方依赖；`gofmt -l internal/cli cmd/displaykvmd` 为空 | 集成测试与静态检查（回归 `verifier`，macOS arm64） | 命令退出码 0 与耗时 |
| A02 | R05 | Windows (`amd64`/`arm64`) 与 Linux (`amd64`) `CGO_ENABLED=0` 交叉 `go vet` 与 `go test -c -o /dev/null` 全部退出 0 | 静态检查与交叉编译验证（回归 `verifier`） | 6 项交叉命令全 exit 0 |
| A03 | R05 | 新增并发/热重载/预览/自愈用例 `go test -race -count=30` 全部通过（0 失败 0 竞态）；`golangci-lint` 与 Win/Linux 真机运行态如实标 `not measured` | 竞态压力测试与文档读回（回归 `verifier`） | 30/30 PASS 及留痕表 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：不适用（纯验证）
- 独立验证会话与短摘要：`b06-t04-t05-ver` `#39` `[PASS]`（`fa84ea9..304ffc2`，27 文件：`internal/cli/` 13 + `cmd/displaykvmd/` 14，`go.mod` 零改动）：① `gofmt -l` 输出为空；② `bash build/ci/unix-go-test.sh --mode macos --race` exit 0（`37.169s`）；③ `windows/amd64`、`windows/arm64`、`linux/amd64` `CGO_ENABLED=0` 交叉 `go vet` 与 `go test -c -o /dev/null` 9/9 exit 0；④ 11 项核心并发用例 `go test -race -count=30` exit 0（`56.903s`，0 失败 0 竞态）。随后 Stage B Carbon High `#43`（`20261225-06-diff/result.md`）首行 `终审通过`（`P0=0, P1=0, P2=3`），末轮 P2 修复 `aa2ce86` 经 `b06-p2-ver` `#47` `[PASS]` 复验通过（`gofmt -l` exit 0、`unix-go-test.sh --mode macos --race` exit 0 `36s`、三平台交叉 `go vet`/`go test -c` 全 exit 0；最终 `fa84ea9..aa2ce86` 共 6 笔提交 27 文件 `+2839/-192`，`go.mod` 零改动）。`not measured`：`golangci-lint`（未安装）、Windows/Linux 真机运行态、桌面前端 UI/E2E 与真实显示器 DDC/CI 硬件通路。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：整批回归 1 次（`304ffc2` `#39` `[PASS]`）；Stage B 末轮 P2 复验 1 次（`aa2ce86` `#47` `[PASS]`）；停止边界、收口与阻塞：已收口通过

## 完成与归档
- 收口结论：已完成（已通过 Stage B 终审与末轮 P2 复验）；迁移状态与记录：由 Step 5 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch06-CLI与守护进程入口/待办事项-20261225-全仓审计Batch06-CLI与守护进程入口-05-整批末尾回归与RuntimeGate确认-已完成.md
