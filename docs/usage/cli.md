# CLI 完整命令与三平台调用参考

DisplayKVM 命令行客户端与桌面端共用同一个本机后台（`displaykvmd`）及同一套串行队列。CLI **不会**自动拉起后台，也不会在超时或失败后自动重发有副作用的硬件写请求。

---

## 一、三平台可执行文件名称与调用方式

| 场景 | macOS | Windows（PowerShell） | Linux |
| --- | --- | --- | --- |
| **桌面候选包内 CLI** | `/Applications/DisplayKvm.app/Contents/MacOS/displaykvm-cli` | `.\displaykvm-cli.exe` | `./displaykvm-cli`（若从核心包同目录共存） |
| **核心候选包 CLI** | `./displaykvm` | `.\displaykvm.exe` | `./displaykvm` |
| **源码开发运行** | `go run ./cmd/displaykvm` | `go run ./cmd/displaykvm` | `go run ./cmd/displaykvm` |

下文命令统一用 `displaykvm` 表示，按实际运行方式替换即可；大写标识符（如 `DISPLAY_ID`、`TARGET_ID`）为占位值。

---

## 二、全局参数、JSON 输出信封与退出码

### 全局参数（可放在子命令之前或之后）

| 参数 | 说明 |
| --- | --- |
| `--json` | 以稳定结构化 JSON 信封输出到 `stdout`，适合脚本集成 |
| `--config-dir DIR` | 指定本机 IPC 端点运行目录（**不是** `-settings` 完整配置文件路径；`startup` 子命令不接受非空 `--config-dir`） |
| `--log-level LEVEL` | 临时开启 CLI 文件日志并设置级别（`debug` / `info` / `warn` / `error`）；**未传参时不创建任何日志文件** |
| `--log-dir DIR` | 临时开启 CLI 文件日志并指定输出目录（生成 `displaykvm.log`，不启动周期清理，异常静默丢弃绝不污染 `--json`） |

### `--json` 固定五字段信封格式

```json
{
  "version": 1,
  "command": "status",
  "ok": true,
  "data": {},
  "error": null
}
```

### 退出码对照表

| 退出码 | 常量 | 含义 |
| --- | --- | --- |
| `0` | `ExitOK` | 操作成功（含切屏拿到有效写回执记为 `sent` 的场景） |
| `1` | `ExitFailure` | 运行或业务失败（部分屏幕失败、读回不匹配、IO 异常等） |
| `2` | `ExitUsage` | 命令行参数、配置文件结构或校验无效 |
| `3` | `ExitUnavailable` | 本机后台 `displaykvmd` 未运行或不可达 |
| `124` | `ExitTimeout` | 等待后台响应超时（**切勿盲目自动重发**，部分屏幕可能已发送） |
| `130` | `ExitCanceled` | 收到中断信号取消等待（**不会撤回**后台已经发出的硬件指令） |

---

## 三、全部子命令详解

### 1. 设备枚举与状态探测（`list` / `status`）

```sh
# 枚举后台当前发现的物理显示器
displaykvm list

# 查看后台基础状态、运行代、定时日程状态、事件能力与最近裁决记录
displaykvm status

# 触发后台实时探测已配置显示器并返回 observations（推荐配 --json 给脚本解析）
displaykvm --json status --probe
```

> `current_input` 可能为 `unknown`；即使读回值一致，也不等同于人工确认目标主机画面已亮起。

### 2. 切屏与干跑预检（`switch`）

```sh
# 干跑预检：仅校验目标与显示器映射计划，不发送任何硬件指令
displaykvm switch --target TARGET_ID --group GROUP_ID --dry-run

# 按屏组切屏（--group 与 --display 互斥；二者皆省略时切换该目标映射的全部显示器）
displaykvm switch --target TARGET_ID --group GROUP_ID --timeout-ms 5000

# 指定单屏或多屏切屏（可重复传入 --display）
displaykvm switch --target TARGET_ID --display DISPLAY_1 --display DISPLAY_2
```

- `--timeout-ms` 默认 `0`（采用后台默认 `10000 ms`，显式允许 `1–30000 ms`）。
- 若写调用已获有效回执但设备不支持读回或切走后失联，状态记为 `sent` 且退出码为 `0`；写入失败或读回不匹配返回非零退出码且**不自动重发**。

### 3. 五秒安全预览（`preview`）

```sh
# 发起后台托管的逐屏 5 秒安全预览
displaykvm preview start --target TARGET_ID --group GROUP_ID
displaykvm preview start --target TARGET_ID --display DISPLAY_ID --timeout-ms 5000

# 失联或关闭终端后查询原测试会话（切勿重复发起 start）
displaykvm preview status
displaykvm preview status --generation GEN_ID --session SESSION_ID
```

安全边界与不支持读回协议限制见 [五秒输入切换测试](input-preview.md)。

### 4. 通用 DDC/CI VCP 读写（`vcp`）

```sh
# 读取亮度 / 对比度 / 音量 / 静音（亦支持十进制 1..255 或 0x01..0xFF）
displaykvm vcp get --display DISPLAY_ID --code brightness
displaykvm vcp get --display DISPLAY_ID --code 0x12

# 写入通用 VCP（范围 0..65535，支持十进制或 0x 十六进制，显式允许 0 值，不自动重试）
displaykvm vcp set --display DISPLAY_ID --code brightness --value 70
displaykvm vcp set --display DISPLAY_ID --code volume --value 0
displaykvm vcp set --display DISPLAY_ID --code mute --value 1
```

预设名映射：`brightness` / `luminance` → `0x10`，`contrast` → `0x12`，`volume` → `0x62`，`mute` → `0x8D`。可选 `--generation GEN_ID`。

### 5. 自动化事件规则（`rules`）与自定义事件（`event emit`）

```sh
# 查看当前运行代已加载规则与最近裁决记录
displaykvm rules list
displaykvm rules records --limit 20

# 只读模拟事件匹配（不切屏、不改变引擎状态）
displaykvm rules preview --kind usb_added --usb-vid 0x046d --usb-pid 0xc52b
displaykvm rules preview --kind custom --name desk_switch --attribute slot=work
displaykvm rules preview --event-file /absolute/event.json

# CLI 两阶段提交规则文件（防重放与落盘/生效分离核验）
displaykvm rules prepare --file /absolute/rules.json
displaykvm rules apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm rules query --commit COMMIT_ID

# 发射自定义事件给后台规则引擎
displaykvm event emit --name EVENT_NAME --attribute KEY=VALUE
```

- `rules records` 支持可选 `--generation ID`；`rules preview` 支持 `--kind` 取值 `custom|usb_added|usb_removed|resume|session_started|timer`，以及可选 `--source`、`--usb-serial`、`--usb-path` 与 `--generation ID`；`rules prepare` 支持可选 `--generation ID`。

### 6. 定时日程管理（`schedules`）

```sh
# 查看当前运行代定时任务与后台计算的下次触发时间
displaykvm schedules list

# CLI 两阶段提交定时日程文件
displaykvm schedules prepare --file /absolute/schedules.json
displaykvm schedules apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm schedules query --commit COMMIT_ID
```

- `schedules list` 与 `schedules prepare` 均支持可选 `--generation ID`。

### 7. 完整配置文件管理（`config`）

无需后台在线即可离线执行：

```sh
# 生成最小合法完整设置文档（含默认 logging 节与 history_max_steps=10）
displaykvm config new --file /absolute/settings.json
# 明确覆盖已有有效文档时须加 --overwrite
displaykvm config new --file /absolute/settings.json --overwrite

# 只读校验完整配置文档结构、版本、logging 与 history_max_steps 范围
displaykvm config check --file /absolute/settings.json

# 局部修改 runtime 工具绝对路径覆盖（未传入项保持不变；显式传 "" 恢复默认自动解析）
displaykvm config set-tool --file /absolute/settings.json --tool /absolute/path/to/m1ddc
displaykvm config set-tool --file /absolute/settings.json --busctl /usr/bin/busctl --udevadm /usr/bin/udevadm
displaykvm config set-tool --file /absolute/settings.json --tool ""
```

- `config new` 亦支持可选 `--tool`、`--busctl`、`--udevadm` 写入运行时工具绝对路径覆盖。

### 8. 三平台登录自启管理（`startup`）

无需后台在线，且**不接受**非空 `--config-dir`：

```sh
# 查询当前用户的后台与桌面自启状态
displaykvm startup status

# 绑定下次登录后台加载的完整设置文件（仅保存选择，不修改业务配置或启停当前进程）
displaykvm startup configure --config /absolute/settings.json

# 分别启用或停用后台（service）与桌面（desktop）
# macOS 示例：--app /Applications/DisplayKvm.app
# Windows 示例：--app "C:\Tools\DisplayKvm"
# Linux 示例：--app "$HOME/.local/opt/displaykvm"
displaykvm startup enable service --app /Applications/DisplayKvm.app
displaykvm startup enable desktop --app /Applications/DisplayKvm.app
displaykvm startup disable service
displaykvm startup disable desktop
```

### 9. 硬件与后台诊断（`diagnose`）

```sh
# 通过后台唯一串行队列执行全局后端诊断
displaykvm diagnose

# 诊断单台显示器或结合指定输入方案诊断
displaykvm diagnose --display DISPLAY_ID
displaykvm diagnose --display DISPLAY_ID --scheme SCHEME_ID

# 结合临时 CLI 文件日志深度排障
displaykvm --json --log-level debug --log-dir /tmp/dk-diag diagnose --display DISPLAY_ID
```

### 10. 输入校准与分步试切（`calibrate`）

```sh
# 1. 生成校准预览（只生成计划，不保存、不切屏；protocol 为 vcp 或 lg_input_alt）
displaykvm calibrate begin --display DISPLAY_ID --target TARGET_ID --port-name DP-1 \
  --scheme SCHEME_ID --protocol vcp --value 15 --vcp-code 96
# LG 私有协议省略 --vcp-code（或为 0）
displaykvm calibrate begin --display DISPLAY_ID --target TARGET_ID --port-name DP-1 \
  --scheme SCHEME_LG_DP1 --protocol lg_input_alt --value 208

# 2. 两阶段准备、确认落盘与核查
displaykvm calibrate prepare --generation GEN_ID --session SESSION_ID --confirm
displaykvm calibrate apply --generation GEN_ID --commit COMMIT_ID --confirm
displaykvm calibrate query --commit COMMIT_ID

# 3. 多目标分步试切（操作真实显示器，请准备好通过显示器物理 OSD 切回）
displaykvm calibrate trial begin --target TARGET_A --target TARGET_B --display DISPLAY_ID
displaykvm calibrate trial step --generation GEN_ID --session SESSION_ID --confirm
displaykvm calibrate trial stop --generation GEN_ID --session SESSION_ID
```

- `calibrate trial begin` 支持 1–8 个重复 `--target`，以及可选 `--group ID`（与 `--display` 互斥）与 `--timeout-ms N`。

---

## 四、后台守护进程（`displaykvmd`）启动参数

桌面客户端会自动定位并脱离拉起后台；如需在终端或脚本中手动启动 `displaykvmd`，必须且只能传入以下两个互斥参数之一（均须为**绝对路径**）：

| 参数 | 说明 |
| --- | --- |
| `-settings /abs/path/settings.json` | 手动启动入口，加载指定完整配置文件 |
| `-startup-profile /abs/path/profile` | 由系统登录自启任务传入的私有启动档案（用户无需手工编写） |

```sh
# macOS / Linux
displaykvmd -settings "$HOME/.config/displaykvm/settings.json"
```

```powershell
# Windows (PowerShell)
.\displaykvmd.exe -settings "$env:USERPROFILE\.config\displaykvm\settings.json"
```

> `displaykvmd` 不提供额外日志命令行参数。进程启动早期自动以默认 `<TempDir>/displaykvm/logs/displaykvmd.log`（级别 `warn`）兜底记录启动诊断，加载 `settings.json` 后立即热切换为文档内 `logging` 节的目录、级别与清理策略；按 `Ctrl+C` 或接收 `SIGTERM` / 桌面优雅停止 RPC 时正常退出并释放独占锁。
