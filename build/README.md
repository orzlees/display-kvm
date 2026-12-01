# 构建准备

源码与构建入口要求 **Go `>= 1.26.10`** 工具链（模块声明见 [go.mod](../go.mod) 与 [desktop/go.mod](../desktop/go.mod)）。各构建脚本会通过 `go env GOVERSION` 校验工具链版本下限，并动态记录实际版本；如需在 CI 或本地强制锁定精确版本，可通过环境变量 `DISPLAYKVM_GO_VERSION` 显式覆盖（例如 `DISPLAYKVM_GO_VERSION=1.26.10`）。历史候选 rc12 使用 Go 1.27.3 构建。Wails v3 的固定版本（`v3.1.0`）见 [桌面模块清单](../desktop/go.mod)。

## 核心构建

核心 CLI（`displaykvm`）与后台（`displaykvmd`）是独立程序；六个候选目标为 `darwin`、`linux`、`windows` 各自的 `amd64` 与 `arm64`。目标、构建参数和限制见 [targets.json](targets.json)。在 macOS 宿主构建本机架构 `displaykvmd` 时，`build/build-core.sh` 会自动启用 `CGO_ENABLED=1` 并设置 `-mmacosx-version-min=13.0` 以保留 IOKit USB/唤醒事件能力；其余目标默认 `CGO_ENABLED=0`。交叉编译只证明产物可构建，运行和硬件兼容须在目标环境验证。

在项目根目录执行：

```sh
sh build/build-core.sh --target all --version 0.0.1-dev --run-id local-core --linux-tools-run-id <linux-tools-run-id>
sh packaging/package.sh core --run-id local-core
```

如仅构建非 Linux 核心目标（例如 `darwin-arm64` 或 `windows-amd64`），可省略 `--linux-tools-run-id`。归档版本参数只作为工件标签。运行编号独占自己的输出目录，命令会报告实际位置；已有产物保留，后续构建须使用新编号。

## 桌面前端与生产构建

桌面应用使用 React 19 + TypeScript + Tailwind CSS v4 构建静态 SPA 前端，并通过 `-tags production` 内嵌进 Go 二进制（开发及纯 Go 契约测试在无 `production` 标签时使用轻量内存占位资源，无需 Node.js 即可运行 `go -C desktop test ./...`）。

**执行任何 `-tags production` 桌面构建或打包脚本前，必须先构建前端产物至 `desktop/uiassets/dist/`：**

```sh
sh desktop/build-frontend.sh
```

`desktop/build-frontend.sh` 在 `desktop/frontend/` 中执行 `npm ci` 与生产构建并输出 `desktop/uiassets/dist/index.html`；随后 macOS、Windows 与 Linux 离线桌面构建脚本会校验该产物已存在再编译。

macOS Apple Silicon 本地构建与打包：

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
sh packaging/package.sh desktop --app desktop/bin/DisplayKvm.app --run-id local-desktop
```

Windows 双架构桌面交叉编译与打包：

```sh
sh desktop/build-frontend.sh
sh build/build-windows.sh --target windows-amd64 --version 0.0.1-dev --run-id local-win-gui
sh packaging/package.sh windows --run-id local-win-pkg --app build/out/local-win-gui/displaykvm.exe --core-run-id <core-run-id>
```

Linux 双架构（`amd64` / `arm64`）原生 Debian 12 GTK3 桌面构建与打包：

- **构建前置**：须在对应原生架构的 Debian 12（glibc 2.36 基线）宿主执行，先安装 `build-essential`、`pkg-config`、`libgtk-3-dev`、`libwebkit2gtk-4.1-dev`、`libglib2.0-dev`、`libsoup-3.0-dev`、`libx11-dev`（精确对应 Wails v3.1.0 `-tags production,gtk3` 的 `pkg-config` 依赖），预取 `desktop/.cache/gomod`，并先运行 `sh desktop/build-frontend.sh` 生成 `desktop/uiassets/dist/index.html`。
- **随包资源**：脚本以 `CGO_ENABLED=1` 与 `-tags production,gtk3` 编译 `displaykvm`，连同 freedesktop.org 启动器 `desktop/build/linux/DisplayKvm.desktop` 与 512×512 图标 `desktop/build/linux/displaykvm.png` 暂存并经 `packaging/notices` 校验 ELF/glibc 基线、白名单与来源哈希；归档名为 `displaykvm-desktop-<version>-linux-<arch>.tar.gz`。

```sh
sh desktop/build-frontend.sh
sh build/build-linux-desktop.sh --target linux-amd64 --version 0.0.1-dev --run-id local-linux-gui
sh packaging/package.sh linux-desktop --run-id local-linux-pkg --app build/out/local-linux-gui/stage/displaykvm
```

macOS 桌面构建需要 Xcode/Clang、CGO 与原生 `arm64` 宿主，应用最低部署声明为 macOS 13，当前签名为本地 ad-hoc 签名且未经公证。Windows 桌面构建产物未签名且需目标系统具备对应架构的 WebView2 Runtime。Linux 桌面构建产物未签名，须搭配对应架构 Linux 核心包内的 `displaykvmd` 后台及系统 GTK 3 / WebKit2GTK 4.1 运行库使用；**当前从 macOS 宿主尚未在真实 Linux 硬件或 GitHub Actions Debian 12 容器中实际执行 Linux 桌面构建与运行验证**。macOS Intel 桌面尚无已验证的构建与运行记录。

## 离线纪律与 CI 工作流

本地 Go 构建脚本统一使用隔离缓存、`GOENV=off`、`GOWORK=off`、`GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off` 与 `-mod=readonly`。依赖须事先按锁定清单准备；缺少缓存或缺少前端 `dist/index.html` 时构建会直接失败，避免隐式下载或改写模块。实际工具链版本、构建目标、参数和哈希随工件记录。

- [跨平台单测工作流](../.github/workflows/ci-test.yml)：在 `push`、`pull_request` 及手动触发时，于 Ubuntu、macOS 与 Windows runner 上执行 Go 核心、CLI 与桌面契约单测及 `go vet`（Go `^1.26.10`）。
- [候选构建与发布工作流](../.github/workflows/build.yml)：在 `workflow_dispatch` 或推送 `v*` 标签时运行，先执行前端构建与测试（`frontend-build`）及跨平台测试/Linux 工具载荷门禁，再调用离线构建与打包入口生成**十一份候选归档**（六份核心 + macOS arm64 桌面 + Windows amd64/arm64 桌面 + Linux amd64/arm64 GTK3 桌面）。

CI 交叉构建与无头单测通过不替代目标主机、桌面宿主和真实显示器的实机测试。参阅 [包装说明](../packaging/README.md) 与 [发布检查](../docs/releases.md)。
