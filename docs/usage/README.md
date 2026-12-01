# 使用说明

本指南说明新版 DisplayKVM 桌面控制台、本机后台（`displaykvmd`）与命令行客户端（`displaykvm` / 桌面候选包内为 `displaykvm-cli`）的日常配置与操作方式。五秒输入预览的安全边界见 [输入源五秒测试](input-preview.md)；更新时必须同时使用新版后台与新版桌面，界面不会自动替换旧后台。

## 桌面控制台与托盘

桌面端已重构为基于 **React 19 + Tailwind CSS v4 + Wails v3.1.0** 的“原生极简硬件控制台”单页应用（SPA），提供固定侧边栏导航、守护进程状态胶囊、原生融合窗口与深浅主题持久化：

1. **工作台**：按屏组与单屏展示一键切屏大卡片、逐屏状态证据与「我已看到画面」内联确认；对支持通用 VCP 的显示器提供防抖亮度、对比度、音量滑块与静音开关（不支持的设备自动隐藏）；后台离线时展示一键重连、平台启动命令与自启引导。
2. **显示器与校准**：扫描枚举与稳定身份绑定，提供常用输入口预设（DP / HDMI / USB-C / Thunderbolt）与自定义标准 VCP / LG 协议码校准、5 秒分步试切与一键停止，以及两阶段提交确认弹窗。
3. **屏组与目标主机**：无刷新配置屏组成员多选与目标主机×显示器输入映射矩阵，支持已保存目标 5 秒安全预览（带倒计时与恢复状态反馈）与未保存草稿浮动保存条。
4. **自动化中心**：四标签统一管理：
   - **事件规则**：可视化条件构造器，支持瞬时事件（USB 插拔 / 唤醒 / 登录 / 自定义）与 `usb_present` / `usb_absent` 持续状态规则（结构化输入 VID / PID / Serial / Path，无需手写 JSON）。
   - **定时任务**：原生风格时间选择、IANA 时区搜索与本机时区快捷选择，支持**直连切屏目标**（`action` 字段）及高级“仅发射 timer 事件”模式，并显示后台计算的下次触发时间。
   - **执行记录**：时间线展示 `rule_records` 裁决结果与触发来源。
   - **事件模拟器**：可视化表单构造模拟事件，只读预览匹配结果。
5. **全局快捷键**：基于 Wails v3.1.0 原生 `GlobalShortcut` 能力提供聚焦按键录制（进入录制自动暂挂已注册热键防误触，退出自动恢复）、绑定目标与范围，并实时展示每条热键的系统注册状态（`active` 生效 / `conflict` 冲突 / `unsupported` 平台受限 / `disabled` 已停用）。
6. **诊断中心**：顶部汇总后台健康状态与平台能力栈（macOS `m1ddc`/IOKit、Windows DXVA2+ADL/NVAPI、Linux `ddcutil`+i2c+udev+logind），支持触发后台全局与逐屏诊断、折叠查看结构化原始字段，以及一键导出脱敏 JSON 诊断报告。
7. **设置**：外观主题（跟随系统 / 浅色 / 深色，持久写入 `desktop.theme` 并同步原生窗口底色）、中英界面语言热切换、跨平台原生文件对话框管理完整配置文件、后台与桌面独立开机自启开关，以及默认折叠的「高级：运行时工具路径」（`tool_path` / `busctl_path` / `udevadm_path`）。

系统托盘使用分层分组菜单（状态头、常用快速切屏目标、「屏组」子菜单、「显示器」子菜单、刷新/重连、打开主窗口、设置与退出）及平台原生适配图标（macOS 自适应深浅菜单栏的 Template 图标、Windows 浅/深双版 ICO、Linux 高对比 PNG）。

## 设置与完整配置文件

在侧边栏或托盘中打开「设置」（后台离线时同样可用）。单份完整设置文档统一保存 `configuration`（版本 3）、`rules`、`schedules`、`runtime` 与 `desktop`（含 `language` 以及向后兼容的可选 `theme` 与 `hotkeys`）；不再支持旧多文件导入。通过跨平台原生文件对话框（已覆盖 macOS、Windows 与 Linux）可新建、打开、另存或重载完整配置文件，覆盖已有有效文档时会弹出确认并核验版本。

设置页中主题与语言会即时同步界面（语言同步更新托盘与应用自有对话框文案；操作系统文件面板侧栏文案仍由系统控制）。保存配置文件或文件选择**不会**立即启动、停止或重启当前后台，也不会自动切换已连接后台正在加载的业务数据。

macOS arm64 客户端随包提供固定版本 `m1ddc v1.3.1`，按应用包位置自动定位，普通用户无需填写路径。如在源码开发或高级场景下需覆盖外部工具路径，可展开设置页中的「高级：运行时工具路径」，或使用 CLI：

```sh
displaykvm config new --file /absolute/settings.json
displaykvm config check --file /absolute/settings.json
displaykvm config set-tool --file /absolute/settings.json --tool /absolute/control-program
displaykvm config set-tool --file /absolute/settings.json --busctl /usr/bin/busctl --udevadm /usr/bin/udevadm
```

`config set-tool` 仅修改显式传入的参数，未传入项保持不变，显式传入空字符串（例如 `--tool ""`）恢复默认解析。配置被后台持有时，离线整体写入会报占用，可另存到新文件。

`displaykvmd -settings` 是显式手动启动后台的命令，不是配置操作的自动副作用。macOS 应用包内的 CLI 为 `DisplayKvm.app/Contents/MacOS/displaykvm-cli`，后台为 `DisplayKvm.app/Contents/MacOS/displaykvmd`。macOS 写者会在配置同目录创建私有隐藏目录 `.displaykvm-settings-locks`，无需手工管理。

源码命令在项目根目录执行；Windows 便携程序命令在解压目录执行。文档中大写路径和标识符均为占位值，请替换为本机实际确认的数据，并先阅读 [兼容说明](../compatibility.md)。

### 最小配置结构

完整设置文档中的 `configuration` 部分版本为 3，最小片段如下（该片段不能单独加载，请通过设置页或 `config new` 生成完整文档）：

```json
{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}
```

显示器、输入方案、目标和分组应依据实际设备与校准确认填写，当前字段定义以 [配置实现](../../internal/config/config.go) 与 [完整文档实现](../../internal/settings/document.go) 为准。修改前请保留配置备份，并随时可用 `config check --file /absolute/settings.json` 只读校验。

## 启动后台和连接

**macOS：**Apple Silicon 应用包自动使用随包 `m1ddc v1.3.1`（不搜索 `PATH`），本机构建的 `displaykvmd` 启用 CGO 以保留 IOKit USB/唤醒事件能力。源码开发裸跑时若未置于 `.app` 内且未设置 `tool_path`，会提示缺少依赖：

```sh
go run ./cmd/displaykvm config check --file /absolute/settings.json
go run ./cmd/displaykvmd -settings /absolute/settings.json
```

**Windows：**标准 VCP 输入切换与通用 VCP 读写直接调用系统原生 DXVA2，无需另装控制工具；显示器须开启 DDC/CI 且驱动与链路允许访问。AMD/LG 与实验性 NVIDIA LG 特殊路径仅限 amd64，完整 EDID 校验上限已放宽至 `4096B`（支持 4K/HDR/DisplayID 多扩展块 LG 显示器），无可靠读回且不提供五秒输入测试。候选最低正式基线为 Windows 10 1803（build 17134）；在 PowerShell 中先启动后台，再于另一窗口打开桌面：

```powershell
.\displaykvmd.exe -settings 'C:\Users\USERNAME\Documents\DisplayKvm\settings.json'
.\DisplayKvm.exe
```

桌面通过 `os.UserConfigDir` 发现本机连接端点，双方须在同一用户与配置环境中运行。Windows 布局与前置条件见 [Windows 候选说明](windows-candidate.md) 与 [包装说明](../../packaging/README.md)。**注：Windows 原生运行、WebView2、原生文件对话框、全局热键、登录启动与真实硬件切换目前仅完成代码、单测与交叉编译验证，尚未在真实 Windows 硬件上完成实机验收。**

**Linux：**运行时后端兼容语义化主版本 `ddcutil >= 2`（`drm_connector_id` 可选，支持通用 VCP 读写），事件源兼容 `systemd >= 252`（`busctl`/`udevadm`）；核心包随包载荷基线为 Debian 12 / glibc 2.36（`ddcutil 3.0.2` 与 `systemd 258`）。Linux 桌面候选包（`displaykvm-desktop-<version>-linux-<arch>.tar.gz`）基于 Debian 12 与 Wails v3.1.0 GTK3/WebKit2GTK 4.1 构建，内含 `displaykvm`、freedesktop.org 启动器 `DisplayKvm.desktop` 与 512×512 图标 `displaykvm.png`；安装时可将 `displaykvm` 与对应架构 Linux 核心包的 `displaykvmd` 放入同一用户目录，并将 `DisplayKvm.desktop` 放入 `~/.local/share/applications/`（按实际路径更新 `Exec=`）、`displaykvm.png` 放入 `~/.local/share/icons/hicolor/512x512/apps/`。宿主仍需 I2C 设备权限、驱动、GTK 3 / WebKit2GTK 4.1 及 D-Bus/logind/udev 环境，工具不会自动安装服务或修改权限。**注：Linux 桌面 Debian 12 CI 构建、随包运行、XDG 自启、全局热键及真实显示器与发行版兼容性尚未在真实 Linux 硬件或 CI 容器上完成实机验收。**

**本机连接安全：**后台只监听 `127.0.0.1` 随机端口，并将带随机令牌的端点写入用户私有运行目录（macOS/Linux 要求目录权限 `0700`、私有文件权限 `0600`），请勿分享端点或令牌。CLI 全局 `--config-dir DIR` 用于指定客户端连接端点目录，不是后台 `-settings` 完整配置文件路径。内部参数 `-startup-profile PATH` 由登录启动项调用，与 `-settings` 互斥，无需手工编辑。

## 通用 DDC/CI VCP 控制

后台通过统一串行队列提供通用 DDC/CI VCP 读写能力：

- **常用预设特性**：亮度（`brightness` / `luminance` → `0x10`）、对比度（`contrast` → `0x12`）、音量（`volume` → `0x62`）、静音（`mute` → `0x8D`），同时支持十进制或 `0x` 十六进制特性码（`1..255` / `0x01..0xFF`）。
- **0 值与防重发**：写入显式允许 `--value 0`（范围 `0..65535`，支持十进制或 `0x` 十六进制），单次提交不自动重试。
- **跨平台实现**：macOS 经 `m1ddc` 支持的属性白名单调用（未知码明确返回 `unsupported_operation`）；Linux 经 `ddcutil >= 2` 同时解析连续特性（`C`）与非连续特性（`SNC`）；Windows 经原生 DXVA2 读写并保留最大值。

桌面端「工作台」会为支持的显示器渲染实时滑块与静音开关；CLI 用法见下方 `vcp get` / `vcp set`。

## CLI 完整命令参考

全局参数 `--json` 与 `--config-dir DIR` 可放在子命令前或后（`startup` 不接受非空 `--config-dir`）。源码开发时将 `displaykvm` 替换为 `go run ./cmd/displaykvm`，桌面候选包内使用 `displaykvm-cli`（Windows 为 `displaykvm-cli.exe`）。

### 设备枚举、状态与诊断

```sh
displaykvm list
displaykvm status
displaykvm --json status --probe
displaykvm diagnose --display DISPLAY_ID
displaykvm diagnose --display DISPLAY_ID --scheme SCHEME_ID
```

- `status` 兼容既有基础字段并按需返回 `generation`、`timer` 与最近自动化记录 `last_record`；加上 `--probe` 会对已配置显示器触发后台诊断探测并返回 `observations`（对接旧版后台时平滑降级）。`current_input` 仍可能为 `unknown`，读回一致不等于确认主机画面出现。

### 切屏与五秒输入预览

```sh
displaykvm switch --target TARGET_ID --display DISPLAY_ID --dry-run
displaykvm switch --target TARGET_ID --group GROUP_ID --timeout-ms 5000
displaykvm preview start --target TARGET_ID --group GROUP_ID
displaykvm preview status [--generation GEN_ID] [--session SESSION_ID]
```

- `switch` 支持重复 `--display` 或互斥的 `--group`。确认干跑计划后再移除 `--dry-run` 发起真实切换。当写调用已获有效回执，且显示器不支持读回或切走后 DDC 通道失联时，结果记为 `sent`（退出码 `0`）；写失败或读回值不匹配仍报错返回非零退出码。取消等待不会撤回已发送动作，失败不会自动重发。
- `preview start` 由后台接管 5 秒保持与自动恢复，断开客户端不会取消；失联后请用 `preview status` 查询原会话，不要重复发起。

### 通用 VCP 读写

```sh
displaykvm vcp get --display DISPLAY_ID --code brightness
displaykvm vcp set --display DISPLAY_ID --code brightness --value 70
displaykvm vcp set --display DISPLAY_ID --code 0x62 --value 0
```

支持 `--code` 传 `brightness`、`luminance`、`contrast`、`volume`、`mute` 或 `1..255` / `0x01..0xFF`，可选 `--generation GEN_ID`。

### 规则与定时日程管理

```sh
# 规则查询、记录与只读模拟
displaykvm rules list
displaykvm rules records --limit 20
displaykvm rules preview --kind usb_added --usb-vid 0x046d --usb-pid 0xc52b
displaykvm rules preview --event-file /absolute/event.json

# 规则两阶段提交与结果核查
displaykvm rules prepare --file /absolute/rules.json
displaykvm rules apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm rules query --commit COMMIT_ID

# 定时日程查询与两阶段提交
displaykvm schedules list
displaykvm schedules prepare --file /absolute/schedules.json
displaykvm schedules apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm schedules query --commit COMMIT_ID

# 发送自定义事件
displaykvm event emit --name EVENT_NAME --attribute KEY=VALUE
```

- `rules preview` 支持 `--event-file PATH` 或行内参数（`--kind` 配合 `--source`、`--name`、`--attribute KEY=VALUE`、`--usb-vid`、`--usb-pid`、`--usb-serial`、`--usb-path`），为只读模拟，不会切屏或改动引擎状态。
- `rules prepare` / `schedules prepare` 接收各自的版本 1 文档，配合 `apply --confirm` 与 `query` 保持防重放与落盘/生效分离核验。

### 校准与试切换

```sh
displaykvm calibrate begin --display DISPLAY_ID --target TARGET_ID --port-name DP-1 \
  --scheme SCHEME_ID --protocol vcp --value 15 --vcp-code 96
displaykvm calibrate prepare --generation GEN_ID --session SESSION_ID --confirm
displaykvm calibrate apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm calibrate query --commit COMMIT_ID

displaykvm calibrate trial begin --target TARGET_A --target TARGET_B --display DISPLAY_ID
displaykvm calibrate trial step --generation GEN_ID --session SESSION_ID --confirm
displaykvm calibrate trial stop --generation GEN_ID --session SESSION_ID
```

试切换会操作真实显示器，请确保可通过显示器物理 OSD 恢复输入；提交结果未知时只按原 `--commit` 执行 `query`，不要重复提交。

## 三端登录启动与桌面驻留

后台服务和桌面客户端是两个独立的**当前用户登录后**启动项，默认均关闭，不提供未登录时的系统服务：

- **macOS**：当前用户 LaunchAgent；登记前请先将 `DisplayKvm.app` 放入 `/Applications/DisplayKvm.app` 或 `~/Applications/DisplayKvm.app`（工作区构建目录与 AppTranslocation 路径会被拒绝）。应用包 `Contents/MacOS` 须完整包含 `displaykvm`、`displaykvmd`、`displaykvm-cli` 与 `m1ddc`。
- **Windows**：当前用户登录启动项，后台与桌面分别管理。
- **Linux**：遵循 XDG Autostart 规范，在 `$XDG_CONFIG_HOME/autostart/`（未设置时回退 `~/.config/autostart/`）写入带归属标记的 `.desktop` 条目，并将启动配置选择保存在 `$XDG_CONFIG_HOME/DisplayKVM/startup.json`。

| 开机启动服务 | 开机启动桌面客户端 | 下次登录的安排 |
| --- | --- | --- |
| 关闭 | 关闭 | 两者均不自动启动 |
| 开启 | 关闭 | 仅后台运行，桌面按需打开 |
| 关闭 | 开启 | 仅桌面静默驻留，后台需要另行启动 |
| 开启 | 开启 | 系统分别启动后台和静默桌面 |

CLI 与桌面「设置」页共用同一登录启动管理器，以下命令可在后台离线时独立执行（示例以 macOS 应用路径为例，Linux/Windows 请替换为本机绝对路径）：

```sh
displaykvm startup status
displaykvm startup configure --config /absolute/settings.json
displaykvm startup enable service --app /Applications/DisplayKvm.app
displaykvm startup enable desktop --app /Applications/DisplayKvm.app
displaykvm startup disable service
displaykvm startup disable desktop
```

`startup` 相关操作只更新下一次登录安排，不修改业务配置，也不启停当前进程。手动打开桌面会显示主窗口；登录自启时以 `--login-start` 静默驻留托盘（macOS 使用 Accessory 模式不抢前台）。关闭主窗口仅隐藏至托盘，从托盘显式退出只结束桌面而不停止后台。实际注销、重启与权限拦截行为仍需在目标系统上人工实测验收。

## 事件规则与定时日程

完整文档的 `rules` 定义见 [规则实现](../../internal/automation/rules.go)，可用事件取决于后台实际报告的平台能力。桌面「自动化中心」同时开放瞬时事件与 `usb_present` / `usb_absent` 持续状态规则的可视化编辑（要求后台同时支持 USB 插入与拔出事件且匹配字段位于可用过滤字段交集内）。

定时日程保存在完整文档的 `schedules` 列表中，包含 `id`、`enabled`、`time`（24 小时制 `HH:MM`）、显式 IANA 时区或 `UTC`，以及可选的直连动作字段 `action`：

- **直连切屏模式（设置 `action`）**：直接绑定目标主机与范围（屏组或显示器列表），后台在内存中合成隐式规则并复用统一串行队列、防抖、冷却、冲突裁决、执行记录与规则预览，无需额外手写一条匹配 `timer` 的规则，也不会污染持久化 `rules` 列表。
- **Timer 事件模式（省略 `action`）**：保持与既有日程 100% 兼容，到期后发射 `timer` 事件交由显式配置的规则匹配。

错过策略固定为 `skip`（不补跑）；恢复事件来源不可用时，界面会提示跳过保证的限制。保存结果需分别核对“已保存”与“已生效”，结果未知时只查询原提交，不重复提交。

## 构建提示、停止与恢复

- **源码构建桌面端提醒**：执行 `-tags production` 桌面构建（`desktop/build-macos.sh`、`build/build-windows.sh` 或原生 Debian 12 的 `build/build-linux-desktop.sh`）前，须先运行 `sh desktop/build-frontend.sh` 生成 `desktop/uiassets/dist/`；完整工具链与 Linux GTK3/WebKit2GTK 4.1 依赖要求（Go `>= 1.26.10` / `DISPLAYKVM_GO_VERSION`）见 [构建说明](../../build/README.md)。
- **停止与恢复**：调整或备份配置前请先停止后台，修改后用 `config check --file /absolute/settings.json` 只读检查再重启。文件恢复失败时后台会停止对应运行能力，切勿将旧状态当作恢复成功。更多排查步骤见 [故障排查](../troubleshooting.md)。
