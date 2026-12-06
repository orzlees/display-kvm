# DisplayKVM 文档中心

DisplayKVM 由本机后台守护进程（`displaykvmd`）、跨平台原生桌面控制台（`displaykvm`）与对齐的命令行客户端（源码/核心包 `displaykvm`，桌面候选包 `displaykvm-cli`）组成。

> **验证边界声明**：历史 rc12 归档已通过构建、CI、Linux 双架构随包工具门禁与下载校验；本轮日志重构、配置改动历史回退、精炼五分区桌面 UI 与跨平台单测均已落地源码。**新版候选归档、分发签名/公证以及 Windows / Linux 真机与 macOS 真实全局热键 / USB 事件 / 登录自启仍待人工实机验收。** 详情见 [兼容与实测证据](compatibility.md)。

## 用户与运维文档

| 文档 | 内容覆盖 |
| --- | --- |
| [项目主页（中文）](../README.md) / [English README](../README.en.md) | 产品定位、核心亮点、桌面 7 大模块与设置五分区、三平台状态矩阵与快速开始 |
| [桌面 UI 与功能总览](usage/README.md) | 覆盖 Windows / macOS / Linux 三平台的 UI 操作全流程：7 大模块、设置五分区、切屏、屏组映射、VCP 控制、自动化、快捷键与诊断导出 |
| [三平台安装、权限与自启指南](usage/platforms.md) | macOS Apple Silicon / Windows / Linux 安装布局、I2C/DDC/驱动/WebView2/GTK3/m1ddc 依赖、权限与登录自启 |
| [配置、滚动日志与改动回退指南](usage/logging-and-history.md) | `settings.json` 完整结构、`logging` 节与纯文件轮转清理（无内置查看器）、`history_max_steps`（0–50）一键撤销与四类草稿页防误丢 |
| [CLI 完整命令参考](usage/cli.md) | 全部 12 组子命令、三平台二进制路径、全局 `--json` / `--log-level` / `--log-dir`、退出码与后台启动参数 |
| [五秒输入切换测试](usage/input-preview.md) | 后台托管 5 秒安全预览规则、恢复判定条件与链路限制 |
| [Windows 候选程序说明](usage/windows-candidate.md) | Windows 便携三程序布局、DXVA2 / AMD ADL / NVIDIA NVAPI、Windows 11 Mica 与真机验证边界 |

## 排障、兼容与发布

| 文档 | 内容覆盖 |
| --- | --- |
| [故障排查手册](troubleshooting.md) | 双端日志文件 + CLI 临时日志排障路径、配置误改一键撤销恢复、原生诊断导出与三平台常见错误速查 |
| [兼容与实测证据](compatibility.md) | 三平台实现与实机验收状态矩阵、证据等级、权限与许可边界 |
| [发布准备与验证记录](releases.md) | 候选发布归档与登录启动候选记录 |

## 开发与架构参考

- [领域、配置与接口契约](contracts.md)：逻辑身份、协议边界、配置版本与本机 IPC 契约。
- [源码构建说明](../build/README.md)：Go 工具链、前端静态资源构建与三平台候选构建脚本。
- [便携包装说明](../packaging/README.md)：核心包与三平台桌面候选归档结构、清单与校验。
- [Linux 随包工具构建契约](development/linux-bundled-tools.md)：Debian 12 基线 `ddcutil` / `systemd` 随包载荷构建与许可门禁。
- [产品与架构设计](design.md)：需求背景、候选架构与平台限制依据。
- [交互与视觉设计草案](ui-design.md)：历史交互与视觉规范参考。
- [开源文档公开边界](documentation.md)：公开文档与本地任务记录的边界约定。

> 内部规划与历史任务追踪记录不是用户使用前提；构建、单测或 CI 通过均不能替代真实目标系统与显示器硬件验收。
