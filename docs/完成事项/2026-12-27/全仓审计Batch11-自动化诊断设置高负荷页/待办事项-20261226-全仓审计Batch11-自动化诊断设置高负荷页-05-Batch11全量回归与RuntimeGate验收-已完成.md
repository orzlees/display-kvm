# 20261226-全仓审计Batch11-自动化诊断设置高负荷页-05 Batch11全量回归与RuntimeGate验收
- 系列标识：20261226-全仓审计Batch11-自动化诊断设置高负荷页
- 任务编号：20261226-全仓审计Batch11-自动化诊断设置高负荷页-05
- 任务类型：末尾回归确认任务（纯验证）
- 总计划：[20261226-全仓审计Batch11-自动化诊断设置高负荷页](【20261226-全仓审计Batch11-自动化诊断设置高负荷页】.md)
- 对应需求：R05
- 状态：已完成
- 实际完成时间：2026-12-27 05:39 +0800
- 当前文件位置：docs/完成事项/2026-12-27/全仓审计Batch11-自动化诊断设置高负荷页/待办事项-20261226-全仓审计Batch11-自动化诊断设置高负荷页-05-Batch11全量回归与RuntimeGate验收-已完成.md
- 步号：3
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：05；创建/更新时间：2026-12-26 13:54 +0800 / 2026-12-27 05:39 +0800
- 系列占用主会话 ID：无；文档操作执行者：b11-archive（holder_type: document_executor）
- 实施执行者/会话：不适用（纯验证任务）；独立验证者/会话：回归 verifier（`VERIFY_05: PASS` / `VERIFY_SB1: PASS` / 末轮 P2 独立 `verifier` PASS，只读）
- 选中范围与硬停止边界：前置任务全部完成，已执行末尾只读回归、Stage B 终审与末轮 P2 独立验收，现收口归档。

## 目标与必要背景
在 Batch-11 全部实施任务收口后，执行整批独立只读全量验证、构建门禁、词典对称性校验、跨页守卫测试（`DraftGuard.test.tsx`）、受保护路径零改动护栏与反花瓶变异抽检。
- 独立目标：验证 Batch-11 全部提交满足 `I01`–`I03` 及全仓前端/词典回归门禁。
- 交付物：只读回归验证报告（含退出码、计数、`git diff` 护栏、变异抽检结论与 `not measured` 清单）。
- 验收：全部可执行门禁命令退出 0、护栏 0 违规、无未解释跳过项。
- 本任务聚焦验证：前端全量 `lint`/`typecheck`/`vitest run`/`build`、`go -C desktop test ./i18n/...`、`bash build/ci/unix-go-test.sh --mode macos --race`、Windows/Linux 交叉 `go vet`、`git diff` 护栏核验与危险模式扫描。
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分。
- 引用契约与不变量：K01, K02, K03, K04, K05, K06, I01, I02, I03
- 引用规范：`stack:web-frontend`, `trait:local-first-sync`, `trait:realtime-stream`（`docs/规范/` 缺失）
- 写入范围：无（纯只读验证任务）

## 前置依赖与开始条件
- 前置任务：步序表中位于其前的全部任务
- 外部前提：无
- 必需交付物与调度依据：前置全部处于 `已完成` 状态且工作区无未提交脏改；回归 `verifier` 严格只读（临时输出仅写 `/tmp/`，不改任何仓库文件）。

## 授权与范围
- 已批准与边界：仅执行只读检查、测试、构建与静态扫描；严禁修改业务代码、测试、词典或文档；发现本系列直接引发的回归立即退回报告，由编排者另派实施任务修复后重验。

| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `desktop/frontend/**` | 全量 `lint`/`typecheck`/`vitest run`/`build` 验证 | 无 | 纯只读验证 |
| `desktop/i18n/**` | `go -C desktop test ./i18n/...` 对称性与完整性验证 | 无 | 纯只读验证 |
| `git diff a9a8d05..HEAD` | 核对受保护路径零改动与危险 API 零引入 | 无 | 纯只读验证 |

## 已有实现与方案
- 复用与新增：直接复用仓库既有脚本与命令（`desktop/frontend/package.json` 的 `lint`/`typecheck`/`build`、`npx vitest run`、`go -C desktop test ./i18n/...`）。

## 实施步骤
1. 核对 `git status --short` 与 `git diff --name-only a9a8d05..HEAD`，确认受保护路径（`desktop/api/**`、`desktop/app/**`、`desktop/frontend/src/{components,context,hooks,lib,styles,types}/`、Batch-10 四页、`go.mod`、`desktop/go.mod`、`desktop/go.sum`、`package.json`、`package-lock.json`、`.omc/`、`staging/`）零改动。
2. 扫描新增/修改行确保零 `dangerouslySetInnerHTML`/`innerHTML`/`eval`/`alert`/`confirm`/`prompt`，且 Batch-11 三份主测试零 `messages: {}` 空词典。
3. 依次执行：
   - `go -C desktop test -v ./i18n/...`
   - `bash build/ci/unix-go-test.sh --mode macos --race`
   - `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...`
   - `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...`
   - `cd desktop/frontend && npm run lint && npm run typecheck && npx vitest run && npm run build`
4. 对核心契约（如 `K01` 全部 51 键在代码中使用覆盖、Batch-11 三页无既有键碰撞与中文硬编码、`RemoteUpdateBanner` 与 `*-stale-banner` 正交、`DraftGuard.test.tsx` 通过）做只读核对，并复核各实施任务提交记录的变异反检证据。
5. 如实标注 `not measured` 清单（Win11 WebView2、Linux GTK3/WebKit2GTK 4.1、物理外接屏、真实壁纸 Mica 透光、Playwright 真机窄窗 320px/800px 渲染与 `WKWebView` 录制/快捷键）并输出 `[accepted]` 或 `[rejected]` 结论。

## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R05 | `go -C desktop test -v ./i18n/...` 退出 0，`en.json`/`zh-CN.json` 对称（1,542/1,542），且 `K01` 全部 51 键无未引用遗留；`bash build/ci/unix-go-test.sh --mode macos --race` 与 Windows/Linux 交叉 `go vet ./cmd/... ./internal/... ./packaging/...` 全部退出 0 | 只读验证（`go -C desktop test` + `unix-go-test.sh --race` + 交叉 `go vet` + 静态脚本核对） | 退出 0 与计数 |
| A02 | R05 | `cd desktop/frontend && npm run lint && npm run typecheck && npx vitest run && npm run build`（含 `DraftGuard.test.tsx` 与 Batch-11 三主测及 `ops/__tests__`）全部退出 0 | 只读验证（命令退出码与摘要） | 全部退出 0 |
| A03 | R05 | `git diff --name-only a9a8d05..HEAD` 受保护路径 0 命中；危险模式 0 新增；三套主测试无 `messages: {}` 且无脆弱中文硬编码断言；`RemoteUpdateBanner` 与 `*-stale-banner` 语义正交；核心变异反检证据齐备 | 只读验证（静态检查与 git diff 护栏） | 0 违规报告 |
| A04 | R05 | `not measured` 项按 `I03` 如实列明，无伪造已验证项 | 只读验证（文档核对与报告回包） | 清单完整 |

## 执行记录、结果与证据
- 实际修改与实施短摘要：不适用（纯只读验证任务）
- 独立验证会话与短摘要：
  - 任务 05 全量回归与 RuntimeGate 验收（基线含 `2f8e745`）：`VERIFY_05: PASS`（`lint` / `typecheck` / `vitest` 17/17 205/205 / `build` / `go -C desktop test ./i18n/...` 7/7 / `unix-go-test.sh --mode macos --race` / Win&Linux 交叉 `go vet` / `K01` 51/51 0 死键）
  - Stage B R1 返修（`7b20e3c`）：`VERIFY_SB1: PASS`（闭环 3 P1 + 1 P2，`vitest` 17/17 209/209）
  - Stage B R2 外部终审：`终审通过`（`P0=0, P1=0, P2=3`）
  - Stage B R2 末轮合理 P2 闭环（`7ceaf2bf5c26b2b168047529444e192306f5ff05` / `7ceaf2b`）：独立 `verifier` PASS（`lint` 0 错 / `typecheck` 0 错 / `vitest` 17/17 215/215 / `build` 0 错；P2-2 `useSettingsState.ts` 因冻结 `context/` 与并发 CLI 变更风险有意跳过；真机浏览器渲染及跨平台真机运行态按 `I03` 标 `not measured`）
- verifier 临时产物路径（仅 /tmp/）：`/tmp/b11_*.md` 等留待主会话末端统一清理；锁核验与释放：按 `task_series_tool.py` 规范在归档后释放
- 验证次数与重跑/修复原因：聚焦 0 次；回归 3 次（`VERIFY_05` → `VERIFY_SB1` → 末轮 P2 独立 `verifier`）；停止边界、收口与阻塞：全部验收通过，无阻塞

## 完成与归档
- 收口结论：已验证收口（`7ceaf2b`，`a9a8d05..7ceaf2b` 共 7 笔提交 / 48 文件）；迁移状态与记录：待 `task_series_tool.py archive --mode series` 归档
- 初次归档路径：docs/完成事项/2026-12-27/全仓审计Batch11-自动化诊断设置高负荷页/待办事项-20261226-全仓审计Batch11-自动化诊断设置高负荷页-05-Batch11全量回归与RuntimeGate验收-已完成.md
- 全系列最终归档路径：docs/完成事项/2026-12-27/全仓审计Batch11-自动化诊断设置高负荷页/待办事项-20261226-全仓审计Batch11-自动化诊断设置高负荷页-05-Batch11全量回归与RuntimeGate验收-已完成.md
