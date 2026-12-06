# 三平台安装、系统权限、依赖与自启指南

本指南面向 **macOS Apple Silicon**、**Windows（amd64 / arm64）** 与 **Linux（amd64 / arm64）** 三个平台，系统说明安装布局、运行时依赖、系统权限要求、默认路径与登录自启配置。

> **实机边界提醒**：各平台硬件兼容与实机验收状态以 [兼容与实测证据](../compatibility.md) 为准。其中 **Windows 与 Linux 的真机运行、桌面宿主及硬件切换均尚未完成实机验收**；macOS 真实全局热键、USB 热插拔与登录自启亦待系统化人工验收。

---

## 三平台默认路径速查

| 用途 | macOS Apple Silicon | Windows（amd64 / arm64） | Linux（amd64 / arm64） |
| --- | --- | --- | --- |
| **默认配置文件** | `~/.config/displaykvm/settings.json` | `%USERPROFILE%\.config\displaykvm\settings.json` | `~/.config/displaykvm/settings.json` |
| **默认日志目录** | `$TMPDIR/displaykvm/logs`（典型为 `/var/folders/.../T/displaykvm/logs`） | `%TEMP%\displaykvm\logs` | `${TMPDIR:-/tmp}/displaykvm/logs`（典型为 `/tmp/displaykvm/logs`） |
| **配置改动历史目录** | `~/Library/Application Support/DisplayKVM/history/<hash>/` | `%APPDATA%\DisplayKVM\history\<hash>\` | `${XDG_CONFIG_HOME:-~/.config}/DisplayKVM/history/<hash>/` |
| **私有 IPC 运行目录** | `~/Library/Application Support/DisplayKVM/`（`0700`） | `%APPDATA%\DisplayKVM\`（用户私有 DACL） | `${XDG_CONFIG_HOME:-~/.config}/DisplayKVM/`（`0700`） |
| **登录自启位置** | `~/Library/LaunchAgents/`（LaunchAgent `.plist`） | 当前用户注册表 `HKCU\...\Run` | `${XDG_CONFIG_HOME:-~/.config}/autostart/*.desktop` |

> 配置文件默认路径在三端保持一致，均优先解析为 `<Home>/.config/displaykvm/settings.json`（仅在无法获取用户主目录时回退到系统应用配置目录）。

---

## 一、macOS Apple Silicon（arm64）

> **注意**：macOS Intel（`amd64`）目前没有可用的显示器控制后端，不提供显示切换能力。

### 1. 安装与程序布局

1. 获取 `arm64` 桌面候选归档并核对 `SHA-256`。
2. 将完整应用包移动至稳定安装目录：`/Applications/DisplayKvm.app` 或 `~/Applications/DisplayKvm.app`（启用登录自启时，工作区构建目录与 macOS AppTranslocation 临时路径会被安全校验拒绝）。
3. 应用包 `DisplayKvm.app/Contents/MacOS/` 内同时包含：
   - `displaykvm`：桌面客户端
   - `displaykvmd`：后台守护进程（启用 CGO 保留 IOKit USB/唤醒事件能力）
   - `displaykvm-cli`：命令行客户端
   - `m1ddc`：随包固定版本 `m1ddc v1.3.1`（拒绝符号链接，不自动搜索 `PATH`）
4. 双击 `DisplayKvm.app` 或终端执行 `open /Applications/DisplayKvm.app` 即可自动定位同目录 `displaykvmd` 与 `m1ddc`，初始化或复用 `~/.config/displaykvm/settings.json` 并自动拉起后台。

### 2. 系统依赖与权限

- **系统基线**：桌面与本机 CGO 后台构建最低部署版本为 **macOS 13**。
- **未公证候选首次打开**：候选包使用 ad-hoc 签名且未经 Apple 公证；首次打开若被系统拦截，需在「系统设置 → 隐私与安全性」显式放行（仅在核对 SHA-256 后操作）。
- **显示器与链路前提**：
  - 显示器 OSD 必须开启 **DDC/CI**。
  - 若经雷电/USB-C 扩展坞或带 DP 分支芯片（MST/Hub）的转接器连接后报 `DDC communication failure`，可能是中转芯片拦截了 DDC/CI，请改用直连 USB-C→DP 或 USB-C→HDMI 线缆排查。
- **全局热键权限**：通过 Wails 原生 Carbon 接口注册，**不需要**授予「辅助功能（Accessibility）」权限。
- **私有目录权限**：`~/Library/Application Support/DisplayKVM/`（IPC 端点、历史目录）及配置同目录隐藏锁目录 `.displaykvm-settings-locks` 必须归属当前用户，目录权限 `0700`、私有文件 `0600`。
- **源码裸跑提示**：若使用 `go run ./cmd/displaykvmd` 在 `.app` 外部运行，不会自动附带 `m1ddc`，需在「设置 → 高级」或 `displaykvm config set-tool --tool /abs/path/to/m1ddc` 中显式指定绝对路径。

### 3. 登录自启（LaunchAgent）

可在桌面「设置 → 后台与自启 → 开机自启」分别切换**「后台服务（displaykvmd）」**与**「桌面客户端」**，或使用 CLI（后台离线时亦可执行）：

```sh
CLI="/Applications/DisplayKvm.app/Contents/MacOS/displaykvm-cli"
"$CLI" startup configure --config "$HOME/.config/displaykvm/settings.json"
"$CLI" startup enable service --app /Applications/DisplayKvm.app
"$CLI" startup enable desktop --app /Applications/DisplayKvm.app
"$CLI" startup status
```

---

## 二、Windows（amd64 / arm64）

> **实机验证声明**：Windows 侧目前通过代码实现、主机回归单测与双架构交叉编译验证，**尚未在真实 Windows 硬件上完成实机验收**。更多细节见 [Windows 候选程序说明](windows-candidate.md)。

### 1. 安装与程序布局

1. 按系统架构选择 `displaykvm-desktop-<version>-windows-amd64.zip` 或 `arm64.zip`，核对 `SHA-256`。
2. 解压到受支持的本地磁盘目录（避免使用网络共享盘或符号链接/重解析点路径），保持三个同版本同架构程序在同一目录：
   - `displaykvm.exe`：桌面界面
   - `displaykvmd.exe`：后台守护进程
   - `displaykvm-cli.exe`：命令行客户端（不要用核心包中的 `displaykvm.exe` 覆盖桌面界面）
3. 直接双击 `displaykvm.exe`（或在 PowerShell 运行 `.\displaykvm.exe`），桌面会自动拉起同目录 `displaykvmd.exe` 并复用/初始化 `%USERPROFILE%\.config\displaykvm\settings.json`。

### 2. 系统依赖、驱动与权限

- **系统基线**：**Windows 10 1803（OS build 17134）** 及以后；在 Windows 11 上支持 **Mica** 透明材质背景（浅/深双主题均自适应）。
- **WebView2**：桌面界面依赖系统 **Microsoft Edge WebView2 Runtime**（Windows 11 默认预装；Windows 10 若缺失需从微软官方安装 Evergreen Runtime）。
- **显示器控制驱动**：
  - **标准 VCP（`0x60`）与通用 VCP（亮度/对比度/音量/静音）**：直接调用 Windows 原生 `user32` / `dxva2`，**无需安装第三方控制软件**；显示器须开启 DDC/CI，且设备路径、显示源/目标与物理显示器句柄须唯一匹配（克隆屏或多物理句柄会拒绝控制）。
  - **AMD LG 特殊协议（`lg_input_alt`）**：仅限 `amd64`，需已安装 AMD 显卡驱动（ADL），完整 EDID 校验上限 `4096B`（支持多扩展块 4K/HDR/DisplayID LG 屏）。
  - **实验性 NVIDIA LG 特殊协议（`lg_input_alt`）**：仅限 `amd64`，需已安装 NVIDIA 驱动且 `System32` 存在 `nvapi64.dll`，需唯一匹配 GDI 名称、完整 EDID（上限 `4096B`）、单 GPU 与单 bit 输出目标；尚未在真机验证。
- **文件系统与 ACL 安全校验**：
  - 本地文件系统须支持目录大小写规则查询与端点替换。
  - 私有 IPC 运行目录与配置历史目录使用当前用户私有 SID/DACL 校验，拒绝宽松权限、异常所有者或重解析点，**且程序不会自动修改已有宽松权限**。

### 3. 登录自启（HKCU Run）

后台与桌面各自在当前用户 `HKCU` Run 项下独立管理，仅在当前用户登录后生效（不是登录前 Windows 服务）。可通过设置页开关或 PowerShell 执行：

```powershell
.\displaykvm-cli.exe startup configure --config "$env:USERPROFILE\.config\displaykvm\settings.json"
.\displaykvm-cli.exe startup enable service --app "C:\Tools\DisplayKvm"
.\displaykvm-cli.exe startup enable desktop --app "C:\Tools\DisplayKvm"
.\displaykvm-cli.exe startup status
```

---

## 三、Linux（amd64 / arm64）

> **实机验证声明**：Linux 核心载荷已通过 Debian 12 构建与许可门禁、代码与无头单测已通过，但 **Linux GTK3 桌面包与真实 Linux 硬件/桌面宿主尚未完成实机验收**。

### 1. 安装与程序布局

1. 获取同架构的两份归档并核对 `SHA-256`：
   - 核心归档：`displaykvm-core-<version>-linux-<arch>.tar.gz`（含 `displaykvmd`、`displaykvm` CLI 及 Debian 12 基线随包工具载荷 `ddcutil 3.0.2` / `systemd 258`）
   - 桌面归档：`displaykvm-desktop-<version>-linux-<arch>.tar.gz`（含 GTK3/WebKit2GTK 4.1 桌面二进制 `displaykvm`、`DisplayKvm.desktop` 与 `displaykvm.png`）
2. 建议安装在同一用户目录（例如 `~/.local/opt/displaykvm/`）：将桌面 `displaykvm`（CLI 若放同目录可改名为 `displaykvm-cli` 避免重名）与 `displaykvmd` 及其随包工具目录保持原有相对布局。
3. 可选安装桌面启动器与图标：

```sh
mkdir -p ~/.local/share/applications ~/.local/share/icons/hicolor/512x512/apps
cp DisplayKvm.desktop ~/.local/share/applications/
cp displaykvm.png ~/.local/share/icons/hicolor/512x512/apps/
# 编辑 ~/.local/share/applications/DisplayKvm.desktop 中的 Exec= 为实际绝对路径
```

### 2. 系统依赖与设备权限（I2C / DDC / GTK3 / D-Bus）

- **发行版与桌面运行库基线**：桌面候选基于 **Debian 12 / glibc 2.36** 构建，运行桌面端需宿主安装系统运行库：
  - **GTK 3**（如 Debian/Ubuntu 的 `libgtk-3-0`）
  - **WebKit2GTK 4.1**（如 `libwebkit2gtk-4.1-0`、`libsoup-3.0-0`）
- **控制工具与事件工具版本要求**：
  - 显示控制兼容 **`ddcutil >= 2`**（支持通用 VCP 连续/非连续读写，`drm_connector_id` 可选）。
  - 系统事件（USB/休眠唤醒）兼容 **`systemd >= 252`**（`busctl`、`udevadm`）。
  - 如不使用随包工具或处于源码开发模式，可在「设置 → 高级」或 `displaykvm config set-tool --tool /usr/bin/ddcutil --busctl /usr/bin/busctl --udevadm /usr/bin/udevadm` 中指定系统绝对路径（程序不会隐式搜索 `PATH` 执行控制工具）。
- **I2C 驱动与设备权限**（程序**不会**自动安装服务或修改设备权限）：
  1. 确保内核加载 `i2c-dev` 模块（如 `sudo modprobe i2c-dev`，开机自动加载可配置 `/etc/modules-load.d/i2c-dev.conf`）。
  2. 将当前用户加入具备 `/dev/i2c-*` 读写权限的用户组（多数发行版为 `i2c` 组：`sudo usermod -aG i2c "$USER"`，重新登录后生效），或安装 `ddcutil` 官方推荐的 udev 规则；**切勿**对 `/dev/i2c-*` 粗暴执行全局 `chmod 777`。
  3. 验证权限可用：`ddcutil detect` 能在当前普通用户下识别到外接显示器。
- **全局热键与桌面会话**：桌面端已接入 X11 / Wayland GlobalShortcuts Portal 适配；不同桌面环境（GNOME / KDE / wlroots）对全局热键的支持存在差异，具体以「快捷键」页实时状态徽章（生效 / 冲突 / 平台受限）为准。
- **私有目录权限**：`${XDG_CONFIG_HOME:-~/.config}/DisplayKVM/`（IPC 端点与配置历史）必须归属当前用户，目录权限 `0700`、私有文件 `0600`。

### 3. 登录自启（XDG Autostart）

DisplayKVM 遵循 freedesktop.org XDG Autostart 规范，在 `${XDG_CONFIG_HOME:-~/.config}/autostart/` 写入带归属标记的 `.desktop` 文件，并将配置选择存于 `${XDG_CONFIG_HOME:-~/.config}/DisplayKVM/startup.json`：

```sh
displaykvm startup configure --config "$HOME/.config/displaykvm/settings.json"
displaykvm startup enable service --app "$HOME/.local/opt/displaykvm"
displaykvm startup enable desktop --app "$HOME/.local/opt/displaykvm"
displaykvm startup status
```

---

## 后台服务启停与升级纪律（三平台通用）

| 开机启动后台 | 开机启动桌面 | 下次用户登录后的行为 |
| --- | --- | --- |
| 关闭 | 关闭 | 两者均不自动启动 |
| 开启 | 关闭 | 仅后台运行，需要时再手动打开桌面或用 CLI |
| 关闭 | 开启 | 桌面以 `--login-start` 静默驻留系统托盘；若未检测到运行中后台会自动拉起同目录 `displaykvmd` |
| 开启 | 开启 | 系统分别启动后台和静默托盘桌面，桌面自动连接该后台 |

- **优雅停止后台**：随时可通过侧边栏左下角状态胶囊、「设置 → 后台与自启」总开关或系统托盘「停止后台服务」优雅停止。关闭主窗口仅隐藏至托盘；托盘「退出桌面程序」只关闭界面，**不会停止后台**。
- **版本升级必须双端同步**：先通过桌面/托盘停止旧后台，再退出旧桌面，替换为同一版本的新版程序后重新启动。
