# 故障排查

先保留可行动的终端错误，并删除端点令牌、个人路径、序列号等私有信息。不要公开私有运行目录的原始文件或完整外部工具输出。

| 现象 | 优先核查 |
| --- | --- |
| CLI/桌面连接失败 | 后台是否已启动（或桌面自动拉起失败）、客户端是否同一用户、端点是否为当前后台、运行目录属主和权限是否正确 |
| 桌面自动拉起/停止后台失败 | 同目录是否存在可执行 `displaykvmd` / `displaykvmd.exe`、默认配置 `~/.config/displaykvm/settings.json` 是否可读写与有效、是否混跑旧版外部后台（不支持 `shutdown` RPC） |
| 外部工具不可用 | 设置文档 `runtime.tool_path`（及 Linux 下 `busctl_path`/`udevadm_path`）是否为真实可执行文件绝对路径，平台与工具是否匹配；不会自动搜索 `PATH`（macOS 应用包自动定位同目录 `m1ddc`） |
| 能枚举但无法切换/读回 | 显示器 OSD 是否开启 DDC/CI、工具返回错误（如 `DDC communication failure`）、总线权限、扩展坞/DP 分支芯片链路、LG 显示器是否需改用 `lg_input_alt` |
| 输入显示 `unknown` | 当前没有足够的读回证据（`lg_input_alt` 等特殊路径无可靠读回）；发送回执不能替代读回或实际画面确认 |
| 规则无动作或引擎提示未运行 | `rules` 与 `schedules` 是否全为空（按需待机属正常状态）、规则是否已保存生效、实际事件能力是否可用、事件名/属性是否匹配；`accepted` 只表示接收 |
| 日程或配置不能保存 | 后台是否以可写单份设置文件 `-settings` 启动、是否混用旧版后台、文件及父目录是否可写、是否被写锁占用或运行代已变化 |
| 日程未触发 | 启用状态、目标、`HH:MM`、明确 IANA 时区、`action` 直连或 `timer` 规则配置、后台真实下次触发，以及固定 `skip` 和恢复来源限制 |

macOS/Linux 私有运行目录应归当前用户所有，目录权限 0700、私有文件 0600。不要对整个配置树或系统设备执行递归放宽权限。Windows 当前的传输和私有 IPC 保护边界见[兼容表](compatibility.md)。

## 桌面自动拉起或停止后台失败

- **自动拉起失败**：桌面端离线启动时会依次检查已保存的登录启动配置路径或默认 `~/.config/displaykvm/settings.json`，并在同目录（macOS 应用包 `Contents/MacOS/`、Windows/Linux 解压目录）查找 `displaykvmd` / `displaykvmd.exe`（未找到时回退 `PATH`）。若拉起失败，先确认随包 `displaykvmd` 存在且具备可执行权限、完整设置文件可通过 `displaykvm config check` 校验；必要时在终端手动运行 `displaykvmd -settings ~/.config/displaykvm/settings.json`（Windows 替换对应绝对路径）观察具体退出原因。
- **停止后台失败**：桌面侧边栏按钮、设置页「后台服务运行状态」开关与系统托盘「停止后台服务」均通过 `shutdown` 管理 RPC 优雅停止后台。若提示当前后台版本不支持远程停止，通常是因为系统中正在运行**旧版外部 `displaykvmd` 进程（不支持 `shutdown` RPC）**；请在对应终端按 `Ctrl+C` 或通过活动监视器/任务管理器结束旧进程后，再重新启动新版后台。若停止超时，等待数秒让后台清理端点并释放 `instance.lock` 后再试。

## Apple Silicon Mac 报 `DDC communication failure`

- 先通过显示器物理 OSD 菜单确认已开启 **DDC/CI**。
- 许多雷电/USB-C 扩展坞、KVM 切换器或内置 DP 分支芯片（MST/Hub）的转接器会拦截或丢弃 I2C/DDC 指令，导致 `m1ddc` 返回 `DDC communication failure`。建议改用**直连 USB-C → DisplayPort / HDMI 线缆**绕过扩展坞和分支芯片复测。

## LG 显示器标准 `VCP 0x60` 切不动

- 部分 LG 显示器不响应标准 MCCS `VCP 0x60` 切换，或切换后写后读回值仍保持不变。
- 请在桌面「显示器与校准 → 输入端口与测试」中将输入协议切换为 **`lg_input_alt`（LG 专用输入协议）**，使用内置预设（`144` HDMI 1、`145` HDMI 2、`208` DisplayPort 1、`209` DisplayPort 2、`210` USB-C / DP 3）直接点击测试（无需先绑定目标主机）。
- `lg_input_alt` 路径无可靠输入读回且不支持 5 秒自动回退预览，测试前请确认可通过显示器物理 OSD 恢复可见输入。

## 规则引擎提示未运行（空规则/空日程按需待机）

- 当设置文档中 `rules` 与 `schedules` **均为空**时，后台采用按需待机策略，不会启动自动化规则引擎；此时自动化页提示引擎未运行且事件模拟器不可用属于正常现象，并非后台故障。
- 只要在桌面「自动化中心」或通过 CLI 添加并保存任意一条规则或定时日程，后台会通过热重载自动启动规则引擎。

## 配置加载失败

先停止后台（可通过桌面设置页/侧边栏/托盘优雅停止，或终端 `Ctrl+C`）、保留设置文件备份，再做只读校验。DisplayKVM 已统一使用单份完整设置文档（`-settings`，默认 `~/.config/displaykvm/settings.json`，内含版本 3 `configuration` 与 `rules`、`schedules`、`runtime`、`desktop`），可直接整份离线校验：

```sh
displaykvm config check --file ~/.config/displaykvm/settings.json
```

源码开发时将 `displaykvm` 替换为 `go run ./cmd/displaykvm`，桌面候选包内使用 `displaykvm-cli`。请按校验或启动错误修复实际字段后重新启动，不要直接删除整份配置以掩盖错误。

## 保存结果或提交结果不明

桌面端配置、规则与日程保存已封装为一键落盘并在后台常驻单端口原子热重载；CLI 场景仍提供两阶段 `prepare` / `apply` / `query` 提交。无论哪种方式，发生超时或断连时都应分别核对“已落盘”和“已生效”：原子替换后发生错误时文件可能已经保存，不能据错误提示直接推断未落盘。CLI 提交结果不明时按原提交 ID 执行 `query` 核查，不重复应用；等待取消也不会撤回已发送的物理动作。

完整设置文件无法严格重读时后台会停止相关运行能力。请先停止后台、保留设置文件备份并按错误修复，再重新启动；不要把旧轮次或旧界面状态当作恢复成功。

## 切错输入与兼容反馈

用显示器物理菜单恢复可见输入，核对设备绑定、校准依据和目标，不盲目重复试切换或套用输入代码。报告问题时区分枚举、发送、读回与实际画面证据，附脱敏后的最小复现步骤和[兼容记录](compatibility.md)所需信息。
