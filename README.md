# displayKvm

简体中文 | [English](README.en.md)

**在多台电脑之间，切换显示器输入源。**

通过现代化桌面控制台、命令行和本机后台管理显示器输入与 DDC/CI 特性。每台电脑控制自己的显示器连接，无需网络远控服务。

[下载候选](#下载候选) · [快速开始](#快速开始) · [平台状态](#平台状态) · [使用指南](docs/usage/README.md) · [MIT 许可](LICENSE)

> **预发布候选** · 历史 rc12 归档的构建、CI 与下载校验已通过；本轮核心收口与新版桌面端代码及跨平台单测已落地，新候选的完整发布归档、签名公证及 Windows/Linux/macOS 真实硬件行为仍待实机验证。

![连接示意：电脑 A 通过 DP、电脑 B 通过 HDMI 分别连接显示器 1 和 2，共四条视频连接。](docs/assets/readme/connection-overview.svg)

*连接示意，非应用截图：两台电脑分别接入同两块显示器。DP、HDMI 仅作举例，实际输入映射需按设备配置。*

## 能做什么

- **原生极简硬件控制台桌面端**：基于 **React 19 + Tailwind CSS v4 + Wails v3.1.0** 重构的单页控制台（SPA），配合分组系统托盘菜单、原生平台应用/托盘图标与深浅主题持久化。
- **一键切屏与通用 DDC/CI 控制**：按单屏或屏组一键切换目标主机，查看逐屏状态证据；支持通过 DDC/CI 实时调节显示器亮度（`0x10`）、对比度（`0x12`）、音量（`0x62`）与静音（`0x8D`）（macOS `m1ddc` / Linux `ddcutil >= 2` / Windows DXVA2）。
- **可视化自动化与定时直连**：在同一份完整设置文档中集中维护显示器、输入方案、屏组、目标、事件规则、定时任务、主题与全局热键；支持可视化 `usb_present` / `usb_absent` 状态规则、定时任务直连切屏动作（`action` 字段）与 timer 事件模式。
- **跨平台全局快捷键与诊断中心**：基于 Wails 原生全局快捷键能力提供聚焦录制与实时系统冲突状态反馈；内置独立诊断中心，支持后台/单屏诊断与一键导出脱敏 JSON 报告。
- **桌面与对齐的 CLI 共用唯一后台**：`displaykvm` CLI 完整对齐后台能力，提供 `switch`、`preview`、`rules`、`schedules`、`vcp`、`status --probe`、`diagnose`、`calibrate`、`config` 与 `startup` 子命令。

### 桌面端 7 大模块

| 模块 | 核心能力 |
| --- | --- |
| **工作台** | 按屏组与单屏展示一键切屏大卡片、逐屏状态证据与「我已看到画面」内联确认；实时亮度/对比度/音量滑块与静音开关；后台离线时展示一键重连与启动引导。 |
| **显示器与校准** | 扫描发现与稳定身份绑定；常用输入口预设与自定义标准 VCP / LG 协议码校准；5 秒分步试切与一键停止；两阶段提交确认。 |
| **屏组与目标主机** | 屏组成员多选、目标主机×显示器输入映射矩阵、已保存目标 5 秒安全预览（带倒计时与恢复反馈）及未保存草稿浮动保存条。 |
| **自动化中心** | 四标签统一管理：可视化事件规则构造器（含瞬时事件与 `usb_present` / `usb_absent` 持续状态）、定时任务（直连切屏动作或 timer 事件 + IANA 时区）、执行记录时间线、可视化事件模拟器。 |
| **全局快捷键** | 聚焦按键录制（录制期间自动暂挂已注册热键防误触），绑定目标主机与范围，实时展示系统注册状态（生效 / 冲突 / 平台受限 / 已停用）。 |
| **诊断中心** | 汇总后端健康状态与平台能力栈，触发后台全局与逐屏诊断、折叠查看结构化原始字段，并一键导出脱敏 JSON 诊断包。 |
| **设置** | 深浅主题持久化（跟随系统 / 浅色 / 深色，同步原生窗口底色）、中英界面语言热切换、跨平台原生文件对话框管理配置文件、后台与桌面独立开机自启开关，以及默认折叠的高级运行时工具路径（`tool_path` / `busctl_path` / `udevadm_path`）。 |

实际控制能力取决于显示器、DDC/CI、驱动和连接链路。当设备不支持读回或切走后 DDC 通道失联时，已拿到有效写回执的切换记为 `sent`（CLI `switch` 返回退出码 `0`），但**命令已发送或输入已读回，均不等于人工确认画面已切换。**

## 下载候选

**[获取 v0.0.1-rc.20261109.1 →](https://github.com/orzlees/display-kvm/releases/tag/v0.0.1-rc.20261109.1)**

按操作系统、CPU 架构和归档类型选择文件，再核对对应的 SHA-256 校验文件。历史 rc12 发布包含九份归档及对应校验文件，[该版本构建与发布流程](https://github.com/orzlees/display-kvm/actions/runs/42381983666)已通过；新版候选发布流水线已扩展为**十一份归档**（六份核心 + macOS arm64 桌面 + Windows amd64/arm64 桌面 + Linux amd64/arm64 GTK3 桌面），包含本轮桌面重构、Linux 桌面构建入口与核心新特性的新候选归档尚待在 CI 中生成并完成发布校验。

这些是预发布候选，不是正式安装包，也未提供受信任的分发签名；macOS 使用 ad-hoc 签名且未经公证。发布包尚未完成全平台实机验证，真实显示器、USB、全局热键、登录自启与睡眠唤醒行为仍需在目标硬件上核验。

## 平台状态

| 平台 | 当前实现与候选边界 |
| --- | --- |
| macOS Apple Silicon | arm64 桌面候选，随包使用固定版本 `m1ddc v1.3.1`（支持输入切换及受支持的标准 VCP 读写）；本地桌面构建与本机 `displaykvmd` CGO（保留 IOKit USB/唤醒事件）最低部署版本为 macOS 13。 |
| macOS Intel | 显示器控制后端尚不可用。 |
| Windows amd64 / arm64 | 原生 DXVA2 标准 VCP 读写（含亮度/对比度/音量/静音）、LG EDID 校验扩展至 `4096B`（支持多扩展块 4K/HDR/DisplayID LG 屏）、跨平台原生文件对话框与桌面交叉编译候选；最低候选基线为 Windows 10 1803（build 17134）。 |
| Linux amd64 / arm64 | 运行时放宽兼容 `ddcutil >= 2`（含通用 VCP 读写，`drm_connector_id` 可选）与 `systemd >= 252`（`busctl`/`udevadm`），已实现 `$XDG_CONFIG_HOME/autostart/` 登录自启；新增 Debian 12 / glibc 2.36 基线的 GTK3/WebKit2GTK 4.1 桌面构建与打包入口（`build/build-linux-desktop.sh`，含 `DisplayKvm.desktop` 与 `displaykvm.png`），CI 构建与真实 Linux 桌面运行仍待验收。 |

**以上实现与单元测试通过不代表对应系统或硬件已完成实机验收。** 显示器需开启 DDC/CI，线缆、扩展坞、驱动和权限也须允许访问；本机切到非当前输入后能否继续控制，取决于实际链路。完整边界见[兼容说明](docs/compatibility.md)。

<details>
<summary>平台技术细节与验证边界</summary>

**macOS：**Apple Silicon 按显示器 UUID 调用随包 `m1ddc v1.3.1` 的 `input` / `input-alt`（输入值使用十进制）及白名单内的通用 VCP 命令（`luminance` / `contrast` / `volume` / `mute` 等）。全局快捷键通过 Wails 原生 Carbon 接口注册（免辅助功能权限）；托盘使用自适应深浅菜单栏的 Template 图标。真实显示器、非当前输入的 DDC/CI 能力与外设热拔插仍需实机验证。

**Windows：**标准 VCP 输入切换与通用 VCP 读写均直接调用系统原生 DXVA2，无需另装显示器控制工具。AMD/LG 特殊输入提交仅限 amd64，使用已安装的 AMD 驱动、源地址 `0x50` 和私有命令 `0xF4`，不能替换为标准 VCP `0x60`；实验性 NVIDIA LG 路径同样仅限 Windows amd64，需要已安装的 NVIDIA 驱动及 `System32` 中的 `nvapi64.dll`，并满足 GDI 名称、完整 EDID、单 GPU 与单 bit 输出目标唯一匹配。两条 LG 路径的完整 EDID 校验上限已放宽至 `4096B`（按扩展块数循环拉取并逐 128B 块校验），均无可靠读回且不提供五秒输入测试。桌面端已解除文件对话框平台拦截，并支持 Mica 材质与浅/深双版托盘 ICO。

Windows 仍依赖相关本地文件系统能力；WebView2、安装、权限、原生文件对话框、全局热键、登录启动和真实显示器控制均**尚未在 Windows 实机验证**（当前仅通过代码实现、单元测试与交叉编译验证）。实际记录见[任务计划](docs/任务计划/【20261105-显示器切换工具开发】.md)。

**Linux：**运行时后端与事件源已放宽校验至 `ddcutil >= 2` 与 `systemd >= 252`，登录自启通过 `$XDG_CONFIG_HOME/autostart/` 带归属标记的 `.desktop` 文件及 `$XDG_CONFIG_HOME/DisplayKVM/startup.json` 管理，原生文件对话框与全局热键（X11 / Wayland Portal）代码已接入。rc12 已生成 amd64/arm64 的 `ddcutil 3.0.2` 与 `systemd 258` 随包工具载荷并通过构建与许可门禁；宿主仍需 I2C 设备权限、相应驱动及 D-Bus/logind/udev 环境，工具不会自动安装服务或修改权限。**Linux 真实硬件、桌面宿主与发行版兼容性均尚未完成实机验证**（当前仅完成代码实现与无头单元测试）。

</details>

## 快速开始

### 1. 准备完整设置文件

后台离线时也可打开桌面「设置」，通过原生文件对话框新建、打开或另存完整设置文件（`configuration` 版本为 3；向后兼容地支持可选 `desktop.theme`、`desktop.hotkeys` 与 `schedules[].action`）。生成的空配置没有设备映射，不能直接切屏；请按实际设备与校准结果填写显示器身份、输入映射和目标并校验配置。

示例路径、显示器 ID、UUID、USB ID 和输入值都需要替换。脱敏字段片段见[配置契约](docs/contracts.md#文章参数与绑定字段示例)，源码创建与检查命令见下方[构建与包装](#构建与包装)。新建或保存文件选择不会启动后台，也不会自动启用登录启动。

### 2. 分别启动后台和桌面

桌面不会自动启动后台。使用完整设置文件的**绝对路径**启动 `displaykvmd`，保持后台运行，再打开桌面。两者应在同一用户及配置环境中运行。

<details>
<summary>macOS Apple Silicon 桌面候选</summary>

在包含 `DisplayKvm.app` 的目录中启动包内后台：

```sh
DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'
```

保持该终端运行，在另一个终端打开桌面：

```sh
DisplayKvm.app/Contents/MacOS/displaykvm
```

请保留完整应用包及其随包工具，CLI 位于 `DisplayKvm.app/Contents/MacOS/displaykvm-cli`。

</details>

<details>
<summary>Windows 桌面候选</summary>

在解压目录的 PowerShell 中启动后台，将示例路径替换为自己的完整设置文件：

```powershell
.\displaykvmd.exe -settings 'C:\Users\USERNAME\Documents\DisplayKvm\settings.json'
```

保持后台运行，从另一个 PowerShell 窗口启动桌面：

```powershell
.\DisplayKvm.exe
```

桌面候选中的命令行客户端为 `displaykvm-cli.exe`。三个程序的布局与前置条件见 [Windows 候选使用说明](docs/usage/windows-candidate.md)。

</details>

### 3. 连接、控制与日常使用

桌面连接后台后，可在「工作台」一键切屏与调节亮度/对比度/音量，在「显示器」「屏组与目标主机」「自动化」「快捷键」「诊断中心」与「设置」中完成全流程配置。源码及核心 CLI 名为 `displaykvm`（入口 `cmd/displaykvm`）；桌面候选中的 CLI 名为 `displaykvm-cli`。完整命令列表与归档组成见[使用指南](docs/usage/README.md)和[包装说明](packaging/README.md)。

macOS、Windows 与 Linux 的登录启动均为**当前用户登录后**的安排（macOS LaunchAgent / Windows 登录项 / Linux XDG Autostart），后台和桌面需分别配置，不是登录前系统服务。关闭主窗口只会隐藏桌面至托盘；从托盘显式退出只结束桌面，不会停止后台。

**更新时需同时换用新版后台和桌面。** 界面不会自动替换或停止旧后台，请先按原启动方式退出旧程序，再启动新版后台和桌面。

## 五秒输入测试

保存目标后，在本机画面可见时可在「屏组与目标主机」点击测试已保存目标，或通过 CLI 执行 `displaykvm preview start`。后台按显示器逐屏读取测试前的真实输入、切到目标，并在五秒保持期后尝试恢复原输入。**从切换调用返回时起计时，目标验证读回耗时计入五秒；不是整个多屏测试共用五秒。**

- 预读失败、缺少可靠读值或读取能力时不切换；原输入与目标相同则跳过。
- 恢复前已读到原输入时无需再写；读到既非原输入、也非目标的第三个值时，不覆盖该输入。
- 任一屏恢复失败、结果未知或出现冲突时，停止后续屏的测试。只有重新读回原输入，才显示恢复成功。
- 计时和恢复由后台负责，页面关闭或重新加载不会取消；倒计时结束、请求超时或界面断线不能证明已经恢复。失联后只查询原测试会话（或运行 `displaykvm preview status`），不要重复发起测试。

若切走后 DDC/CI 控制通路断开，或后台被强杀、机器断电，自动恢复可能失败，需要通过显示器 OSD（屏幕菜单）手动切回。Windows AMD/LG 及 NVIDIA LG 实验性路径没有可靠读回，不提供此测试，失败不自动回退标准 VCP。使用前请阅读[五秒测试说明](docs/usage/input-preview.md)。

## 构建与包装

<details>
<summary>展开源码开发、构建与打包步骤</summary>

源码与构建入口要求 **Go `>= 1.26.10`** 工具链（可通过 `DISPLAYKVM_GO_VERSION` 显式锁定精确版本；历史 rc12 候选使用 Go 1.27.3 构建）。桌面是独立 Go 模块；生产构建（`-tags production`）依赖先由 Node.js / npm 通过 `desktop/build-frontend.sh` 生成 `desktop/uiassets/dist/` 静态前端产物（纯 Go 单测 `go -C desktop test ./...` 无需 Node.js）。macOS 桌面构建还需要 Xcode/Clang 和 CGO，脚本使用本机工具链（`GOTOOLCHAIN=local`）。

以下 `go run` 示例用于源码开发。macOS 裸 `go run` 不会自动附带 `m1ddc`；程序不在 `.app` 内且未设置高级工具路径覆盖时，会报告缺少依赖。macOS 日常运行请优先使用完整 `.app` 与包内后台；源码高级路径覆盖见[完整使用说明](docs/usage/README.md)。

创建并检查完整设置文件，按实际设备与校准结果填写配置：

```sh
go run ./cmd/displaykvm config new --file '/absolute/settings.json'
go run ./cmd/displaykvm config check --file '/absolute/settings.json'
```

使用完整设置文件的绝对路径启动后台：

```sh
go run ./cmd/displaykvmd -settings '/absolute/settings.json'
```

保持后台运行，在另一个终端使用 CLI：

```sh
go run ./cmd/displaykvm list
go run ./cmd/displaykvm status --probe
go run ./cmd/displaykvm vcp get --display DISPLAY_ID --code brightness
go run ./cmd/displaykvm rules list
go run ./cmd/displaykvm schedules list
```

macOS Apple Silicon 桌面可在本机构建后启动。先构建前端产物，再构建 `.app` 并启动包内后台：

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
desktop/bin/DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'
```

另开终端启动桌面：

```sh
desktop/bin/DisplayKvm.app/Contents/MacOS/displaykvm
```

构建并包装核心候选（含 Linux 目标时需提供原生 `--linux-tools-run-id`；单构非 Linux 目标可省略）：

```sh
sh build/build-core.sh --target darwin-arm64 --version 0.0.1-dev --run-id local-core
sh packaging/package.sh core --run-id local-core
```

构建并包装 macOS 桌面候选：

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
sh packaging/package.sh desktop \
  --app desktop/bin/DisplayKvm.app \
  --run-id local-desktop
```

在原生 Debian 12（amd64 / arm64）宿主构建并包装 Linux 桌面候选（需先安装 `build-essential`、`pkg-config`、`libgtk-3-dev`、`libwebkit2gtk-4.1-dev`、`libglib2.0-dev`、`libsoup-3.0-dev`、`libx11-dev` 并预取桌面模块缓存）：

```sh
sh desktop/build-frontend.sh
sh build/build-linux-desktop.sh --target linux-amd64 --version 0.0.1-dev --run-id local-linux-gui
sh packaging/package.sh linux-desktop \
  --app build/out/local-linux-gui/stage/displaykvm \
  --run-id local-linux-desktop
```

上面的命令不会在 macOS 或 Windows 上生成 Linux 随包工具载荷或原生 Linux GTK3 桌面二进制；Linux 构建需在对应架构的原生 Linux 宿主（或 Debian 12 CI 容器）执行。构建输出、缓存、原始验证记录和本地配置不纳入 Git。构建、单测或交叉编译通过仅证明软件可构建，不代表目标系统、CI Debian 12 构建或真实硬件已运行验证。详细前置条件、输出与参数见[构建说明](build/README.md)和[包装说明](packaging/README.md)。

</details>

## 文档与许可

- [文档索引](docs/README.md)
- [完整使用说明](docs/usage/README.md)
- [五秒测试说明](docs/usage/input-preview.md)
- [兼容与交付边界](docs/compatibility.md)
- [构建说明](build/README.md)
- [包装说明](packaging/README.md)
- [贡献指南](CONTRIBUTING.md)

项目代码采用 [MIT License](LICENSE)。Go、Wails、React、m1ddc 等第三方组件保留各自许可证。分发时需保留第三方声明、许可证、源码材料、清单和校验文件；随包材料见 `packaging/` 和 `third_party/`，macOS 工具来源与许可见 `third_party/m1ddc/`。
