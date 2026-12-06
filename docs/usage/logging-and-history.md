# 配置文件、纯文件滚动日志与改动历史回退指南

本指南详细介绍 DisplayKVM 的统一完整配置文件（`settings.json`）、纯本地滚动文件日志系统（含双端热生效与 CLI 显式排障参数），以及配置改动历史快照与一键撤销（Undo）机制。

---

## 一、统一完整配置文件（`settings.json`）

DisplayKVM 使用**单份完整配置文档**集中管理显示配置、自动化、运行工具、桌面偏好、日志策略与历史步数，不再支持旧多文件拆分导入。

- **三端统一默认路径**：
  - macOS / Linux：`~/.config/displaykvm/settings.json`
  - Windows：`%USERPROFILE%\.config\displaykvm\settings.json`
- **文档上限与严格校验**：最大 `1 MiB`，严格校验 UTF-8、必填字段与类型，拒绝未知键、重复 JSON 键或损坏结构；读取失败绝不会转为空文档覆盖磁盘。
- **向后兼容**：旧版本中未填写 `logging`、`history_max_steps`、`desktop.theme`、`desktop.hotkeys` 或 `schedules[].action` 的文档仍可无损加载，程序仅在内存中补全默认值，不会在读取时强行改写原文件。

### 完整文档结构示例

```json
{
  "kind": "displaykvm-settings",
  "version": 1,
  "configuration": {
    "version": 3,
    "displays": [],
    "input_schemes": [],
    "targets": [],
    "groups": []
  },
  "rules": [],
  "schedules": [],
  "runtime": {
    "tool_path": "",
    "busctl_path": "",
    "udevadm_path": ""
  },
  "desktop": {
    "language": "system",
    "theme": "system",
    "hotkeys": []
  },
  "logging": {
    "dir": "",
    "level": "warn",
    "max_size_mb": 10,
    "auto_clean": true,
    "retention_days": 7
  },
  "history_max_steps": 10
}
```

### 顶层关键节说明

| 字段 | 说明与约束 |
| --- | --- |
| `kind` / `version` | 固定为 `"displaykvm-settings"` 与 `1` |
| `configuration` | 业务配置（当前版本 `3`），包含 `displays`、`input_schemes`、`targets`、`groups`，详见 [配置契约](../contracts.md) |
| `rules` / `schedules` | 自动化事件规则与定时任务（支持直连 `action` 与 `timer` 事件模式） |
| `runtime` | 底层绝对路径覆盖：`tool_path`（必填键，空串表示自动解析随包工具）、可选 `busctl_path` / `udevadm_path`（Linux） |
| `desktop` | `language`（`"system"` / `"zh-CN"` / `"en"`）、可选 `theme`（`"system"` / `"light"` / `"dark"`）、可选 `hotkeys` |
| `logging` | 持久化日志策略节（详述见下文） |
| `history_max_steps` | 可选整型，范围 **`0–50`**，默认 **`10`**；设为 `0` 表示禁用改动历史记录并立即清空已有快照 |

离线创建与只读校验命令：

```sh
displaykvm config new --file ~/.config/displaykvm/settings.json
displaykvm config check --file ~/.config/displaykvm/settings.json
```

---

## 二、纯文件滚动日志管理与清理

### 1. 设计原则：纯本地文件，无应用内实时日志查看器

DisplayKVM **刻意不内嵌应用内实时日志流查看器**，以保持桌面界面轻盈无内存膨胀、避免日志视图拖累主界面或意外暴露敏感运行信息。所有日志均直接写入结构化本地文件，并由桌面「设置 → 日志」分区展示当前生效目录与活跃文件路径，配合**「打开日志目录」**按钮用系统自带编辑器或终端直接查阅。

### 2. 三类日志文件与默认目录

| 进程 | 活跃日志文件名 | 历史归档命名格式 | 启用策略 |
| --- | --- | --- | --- |
| 后台守护进程（`displaykvmd`） | `displaykvmd.log` | `displaykvmd-YYYYMMDD-HHMMSS[.NNN].log` | 默认始终启用（启动早期兜底默认目录 + `warn`，读取 `settings.json` 后立即热切换至 `logging` 配置） |
| 桌面客户端（`displaykvm`） | `desktop.log` | `desktop-YYYYMMDD-HHMMSS[.NNN].log` | 默认始终启用（加载 `settings.json` 后热切换至 `logging` 配置） |
| 命令行客户端（`displaykvm` / `displaykvm-cli`） | `displaykvm.log` | `displaykvm-YYYYMMDD-HHMMSS[.NNN].log` | **默认不创建任何日志文件**；仅显式传入 `--log-level` 或 `--log-dir` 时临时启用 |

**默认日志目录（`logging.dir == ""` 时运行时动态解析为 `<os.TempDir()>/displaykvm/logs`）：**

- **macOS**：`$TMPDIR/displaykvm/logs`（通常位于 `/var/folders/.../T/displaykvm/logs`）
- **Linux**：`${TMPDIR:-/tmp}/displaykvm/logs`（通常为 `/tmp/displaykvm/logs`）
- **Windows**：`%TEMP%\displaykvm\logs`（通常为 `C:\Users\<USER>\AppData\Local\Temp\displaykvm\logs`）

### 3. `logging` 配置字段与默认值

| 字段 | 类型 | 允许范围 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `dir` | string | 空字符串或有效绝对路径（无控制字符） | `""` | 空串自动解析为当前系统的 `<TempDir>/displaykvm/logs`，方便跨平台同步配置 |
| `level` | string | `debug` / `info` / `warn` / `error` | `"warn"` | 日常推荐 `warn` 或 `info`；排查硬件/IPC 问题时临时切到 `debug` |
| `max_size_mb` | int | `1–500` | `10` | 单个活跃日志文件达到阈值后自动切割为带时间戳的归档文件 |
| `auto_clean` | bool | `true` / `false` | `true` | 开启后在进程启动时与每 `1` 小时自动清理过期归档 |
| `retention_days` | int | `>= 0`（UI 上限 `3650`） | `7` | 保留过期归档的天数；设为 `0` 时清理会移除全部历史归档（不删活跃 `.log`） |

### 4. 安全清理白名单与自动脱敏

- **白名单防误删**：无论是后台定时自动清理还是桌面点击**「立即清理」**，清理器仅删除匹配 `<base>-YYYYMMDD-HHMMSS[.NNN].log`（合法日期时间）的受控普通归档文件（桌面清理范围限定为 `displaykvmd` 与 `desktop`）。**绝不删除**活跃的 `displaykvmd.log` / `desktop.log`、目录内其他无关文件、子目录或任何符号链接，且拒绝清理指向外部的符号链接目录。
- **敏感信息自动脱敏**：所有日志在落盘前均经过 `RedactHandler` 过滤，对包含 `token`、`secret`、`password`、`authorization`、`cookie`、`credential`、`api_key`、`private_key`、`access_key`、`session_id`、`auth`、`pwd`、`bearer`、`jwt` 等敏感字段以及内联 Bearer/Basic/JWT 令牌自动替换为 `[REDACTED]`。

### 5. 桌面端操作与双端热生效

打开桌面 **「设置 → 日志」**（快捷键 `Cmd/Ctrl + ,`）：

1. 顶部直接展示当前生效目录、`desktop.log` 与 `displaykvmd.log` 的精确路径（可选中复制）。
2. 修改日志级别、单文件大小上限、自定义日志目录（支持原生文件夹浏览弹窗）、自动清理开关或保留天数后，点击**「保存日志设置」**（或按 `Cmd/Ctrl + S`）：
   - **后台在线**：经 IPC 由 `displaykvmd` 在唯一排他锁内原子落盘 `settings.json` 并热切换 `displaykvmd.log`，桌面端同步热切换 `desktop.log`，**全程无需重启进程**。
   - **后台离线**：桌面端先热切换 `desktop.log` 验证目录可写，再原子落盘 `settings.json`（若落盘失败自动回滚）。
3. 快捷工具按钮：
   - **打开日志目录**：用系统访达 / 资源管理器 / 文件管理器直接打开当前生效日志目录。
   - **立即清理**：立刻按当前保留天数清理受控过期归档（后台在线时同步清理 `displaykvmd` 与 `desktop` 归档）并提示释放文件数与字节数。
   - **恢复默认**：恢复默认策略（默认临时目录、`warn`、`10 MB`、开启自动清理、保留 `7` 天）。

### 6. 三平台终端实时查看日志与 CLI 临时排障日志

在系统终端查看双端最新日志：

```sh
# macOS
tail -n 100 -f "${TMPDIR%/}/displaykvm/logs/displaykvmd.log"
tail -n 100 -f "${TMPDIR%/}/displaykvm/logs/desktop.log"

# Linux
tail -n 100 -f "${TMPDIR:-/tmp}/displaykvm/logs/displaykvmd.log"
tail -n 100 -f "${TMPDIR:-/tmp}/displaykvm/logs/desktop.log"
```

```powershell
# Windows (PowerShell)
Get-Content -Path "$env:TEMP\displaykvm\logs\displaykvmd.log" -Tail 100 -Wait
Get-Content -Path "$env:TEMP\displaykvm\logs\desktop.log" -Tail 100 -Wait
```

CLI 单次命令显式开启临时排障日志（不会启动后台周期清理，也不会向 `stdout` 混入日志污染 `--json` 输出）：

```sh
# 写入默认日志目录下的 displaykvm.log（级别 debug）
displaykvm --log-level debug diagnose --display DISPLAY_ID

# 写入指定临时目录的 displaykvm.log（级别 debug，配合 JSON 输出）
displaykvm --json --log-level debug --log-dir /tmp/dk-trace status --probe
```

---

## 三、配置改动历史与后退（Undo）

### 1. 自动快照与隔离存储

- 每次通过桌面界面或后台管理接口保存配置且**规范编码存在实质差异**前，系统自动将变更前的完整 `settings.json` 原子写入私有历史快照，并更新索引 `index.json`（内容完全相同则跳过记录；超过 `history_max_steps` 时按最旧先出自动裁剪）。
- **默认保留步数**：`10` 步（可在 `0–50` 之间自由调整；设为 `0` 将禁用后续记录并立即清空当前配置文件的历史快照）。
- **私有隔离路径**（按目标 `settings.json` 规范路径哈希隔离，避免不同配置文件历史串扰）：
  - macOS：`~/Library/Application Support/DisplayKVM/history/<hash>/`（目录 `0700`、文件 `0600`）
  - Linux：`${XDG_CONFIG_HOME:-~/.config}/DisplayKVM/history/<hash>/`（目录 `0700`、文件 `0600`）
  - Windows：`%APPDATA%\DisplayKVM\history\<hash>\`（当前用户私有 SID/DACL）

### 2. 在桌面端撤销或恢复历史快照

进入 **「设置 → 配置与改动历史」**：

1. **调整保存步数**：在「历史保存步数（0–50）」输入目标步数并点击「保存步数」（后台在线时通过唯一写锁原子更新并立即裁剪超出旧快照）。
2. **一键撤销上一步（Undo Last Change）**：点击卡片右上角**「一键撤销上一步」**，立即将配置原子回退到最近一条历史快照并热生效。
3. **按历史列表精确恢复**：列表按时间倒序展示最近 N 条改动，每条标明来源标签（桌面偏好 / 显示器 / 目标与屏组 / 事件规则 / 定时任务 / 快捷键 / 日志策略 / 工具路径 / 回退前备份 / 命令行）、时间与改动摘要；点击任意条目的**「回退到此版本」**即可回到该时刻的完整状态。
4. **防误回退保护**：每次执行「一键撤销上一步」或「回退到此版本」前，系统会先把回退前的当前配置自动记为一条来源为**「回退前备份（`history_restore`）」**的快照；即使回退错了，也可以再回退回来。
5. **全链路热生效**：恢复成功后，后台配置、规则、定时任务、全局热键、双端日志策略与桌面主题/语言均立即原子热重载，无需重启进程。

### 3. 四类草稿页离开防误丢保护

为避免在编辑尚未保存时误点导航栏或快捷键导致草稿丢失，桌面端以下四类页面均接入了未保存草稿拦截守卫：

1. **目标与分组**（编辑屏组或目标×显示器映射后未保存）
2. **自动化**（编辑事件规则或定时任务草稿后未保存）
3. **快捷键**（修改或录制全局快捷键后未保存）
4. **设置**（修改日志策略、历史保存步数或高级运行时工具路径后未保存）

当存在未保存修改并尝试切换页面时，将弹出防误丢确认对话框，支持**「保存并离开」**、**「放弃修改并离开」**或**「留在当前页」**。
