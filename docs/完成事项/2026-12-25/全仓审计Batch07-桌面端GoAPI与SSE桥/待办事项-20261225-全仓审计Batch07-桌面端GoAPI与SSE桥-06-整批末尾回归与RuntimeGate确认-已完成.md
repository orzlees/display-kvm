# 20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-06 整批末尾回归与RuntimeGate确认
- 系列标识：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥
- 任务编号：20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-06
- 任务类型：末尾回归确认任务（纯验证）
- 总计划：[【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】](【20261225-全仓审计Batch07-桌面端GoAPI与SSE桥】.md)
- 对应需求：R06
- 状态：已完成
- 实际完成时间：2026-12-25
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-06-整批末尾回归与RuntimeGate确认-已完成.md
- 步号：3
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：06；创建/更新时间：2026-12-25 21:40 +0800 / 2026-12-25 22:25 +0800
- 系列占用主会话 ID：无；文档操作执行者：b07-archive（holder_type: document_executor）
- 实施执行者/会话：不适用（纯验证）；独立验证者/会话：b07-w2-t06-ver（`#120`/`#124`）、b07-sb-ver（`#132`）
- 选中范围与硬停止边界：Batch-07 全量选中（01..06），已通过本地独立验收、Stage B R2 Carbon 终审（`P0=0, P1=0, P2=0`）与 `b07-sb-ver` `#132` `[PASS]` 复验，执行 Step 5 终审归档。

## 目标与必要背景
在 Batch-07 全部实施任务（01..05）完成后，由独立只读回归 `verifier` 对全仓 Go 模块、桌面模块、`desktop/tests/*`、三平台交叉静态检查/测试编译及关键并发路径 30x `-race` 压测执行整批 Runtime Gate 确认，核实零回归、零竞态、零新增第三方依赖、零越界文件修改，并对受限环境项（`golangci-lint`、Windows WebView2 / Linux GTK3+WebKit2GTK 4.1 真机运行态、前端 UI/E2E、物理 DDC 显示器）合规留痕 `not measured`。

- 独立目标：完成 Batch-07 整批只读全量回归、三平台交叉校验、30x 定向竞态压测与红线审计，出具客观证据。
- 交付物：客观命令退出码、耗时统计、变更文件白名单审计结论与 `not measured` 留痕表。
- 验收：全部可运行回归、交叉校验与 30x `-race` 压测退出码均为 0，`gofmt -l` 为空，`go.mod`/`desktop/go.mod`/`desktop/go.sum` 零变更，全部改动文件严格落在 01..05 白名单内。
- 本任务聚焦验证：执行本任务末尾全量回归、跨平台交叉校验与 30x 竞态压测命令清单（macOS arm64 宿主只读验证）。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K01, K02, K03, K04, I01, I02, I03, I04
- 写入范围：无

## 前置依赖与开始条件
- 前置任务：步序表中位于其前的全部任务
- 外部前提：无
- 必需交付物与调度依据：必须确认 01..05 全部状态为 `已完成` 且无未提交脏改；本任务为唯一末尾只读回归任务，不与任何任务并行。

## 授权与范围
- 已批准与边界：仅只读执行命令与核查 `git status`/`git diff`；严禁修改任何业务代码、测试代码、计划文档或 `go.mod`；临时产物（如有）仅放 `/tmp/` 并列明路径。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| 只读核验全仓与 `desktop/` 模块 | 核实 Batch-07 跨任务整体协同、零回归、零越界与依赖不变 | 缺少整批 Runtime Gate 实测证据无法进入 Stage B 终审 | 只读无写入风险 |

## 已有实现与方案
- 复用与新增：直接复用仓库标准 CI 脚本 `build/ci/unix-go-test.sh --mode macos --race`、标准 `go test`/`go vet`/`gofmt` 与 `git diff --stat`。

## 实施步骤
1. 核对前置 01..05 全部已完成、工作区干净（忽略无关 `.omc/`），并执行 `git diff --name-only f2808aabf52ad3a40f303320143df4d94383c8e3..HEAD` 核验所有改动严格落在 01..05 写入白名单内且 `go.mod`、`desktop/go.mod`、`desktop/go.sum` 零变更。
2. 执行根与桌面完整测试门禁：`bash build/ci/unix-go-test.sh --mode macos --race` 与 `cd desktop && go test -race -count=1 ./... && go vet ./...`。
3. 执行三平台交叉校验（`GOOS=windows GOARCH=amd64`、`GOOS=windows GOARCH=arm64`、`GOOS=linux GOARCH=amd64`）：对根模块受影响包 `./internal/model ./internal/settings ./cmd/displaykvmd` 与桌面模块 `./api ./app` 分别运行 `go vet` 与 `go test -c -o /dev/null`。
4. 执行 30x 定向 `-race` 竞态压测：覆盖 `internal/settings` 历史跨进程锁、`desktop/api` 在线真实排他锁协同、SSE 溢出回拉与 32 上限、`targets` 锁外并发读、预览状态机与互斥、`displays` 批量互换与缓存隔离、`schedules` 夏令时预览。
5. 运行 `gofmt -l` 核对全部改动 `.go` 文件格式零差异；检查 `golangci-lint` 是否安装，若未安装如实登记 `not measured`（严禁擅自安装），并汇总 Windows WebView2 / Linux GTK3+WebKit2GTK 4.1 真实打包态（含核验 `wails://` 发起 `/api/v1/bootstrap` 与 `/api/v1/events` 是否附带 `Origin: null`，必返 `200` 且 `0` 次 `403`）、前端 UI/E2E 与物理外接屏 `not measured` 留痕。

## 验收标准与验证方法
<!-- 提示：中高复杂度实施任务至少含 1 条负向/边界/异常或回归防护聚焦用例 -->
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R06 | `bash build/ci/unix-go-test.sh --mode macos --race` 与 `cd desktop && go test -race -count=1 ./... && go vet ./...` 全部通过且退出码为 0 | 回归验证（独立只读回归 `verifier`） | 全仓与桌面模块 `-race` / `go vet` exit 0 输出与耗时 |
| A02 | R06 | Win `amd64`/`arm64` 与 Linux `amd64` 三平台交叉 `go vet` 与 `go test -c -o /dev/null`（根受影响包 + `desktop/api` + `desktop/app`）全部 exit 0 | 跨平台交叉静态与测试编译验证（独立只读回归 `verifier`） | 三平台全部交叉命令 exit 0 |
| A03 | R06 | 关键并发与状态机用例 30x `-race`（`-count=30`）零竞态、零偶发失败 | 定向 30x 并发压测验证（独立只读回归 `verifier`） | 30x `-race` 全绿输出与耗时 |
| A04 | R06 | 变更文件 100% 落在白名单内，`gofmt -l` 为空，`go.mod`/`desktop/go.mod`/`desktop/go.sum` 零变更，`golangci-lint` 与 Win/Linux 真机运行态等如实标 `not measured` | 静态与红线只读核查（独立只读回归 `verifier`） | `git diff --name-only`、`gofmt -l` 空输出与 `not measured` 清单 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：不适用（纯验证）
- 独立验证会话与短摘要：① 首轮 `#120` 检出 `desktop/api/server.go:530` 4xx 兜底回归（`tests/overview` 404≠409），已于 `16c5dd3` 修复并经 `#124` `[PASS]` 复验通过（`desktop` 15/15 包 `11s`、`unix-go-test.sh --mode macos --race` `43s`、三平台交叉 `go vet`/`go test -c` 全 exit 0、30x `-race` `internal/settings` `99.901s` + `desktop/api` `24.836s` 零竞态零失败）；② Stage B R1（`20261225-07-diff`）返修 `321ea0d` 经 `b07-sb-ver` `#132` `[PASS]`（`gofmt -l` 0 告警、`unix-go-test.sh --mode macos --race` `41s`、`windows/amd64`/`windows/arm64`/`linux/amd64` 交叉 `./internal/settings` 全 exit 0）；③ Stage B R2 外部 MCP Carbon（`20261225-07-diff-r2/.gemini-task/20261226-004226/result.md`）首行 `终审通过`（`P0=0, P1=0, P2=0`）；最终 `f2808aa..321ea0d` 共 7 笔提交（`9720de9`、`bc1772a`、`cf2b943`、`a98e2af`、`7de0f91`、`16c5dd3`、`321ea0d`），44 文件 `+9035/-673`，`go.mod`/`desktop/go.mod`/`desktop/go.sum`/`internal/winsec/`/`third_party/m1ddc/` 零改动。`not measured`：`golangci-lint`（未安装）、Windows 11 WebView2 / Linux GTK3+WebKit2GTK 4.1 真机打包运行态（含 `B07-X3` `wails://` `Origin: null` 核验）、物理 DDC/CI 外接显示器、前端 UI/E2E。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：不适用
- 验证次数与重跑/修复原因：回归 3 次（`#120` `[FAIL]`→`16c5dd3`→`#124` `[PASS]`；`321ea0d`→`#132` `[PASS]`）；停止边界、收口与阻塞：已通过 Stage B R2 Carbon 终审收口

## 完成与归档
- 收口结论：已完成（已通过 Stage B R2 Carbon 终审 `P0=0, P1=0, P2=0` 与 `b07-sb-ver` `#132` `[PASS]`）；迁移状态与记录：由 Step 5 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：未归档
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch07-桌面端GoAPI与SSE桥/待办事项-20261225-全仓审计Batch07-桌面端GoAPI与SSE桥-06-整批末尾回归与RuntimeGate确认-已完成.md
