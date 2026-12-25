# Project Truth / 审计画像：displayKvm

- 核对：`阶段0已复核（Carbon可开审，P2×4已合入；推断项待实锤）`
- 更新：`2026-12-25`；基线：`126cddcd0d81fd6753f88640d03dd3733a08888d`（`main`）
- 界面：`含 UI/交互层`（B01..06/12 维6–7 N/A；B07..11 桌面/UI，B09..11 易用性专项）
- Overlay：`stack:{backend-service,desktop-crossplatform,web-frontend}` + `trait:{local-first-sync,realtime-stream}`（≤1 Stack+≤2 Trait；禁 `trait:public-cms-seo`）

## 1. 核心业务不变量
- `[代码/配置]` 三进程：`displaykvmd`（`-settings`/`-startup-profile` 互斥、实例锁+私有TCP4 IPC+32B令牌）、`displaykvm`（CLI）、`DisplayKvm`（Wails v3.1.0/React 19/Tailwind v4/Vite 6；关窗隐藏托盘、退出不停后台）。
- `[代码/配置]` 配置 `kind=displaykvm-settings`, `version=1`（内嵌 `config.Config` v3，`MaxConfigBytes=1048576`，支持 v1/v2 迁移），禁重/悬空/未知字段；历史 `history_max_steps` 0–50（默认 10），原子回退。
- `[代码/配置]` `InputScheme` 仅 `vcp`(0x60) 与 `lg_input_alt`(0)，**禁止静默互退**；`lg_input_alt` 及 Win LG 无可靠读回、不支持 5 秒预览。
- `[代码/配置]` 状态：`sent` ≠ 读回确认 ≠ 人工确认看到画面。
- `[代码/配置]` 根 Go 零第三方依赖（`go 1.26.10`）；前端零 `dangerouslySetInnerHTML`/`innerHTML`/`eval`/`alert`/`confirm`/`prompt`。
- `[推断]` 引导与 5 分区设置减负须保持 Schema 兼容，以渐进引导与就地反馈为主，不重写信息架构。

## 2. 环境、数据源与隔离边界
- `[代码/配置]` 真机仅 macOS arm64（`m1ddc v1.3.1`、IOKit USB/唤醒、Carbon 热键、LaunchAgent）。
- `[代码/配置]` Windows（DXVA2/ADL/NVAPI/WebView2/Mica/HKCU Run/私有 ACL 拒重解析点）与 Linux（`ddcutil>=2`/systemd/X11&Wayland Portal/XDG/GTK3 WebKit2GTK 4.1）无真机，仅交叉 `go vet`/`golangci-lint` 与代码审校。
- `[代码/配置]` `desktop/api` 写操作 `sameOrigin` + 常量时间 `X-DisplayKVM-Token`（`bootstrap` 签发）；SSE `/api/v1/events` 25s 心跳、丢帧全量回拉。
- `[推断]` Wails Events+SSE+`focus` 须幂等回拉，双层基线：有未保存草稿时不覆盖脏表单，仅静默更新服务端基线并非侵入提示远端变更；以单调序号/`AbortController` 防止慢 `focus` 覆盖较新 SSE/Wails 快照。
- `[推断]` Win/Linux 无真机，高 DPI、Portal 热键与托盘一致性须标跨平台风险。

## 3. 关键路径与 UI 易用性关注面
- `[代码/配置]` 7 页无路由（`NavigationContext` 跨页脏草稿拦截）、14 原语、浅/深/系统 + Mica。
- `[代码/配置]` 关键路径：`internal/{settings,winsec,ipc,backend,switcher,events,loginstart}`、`cmd/displaykvmd`、`desktop/{api,app,tray,i18n,uiassets}`、`desktop/frontend/src`。
- `[代码/配置]` 痛点：`useSettingsState`(958L)、`DiagnosticsPage`(635L)、`AppShell`(602L，断点 `900` 与 L193 注释 `860px` 不符)、`useDisplaysState`(557L)、`useTargetsState`(506L)、`SimulatorTab`(500L)；`DisplaysPage` 缺草稿保护；`index.html` 固定 `lang="en"`；`DaemonContext.startDaemon` 强转；`useAppShortcuts` 空 `onSave` 仍 `preventDefault` 且缺发现入口；仅 `Toast.tsx` 含 `aria-live`。
- `[代码/配置]` UI 必查：上手闭环、双层基线与乱序防护、切屏状态/5s 预览、VCP 滑块防抖串行、5 分区负荷、窄窗/中英文溢出与托盘同步。

## 4. 豁免与历史约束
- `[代码/配置]` 文件滚动日志（`warn`、`10 MB`、`7` 天白名单），**不内嵌实时日志查看器**。
- `[代码/配置]` `desktop/app/host/theme.go` 曾误报 `trait:public-cms-seo`（实为桌面主题管理），**禁挂**。
- `[代码/配置]` `.syso`、`docs/`、`desktop/assets/` 不入源码主卷；禁触碰 `.omc/`。

## 5. 默认 Runtime Gate
- Go：`bash build/ci/unix-go-test.sh --mode macos --race`（已含 `desktop`）；`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...`；`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...`；`golangci-lint`（根+`desktop --build-tags purego`）。
- 前端：`cd desktop/frontend && npm run lint && npm run typecheck && npx vitest run && npm run build`（UI 批补组件测试与浅深色/窄窗抽查）。
