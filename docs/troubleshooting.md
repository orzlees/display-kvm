# 故障排查手册

排查或反馈问题时，请优先使用**纯文件滚动日志**、**一键撤销历史回退**与**原生脱敏诊断报告导出**三套内建能力。对外提交问题单前，务必删除个人目录名、序列号、端点令牌或完整外部工具原始输出。

---

## 一、利用双端日志文件与 CLI 临时日志定位问题

DisplayKVM 不内嵌应用内实时日志查看器，所有运行日志直接落盘为本地滚动文件（自动脱敏常见敏感令牌）。

### 1. 打开并查看双端日志

1. 在桌面端打开 **「设置 → 日志」**（快捷键 `Cmd/Ctrl + ,`），点击**「打开日志目录」**直接打开当前生效目录。
2. 关键活跃日志文件：
   - **`displaykvmd.log`**：后台守护进程日志（配置加载、DDC/CI 调用、切屏、5 秒预览、规则引擎、定时日程、IPC）。
   - **`desktop.log`**：桌面端日志（后台自动拉起、页面接口、全局热键注册、原生对话框、主题/托盘）。
3. 排查隐蔽问题时，在「设置 → 日志」将日志级别临时调为 **`debug`** 并保存（**双端热生效，无需重启**），复现问题后查看最新日志，排查完毕再改回 **`warn`** 或 **`info`**。

默认日志目录终端快速追踪命令：

```sh
# macOS
tail -n 120 -f "${TMPDIR%/}/displaykvm/logs/displaykvmd.log"

# Linux
tail -n 120 -f "${TMPDIR:-/tmp}/displaykvm/logs/displaykvmd.log"
```

```powershell
# Windows (PowerShell)
Get-Content -Path "$env:TEMP\displaykvm\logs\displaykvmd.log" -Tail 120 -Wait
```

### 2. CLI 临时排障日志（不污染 `--json` 输出）

CLI 默认不写日志文件；排查某条具体命令时，可显式传入 `--log-level` 与 `--log-dir` 临时记录 `displaykvm.log`：

```sh
displaykvm --json --log-level debug --log-dir /tmp/dk-trace diagnose --display DISPLAY_ID
```

---

## 二、配置误改快速恢复（一键撤销与历史回退）

如果在修改显示器映射、规则、日程、热键或日志配置后出现异常，**切勿手动删除整份 `settings.json`**：

1. 打开桌面 **「设置 → 配置与改动历史」**。
2. 点击卡片右上角**「一键撤销上一步（Undo Last Change）」**，立即将配置原子回退至上一次保存前的状态并热生效。
3. 如需回到更早的版本，在下方历史快照列表中按来源标签与改动摘要找到目标条目，点击**「回退到此版本」**即可。
4. 每次回退前都会自动留存一条「回退前备份（`history_restore`）」，即使误回退也可再次撤销。
5. 若手改 `settings.json` 导致后台无法启动，请先停止后台、备份原文件，运行只读校验定位出错字段：

```sh
displaykvm config check --file ~/.config/displaykvm/settings.json
```

---

## 三、导出脱敏诊断报告（原生「另存为」）

1. 打开桌面 **「诊断中心」**（`Cmd/Ctrl + 6`）。
2. 先运行**「诊断后台与设备」**或对异常显示器运行**「诊断单屏」**。
3. 点击**「导出脱敏报告」**，在操作系统原生「另存为」对话框中选择保存路径（默认建议 `displaykvm-diagnostics-<timestamp>.json`）。
4. 反馈问题时附带该脱敏 JSON 与最小复现步骤，并明确区分设备枚举、发送回执、读回值与实际画面结果（参见 [兼容与实测证据](compatibility.md#三证据等级)）。

---

## 四、常见故障速查表

| 现象 | 优先核查项 |
| --- | --- |
| **CLI / 桌面无法连接后台** | 后台是否已启动（查看侧边栏状态胶囊或 `displaykvmd.log`）、是否同一操作系统用户、私有 IPC 目录属主与权限（macOS/Linux `0700`/`0600`；Windows 私有 DACL） |
| **桌面自动拉起或停止后台失败** | 同目录是否存在可执行 `displaykvmd` / `displaykvmd.exe`、`settings.json` 是否通过 `config check`、是否混跑旧版外部后台（不支持 `shutdown` RPC） |
| **日志目录不可写或无法清理** | 自定义 `logging.dir` 是否为真实可写绝对路径（非符号链接目录）、尝试在「设置 → 日志」点击「恢复默认」回到 `<TempDir>/displaykvm/logs` |
| **外部工具不可用** | `runtime.tool_path`（及 Linux `busctl_path`/`udevadm_path`）是否为真实可执行文件绝对路径且平台匹配；后台不搜索 `PATH`（macOS 应用包自动定位同目录 `m1ddc`） |
| **Linux 无法探测/切换显示器** | 是否加载 `i2c-dev`、当前用户是否具备 `/dev/i2c-*` 权限（如 `i2c` 组并已重新登录）、`ddcutil detect` 是否正常、系统是否具备 GTK 3 与 WebKit2GTK 4.1（桌面端） |
| **Windows 无法启动或无法控屏** | 系统是否 >= Windows 10 1803、是否安装 WebView2 Runtime、本地盘是否支持 ACL/端点替换、显示器是否非克隆且句柄唯一 |
| **Apple Silicon 报 `DDC communication failure`** | 显示器 OSD 是否开启 DDC/CI、是否经过扩展坞或 DP 分支芯片（MST/Hub），改用直连 USB-C→DP / HDMI 线缆复测 |
| **LG 显示器标准 `VCP 0x60` 切不动** | 在「显示器 → 输入端口与测试」切换为 **`lg_input_alt`**（内置 `144/145/208/209/210` 预设）免绑目标直测 |
| **输入显示 `unknown`** | 缺少可靠读回证据（如 `lg_input_alt` 或切走后 DDC 失联）；`sent` 回执不代表已验证画面出现 |
| **规则引擎提示未运行 / 无动作** | `rules` 与 `schedules` 全为空时按需待机属正常；确认已保存生效、事件能力可用、过滤字段匹配 |
| **全局热键显示冲突或受限** | 组合键已被系统或其他应用占用（更换组合键），或 Linux Wayland 会话 Portal 受限；后台停止时全局热键暂停 |
| **应用内快捷键无反应** | 当前焦点在输入框/下拉框/IME 组合态、正在录制全局热键或模态确认窗已打开时会自动屏蔽，点空白区后重试 |
| **配置或日程不能保存** | 后台是否以可写 `-settings` 启动、父目录是否可写、是否被锁占用或运行代已变化 |

---

## 五、专项深度排障指引

### 1. 桌面自动拉起或停止后台失败

- **自动拉起失败**：桌面离线启动时依次查找登录启动配置或默认 `~/.config/displaykvm/settings.json`，并在同目录查找 `displaykvmd` / `displaykvmd.exe`（未找到时回退 `PATH`）。先查看 `desktop.log` 与 `displaykvmd.log`，确认 `displaykvmd` 存在且可执行、`settings.json` 通过 `displaykvm config check`；必要时在终端手动执行 `displaykvmd -settings /absolute/settings.json` 观察退出信息。
- **停止后台失败**：若提示后台不支持远程停止，通常是因为系统中运行着**旧版外部 `displaykvmd`（不支持 `shutdown` RPC）**。请在对应终端按 `Ctrl+C` 或在活动监视器/任务管理器结束旧进程后重启新版；若停止超时，等待数秒待其释放 `instance.lock` 后重试。

### 2. Apple Silicon Mac 报 `DDC communication failure`

- 确认显示器物理 OSD 菜单已开启 **DDC/CI**。
- 多数雷电/USB-C 扩展坞、KVM 切换器或带 DP MST/分支芯片的转接器会拦截 I2C/DDC 指令；请先用**直连 USB-C → DP / HDMI 线缆**绕过中转设备复测。

### 3. LG 显示器标准 `VCP 0x60` 无效或读回不变

- 部分 LG 显示器不响应 MCCS `VCP 0x60`。请在「显示器 → 输入端口与测试」改选 **`lg_input_alt`（LG 专用输入协议）**，使用内置预设（`144` HDMI 1、`145` HDMI 2、`208` DP 1、`209` DP 2、`210` USB-C / DP 3）直接点击单屏测试（无需先绑目标）。
- `lg_input_alt` 无可靠读回且不支持 5 秒自动回退预览，测试前确保可通过显示器物理 OSD 手动切回。

### 4. Linux I2C 权限与桌面运行库排查

- 验证内核模块与普通用户权限：`lsmod | grep i2c_dev`、`ls -l /dev/i2c-*`、`ddcutil detect`。若提示 `Permission denied`，请将当前用户加入 `i2c` 组并重新登录（不要对 `/dev/i2c-*` 执行 `chmod 777`）。
- 桌面端启动报缺少共享库时，请确认已安装系统 GTK 3 与 WebKit2GTK 4.1 运行库（Debian 12 为 `libgtk-3-0`、`libwebkit2gtk-4.1-0`、`libsoup-3.0-0`）。

### 5. 规则引擎提示未运行（按需待机）

- 当 `rules` 与 `schedules` 均为空时，后台按需待机不启动规则引擎，此时事件模拟器不可用属正常设计。保存任意一条规则或定时任务后，热重载会自动拉起规则引擎。

### 6. 保存或 CLI 提交结果不明 / 切错输入

- 无论桌面热重载保存还是 CLI 两阶段 `prepare` / `apply` / `query`，若遇超时或断连，切勿盲目重试有副作用操作：CLI 提交请按原 `--commit` 执行 `query` 核查“已落盘”与“已生效”，五秒预览失联请执行 `displaykvm preview status`。
- 切错输入后请立即使用显示器物理 OSD 恢复可见画面，再核对设备绑定与校准值。
