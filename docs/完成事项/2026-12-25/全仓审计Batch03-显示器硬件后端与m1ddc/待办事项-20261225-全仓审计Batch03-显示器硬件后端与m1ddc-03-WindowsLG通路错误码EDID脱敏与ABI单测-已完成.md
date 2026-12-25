# 20261225-全仓审计Batch03-显示器硬件后端与m1ddc-03 WindowsLG通路错误码EDID脱敏与ABI单测
- 系列标识：20261225-全仓审计Batch03-显示器硬件后端与m1ddc
- 任务编号：20261225-全仓审计Batch03-显示器硬件后端与m1ddc-03
- 任务类型：实施任务
- 总计划：[20261225-全仓审计Batch03-显示器硬件后端与m1ddc](【20261225-全仓审计Batch03-显示器硬件后端与m1ddc】.md)
- 对应需求：R03
- 状态：已完成
- 实际完成时间：2026-12-25 14:00 +0800
- 当前文件位置：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-03-WindowsLG通路错误码EDID脱敏与ABI单测-已完成.md
- 步号：1
- 项目归属：`/Users/orzlee/work/project/other/displayKvm`（displayKvm）；组内序号：03；创建/更新时间：2026-12-25 13:09 +0800 / 2026-12-25 14:00 +0800
- 系列占用主会话 ID：无；文档操作执行者：串行 self（holder_type: document_executor）
- 实施执行者/会话：`b03-t03`（swarm worker，分支 `swarm-b03-t03-7f562c86`）；独立验证者/会话：`b03-ver-a`（独立只读 verifier，board `#72`）
- 选中范围与硬停止边界：Batch-03 步 1 已完成并本地提交（`cbeb19e`，原分支提交 `f82ea1c`，基线 `4601062`）；Step 4 暂不归档（延后至 Step 5 外部终审后归档）
## 目标与必要背景
覆盖 Batch-03 组 **G3**（`B03-05` SetupAPI/ADL、`B03-09` Win 路径剥离、`B03-10` NVAPI 4096B/抽纯函数/ABI 断言、`B03-11` `displayVendor` 缓存、`B03-19` `winEDID`/`adlHeap`）：
- `B03-05`（SetupAPI/ADL）：`native_lg_windows.go:125-128,173-186` 中 `Errno(2)`/`Errno(3)`（缺键/缺 `EDID` 值）当前落入 `CodeTransport`；`adl_abi.go:62-68` 将 `ADL_ERR_NOT_SUPPORTED (-8)` 与 `ADL_ERR_DISABLED_ADAPTER (-10)` 映为 `CodeTransport`；`adl_windows_amd64.go:108-113,187` 在 `Create` 前置 `createAttempted=true` 致初始化失败仍调 `Destroy`。
- `B03-09`（Win 路径剥离）：`adl_windows_amd64.go:49-52,78-81,98-101`、`nvapi_windows_amd64.go:60-62,125-128,135-138` 与 `native_lg_windows.go:67-70`（含 `NewSystemLazyDLL` 的 `proc.Find()` 失败）会将含 `C:\Windows\System32\...` 的 `err.Error()` 拼入公共 `Message`。
- `B03-10`（NVAPI 4096B/纯函数/ABI 断言）：`nvapi_windows_amd64.go:239` 硬编码 `page.Size > 1024`，与 `lg.go:17` `maxLGEDIDBytes = 4096` 矛盾；`windowsNVAPISession.edid` 与 `displayVendor` PCI 解析未抽离跨平台纯函数测试；`native_lg_windows.go:24-36`（`winDeviceInterfaceData`/`winDeviceInstanceData`）与 `nvapi_windows_amd64.go:45-52`（`nvapiDisplayDevice`）缺编译期 ABI 断言。
- `B03-11`（`displayVendor` 缓存）：`nvapi_windows_amd64.go:54-62` 每次调用新建 `LazyDLL("user32.dll")`。
- `B03-19`（`winEDID`/`adlHeap`）：`native_lg_windows.go:43-75` 与 `adl_windows_amd64.go:22-63` 用 `sync.Once` 永久缓存首次失败（`adlAllocate` 回调须保留独立 `sync.Once`）。
- 注：`B03-12` 已证伪驳回（Go 1.26.10 `(*syscall.Proc).Call` 含 `//go:uintptrescapes`），本任务不改相关直接传参。
- 独立目标：加固 Windows LG 通路（SetupAPI/ADL/NVAPI）错误分类、4096B EDID 分页纯函数、公共消息路径脱敏、ABI 编译期断言与成功缓存策略
- 交付物：更新后的 `adl_abi.go`、`adl_windows_amd64.go`、`native_lg_windows.go`、`nvidia.go`、`nvapi_windows_amd64.go`、`lg_test.go`、`nvidia_test.go`
- 验收：本机 `lg_test.go`/`nvidia_test.go`（`-race`）与 Windows `amd64`/`arm64` 交叉 `go vet`/`go test -c` 全过
- 本任务聚焦验证：在 macOS 本机执行 `go test -race -count=1 ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows`（单一指定环境与交叉编译）
- 独立收尾声明：本任务全部验收在本任务内验证完毕；做不到则先拆分
- 引用契约与不变量：K03, I01, I03
- 写入范围：`internal/backend/windows/adl_abi.go`, `internal/backend/windows/adl_windows_amd64.go`, `internal/backend/windows/native_lg_windows.go`, `internal/backend/windows/nvidia.go`, `internal/backend/windows/nvapi_windows_amd64.go`, `internal/backend/windows/lg_test.go`, `internal/backend/windows/nvidia_test.go`
## 前置依赖与开始条件
- 前置任务：无
- 外部前提：无
- 必需交付物与调度依据：与步 1 任务 01、02 物理写集 100% 互斥（严格不触碰 `backend.go`、`native.go`、`native_windows.go`、`backend_test.go`、`native_test.go`、`native_windows_test.go`、`logging_test.go`），可并行实施
## 授权与范围
- 已批准与边界：仅限修改上述 7 个 `internal/backend/windows/` 文件；严禁触碰任务 02 写集及其他包；`verifier` 只读不改工作区。
| 涉及文件/位置 | 当前作用与修改理由 | 不修改的影响 | 对其他逻辑的风险 |
| --- | --- | --- | --- |
| `internal/backend/windows/adl_abi.go` | `adlStatus` 将 `ADL_ERR_NOT_SUPPORTED (-8)` 与 `ADL_ERR_DISABLED_ADAPTER (-10)` 映射为 `CodeUnsupportedOperation`（`B03-05`） | 无 0x60 的非 DDC 内屏硬报错阻断枚举 | 须保留其余负错误码的 `CodeTransport` 分类 |
| `internal/backend/windows/adl_windows_amd64.go` | 仅在 `ADL_Main_Control_Create` 成功后置 `created=true` 配对 `Destroy`（`B03-05`）；DLL/符号加载失败公共 `Message` 剥离绝对路径（`B03-09`）；`windowsADLHeap` 改 `sync.Mutex` 仅缓存成功且 `adlAllocate` 回调保留独立 `sync.Once`（`B03-19`） | 初始化失败误调 `Destroy`、泄漏 `System32` 路径、瞬时堆失败永久固化 | 回调槽位必须只创建一次 |
| `internal/backend/windows/native_lg_windows.go` | `Errno(2)`/`Errno(3)` 映 `CodeUnsupportedOperation` 并保留 `Errno(5)` 权限拒绝（`B03-05`）；补 `winDeviceInterfaceData`/`winDeviceInstanceData` 编译期 ABI 断言（`24 + unsafe.Sizeof(uintptr(0))`）（`B03-10`）；`windowsEDIDProcedures` 改 `sync.Mutex` 仅缓存成功（`B03-19`） | 缺键/缺 `EDID` 值误报传输错、布局漂移无编译期拦截 | 须兼容 32/64 位指针尺寸断言 |
| `internal/backend/windows/nvidia.go` | 抽离跨平台纯函数 `readNVAPIEDIDPages`（上限绑定 `maxLGEDIDBytes = 4096`）与 `parsePCIVendorID`（`B03-10`） | 4096B 分页与 PCI 解析逻辑无法在非 Windows 宿主单测 | 仅新增包内纯函数并由 `nvapi_windows_amd64.go` 调用 |
| `internal/backend/windows/nvapi_windows_amd64.go` | 调用 `readNVAPIEDIDPages`（修复 `page.Size > 1024`）与 `parsePCIVendorID`、补 `nvapiDisplayDevice`（`840B`）编译期 ABI 断言（`B03-10`）；DLL/符号加载失败公共 `Message` 剥离绝对路径（`B03-09`）；`sync.Mutex` 缓存 `EnumDisplayDevicesW`（`B03-11`） | 2048B/4096B EDID 被拒、泄漏系统路径、重复解析 `user32.dll` | 保留 `session.initialized` 仅在成功后置 `true` |
| `internal/backend/windows/lg_test.go` | 补 ADL `-8`/`-10` 映射及其他错误码保留负向单测 | 缺乏 `B03-05` ADL 分类回归保护 | 低 |
| `internal/backend/windows/nvidia_test.go` | 补 `readNVAPIEDIDPages`（128B/1024B/4096B、超 4096B、跨页 `ID`/`Size` 变化、非法偏移）与 `parsePCIVendorID` 正/负向单测 | 缺乏 `B03-10` 纯函数回归保护 | 低 |
## 已有实现与方案
- 复用与新增：直接复用 `lg.go:17` 的 `maxLGEDIDBytes = 4096` 与 `lgUnsupported`；参考 `nvapi_windows_amd64.go:168`（仅成功后置 `initialized=true`）修复 `adl_windows_amd64.go`；参考 `internal/winsec/winsec_windows.go:40-64` 仅缓存成功的 `sync.Mutex` 模式。
## 实施步骤
1. 修改 `adl_abi.go`：在 `adlStatus`（L62-68）将 `-8`、` -10` 映射为 `model.CodeUnsupportedOperation`，其余非 0 状态保持 `CodeTransport`。
2. 修改 `adl_windows_amd64.go`：
   - 将 `session.createAttempted = true`（L108-113）替换为 `session.created = true` 并移至 `ADL_Main_Control_Create` 成功返回后，`close()`（L187）仅在 `session.created` 为 true 时调用 `Destroy`。
   - 剥离 L49-52（`proc.Find()`，`kernel32.dll` 属系统基础 DLL）、L78-81、L98-101 公共 `Message` 中的 `err.Error()`/`findErr.Error()` 绝对路径（使用固定 DLL/符号名文案，如 `"已安装的AMD atiadlxx.dll不可用"`，严禁引入跨任务包内依赖；**注：L49-52 须保留 `nativeError` 既有错误码分类，如 `code := model.CodeOf(nativeError(stage, err)); model.NewError(code, fixedMsg, err)`，勿误改为 `CodeUnsupportedOperation`**），原始 `err` 仅留作 `cause`。
   - 将 `windowsADLHeap`（L40-63）改为 `sync.Mutex` 仅缓存成功句柄；`syscall.NewCallback(adlAllocate)` 留在独立 `sync.Once` 防止重复占槽。
3. 修改 `native_lg_windows.go`：
   - 在 `SetupDiOpenDevRegKey`（L125-128）遇 `syscall.Errno(0xe0000204)`（`ERROR_KEY_DOES_NOT_EXIST`）/`Errno(2)`/`Errno(3)` 及 `RegQueryValueExW`（L173-186）遇 `syscall.Errno(2)`/`syscall.Errno(3)` 时返回 `lgUnsupported`（`CodeUnsupportedOperation`），保留 `Errno(5)` 等真实权限/传输故障。
   - L67-70 `proc.Find()`（`setupapi.dll`/`advapi32.dll` 属系统基础 DLL）失败出口构造公共 `Message` 仅保留固定 DLL/符号名，不拼接含系统绝对路径的 `err.Error()`（**须保留 `nativeError` 既有错误码分类，勿误改为 `CodeUnsupportedOperation`**，原始 `err` 仅留 `cause`）。
   - 新增 `winDeviceInterfaceData`/`winDeviceInstanceData` 编译期断言（尺寸等于 `24 + unsafe.Sizeof(uintptr(0))`）。
   - 将 `windowsEDIDProcedures`（L43-75）改为 `sync.Mutex` 仅缓存成功绑定。
4. 修改 `nvidia.go` 与 `nvapi_windows_amd64.go`：
   - 在 `nvidia.go` 抽离 `readNVAPIEDIDPages`（绑定 `maxLGEDIDBytes = 4096`、校验版本/偏移/128B 对齐/跨页 `ID` 与 `Size` 一致）与 `parsePCIVendorID`。
   - `nvapi_windows_amd64.go` 改为调用上述两纯函数（修复 L239 `> 1024` 截断）；新增 `nvapiDisplayDevice`（`840B`）编译期 ABI 断言；剥离 L60-62（`proc.Find()`，`user32.dll` 属系统基础 DLL，**须保留 `nativeError` 既有错误码分类，勿误改为 `CodeUnsupportedOperation`**）、L125-128、L135-138 公共 `Message` 中的系统路径（固定 DLL/符号名文案，原始 `err` 仅留 `cause`）；用 `sync.Mutex` 缓存 `EnumDisplayDevicesW`（`user32.dll` 成功查找后复用）。
5. 扩充 `lg_test.go` 与 `nvidia_test.go`，覆盖 ADL `-8`/`-10` 与其余状态码、`readNVAPIEDIDPages`（含 4096B 与跨页变异/超限负向）及 `parsePCIVendorID` 正/负向用例。
6. 停止写入并交付修改文件清单、短摘要、风险与建议验证范围。
7. 由独立只读 `verifier` 核对 `diff` 与契约，执行一次本任务聚焦验证；失败按同编号修复重测。
## 验收标准与验证方法
| 验收编号 | 对应需求 | 完成标准 | 本任务内验证手段与验证会话/位置 | 预期证据 |
| --- | --- | --- | --- | --- |
| A01 | R03 | ADL `-8`/`-10` 映射 `CodeUnsupportedOperation` 且其他非 0 状态保持 `CodeTransport`；`readNVAPIEDIDPages` 支持至 `4096B` 并拒绝超限/偏移错位/跨页变异；`parsePCIVendorID` 正/负向全过；`TestCompleteEDIDValidation` 与 `TestOptionalLGFailureDoesNotInvalidateStandardCapabilities` 全过 | 聚焦单测：`go test -race -count=1 ./internal/backend/windows`（独立只读 verifier） | 全部用例 PASS 且退出 0 |
| A02 | R03 | `adl_windows_amd64.go`（L50/79/99）、`nvapi_windows_amd64.go`（L61/126/136）与 `native_lg_windows.go`（L68）公共 `Message` 不含系统绝对路径；`ADL_Main_Control_Destroy` 仅配对成功的 `Create`；`Errno(2)`/`(3)` 与 `SetupDiOpenDevRegKey` 的 `0xE0000204` 映 `CodeUnsupportedOperation` 且保留 `Errno(5)`；`winEDID`/`adlHeap`/`EnumDisplayDevicesW` 仅缓存成功且 `adlAllocate` 回调保留独立 `sync.Once` | 静态检查：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/backend/windows`（独立只读 verifier） | 两条 `go vet` 退出 0 且 `diff` 逐项符合 K03 |
| A03 | R03 | 新增编译期 ABI 断言（`24 + sizeof(uintptr)` 与 `840B`）在 Windows `amd64`/`arm64` 下均编译通过，且未触碰本任务写入范围外文件 | 静态检查：`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows && GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/backend/windows`（独立只读 verifier） | 两条 `go test -c` 退出 0（Win 真机运行态标 `not measured`） |
## 执行记录、结果与证据
- 实际修改与实施短摘要：`main` 提交 `cbeb19e`（源分支 `swarm-b03-t03-7f562c86` `f82ea1c`，board `#63`），精确修改 7 文件（+390/-96）：`internal/backend/windows/{adl_abi.go,adl_windows_amd64.go,native_lg_windows.go,nvidia.go,nvapi_windows_amd64.go,lg_test.go,nvidia_test.go}`；落实 `adlStatus` `-8`/`-10` 映 `CodeUnsupportedOperation`、`session.created` 配对 `Destroy`、`SetupDiOpenDevRegKey` `Errno(0xe0000204)/2/3` 与 `RegQueryValueExW` `Errno(2)/3` 映 `lgUnsupported`（保留 `Errno(5)`）、3 处系统 DLL 与 `proc.Find()` 剥离路径并保 `nativeError` 错误码分类、`atiadlxx.dll`/`nvapi64.dll` 固定文案留 `cause`、抽离 `readNVAPIEDIDPages`（上限 `maxLGEDIDBytes=4096`）与 `parsePCIVendorID` 并补单测、双向编译期 ABI 断言、`windowsADLHeap`/`windowsEDIDProcedures`/`windowsEnumDisplayDevicesProc` 仅成功缓存（`adlAllocate` 保留独立 `sync.Once`）。
- 独立验证会话与短摘要：`b03-ver-a`（board `#72`）独立只读验收 `[PASS]`；实测 `go test -race -count=1 ./internal/backend/windows` PASS（1.331s）、`go vet ./internal/backend/windows/...` PASS、Windows `amd64`/`arm64` 与 Linux `amd64` `CGO_ENABLED=0` `go vet` & `go test -c -o /dev/null` 全 PASS（exit 0），`gofmt` 干净；`not measured`：`golangci-lint`（本机未装，未擅自安装）、Windows 真机 ADL/NVAPI/SetupAPI DLL 调用运行态。
- verifier 临时产物路径（仅 /tmp/）：无；锁核验与释放：已按 Batch-03 文档更新锁完成同步并释放
- 验证次数与重跑/修复原因：聚焦 1 次通过；回归 1 次通过（任务 06 `#75`）；停止边界、收口与阻塞：步 1 已验收收口（无阻塞，P0=0/P1=0/P2=0）
## 完成与归档
- 收口结论：已验收收口（Step 4 暂不归档，待 Step 5 外部终审）；迁移状态与记录：无历史来源
- 初次归档路径：未归档（Step 4 延后至 Step 5 外部终审后归档）
- 全系列最终归档路径：docs/完成事项/2026-12-25/全仓审计Batch03-显示器硬件后端与m1ddc/待办事项-20261225-全仓审计Batch03-显示器硬件后端与m1ddc-03-WindowsLG通路错误码EDID脱敏与ABI单测-已完成.md
