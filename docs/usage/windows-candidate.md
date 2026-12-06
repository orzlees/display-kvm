# DisplayKVM Windows 候选程序说明

本候选集包含桌面界面、后台守护进程和命令行程序，分别提供 `amd64` 与 `arm64` 架构归档。候选包名为 `displaykvm-desktop-<version>-windows-<arch>.zip`；实际工件与下载状态见 [发布记录](../releases.md)。

> **真机验证声明**：Windows 候选目前已完成代码实现、主机侧行为回归单测与双架构交叉编译；**尚未在真实 Windows 硬件上完成运行、WebView2、Mica 材质、原生对话框、全局热键、登录自启及真实显示器切换的实机验收。**

---

## 一、运行条件与系统依赖

- **系统基线**：**Windows 10 1803（OS build 17134）** 及以后；在 Windows 11 上启用原生 **Mica** 透明材质背景（浅/深双主题自适应，WebView2 根层透明透出系统材质）。
- **WebView2 Runtime**：桌面端依赖系统 Microsoft Edge WebView2（Windows 11 默认自带；Windows 10 缺失时需先从微软官方安装）。
- **本地文件系统与 ACL**：本地文件系统须支持目录大小写规则查询与后台端点替换；私有 IPC 运行目录（`%APPDATA%\DisplayKVM\`）与配置改动历史目录（`%APPDATA%\DisplayKVM\history\`）要求当前用户私有 SID/DACL，拒绝宽松权限、重解析点或异常所有者，且程序**不会**自动修改已有目录权限。
- **显示器控制驱动**：
  - **标准 VCP（`0x60`）与通用 VCP（亮度/对比度/音量/静音）**：直接调用 Windows 原生 `user32` / `dxva2`，无需另装第三方显示控制工具。显示器须开启 DDC/CI，且设备路径、显示源/目标与物理显示器句柄须唯一匹配（克隆屏或多物理句柄会拒绝控制）。
  - **AMD LG 特殊协议（`lg_input_alt`）**：仅限 `amd64`，需已安装 AMD 显卡驱动（ADL），完整 EDID 校验上限 `4096B`（支持多扩展块 4K/HDR/DisplayID LG 屏）。
  - **实验性 NVIDIA LG 特殊协议（`lg_input_alt`）**：仅限 `amd64`，需已安装 NVIDIA 驱动且 `System32` 存在 `nvapi64.dll`，并能唯一匹配 GDI 名称、完整 EDID（上限 `4096B`）、单 GPU 和单 bit 输出目标。两条 LG 路径均无可靠读回、不支持五秒预览、失败不会自动回退标准 VCP，且尚未在真机验证。

---

## 二、文件布局与默认路径

将压缩包解压到受支持的本地磁盘目录，保持三个同版本、同架构程序在同一目录，并保留随附许可证、清单与 `SHA256SUMS` 校验文件：

- `displaykvm.exe`：桌面控制台界面
- `displaykvmd.exe`：本机后台守护进程
- `displaykvm-cli.exe`：命令行客户端（核心包中原名 `displaykvm.exe` 为 CLI，打包进桌面候选时更名为 `displaykvm-cli.exe`；**切勿**用核心包的 `displaykvm.exe` 覆盖桌面程序）

### Windows 默认数据与日志路径

| 类型 | 默认路径 |
| --- | --- |
| **完整配置文件** | `%USERPROFILE%\.config\displaykvm\settings.json` |
| **默认滚动日志目录** | `%TEMP%\displaykvm\logs`（含 `displaykvmd.log`、`desktop.log`） |
| **配置改动历史目录** | `%APPDATA%\DisplayKVM\history\<hash>\` |
| **私有 IPC 运行目录** | `%APPDATA%\DisplayKVM\` |

---

## 三、启动、停止、日志与排障

### 1. 直接启动桌面（推荐）

双击或在 PowerShell 运行 `.\displaykvm.exe`。若未检测到运行中后台，桌面会自动定位同目录 `displaykvmd.exe`，复用登录启动配置或自动初始化 `%USERPROFILE%\.config\displaykvm\settings.json`，并以脱离方式拉起后台（双方须在同一 Windows 用户会话下运行）。

### 2. 优雅停止与驻留

- 关闭主窗口仅隐藏至系统托盘；从托盘退出桌面程序**不会**停止后台。
- 需要启停后台时，可通过以下任一入口优雅操作：
  1. 桌面侧边栏左下角状态胶囊
  2. 「设置 → 后台与自启 → 后台服务运行状态」开关
  3. 系统托盘菜单「停止后台服务」/「启动后台服务」
- 若系统中正在运行外部启动的旧版后台（不支持 `shutdown` RPC），请在原终端按 `Ctrl+C` 或在任务管理器结束旧进程后再启动新版。

### 3. 手动启动与 CLI 排障

如需在 PowerShell 中指定自定义配置路径手动启动后台或使用 CLI（含临时文件日志排障）：

```powershell
# 手动启动后台（传入完整配置文件绝对路径）
.\displaykvmd.exe -settings "$env:USERPROFILE\.config\displaykvm\settings.json"

# 检查配置与实时状态
.\displaykvm-cli.exe config check --file "$env:USERPROFILE\.config\displaykvm\settings.json"
.\displaykvm-cli.exe --json status --probe

# 仅本次命令开启 debug 临时日志文件（默认不创建 CLI 日志文件）
.\displaykvm-cli.exe --log-level debug --log-dir "$env:TEMP\dk-trace" diagnose

# 实时追踪后台与桌面日志
Get-Content -Path "$env:TEMP\displaykvm\logs\displaykvmd.log" -Tail 100 -Wait
Get-Content -Path "$env:TEMP\displaykvm\logs\desktop.log" -Tail 100 -Wait
```

在桌面「诊断中心」点击**「导出脱敏报告」**会唤起 Windows 原生「另存为」对话框保存脱敏 JSON 诊断包；配置误改时可在「设置 → 配置与改动历史」点击**「一键撤销上一步」**立即回退。

### 4. 当前用户登录自启

在「设置 → 后台与自启」或通过 `.\displaykvm-cli.exe startup` 分别启用后台与桌面登录自启。登录项写入当前用户 `HKCU` Run，仅管理本应用条目且在当前用户登录后生效（不是登录前系统服务）；路径或文件身份不符合安全校验时会拒绝写入，请勿移动或拆散三程序目录。

---

## 四、验证范围

当前仅完成主机侧行为回归及 Windows 双架构交叉编译，**Windows 实机上的显示器控制、权限/ACL、互斥锁、端点替换、Mica、WebView2、全局热键与登录自启均未实机验收**。完整边界见 [兼容与实测证据](../compatibility.md)。
