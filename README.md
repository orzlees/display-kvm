# displayKvm

简体中文 | [English](README.en.md)

**在多台电脑之间，切换显示器输入源。**

通过现代化桌面控制台、命令行和本机后台管理显示器输入与 DDC/CI 特性。每台电脑控制自己的显示器连接，无需网络远控服务。

[下载候选](#下载候选) · [快速开始](#快速开始) · [平台状态](#平台状态) · [使用指南](docs/usage/README.md) · [MIT 许可](LICENSE)

> **预发布候选** · 历史 rc12 归档的构建、CI 与下载校验已通过；本轮新版桌面端、随包后台自动拉起、优雅启停与跨平台单测已落地，但新候选的完整发布归档、签名公证，以及 Windows / Linux 真机与 macOS 真实全局热键 / USB 事件仍待人工实机验收。

![连接示意：电脑 A 通过 DP、电脑 B 通过 HDMI 分别连接显示器 1 和 2，共四条视频连接。](docs/assets/readme/connection-overview.svg)

*连接示意，非应用截图：两台电脑分别接入同两块显示器。DP、HDMI 仅作举例，实际输入映射需按设备配置。*

## 能做什么

- **开箱即用的桌面控制台与随包后台管理**：基于 **React 19 + Tailwind CSS v4 + Wails v3.1.0** 的单页桌面端，打开应用即可自动定位随包 `displaykvmd`、复用或初始化 `~/.config/displaykvm/settings.json` 并自动拉起后台；支持侧边栏状态胶囊、设置总开关与系统托盘三处优雅启停后台，配合分组托盘菜单、原生图标与深浅主题持久化。
- **一键切屏与按需串行 DDC/CI 控制**：在「工作台」专注按屏组/单屏一键切屏、查看当前端口状态与确认画面；在「显示器与端口」按需严格串行读取并内存缓存亮度（`0x10`）、对比度（`0x12`）、音量（`0x62`）与静音（`0x8D`）（macOS `m1ddc` / Linux `ddcutil >= 2` / Windows DXVA2），避免并发 DDC 引起 LG OSD 跳动；支持标准 `VCP 0x60` 与 `LG 专用输入协议（lg_input_alt）`，且 `lg_input_alt` 无需先关联目标即可直接单屏测试。
- **一键保存热重载与按需自动化**：同一份完整设置文档集中管理显示器、输入方案、屏组、目标、事件规则、定时任务、主题与全局热键；取消冗余勾选与两阶段提交弹窗（仅删除或覆盖外部文件保留确认），改为一键保存生效并由常驻后端单端口原子热重载；支持 `usb_present` / `usb_absent` 状态规则、定时直连切屏（`action`）与 timer 事件模式，规则引擎与定时日程在空配置时待机、保存首条后自动拉起。
- **跨平台全局快捷键与诊断中心**：基于 Wails 原生全局快捷键能力提供聚焦录制与实时系统冲突状态反馈；内置独立诊断中心，支持后台/单屏诊断与一键导出脱敏 JSON 报告。
- **桌面与对齐的 CLI 共用唯一后台**：`displaykvm` CLI 完整对齐后台能力，提供 `switch`、`preview`、`rules`、`schedules`、`vcp`、`status --probe`、`diagnose`、`calibrate`、`config` 与 `startup` 子命令。

### 桌面端 7 大模块

| 模块 | 核心能力 |
| --- | --- |
| **工作台** | 专注按屏组与单屏一键切屏、展示当前端口状态与逐屏证据及「我已看到画面」内联确认（无目标时展示两步新手引导）；后台离线时提供「一键启动后台服务」与重连，手动命令行折叠在高级区。工作台不再放置底部 VCP 控制条，画质与音量调节统一移至「显示器与端口」。 |
| **显示器与端口** | 打开页面自动执行非强制探测并按屏驻留内存缓存（支持手动重新探测），一键纳管物理显示器；二级 Tab 拆分为 **Tab 1「输入端口与测试」**与 **Tab 2「画质与音量」**（按需严格串行读取与内存缓存，避免并发 DDC 导致 LG OSD 跳动）。支持标准 `VCP 0x60` 与 `LG 专用输入协议（lg_input_alt）`（自动走 `0x50 / 0xF4`，内置预设 `HDMI1=144 / HDMI2=145 / DP1=208 / DP2=209 / USB-C=210`，切换协议自动换算常见预设值），`lg_input_alt` 无需先关联目标即可直接单屏测试；写后读回未变化时提示改试 LG 协议。 |
| **屏组与目标** | 取消冗余勾选框与两阶段提交弹窗（仅删除保留确认弹窗），改为一键保存生效并经单端口原子热重载立即生效；目标×显示器映射矩阵内置常用接口快速预设，保存时自动原子创建对应输入方案；提供已保存目标 5 秒安全预览（带倒计时与恢复反馈）。 |
| **自动化** | 四标签统一管理：事件规则（瞬时事件与 `usb_present` / `usb_absent` 持续状态）、定时任务（直连切屏 `action` 或 timer 事件 + IANA 时区）、执行记录时间线与只读事件模拟器；同样支持一键保存生效，规则引擎与定时日程按需启动（空规则/空日程时待机，保存首条后热重载自动拉起）。 |
| **全局快捷键** | 聚焦按键录制（录制期间自动暂挂已注册热键防误触），绑定目标主机与范围，实时展示系统注册状态（生效 / 冲突 / 平台受限 / 已停用）；关闭后台服务时会暂停全局快捷键触发。 |
| **诊断中心** | 汇总后端健康状态与平台能力栈，触发后台全局与逐屏诊断、折叠查看结构化原始字段，并一键导出脱敏 JSON 诊断包；后台离线时可直接引导启动。 |
| **设置** | 提供独立「后台服务运行状态」总开关（与开机自启相互独立，关闭会暂停切屏、全局快捷键与自动化）；支持深浅主题持久化（跟随系统 / 浅色 / 深色，同步原生窗口底色）、中英界面语言热切换、跨平台原生文件对话框（覆盖外部文件保留确认弹窗）、后台与桌面独立开机自启开关，以及默认折叠的高级运行时工具路径（`tool_path` / `busctl_path` / `udevadm_path`）。 |

实际控制能力取决于显示器、DDC/CI、驱动和连接链路。当设备不支持读回或切走后 DDC 通道失联时，已拿到有效写回执的切换记为 `sent`（CLI `switch` 返回退出码 `0`），但**命令已发送或输入已读回，均不等于人工确认画面已切换。**

## 下载候选

**[获取 v0.0.1-rc.20261109.1 →](https://github.com/orzlees/display-kvm/releases/tag/v0.0.1-rc.20261109.1)**

按操作系统、CPU 架构和归档类型选择文件，再核对对应的 SHA-256 校验文件。历史 rc12 发布包含九份归档及对应校验文件，[该版本构建与发布流程](https://github.com/orzlees/display-kvm/actions/runs/42381983666)已通过；新版候选发布流水线已扩展为**十一份归档**（六份核心 + macOS arm64 桌面 + Windows amd64/arm64 桌面 + Linux amd64/arm64 GTK3 桌面），包含本轮桌面 UX 简化、后台自动拉起与优雅启停、Linux 桌面构建入口的新候选归档尚待在 CI 中生成并完成发布校验。

这些是预发布候选，不是正式安装包，也未提供受信任的分发签名；macOS 使用 ad-hoc 签名且未经公证。发布包尚未完成全平台实机验收：Windows / Linux 真机及 macOS 真实全局热键、USB 事件、登录自启与睡眠唤醒行为仍需在目标硬件上人工核验。

## 平台状态

| 平台 | 当前实现与候选边界 |
| --- | --- |
| macOS Apple Silicon | arm64 桌面候选，随包使用固定版本 `m1ddc v1.3.1`（支持标准 `VCP 0x60`、`lg_input_alt` 及受支持的标准 VCP 读写）；打开桌面自动探测随包 `m1ddc` 并拉起后台；本地桌面构建与本机 `displaykvmd` CGO（保留 IOKit USB/唤醒事件）最低部署版本为 macOS 13。真实全局热键与 USB 事件仍待人工实机验收。 |
| macOS Intel | 显示器控制后端尚不可用。 |
| Windows amd64 / arm64 | 原生 DXVA2 标准 VCP 读写（含亮度/对比度/音量/静音）、AMD ADL 与实验性 NVIDIA NVAPI LG 路径（完整 EDID 校验上限 `4096B`，支持多扩展块 4K/HDR/DisplayID LG 屏）、跨平台原生文件对话框与桌面交叉编译候选；最低候选基线为 Windows 10 1803（build 17134）。尚未在 Windows 真机完成实机验收。 |
| Linux amd64 / arm64 | 运行时放宽兼容 `ddcutil >= 2`（含通用 VCP 读写，`drm_connector_id` 可选）与 `systemd >= 252`（`busctl`/`udevadm`），已实现 `$XDG_CONFIG_HOME/autostart/` 登录自启；提供 Debian 12 / glibc 2.36 基线的 GTK3/WebKit2GTK 4.1 桌面构建与打包入口（`build/build-linux-desktop.sh`，含 `DisplayKvm.desktop` 与 `displaykvm.png`）。CI 构建与真实 Linux 硬件/桌面运行均待实机验收。 |

**以上实现与单元测试通过不代表对应系统或硬件已完成实机验收。** 显示器需开启 DDC/CI，线缆、扩展坞、驱动和权限也须允许访问；本机切到非当前输入后能否继续控制，取决于实际链路。完整边界见[兼容说明](docs/compatibility.md)。

<details>
<summary>平台技术细节与验证边界</summary>

**macOS：**Apple Silicon 按显示器 UUID 调用随包 `m1ddc v1.3.1` 的 `input` / `input-alt`（输入值使用十进制）及白名单内的通用 VCP 命令（`luminance` / `contrast` / `volume` / `mute` 等）。`lg_input_alt` 在实测 LG 屏上无可靠读回（与 Windows LG 一致，读回返回 `unsupported_operation`，不提供五秒输入预览；支持在「显示器与端口」免绑目标直接单屏测试，提交后记为 `sent`）。`m1ddc` 失败时会提取脱敏且截断的单行错误摘要（如 `DDC communication failure`）经 IPC 透传至 CLI 与桌面端，不泄露本机目录结构。若经扩展坞或 DisplayPort 分支芯片连接出现 `DDC communication failure`，可能是中转芯片拦截了 DDC/CI 通道，建议改用直连 USB-C→DP 或 USB-C→HDMI 线缆排查。全局快捷键通过 Wails 原生 Carbon 接口注册（免辅助功能权限）；托盘使用自适应深浅菜单栏的 Template 图标。macOS 真实全局热键、USB 外设热拔插及非当前输入的 DDC/CI 行为仍待人工实机验收。

**Windows：**标准 VCP 输入切换与通用 VCP 读写均直接调用系统原生 DXVA2，无需另装显示器控制工具。AMD/LG 特殊输入路径仅限 amd64，使用已安装的 AMD ADL 驱动、源地址 `0x50` 和私有命令 `0xF4`，不能替换为标准 VCP `0x60`；实验性 NVIDIA LG 路径同样仅限 Windows amd64，需要已安装的 NVIDIA 驱动及 `System32` 中的 `nvapi64.dll`，并满足 GDI 名称、完整 EDID、单 GPU 与单 bit 输出目标唯一匹配。两条 LG 路径的完整 EDID 校验上限已扩展至 `4096B`（按扩展块数循环拉取并逐 128B 块校验），均无可靠读回且不提供五秒输入测试。桌面端支持原生文件对话框、Mica 材质与浅/深双版托盘 ICO。

Windows 仍依赖相关本地文件系统能力；WebView2、安装、权限、原生文件对话框、全局热键、登录启动和真实显示器控制均**尚未在 Windows 真机验收**（当前仅通过代码实现、单元测试与交叉编译验证）。实际记录见[任务计划](docs/任务计划/【20261105-显示器切换工具开发】.md)。

**Linux：**运行时后端与事件源已放宽校验至 `ddcutil >= 2` 与 `systemd >= 252`，登录自启通过 `$XDG_CONFIG_HOME/autostart/` 带归属标记的 `.desktop` 文件及 `$XDG_CONFIG_HOME/DisplayKVM/startup.json` 管理，原生文件对话框与全局热键（X11 / Wayland Portal）代码已接入。rc12 已生成 amd64/arm64 的 `ddcutil 3.0.2` 与 `systemd 258` 随包工具载荷并通过构建与许可门禁；宿主仍需 I2C 设备权限、相应驱动及 D-Bus/logind/udev 环境，工具不会自动安装服务或修改权限。**Linux 真实硬件、桌面宿主与发行版兼容性均尚未完成实机验收**（当前仅完成代码实现与无头单元测试）。

</details>

## 快速开始

### 1. 直接打开桌面客户端（默认推荐）

无需提前手动创建配置或从终端拉起后台。直接启动桌面客户端后，应用会按以下顺序自动完成初始化并拉起后台：

1. 自动定位当前桌面可执行文件同目录（未找到时回退系统 `PATH`）的 `displaykvmd`（Windows 为 `displaykvmd.exe`）。
2. 优先复用已保存服务档案中的配置文件，或复用已存在的三端统一默认路径 `~/.config/displaykvm/settings.json`；若尚不存在，则自动创建目录并写入合法的最小 `configuration` v3 配置（macOS 同时自动探测同目录 `m1ddc` 并写入 `runtime.tool_path`）。
3. 自动以脱离方式拉起 `displaykvmd` 并建立连接。

<details>
<summary>macOS Apple Silicon 桌面候选</summary>

将完整的 `DisplayKvm.app` 解压或移至常用位置后，直接双击打开（或通过终端启动）：

```sh
open DisplayKvm.app
# 或直接运行包内可执行文件：
DisplayKvm.app/Contents/MacOS/displaykvm
```

应用会自动探测并拉起包内同目录的 `displaykvmd` 与 `m1ddc`。请保留完整应用包及其随包工具，CLI 位于 `DisplayKvm.app/Contents/MacOS/displaykvm-cli`。

</details>

<details>
<summary>Windows 桌面候选</summary>

将 `displaykvm-desktop-<version>-windows-<arch>.zip` 解压到受支持的本地目录，保持 `displaykvm.exe`、`displaykvmd.exe` 与 `displaykvm-cli.exe` 在同一目录，直接双击或在 PowerShell 中启动桌面：

```powershell
.\displaykvm.exe
```

应用会自动拉起同目录的 `displaykvmd.exe` 并初始化 `~/.config/displaykvm/settings.json`。命令行客户端为 `displaykvm-cli.exe`，三程序布局与前置条件见 [Windows 候选使用说明](docs/usage/windows-candidate.md)。

</details>

<details>
<summary>Linux GTK3 桌面候选（amd64 / arm64）</summary>

下载对应架构的 Linux GTK3 桌面归档（`displaykvm-desktop-<version>-linux-<arch>.tar.gz`，包含 `displaykvm`、`DisplayKvm.desktop` 与 `displaykvm.png`）与同架构 Linux 核心归档（提供 `displaykvmd` 及随包工具载荷）。在具备系统 GTK 3 与 WebKit2GTK 4.1 运行库及 I2C/D-Bus 权限的环境中，将 `displaykvmd` 放入与 `displaykvm` 相同的目录（或加入系统 `PATH`），直接启动桌面：

```sh
./displaykvm
```

桌面客户端会自动定位同目录或 `PATH` 中的 `displaykvmd`，复用或初始化 `~/.config/displaykvm/settings.json` 并自动拉起后台。如需桌面菜单启动器，可将 `DisplayKvm.desktop` 与 `displaykvm.png` 放入用户 XDG 应用/图标目录（当前尚待真实 Linux 桌面宿主验收）。

</details>

### 2. 完成引导配置与后台启停管理

- **两步初始化配置**：首次打开且尚未配置目标时，「工作台」会展示两步新手引导——先在「显示器与端口」自动探测并一键纳管物理显示器、测试输入端口（标准 `VCP 0x60` 或 `lg_input_alt`），再到「屏组与目标」用内置快速预设映射各电脑输入口并一键保存生效。
- **后台服务 3 处启停入口**：
  1. **侧边栏左下角状态胶囊**：后台在线时点击可一键停止，离线时点击可一键启动。
  2. **设置页「后台服务运行状态」独立总开关**：与开机自启开关相互独立，可随时启停后台服务。
  3. **系统托盘菜单**：后台在线时提供「停止后台服务」，离线时提供「启动后台服务」与「重新连接后台」。
- **驻留与退出行为**：关闭后台服务会暂停切屏控制、全局快捷键与自动规则/日程（不影响开机自启配置）。仅关闭主窗口只会隐藏桌面至托盘；从托盘显式退出只结束桌面客户端，**不会停止后台服务**。
- **开机自启与版本升级**：macOS、Windows 与 Linux 的登录启动均为**当前用户登录后**的安排（macOS LaunchAgent / Windows 登录项 / Linux XDG Autostart），后台与桌面需分别配置，不是登录前系统服务。**更新时需同时换用新版后台和桌面**：请先通过桌面/托盘停止旧后台并退出旧桌面，再启动新版程序。

源码及核心 CLI 名为 `displaykvm`（入口 `cmd/displaykvm`）；桌面候选中的 CLI 名为 `displaykvm-cli`。完整命令列表与归档组成见[使用指南](docs/usage/README.md)和[包装说明](packaging/README.md)。

### 3. 高级与排障：手动配置与命令行启动

<details>
<summary>手动准备配置或显式通过命令行启动后台</summary>

后台离线时也可打开桌面「设置」，通过原生文件对话框新建、打开或另存完整设置文件（`configuration` 版本为 3，向后兼容可选的 `desktop.theme`、`desktop.hotkeys` 与 `schedules[].action`；脱敏字段片段见[配置契约](docs/contracts.md#文章参数与绑定字段示例)）。

如需指定非默认配置文件路径或进行终端排障，可使用完整设置文件的**绝对路径**手动启动后台（需与桌面客户端在同一用户及配置环境中运行；桌面工作台离线卡片的「手动命令行启动（高级）」折叠区亦提供快捷复制）：

```sh
# macOS Apple Silicon
DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'

# Linux
./displaykvmd -settings '/absolute/settings.json'
```

```powershell
# Windows (PowerShell)
.\displaykvmd.exe -settings 'C:\Users\USERNAME\Documents\DisplayKvm\settings.json'
```

</details>

## 五秒输入测试

保存目标后，在本机画面可见时可在「屏组与目标」点击预览已保存目标，或通过 CLI 执行 `displaykvm preview start`。后台按显示器逐屏读取测试前的真实输入、切到目标，并在五秒保持期后尝试恢复原输入。**从切换调用返回时起计时，目标验证读回耗时计入五秒；不是整个多屏测试共用五秒。**

- 预读失败、缺少可靠读值或读取能力时不切换；原输入与目标相同则跳过。
- 恢复前已读到原输入时无需再写；读到既非原输入、也非目标的第三个值时，不覆盖该输入。
- 任一屏恢复失败、结果未知或出现冲突时，停止后续屏的测试。只有重新读回原输入，才显示恢复成功。
- 计时和恢复由后台负责，页面关闭或重新加载不会取消；倒计时结束、请求超时或界面断线不能证明已经恢复。失联后只查询原测试会话（或运行 `displaykvm preview status`），不要重复发起测试。

若切走后 DDC/CI 控制通路断开，或后台被强杀、机器断电，自动恢复可能失败，需要通过显示器 OSD（屏幕菜单）手动切回。macOS `lg_input_alt`、Windows AMD/LG 及实验性 NVIDIA LG 路径均无可靠读回（返回 `unsupported_operation`），不提供五秒自动恢复预览，且失败不会自动回退标准 VCP（可在「显示器与端口」直接单屏测试，记为 `sent`）。使用前请阅读[五秒测试说明](docs/usage/input-preview.md)。

## 构建与包装

<details>
<summary>展开源码开发、构建与打包步骤</summary>

源码与构建入口要求 **Go `>= 1.26.10`** 工具链（可通过 `DISPLAYKVM_GO_VERSION` 显式锁定精确版本；历史 rc12 候选使用 Go 1.27.3 构建）。桌面是独立 Go 模块；生产构建（`-tags production`）依赖先由 Node.js / npm 通过 `desktop/build-frontend.sh` 生成 `desktop/uiassets/dist/` 静态前端产物（纯 Go 单测 `go -C desktop test ./...` 无需 Node.js）。macOS 桌面构建还需要 Xcode/Clang 和 CGO，脚本使用本机工具链（`GOTOOLCHAIN=local`）。

以下 `go run` 示例用于源码开发。macOS 裸 `go run` 不会自动附带 `m1ddc`；程序不在 `.app` 内且未设置高级工具路径覆盖时，会报告缺少依赖。macOS 日常运行请优先使用完整 `.app` 与随包后台；源码高级路径覆盖见[完整使用说明](docs/usage/README.md)。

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

macOS Apple Silicon 桌面可在本机构建后直接启动（将自动定位并拉起包内 `displaykvmd` 与 `m1ddc`；亦可先手动运行 `displaykvmd -settings '/absolute/settings.json'`）：

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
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
- [故障排查](docs/troubleshooting.md)
- [兼容与交付边界](docs/compatibility.md)
- [构建说明](build/README.md)
- [包装说明](packaging/README.md)
- [贡献指南](CONTRIBUTING.md)
- [项目许可](LICENSE)

项目代码采用 [MIT License](LICENSE)。Go、Wails、React、m1ddc 等第三方组件保留各自许可证。分发时需保留第三方声明、许可证、源码材料、清单和校验文件；随包材料见 `packaging/` 和 `third_party/`，macOS 工具来源与许可见 `third_party/m1ddc/`。
