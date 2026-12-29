# 发布准备与验证记录

当前没有正式发布或已确认可下载的候选。本页记录准备状态与查询入口，不表示候选平台或硬件已经验收通过。

当前构建与模块最低 Go 版本统一为 **Go 1.27.5**，Wails 固定为 **v3.1.0**，Node.js 固定为 **22**（单一版本真源见 [build/version-pins.env](../build/version-pins.env)；历史候选 rc12 曾使用 Go 1.27.3 构建）。间接依赖锁定值以[桌面模块清单](../desktop/go.mod)为准；构建目标以[目标清单](../build/targets.json)为准。

核心候选矩阵为Windows/Linux/macOS各amd64与arm64；可构建、可安装运行与显示器实际切换分别记录。桌面候选构建入口覆盖macOS arm64、Windows amd64/arm64及Linux amd64/arm64（Debian 12 GTK3/WebKit2GTK 4.1），原生运行与真实硬件仍待验证。Windows、Linux与macOS Intel的现有功能限制见[兼容表](compatibility.md)。

发布前逐项确认：
- 用同一锁定工具链完成测试、实际目标构建与安装运行，保存命令和退出结果。
- 核对每个二进制的构建信息、目标、源版本、模块替换与真实许可载荷；缺项停止分发。
- 校验归档和SHA-256，确认安装、卸载、备份与回滚保留用户配置。
- 分别验证桌面交互、权限、会话、休眠恢复、规则及定时；记录真实显示器链路和证据等级。
- 为实际发布另行准备开发者签名、公证或Windows签名。现有macOS ad-hoc签名只供本地使用。

[构建](../build/README.md)和[包装](../packaging/README.md)入口将实际版本、产物与哈希写入本次工件。本次文档收口不执行提交、推送或发布。

尚未实际执行的构建、平台、GUI或硬件项保持未验证。后续验收应附真实命令、退出码、工件与哈希，不以未来CI或交叉编译替代实机记录。

## 当前候选入口

候选通过 GitHub Actions 构建。普通构建上传工件；标签触发或手动明确选择发布时，工作流才尝试创建 Release。完整发布须先通过 Linux 双架构物料和候选校验，再由 `build/ci-artifacts.py collect-release` 收集**十一份归档**及各自的 `.sha256` 校验文件（缺一拒绝发布）：

- 六份核心包：`displaykvm-<version>-darwin-{amd64,arm64}.tar.gz`、`displaykvm-<version>-linux-{amd64,arm64}.tar.gz`、`displaykvm-<version>-windows-{amd64,arm64}.zip`
- 一份 macOS arm64 桌面包：`displaykvm-desktop-<version>-darwin-arm64.tar.gz`（CI 通过 `sh desktop/build-macos.sh --version "$BUILD_VERSION"` 在签名前注入临时 `.app/Contents/Info.plist`，与其余十份归档版本严格一致）
- 两份 Windows 桌面 ZIP：`displaykvm-desktop-<version>-windows-{amd64,arm64}.zip`
- 两份 Linux GTK3 桌面包：`displaykvm-desktop-<version>-linux-{amd64,arm64}.tar.gz`

[Actions](https://github.com/orzlees/display-kvm/actions) 和 [Releases](https://github.com/orzlees/display-kvm/releases) 是查询入口，不代表某个候选已经构建或发布成功。仅在实际运行成功、工件可下载且 SHA256、版本、架构、许可证核验通过后，才把对应候选记为可交付；最终验证记录应提供运行、标签及下载证据。

Actions、Release、源码目录和本地历史候选分开记录。没有本轮实际运行和下载证据时，不提供预先假定的下载地址或测试通过结论。

## 登录启动功能候选

登录启动功能现已扩展覆盖 macOS、Windows 与 Linux 三端，使用当前用户的两个独立登录任务分别管理服务和桌面；三端设置方法与生效边界见[三平台安装、系统权限、依赖与自启指南](usage/platforms.md)。本节保留 macOS 登录启动候选构建入口与待执行检查，最终测试、构建、包装和GUI结果应由独立验收补充，当前不标记通过。

候选构建使用独占目录，不覆盖 `desktop/bin/DisplayKvm.app` 或任何旧运行目录。在项目根目录执行：

```sh
project_root=$(pwd -P)
./desktop/build-macos.sh --output "$project_root/build/out/loginstart-20261106/DisplayKvm.app"
./packaging/package.sh desktop --run-id loginstart-20261106-package --app "$project_root/build/out/loginstart-20261106/DisplayKvm.app"
```

`project_root` 取当前项目的真实绝对路径；这些命令尚未在本功能实施阶段执行。构建目录及应用目标已存在时拒绝接管，失败现场保留；包装使用不同的新编号。无参构建仍选择原桌面输出路径，但同样拒绝覆盖已有应用。候选目录的身份标记与包装目录区分，包装仅接受原桌面路径或项目 `build/out/单个构建编号/DisplayKvm.app` 的受控布局，不接受符号链接或任意外部应用。

应用内三个程序分别从真实入口构建：`displaykvm` 为桌面模块的GUI主入口，`displaykvmd` 与 `displaykvm-cli` 分别为根模块后台和CLI。沿用Go 1.27.5、本机离线缓存、只读模块及最低macOS13；桌面保留 `production` 构建标签，后台保留CGO原生事件支持。辅助程序先做本地ad-hoc签名，再签整个应用并严格验证；这不等于正式签名或公证。

桌面包装按三个程序各自实际的 Go BuildInfo（构建信息）核对入口、模块、目标和构建参数，再收集实际链接模块及Go工具链许可，分别列入 `manifest.json` 和 `SHA256SUMS`。未链接的模块声明不能冒充依赖载荷；普通非空许可文件、来源归属、哈希和复制一致性检查继续保留。新包装明确拒绝缺少后台或CLI的旧单程序应用，旧工件与历史证据保持原样，核心六目标包装及 `archives.json` 语义不变。应用包不携带用户业务配置、实际控制工具或私有源目录。

待独立验收：定向测试、一次新候选构建与包装、三个程序的Mach-O/构建信息/签名/许可核对，以及可安全完成的桌面观察。真实注销、重启、登录、权限拦截和硬件操作仍需单独记录人工证据；不能用设置文件生成或托盘对象创建替代。
