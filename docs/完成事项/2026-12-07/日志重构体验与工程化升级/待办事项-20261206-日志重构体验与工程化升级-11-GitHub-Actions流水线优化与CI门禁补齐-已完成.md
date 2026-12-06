# 20261206-日志重构体验与工程化升级-11 GitHub-Actions流水线优化与CI门禁补齐
- 系列标识：20261206-日志重构体验与工程化升级
- 任务编号：20261206-日志重构体验与工程化升级-11
- 任务类型：实施任务
- 总计划：[日志重构体验与工程化升级](【20261206-日志重构体验与工程化升级】.md)
- 对应需求：R11
- 状态：已完成
- 实际完成时间：2026-12-07
- 当前文件位置：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-11-GitHub-Actions流水线优化与CI门禁补齐-已完成.md
- 步号：8
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：11；创建/更新时间：2026-12-06T23:12:26+08:00 / 2026-12-07T02:27:11+08:00
- 系列占用主会话 ID：d5630ce2-7038-4860-9c89-50eac885a8c8；文档操作执行者：direct_session（d5630ce2-7038-4860-9c89-50eac885a8c8，holder_type=direct_session）
- 实施执行者/会话：swarm worker `ci-11`（`37aed5b2-cee5-4958-9151-ad881a6cb817`，workspace=share）；独立验证者/会话：swarm worker `verifier-11`（`51e0214e-b00e-4fb7-b983-8f29a545cb7b`，只读 workspace=inherit）
- 选中范围与硬停止边界：已选中（本轮选中 03–14；步 8 与 12 并行实施并分别独立聚焦验证）

## 目标与必要背景
当前 `.github/workflows/ci-test.yml` 与 `.github/workflows/build.yml` 存在多处可维护性与执行效率问题：未开启 Go/npm 缓存、手工硬编码 `DESKTOP_MODULES` 易随 `desktop/go.mod` 漂移、`desktop-linux-amd64`/`desktop-linux-arm64` 大段重复、`windows-native` 内联约 285 行 PowerShell 脚本、`ci-test.yml` 与 `build.yml` 测试逻辑与 runner 版本未统一、`core` 串行任务不必要地阻塞桌面 GUI 构建、Linux 容器每次重复安装 `apt` 依赖；同时 `ci-test.yml` 缺少前端 Biome lint / `typecheck` / `test` / `build`、Go `-race`、`golangci-lint`、Windows 完整 `go vet`（曾因 `unsafeptr` 绕过）与合理 `paths` 过滤，且 Release 未能按语义化 tag 智能区分 prerelease 与正式版。

- 独立目标：全面重构并优化 `.github/workflows/ci-test.yml` 与 `.github/workflows/build.yml`，抽离独立 Windows PowerShell 脚本、新增 `.golangci.yml` 并实现 Release 智能预发布判定。
- 交付物：优化后的 `.github/workflows/ci-test.yml`、`.github/workflows/build.yml`、`.golangci.yml`、抽离后的 `build/ci/windows-native.ps1` 及对应的静态与脚本聚焦验证。
- 验收：工作流全部开启 Go/npm 缓存；`desktop/go.mod` 依赖改为动态解析替代硬编码 `DESKTOP_MODULES`；`desktop-linux-amd64/arm64` 合并为 `matrix`；`windows-native` ~285 行内联 PowerShell 抽离为仓库脚本 `build/ci/windows-native.ps1`；`ci-test.yml` 与 `build.yml` 统一跨平台测试逻辑与固定 runner；解除 `core` 对桌面 GUI 构建的不必要串行阻塞并优化 Linux 容器 `apt` 缓存；`ci-test.yml` 补齐前端 Biome lint + `typecheck` + `test` + `build`、Go `-race`、`golangci-lint`、无 `-unsafeptr=false` 绕过的完整 Windows `go vet` 以及合理 `paths` 过滤；Release 任务对含 `-` 的 tag（如 `v1.0.0-rc.1`/`-beta`）自动标 `--prerelease`，正式语义化 tag 发布正式 Release；本地工作流 YAML 语法、静态检查与脚本逻辑测试通过。
- 本任务聚焦验证：对 YAML 语法与工作流结构执行静态检查（Python YAML 解析 + `actionlint` 若本机可用），对动态解析 `desktop/go.mod` 与 tag prerelease 判定逻辑执行单元测试/聚焦脚本测试，并在本地针对新增 `.golangci.yml` 与前端 Biome 门禁命令执行静态检查。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 写入范围：`.github/workflows/ci-test.yml`、`.github/workflows/build.yml`、`.golangci.yml`（新建）、`build/ci/windows-native.ps1`（新建）及必要的脚本/CI 聚焦测试辅助。

## 前置依赖与开始条件
- 前置任务：[20261206-日志重构体验与工程化升级-03](待办事项-20261206-日志重构体验与工程化升级-03-Windows安全底座抽取与Vet合规修复-已完成.md)、[20261206-日志重构体验与工程化升级-06](待办事项-20261206-日志重构体验与工程化升级-06-前端Biome工程化与死代码Context拆分-已完成.md)、[20261206-日志重构体验与工程化升级-08](待办事项-20261206-日志重构体验与工程化升级-08-配置改动历史持久化与原子回退能力-已完成.md)、[20261206-日志重构体验与工程化升级-10](待办事项-20261206-日志重构体验与工程化升级-10-设置页重构与原生对话框防误丢接入-已完成.md)
- 外部前提：无
- 必需交付物与调度依据：依赖 Windows `unsafeptr` vet 修复（03）、前端 Biome 脚本就绪（06）及全部 Go/前端主线改动收口（08/10），确保新增 `golangci-lint`、Biome 与无绕过 Windows `go vet` 门禁在当前代码树上一次通过；本任务与步 9 文档升级任务写入范围完全无交集，可同一步并行实施与独立验证。

## 授权与范围
- 已批准与边界：仅在用户选中本任务并授权后修改下表 CI/工作流与构建脚本文件；严禁触发远端 `git push` 或创建远端 Release/Tag，不修改业务源码与文档；`verifier` 只读不改工作区。

| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `.github/workflows/ci-test.yml` | 补齐 Go/npm 缓存、前端 Biome lint + `typecheck` + `test` + `build`、Go `-race`、`golangci-lint`、无 `-unsafeptr=false` 的 Windows 完整 `go vet`、统一跨平台测试逻辑与固定 runner、合理 `paths` 过滤 | PR/主干缺乏前端与 Go 竞态/lint/vet 强门禁 | 须核对 `paths` 过滤确保不漏跑核心配置、工作流自身与前端/Go 变更 |
| `.github/workflows/build.yml` | 开启 Go/npm 缓存、动态解析 `desktop/go.mod` 替代手工 `DESKTOP_MODULES`、合并 `desktop-linux-amd64/arm64` 为 `matrix`、调用抽离后的 `build/ci/windows-native.ps1`、统一固定 runner 与测试逻辑、解除 `core` 对桌面 GUI 构建的不必要串行阻塞、优化 Linux 容器 `apt` 缓存、实现 Release tag 含 `-` 自动 `--prerelease` 与正式语义化 tag 发正式 Release | 构建慢、脚本臃肿难维护、正式 tag 误发为 prerelease | 须完整保留产物命名、SHA-256 校验与 NOTICE/许可门禁 |
| `build/ci/windows-native.ps1`（新建） | 抽离原 `build.yml` 中 `windows-native` ~285 行内联 PowerShell 逻辑并结构化参数与错误处理 | YAML 难以阅读、审查与复用 | 须与原 `windows-native` 构建/测试/产物产出 100% 等价 |
| `.golangci.yml`（新建） | 定义务实、无噪音且适配 Go 标准库与跨平台 build tag 的 `golangci-lint` 规则配置 | CI 引入 `golangci-lint` 时规则漂移或误报 | 仅启用高价值稳定 linter，避免阻塞合法跨平台底层代码 |

## 已有实现与方案
- 复用与新增：先通读现有 `.github/workflows/build.yml` 与 `ci-test.yml`，完整保留现有产物清单、macOS 15 runner 约定、`safe.directory` 与 Linux 工具载荷构建契约；复用仓库内 `build/` 目录放置独立 PowerShell 脚本。

## 实施步骤
1. 审阅 `.github/workflows/build.yml` 与 `ci-test.yml` 全部 job、依赖 DAG、环境变量与产物归档步骤，整理出无遗漏的等价迁移清单。
2. 抽离 `windows-native` 内联脚本至 `build/ci/windows-native.ps1`，并新增务实的 `.golangci.yml`（本地按需验证或静态校验）。
3. 重构 `.github/workflows/build.yml`：启用 Go/npm 缓存、动态解析 `desktop/go.mod`、合并 Linux 桌面构建为 `matrix`、解除 `core` 对桌面 GUI 构建的冗余串行依赖、优化 Linux 容器 `apt` 缓存、接入 `windows-native.ps1` 并实现 Release 智能 prerelease 判定。
4. 升级 `.github/workflows/ci-test.yml`：补齐前端 Biome/`typecheck`/`test`/`build`、Go `-race`、`golangci-lint`、恢复完整 Windows `go vet`（无 `-unsafeptr=false`）、统一固定 runner 与合理 `paths` 过滤。
5. 停止写入并交付修改文件清单、DAG 优化前后对比与建议验证范围；由独立只读 `verifier` 执行 YAML 静态校验、动态模块解析与 Release 判定逻辑聚焦测试以及本地 lint/vet 门禁校验；通过后仅暂存本任务文件执行本地 `git commit`。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R11 | `.github/workflows/ci-test.yml` 与 `build.yml` YAML 语法合法；Go/npm 缓存、Linux 桌面 `matrix`、Linux `apt` 缓存、固定 runner、`paths` 过滤、`core` 与桌面 GUI 解耦、`build/ci/windows-native.ps1` 抽离均按要求落位 | 静态检查与文档读回：Python YAML 解析校验、检查工作流 job DAG 与关键配置项（含 `actionlint` 若可用）（独立只读 verifier） | YAML 解析零错误且全部结构优化项逐条命中 |
| A02 | R11 | 动态解析 `desktop/go.mod` 脚本片段能准确产出模块列表（不再硬编码 `DESKTOP_MODULES`）；Release prerelease 判定对 `v1.0.0-rc.1`、`v1.0.0-beta.1` 输出 `--prerelease`，对 `v1.0.0`、`v1.2.3` 输出正式发布（无 `--prerelease`） | 聚焦集成测试：在沙箱/子 shell 对动态解析命令与多组 tag 样本执行断言校验（独立只读 verifier） | 模块解析非空且匹配 `desktop/go.mod`，多组 tag 判定 100% 准确 |
| A03 | R11 | `ci-test.yml` 中无 `-unsafeptr=false` 绕过，覆盖前端 Biome lint + `typecheck` + `test` + `build`、Go `-race`、`golangci-lint` 与完整 Windows `go vet`；本地复跑 `GOOS=windows GOARCH=amd64 go vet ./...`、前端 `npm run lint && npm run typecheck`（及 `golangci-lint` 若本机已安装）均通过 | 静态检查：核对 `ci-test.yml` 内容并在本机执行对应静态门禁命令（独立只读 verifier） | 无 `-unsafeptr=false` 残留，门禁命令退出码 0 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：`ci-11` 重构 `.github/workflows/build.yml` 与 `ci-test.yml`，新建 `.golangci.yml`（v2 schema）并抽离 `build/ci/{windows-native.ps1,unix-go-test.sh,resolve-desktop-modules.sh,release-flags.sh}`：全量启用 Go/npm/Linux apt 缓存、动态解析 `desktop/go.mod` 替代硬编码 `DESKTOP_MODULES`、合并 Linux 桌面为 matrix、解除 `core` 对桌面构建串行阻塞、固定 runner 版本、补齐前端 Biome/`typecheck`/`vitest`/`build` + Go `-race` + `golangci-lint` + 无 `-unsafeptr=false` 的 Windows 完整 `go vet` + 合理 `paths` 过滤，以及 Release 智能 `--prerelease` 判定。
- 独立验证会话与短摘要：`verifier-11`（`51e0214e-b00e-4fb7-b983-8f29a545cb7b`，`#45` 终审 `[accepted]`）核验 A01–A03 全部通过：`YAML.safe_load`、`sh -n`/`bash -n`、`resolve-desktop-modules.sh`（7 模块 100% 匹配 `desktop/go.mod`）、`release-flags.sh`（多组 tag 判定全准）、零 `-unsafeptr=false` 残留、Windows `go vet` 与前端 Biome/`typecheck` 全绿（本机未装 `golangci-lint`/`actionlint`/`pwsh` 标 `not measured`）。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：由主协调 `direct_session`（`d5630ce2-7038-4860-9c89-50eac885a8c8`）锁内归档并即时释放。
- 验证次数与重跑/修复原因：聚焦 1 次（首轮通过）；回归 0 次；停止边界、收口与阻塞：步 8 按步收口归档，无阻塞。

## 完成与归档
- 收口结论：已验收通过并按步收口归档（2026-12-07）；迁移状态与记录：已迁至 `docs/完成事项/2026-12-07/日志重构体验与工程化升级/`
- 初次归档路径：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-11-GitHub-Actions流水线优化与CI门禁补齐-已完成.md
- 全系列最终归档路径：docs/完成事项/2026-12-07/日志重构体验与工程化升级/待办事项-20261206-日志重构体验与工程化升级-11-GitHub-Actions流水线优化与CI门禁补齐-已完成.md
