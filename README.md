<div align="center">

# DisplayKVM

**在多台电脑之间，安全可控地切换显示器输入源与 DDC/CI 参数**

简体中文 · [English](README.en.md)

[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-2563eb?style=flat-square)](#平台状态)
[![Go](https://img.shields.io/badge/Go-%3E%3D%201.27.5-00add8?style=flat-square&logo=go&logoColor=white)](#构建与包装)
[![Desktop](https://img.shields.io/badge/Desktop-Wails%20v3.1.0%20%2B%20React%2019-0f172a?style=flat-square)](#桌面控制台与设置五分区)
[![License](https://img.shields.io/badge/License-MIT-16a34a?style=flat-square)](LICENSE)
[![Status](https://img.shields.io/badge/Release-Prerelease%20Candidate-d97706?style=flat-square)](#下载候选)

[下载候选](#下载候选) · [核心亮点](#核心亮点) · [桌面控制台](#桌面控制台与设置五分区) · [平台状态](#平台状态) · [快速开始](#快速开始) · [CLI 速览](#3-cli-速览) · [完整文档](#完整文档地图)

</div>

---

> [!NOTE]
> **预发布候选与验证边界**：已完成全仓 Batch-01..12 审计加固、跨平台 CI 静态检查与测试门禁、前端运行时许可导出，以及新版桌面控制台、纯文件滚动日志与双端热生效、配置改动历史与一键撤销、全应用快捷键和防误丢保护。**新版候选归档发布、正式分发签名/公证，以及 Windows / Linux 真机与 macOS 真实全局热键 / USB 事件 / 登录自启等硬件环境验收尚未完成。** 完整边界见 [兼容与实测证据](docs/compatibility.md)。

通过精炼原生桌面控制台、对齐的命令行客户端与本机后台进程管理显示器输入源及常用 DDC/CI 特性。**每台电脑仅控制自身直连的显示器通道，无需网络远控服务。**

<p align="center">
  <img src="docs/assets/readme/connection-overview.svg" alt="连接示意：电脑 A 通过 DP、电脑 B 通过 HDMI 分别连接显示器 1 和 2，共四条视频连接。" />
</p>

<p align="center">
  <em>连接示意（非应用截图）：两台电脑分别接入同两块显示器。DP、HDMI 仅作举例，实际输入映射需按设备校准配置。</em>
</p>

---

## 核心亮点

| 维度 | 核心能力 |
| --- | --- |
| **开箱即用的原生桌面端** | 基于 **React 19 + Tailwind CSS v4 + Wails v3.1.0**，支持深/浅/跟随系统主题持久化、中英界面热切换与 **Windows 11 Mica** 透明材质适配；打开桌面即自动定位同目录随包 `displaykvmd`、复用或初始化 `~/.config/displaykvm/settings.json` 并拉起后台；侧边栏状态胶囊、设置总开关与分组托盘菜单三处均可优雅启停后台。 |
| **纯文件滚动日志与双端热生效** | 后台与桌面分别写入 `displaykvmd.log`、`desktop.log`，默认位于 `<TempDir>/displaykvm/logs`（默认 `warn`、`10 MB` 单文件轮转、保留 `7` 天按白名单自动清理，自动脱敏敏感令牌）；**坚持纯本地文件、不内嵌应用内实时日志查看器**，在设置页提供一键打开日志目录、立即清理与双端热生效；CLI 默认不写日志文件，排障时显式传 `--log-level` / `--log-dir` 临时记录 `displaykvm.log`。 |
| **配置改动历史与一键撤销** | 完整配置文档统一保存业务、规则、日程、日志与桌面偏好，内置 `history_max_steps`（`0–50` 步，默认 `10` 步）；每次实质保存前自动留存私有权限历史快照，支持设置页**一键撤销上一步**或按历史列表原子回退并热生效（回退前自动生成回退前备份）；五大草稿编辑页（目标与分组、快捷键、自动化、设置、显示器）均内置离开防误丢拦截。 |
| **一键切屏、安全预览与串行 VCP** | 支持标准 MCCS `VCP 0x60` 与 `LG 专用输入协议（lg_input_alt）`（免绑目标直测，内置 HDMI/DP/USB-C 常用预设）；已保存目标支持后台托管的**五秒安全预览**；亮度（`0x10`）、对比度（`0x12`）、音量（`0x62`）、静音（`0x8D`）采用按需严格串行读写与内存缓存，避免并发 DDC 触发 LG OSD 跳动。 |
| **按需自动化与全应用快捷键** | 支持瞬时事件、`usb_present` / `usb_absent` 状态规则、直连切屏定时任务（`action`）与 `timer` 事件模式（IANA 时区、错过固定 `skip`），空规则/空日程时自动待机；同时提供 Wails 原生跨平台**全局热键**录制（实时冲突反馈）与**应用内快捷键**（`Cmd/Ctrl+1..7`、`Cmd/Ctrl+,`、`Cmd/Ctrl+S`、`Cmd/Ctrl+R`）。 |
| **原生另存为诊断与完整 CLI 对齐** | 诊断中心汇总后台健康与平台能力栈，支持后台/单屏诊断并通过系统原生**「另存为」**对话框一键导出脱敏 JSON 诊断包；`displaykvm` CLI 完整覆盖切屏、预览、VCP、规则、日程、配置校验、登录自启、校准与诊断，支持 `--json` 稳定输出信封。 |

> [!IMPORTANT]
> 实际硬件控制能力取决于显示器、DDC/CI、驱动、权限和视频连接链路。当设备不支持读回或切走后 DDC 通道失联时，已拿到有效写回执的切换记为 `sent`（CLI `switch` 退出码 `0`）；**命令已发送或输入已读回，均不等于人工确认目标主机画面已出现。**

---

## 桌面控制台与设置五分区

### 7 大核心模块

| 快捷键 | 模块 | 核心能力 |
| --- | --- | --- |
| `Cmd/Ctrl + 1` | **工作台** | 专注按屏组与单屏一键切屏、展示当前端口状态与逐屏证据及「我已看到画面」内联确认；无目标时展示两步新手引导；后台离线时支持一键启动后台与重连。 |
| `Cmd/Ctrl + 2` | **显示器** | 打开自动非强制探测并内存缓存（支持手动重新探测），一键纳管物理显示器；二级 Tab 拆分为 **「输入端口与测试」**（`VCP 0x60` / `lg_input_alt` 预设与免绑目标直测）与 **「画质与音量」**（按屏严格串行读写亮度/对比度/音量/静音）；支持未保存草稿离开防误丢保护。 |
| `Cmd/Ctrl + 3` | **目标与分组** | 屏组成员多选与目标×显示器映射矩阵（内置常用端口快选，保存时原子创建对应输入方案），支持已保存目标 5 秒安全预览、一键保存热重载与未保存草稿防误丢保护。 |
| `Cmd/Ctrl + 4` | **自动化** | 四标签统一管理：**事件规则**（瞬时事件与 `usb_present`/`usb_absent`）、**定时任务**（直连 `action` 或 `timer` 事件 + IANA 时区）、**执行记录**时间线与只读**事件模拟器**；空配置待机，保存首条后自动拉起；支持草稿防误丢保护。 |
| `Cmd/Ctrl + 5` | **快捷键** | 聚焦录制跨平台全局快捷键（录制期间自动暂挂已注册热键防误触，120 秒超时自动恢复），绑定目标主机与范围，实时展示系统状态（生效 / 冲突 / 平台受限 / 已停用）；支持草稿防误丢保护。 |
| `Cmd/Ctrl + 6` | **诊断中心** | 展示后台健康度与三平台能力栈，按需执行后台或逐屏诊断、折叠查看原始字段，并通过操作系统原生「另存为」对话框一键导出脱敏 JSON 报告。 |
| `Cmd/Ctrl + 7` / `,` | **设置** | 精炼为五大清晰分区（见下表），后台离线时同样可打开管理配置、日志、历史与自启；内置草稿防误丢保护。 |

### 设置页五分区

| 分区 | 涵盖内容与生效方式 |
| --- | --- |
| **1. 常规** | 外观主题（跟随系统 / 浅色 / 深色，同步原生窗口底色与 Windows 11 Mica 材质）与中英界面语言，**切换即刻生效**。 |
| **2. 日志** | 展示当前生效目录与活跃文件路径（`desktop.log` / `displaykvmd.log`，无内置查看器），配置日志级别（`debug` / `info` / `warn` / `error`）、单文件上限（`1–500 MB`）、自定义目录（原生浏览）、自动清理与保留天数（桌面 UI `0–3650` 天、后端校验 `>= 0`；设为 `0` 时清理需二次确认且仅删除归档文件、保护活跃日志）；提供「打开日志目录」「立即清理」「恢复默认」及保存后**双端热生效**。 |
| **3. 后台与自启** | 独立的「后台服务运行状态」实时总开关（关闭暂停切屏、全局热键与自动化），以及后台服务、桌面客户端各自独立的当前用户登录后自启开关。 |
| **4. 配置与改动历史** | 统一配置文件卡片（原生文件对话框新建 / 打开 / 另存 / 重载，覆盖外部文件二次确认）与改动历史卡片（配置 `0–50` 步保留数、**一键撤销上一步**、历史快照列表按条原子恢复）。 |
| **5. 高级** | 默认折叠，按当前操作系统显隐底层工具绝对路径覆盖（`tool_path`，Linux 下额外含 `busctl_path` / `udevadm_path`），附带原生文件浏览按钮。 |

> **应用内快捷键**：除 `Cmd/Ctrl + 1..7`（切页）与 `Cmd/Ctrl + ,`（直达设置）外，还支持 `Cmd/Ctrl + S`（保存当前页草稿）、`Cmd/Ctrl + R`（刷新当前页）、`?`（打开快捷键速查弹窗）及窄窗侧栏抽屉按 `Escape` 收起。主修饰键按平台收敛：**macOS 仅响应 `Cmd`，非 macOS 仅响应 `Ctrl`**。焦点处于输入框、输入法组合、热键录制中、模态弹窗打开或下拉列表（listbox）展开时自动屏蔽，杜绝误触。

---

## 平台状态

| 平台 | 控制与系统能力 | 候选形态与基线 | 实机验证状态 |
| --- | --- | --- | --- |
| **macOS Apple Silicon** | 随包 `m1ddc v1.3.1`（`VCP 0x60`、`lg_input_alt`、白名单通用 VCP）；CGO IOKit USB/唤醒事件；Carbon 全局热键；LaunchAgent 登录自启 | `arm64` 桌面 `.app` 与核心归档；构建最低部署版本 macOS 13；ad-hoc 签名、未公证 | 部分路径在开发者本机验证；**真实全局热键、USB 热插拔、登录自启、休眠唤醒与多机型显示器链路仍待系统化人工实机验收** |
| **macOS Intel** | 显示器控制后端不可用 | 仅候选源码，无可用显示控制后端 | **未支持 / 未验证** |
| **Windows amd64 / arm64** | 原生 DXVA2 标准与通用 VCP；amd64 支持 AMD ADL 与实验性 NVIDIA NVAPI LG 路径（完整 EDID 上限 `4096B`）；WebView2 + Windows 11 Mica；HKCU Run 登录自启 | 桌面便携包（`displaykvm.exe` + `displaykvmd.exe` + `displaykvm-cli.exe`）与核心包；最低基线 Windows 10 1803（build 17134） | 通过代码实现、主机回归单测与双架构交叉编译；**尚未在 Windows 真机完成任何实机验收** |
| **Linux amd64 / arm64** | 兼容 `ddcutil >= 2`（通用 VCP、`drm_connector_id` 可选）与 `systemd >= 252`（`busctl`/`udevadm`）；X11 / Wayland Portal 全局热键；XDG Autostart 登录自启 | 核心包（含 Debian 12 `ddcutil 3.0.2` / `systemd 258` 随包载荷）+ GTK3/WebKit2GTK 4.1 桌面包（Debian 12 / glibc 2.36 基线） | 通过代码实现、无头单测与 rc12 核心载荷门禁；**Linux GTK3 桌面包与真实 Linux 硬件/发行版运行均尚未实机验收** |

**构建、单元测试或交叉编译通过不代表目标系统或硬件已完成实机验收。** 详情见 [兼容与实测证据](docs/compatibility.md) 与 [三平台安装与权限指南](docs/usage/platforms.md)。

<details>
<summary>展开平台技术细节与协议边界</summary>

- **macOS**：`m1ddc v1.3.1` 按显示器 UUID 调用 `input` / `input-alt`（十进制输入值）与白名单通用 VCP（`luminance`/`contrast`/`volume`/`mute` 等）。`lg_input_alt` 无可靠读回（读回返回 `unsupported_operation`，不提供五秒预览，支持免绑目标直测并记为 `sent`）。若经扩展坞或 DP 分支芯片（MST/Hub）出现 `DDC communication failure`，建议改用直连 USB-C→DP / HDMI 线缆排查。
- **Windows**：标准 VCP 与通用 VCP 均走原生 DXVA2，无需额外控制工具。AMD ADL 与实验性 NVIDIA NVAPI LG 路径仅限 `amd64`，均需对应驱动及完整 EDID（上限 `4096B`）唯一匹配，无可靠读回、不提供五秒预览、失败不自动回退标准 VCP。本地文件系统须支持目录大小写规则查询与端点替换；安全校验拒绝宽松权限或重解析点且不自动修改现有权限。
- **Linux**：运行时兼容 `ddcutil >= 2` 与 `systemd >= 252`。宿主仍需 `i2c-dev` 驱动与 I2C 设备读写权限（如 `i2c` 用户组）、D-Bus/logind/udev 环境，桌面端需系统 GTK 3 与 WebKit2GTK 4.1 运行库；程序不会自动安装系统服务或修改设备权限。

</details>

---

## 下载候选

**[前往 GitHub Releases 查看最新预发布候选与下载包 →](https://github.com/orzlees/display-kvm/releases)**

按操作系统、CPU 架构与归档类型选择对应文件，并务必核对随附的 `SHA-256` 校验文件：

- 发行流水线按 **11 份归档**组织（6 份核心包 + macOS arm64 桌面 + Windows amd64/arm64 桌面 + Linux amd64/arm64 GTK3 桌面），请以对应 Release 页面实际附带的资产与校验文件为准。
- 所有候选包均无受信任商业签名（macOS 为 ad-hoc 签名且未经公证），仅供本地试用与人工验收。

---

## 快速开始

### 1. 直接打开桌面客户端（推荐）

无需预先手写配置或手动拉起后台。启动桌面客户端后会自动：
1. 定位同目录的 `displaykvmd`（Windows 为 `displaykvmd.exe`，缺失时回退 `PATH`）；
2. 优先复用登录启动档案所指配置，否则复用或自动初始化三端统一默认配置 `~/.config/displaykvm/settings.json`（macOS 自动写入同目录 `m1ddc` 路径）；
3. 以脱离方式拉起后台并建立本机加密令牌连接，同时写入纯文件滚动日志 `displaykvmd.log` 与 `desktop.log`。

<details>
<summary>macOS Apple Silicon 启动步骤</summary>

将完整 `DisplayKvm.app` 移至 `/Applications/DisplayKvm.app`（或 `~/Applications/DisplayKvm.app`）后直接双击打开，或终端运行：

```sh
open /Applications/DisplayKvm.app
# 包内 CLI 路径：
/Applications/DisplayKvm.app/Contents/MacOS/displaykvm-cli --help
```

</details>

<details>
<summary>Windows amd64 / arm64 启动步骤</summary>

将 `displaykvm-desktop-<version>-windows-<arch>.zip` 解压到受支持的本地目录，保持 `displaykvm.exe`、`displaykvmd.exe`、`displaykvm-cli.exe` 位于同一目录，双击或在 PowerShell 运行：

```powershell
.\displaykvm.exe
# 包内 CLI：
.\displaykvm-cli.exe help
```

完整前置条件与三程序布局见 [Windows 候选使用说明](docs/usage/windows-candidate.md)。

</details>

<details>
<summary>Linux amd64 / arm64 GTK3 启动步骤</summary>

将同架构 Linux GTK3 桌面归档中的 `displaykvm` 与 Linux 核心归档中的 `displaykvmd`（及随包工具目录）置于同一目录，在具备 GTK 3、WebKit2GTK 4.1 及 I2C/D-Bus 权限的环境下运行：

```sh
./displaykvm
```

详细依赖与 `DisplayKvm.desktop` 安装见 [三平台安装与权限指南](docs/usage/platforms.md)。

</details>

### 2. 两步上手与日常管理

- **两步初始化**：进入「显示器」自动探测并一键纳管物理显示器、测试端口（`VCP 0x60` 或 `lg_input_alt`）→ 进入「目标与分组」用内置预设映射各主机端口并一键保存热重载。
- **后台 3 处优雅启停**：侧边栏左下角状态胶囊、设置页「后台与自启 → 后台服务运行状态」总开关、系统托盘菜单。关闭主窗口仅隐藏到托盘，托盘退出仅关闭桌面端、**保持后台继续运行**。
- **误改快速回退**：任何保存都会自动留下配置快照（默认保留 10 步），误改后到「设置 → 配置与改动历史」点击**「一键撤销上一步」**或恢复任意历史快照即可原子热生效。
- **版本升级提醒**：升级时务必同时替换后台与桌面端——先在桌面或托盘停止旧后台并退出旧桌面，再启动新版本。

### 3. CLI 速览

核心/源码 CLI 名为 `displaykvm`（桌面候选包内为 `displaykvm-cli` / `displaykvm-cli.exe`）。完整命令与三平台示例见 [CLI 完整参考](docs/usage/cli.md)。

```sh
# 查看设备、运行状态与实时探测
displaykvm list
displaykvm --json status --probe

# 干跑验证后切屏，或发起后台托管 5 秒安全预览
displaykvm switch --target TARGET_ID --group GROUP_ID --dry-run
displaykvm switch --target TARGET_ID --group GROUP_ID
displaykvm preview start --target TARGET_ID --group GROUP_ID

# 通用 VCP 读写（支持 brightness / contrast / volume / mute 或 0x 十六进制码，显式允许 0）
displaykvm vcp get --display DISPLAY_ID --code brightness
displaykvm vcp set --display DISPLAY_ID --code volume --value 0

# 离线配置校验与临时开启 CLI 文件日志排障（默认不生成 CLI 日志文件）
displaykvm config check --file ~/.config/displaykvm/settings.json
displaykvm --log-level debug --log-dir /tmp/dk-debug diagnose --display DISPLAY_ID
```

<details>
<summary>进阶：手动准备配置并从终端显式启动后台</summary>

如需指定自定义配置路径或终端排障，请传入完整设置文件的**绝对路径**（后台启动早期默认写 `<TempDir>/displaykvm/logs/displaykvmd.log`，加载配置后自动热切换至 `logging` 节配置）：

```sh
# macOS / Linux
displaykvmd -settings '/absolute/path/to/settings.json'
```

```powershell
# Windows (PowerShell)
.\displaykvmd.exe -settings 'C:\Users\USERNAME\.config\displaykvm\settings.json'
```

</details>

---

## 五秒输入测试

已保存目标支持在「目标与分组」或通过 `displaykvm preview start` 发起五秒安全预览：

- 后台按显示器**逐屏**执行：先真实读取当前输入作为返回点 → 切换至目标输入 → 从切换返回起计时 5 秒（含验证读回耗时）→ 到期后尝试恢复原输入并再次读回确认。
- 预读失败、无可靠读回能力或原输入已与目标相同时不盲目切换；恢复前若读到第三个未知输入值则报冲突且不覆盖；任一屏恢复失败/未知/冲突时停止后续屏。
- 计时与恢复由后台托管，关闭页面不会取消；失联后请查询原会话（`displaykvm preview status`），不要重复发起。
- macOS `lg_input_alt`、Windows AMD/NVIDIA LG 路径无可靠读回，不提供 5 秒自动回退预览。详情见 [五秒输入切换测试说明](docs/usage/input-preview.md)。

---

## 构建与包装

<details>
<summary>展开源码开发、三平台桌面构建与打包命令</summary>

要求 **Go `>= 1.27.5`**（可用 `DISPLAYKVM_GO_VERSION` 锁定精确版本；版本单源维护于 `build/version-pins.env` 与 `desktop/frontend/.nvmrc`）。桌面端为独立 Go 模块；`-tags production` 生产构建需先使用 **Node.js 22 LTS** / npm 运行 `sh desktop/build-frontend.sh`（已安装依赖时可加 `--skip-install`），该脚本除生成 `desktop/uiassets/dist/` 外，还会导出运行时许可清单 `desktop/uiassets/dist-licenses/frontend-licenses.json` 并执行 `desktop/frontend/scripts/check-frontend-guards.mjs` 守卫（可按需加 `--check-unused` 检查未用项；纯 Go 单测 `go -C desktop test ./...` 无需 Node.js）。macOS 桌面构建另需 Xcode/Clang 与 CGO（`GOTOOLCHAIN=local`）；`build/build-core.sh` 在 macOS 宿主构建本机架构 `displaykvmd` 时会自动启用 `CGO_ENABLED=1` 与 `MACOSX_DEPLOYMENT_TARGET=13.0`。

```sh
# 1. 源码开发：生成、校验配置并启动后台与 CLI
go run ./cmd/displaykvm config new --file '/absolute/settings.json'
go run ./cmd/displaykvm config check --file '/absolute/settings.json'
go run ./cmd/displaykvmd -settings '/absolute/settings.json'
go run ./cmd/displaykvm status --probe

# 2. 构建并包装 macOS Apple Silicon 桌面候选（可传 --version 注入临时 Info.plist 版本）
sh desktop/build-frontend.sh
sh desktop/build-macos.sh --version 0.0.1-dev
sh packaging/package.sh desktop --app desktop/bin/DisplayKvm.app --run-id local-desktop

# 3. 构建并包装核心候选（Linux 目标另需原生 --linux-tools-run-id）
# macOS 宿主构建本机架构 displaykvmd 自动启用 CGO_ENABLED=1 与 MACOSX_DEPLOYMENT_TARGET=13.0
sh build/build-core.sh --target darwin-arm64 --version 0.0.1-dev --run-id local-core
sh packaging/package.sh core --run-id local-core

# 4. 交叉构建并包装 Windows 桌面候选（需先完成对应架构核心构建与前端构建）
sh build/build-core.sh --target windows-amd64 --version 0.0.1-dev --run-id local-win-core
sh desktop/build-frontend.sh
sh build/build-windows.sh --target windows-amd64 --version 0.0.1-dev --run-id local-win-gui
sh packaging/package.sh windows --app build/out/local-win-gui/displaykvm.exe --core-run-id local-win-core --run-id local-win-desktop

# 5. 原生 Debian 12 (amd64/arm64) 构建并包装 Linux GTK3 桌面候选
sh desktop/build-frontend.sh
sh build/build-linux-desktop.sh --target linux-amd64 --version 0.0.1-dev --run-id local-linux-gui
sh packaging/package.sh linux-desktop --app build/out/local-linux-gui/stage/displaykvm --run-id local-linux-desktop

# 6. CI 同源本地测试与门禁速查
bash build/ci/local-check.sh --full   # 或 --lint（仅静态检查、交叉 go vet 与 Python 门禁单测）
bash build/ci/unix-go-test.sh --mode macos --race --offline   # 或 --mode linux
pwsh -NoProfile -File build/ci/windows-native.ps1 -BuildArch amd64   # 或 arm64
(cd desktop/frontend && npm run lint && npm run typecheck && npx vitest run && npm run test:scripts)
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest build/linux/test_bundle.py build/test_ci_artifacts.py build/test_ci_gates.py build/test_windows_ci_guards.py
```

详细依赖与构建参数见 [构建说明](build/README.md) 与 [包装说明](packaging/README.md)。

</details>

---

## 完整文档地图

| 分类 | 文档 | 说明 |
| --- | --- | --- |
| **使用与操作** | [文档总索引](docs/README.md) | 全站文档入口与阅读路径 |
| **使用与操作** | [桌面 UI 与功能总览](docs/usage/README.md) | 7 大模块、设置五分区、VCP、自动化、快捷键全覆盖 |
| **使用与操作** | [三平台安装、权限与自启指南](docs/usage/platforms.md) | Windows / macOS / Linux 安装、I2C/DDC/驱动/依赖与自启详解 |
| **使用与操作** | [配置、滚动日志与改动回退指南](docs/usage/logging-and-history.md) | `settings.json`、`logging` 节、纯文件清理、Undo 与防误丢 |
| **使用与操作** | [CLI 完整命令参考](docs/usage/cli.md) | 全部子命令、退出码、JSON 信封与 `--log-level`/`--log-dir` |
| **专题与安全** | [五秒输入切换测试](docs/usage/input-preview.md) | 安全预览状态机、恢复保证与链路限制 |
| **专题与安全** | [Windows 候选程序说明](docs/usage/windows-candidate.md) | Windows 便携包布局、DXVA2/ADL/NVAPI、Mica 与验证边界 |
| **排障与兼容** | [故障排查手册](docs/troubleshooting.md) | 日志定位、一键撤销恢复、原生诊断导出与常见错误速查 |
| **排障与兼容** | [兼容与实测证据](docs/compatibility.md) | 平台能力矩阵、证据等级与诚实的未实机验收边界 |
| **开发与工程** | [配置契约](docs/contracts.md) · [构建说明](build/README.md) · [包装说明](packaging/README.md) · [发布准备](docs/releases.md) · [开发说明](docs/development/README.md) · [贡献指南](CONTRIBUTING.md) | 协议/字段契约、源码构建、候选打包、发布准备与贡献规范 |

## 许可

本项目核心源码采用 [MIT License](LICENSE)。Go、Wails、React、`m1ddc` 及随包第三方工具保留各自许可证。桌面端生产构建会自动导出前端运行时依赖许可清单与原文（`frontend-licenses.json` 及 `texts/`），并由 `packaging/notices` 随包校验收集至分发归档的 `licenses/displaykvm-desktop/frontend/` 目录；分发时请完整保留 `packaging/` 与 `third_party/` 中的许可与来源清单。
