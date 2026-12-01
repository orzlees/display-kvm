# 兼容与实测证据

目前没有具体显示器、显卡、转接器和连接方式组合的项目实测记录。下表区分实现边界与实际支持证据；成功构建或枚举设备不能证明输入切换、读回或画面成功。

| 平台/架构 | 当前实现边界 | 验证状态 |
| --- | --- | --- |
| macOS Apple Silicon | 随包 `m1ddc v1.3.1` 传输，仅限Apple Silicon，使用CoreDisplay私有API；支持标准 VCP、通用 VCP 白名单读写与 LG `lg_input_alt`（无可靠读回、不支持5秒预览，支持免绑定目标直测）；现有桌面本地包构建下限为macOS 13 | 缺具体显示器链路实测；扩展坞/DP分支芯片可能拦截DDC/CI；构建下限不是完整支持声明 |
| macOS Intel | 显示器控制后端当前不适用；桌面构建仍为候选 | 未验证 |
| Linux amd64/arm64 | 运行时后端兼容 `ddcutil >= 2`（含通用 VCP 读写，`drm_connector_id` 可选）与 `systemd >= 252`（`busctl`/`udevadm` 事件源），支持 XDG Autostart 登录自启；rc12 核心包随包载荷与新增 Linux `amd64/arm64` GTK3/WebKit2GTK 4.1 桌面构建均以 Debian 12 / glibc 2.36 为基线，不能泛称所有发行版或显示器兼容 | 核心发布包、Linux GTK3 桌面包、XDG 自启及通用 VCP 均尚未在真实 Linux 硬件或 CI 容器完成实机验收 |
| Windows amd64/arm64 | user32/dxva2原生后端可枚举、读取当前输入、按配置切换VCP 0x60并支持通用 VCP 读写（保留最大值），无需外部显示控制工具；完整 EDID 校验上限已放宽至 `4096B`（支持多扩展块 LG 显示器）；启动前置包括设置写锁及IPC私有权限/单实例保护 | 主机七包回归、六份双架构专测编译、六个程序构建及带许可ZIP核验通过；exe均未运行，真实系统及硬件未验证 |

软件定向验证已覆盖标准协议与 LG 特殊提交的边界，Windows 原生 API、AMD/NVIDIA 驱动、双架构桌面运行及真实设备仍须最终验证。标准 VCP 支持、AMD/NVIDIA LG 特殊支持和实际链路可用性分别判断。既有原生接入的设计与实施边界见[本轮设计](superpowers/specs/2026-11-07-windows-display-design.md)和[实施计划](superpowers/plans/2026-11-07-windows-display.md)。

Windows 的 AMD LG 特殊路径仅限 amd64，要求已安装的 AMD 驱动、稳定物理映射及 EDID 唯一匹配（完整 EDID 校验上限已放宽至 `4096B`，兼容 4K/HDR/DisplayID 多扩展块显示器）；无法确认目标时拒绝写入。arm64 不承诺此特殊功能，标准 VCP 与通用 VCP 路径独立判断。Intel 不支持此特殊通道；当前实现已包含仅限 Windows amd64 的 NVIDIA LG 实验性通道，需已安装的 NVIDIA 驱动及 Windows 系统目录 `System32` 中的 `nvapi64.dll`，并能唯一匹配 GDI 名称、完整 EDID（上限 `4096B`）、单 GPU 和单 bit 输出目标。NVIDIA 通道尚未实机验证。AMD 与 NVIDIA LG 通道均无可靠输入读回，不提供五秒预览，失败不自动回退标准 VCP。

主机七包回归返回码0、7包通过：427个叶测试通过、1个叶测试跳过、66个父级测试通过，无失败；父级与叶测试不合并计数，先前原生后端诊断失败项已通过。证据见[主机结果](verification/2026-11-07-windows-display/host-results.json)及[命令元数据](verification/2026-11-07-windows-display/host-tests.meta.json)。原生后端、IPC、设置专测共六份Windows amd64/arm64测试编译及三入口双架构共六个程序构建均返回码0，见[两包测试编译](verification/2026-11-07-windows-display/native-ipc-windows-builds.results.json)与[后续构建](verification/2026-11-07-windows-display/program-builds.results.json)。最终带许可ZIP及完整哈希见[本轮摘要](verification/2026-11-07-windows-display/summary.md)，手动运行见[候选说明](usage/windows-candidate.md)。exe均未运行；主机注入API测试与交叉编译不等于Windows运行验证，真实ACL、锁、端点替换、启动、DDC/CI、桌面、WebView2及安装均未实机验证。

本次Windows接入的整体候选最低正式基线为Windows 10 1803（OS build 17134）及以后；本地文件系统须支持目录大小写规则查询及端点扩展替换，仅“本地磁盘”不保证支持。能力不足时拒绝并返回原生失败，替换失败时保留旧端点，不静默降级。Windows各版本（包括Windows 11/NTFS）、驱动及真实系统行为仍未实机验证，版本号不表示已确认运行支持。

Windows仅在显示源与目标、设备路径和物理显示器可唯一关联时允许控制；克隆、多物理显示器、路径缺失或重复均拒绝。物理句柄枚举失败会使整轮扫描失败；取得真实句柄后，能力明确不支持的显示器可单独隔离。显示器须开启DDC/CI，链路和驱动也须允许访问，不能承诺所有笔记本、扩展坞或转接链路可用。原生同步调用无法立即强制取消，须待调用结束再释放资源；写后结果未知时不自动重发。

Windows不探测m1ddc/ddcutil/busctl/udevadm，也不清空完整配置文档中已有的跨平台Runtime绝对路径；相对路径和NUL字符校验仍保留。

Linux 后端兼容语义化主版本 `ddcutil >= 2`（支持通用 VCP 连续/非连续特性读写，`drm_connector_id` 可选）与 `systemd >= 252`（`busctl`/`udevadm` 事件源），保留 2.2.7 解析基线及 3.0.2 格式适配；3.0.2 的模拟用例依据官方源码格式构造，版本响应、写入回执及底层驱动行为仍需 Linux 实机确认。macOS Apple Silicon 随包工具固定为 `m1ddc v1.3.1`，不自动升级，按 UUID 选择显示器并支持白名单通用 VCP 读写；LG 路径使用 `lg_input_alt`（底层调用 `input-alt`），无可靠输入读回且不支持 5 秒预览，但可在桌面「显示器与校准」页免绑定目标主机一键直测。Apple Silicon Mac 经扩展坞或带 DP 分支芯片（MST/Hub）的转接器连接时，硬件链路可能拦截 DDC/CI 指令并触发 `DDC communication failure`，请分别记录直连与转接链路实测结果；不能因旧文章中的 M4 失败记录断言当前路径失败，也不能以新源码或命令契约的静态核对断言实机通过。

rc12 已生成 Linux amd64/arm64 的 ddcutil（3.0.2）、busctl、udevadm（systemd 258）随包载荷，并通过构建、依赖闭包、来源和许可发布门禁；Linux amd64/arm64 GTK3/WebKit2GTK 4.1 桌面构建与 XDG Autostart 登录自启也已完成代码与打包契约接入，生成基线为 Debian 12 / glibc 2.36。核心发布包与 Linux 桌面候选包均尚未在真实 Linux 硬件或 CI 容器实机运行，不代表所有发行版或显示器兼容。宿主仍需 I2C 设备权限、I2C 驱动、GTK 3 / WebKit2GTK 4.1（桌面端）及 D-Bus/logind/udev 环境，工具不会自动安装服务或修改权限；构建契约见[Linux随包工具构建契约](development/linux-bundled-tools.md)。

操作系统版本、显示器品牌、接口类型或工具版本本身均不足以证明兼容。USB/扩展坞/转接器等实际链路需要分别记录；不要套用其他型号的输入代码。所有平台在未选中输入时是否仍可控制，由实际显示器与连接决定；用户已有Windows脚本经验不是本项目当前实现的验收证据。

## 证据等级

贡献兼容记录时分别提供：设备枚举、能力报告、命令发送回执、同值读回、主机实际画面确认。注明操作系统、架构、工具版本、显示器型号及连接链路，并删除序列号、令牌和个人路径。没有对应证据的等级保持“未验证”，不能从前一级推断后一级。

## 事件、休眠与权限

规则只可使用后台真实提供的事件能力。定时错过策略固定为 `skip`，恢复来源不可用时不能保证所有休眠期间错过任务均被可靠识别。macOS/Linux 私有通信目录和文件需当前用户所有且分别满足0700/0600。工具可执行不表示已具备显示器总线权限；按实际错误排查，勿以宽泛权限修改替代诊断。

Windows启动前置包括设置文件锁，以及IPC真实SID（用户安全标识符）/ACL（访问控制列表）核验、目录持有与单实例锁。已有宽松权限、所有者不匹配、重解析点或无法核验的路径会被拒绝；只核验已有私有权限，不自动修改用户已有权限。这些行为仍需Windows实机验证。

## 许可与分发

项目核心采用 [MIT](../LICENSE)。Go、Wails 及传递依赖保留各自许可，应按实际构建产物和固定模块核对第三方声明；模块入口见[根 go.mod](../go.mod)与[桌面 go.mod](../desktop/go.mod)。macOS arm64客户端随包提供固定源码编译的m1ddc v1.3.1，保留其MIT许可及来源清单。Linux随包工具和随包库须保留各自完整对应源码、构建脚本及许可；rc12 双架构载荷已通过构建、依赖闭包、来源和许可发布门禁，实机运行仍待验证。第三方工具的许可不由项目MIT覆盖。

本地临时签名不代表发布签名、公证或第三方工具再分发授权。
