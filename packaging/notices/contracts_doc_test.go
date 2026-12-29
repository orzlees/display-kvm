package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func loadContractsDocFrom(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	// 仅归一化 Windows CRLF (\r\n -> \n)，保留前导 UTF-8 BOM 与孤立 \r 供 validateContractsDoc 显式拦截。
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func loadContractsDoc(t *testing.T) string {
	t.Helper()
	return loadContractsDocFrom(t, filepath.Join("..", "..", "docs", "contracts.md"))
}

func sectionBetween(doc, startHeading, endHeading string) (string, bool) {
	start := strings.Index(doc, startHeading)
	if start < 0 {
		return "", false
	}
	rest := doc[start+len(startHeading):]
	if endHeading == "" {
		return rest, true
	}
	end := strings.Index(rest, endHeading)
	if end < 0 {
		return rest, true
	}
	return rest[:end], true
}

func extractTableFirstColCodes(section string) map[string]bool {
	found := make(map[string]bool)
	re := regexp.MustCompile("`([a-z0-9_]+)`")
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		parts := strings.Split(trimmed, "|")
		if len(parts) < 3 {
			continue
		}
		firstCol := strings.TrimSpace(parts[1])
		for _, m := range re.FindAllStringSubmatch(firstCol, -1) {
			found[m[1]] = true
		}
	}
	return found
}

func extractAllBacktickCodes(section string) map[string]bool {
	found := make(map[string]bool)
	re := regexp.MustCompile("`([a-z0-9_]+)`")
	for _, m := range re.FindAllStringSubmatch(section, -1) {
		found[m[1]] = true
	}
	return found
}

func validateContractsDoc(doc string) []string {
	var errs []string

	// 0. 显式拒绝前导 UTF-8 BOM 与未归一化的孤立 CR。
	if strings.HasPrefix(doc, "\xef\xbb\xbf") {
		errs = append(errs, "文档包含前导 UTF-8 BOM")
	}
	if strings.ContainsRune(doc, '\r') {
		errs = append(errs, "文档包含孤立 CR 字符")
	}

	// 1. 抬头不得残留旧任务初稿待评审描述。
	header, _, _ := strings.Cut(doc, "## 1.")
	for _, stale := range []string{
		"任务03的唯一共享契约",
		"等待03专属独立验收评审",
		"本任务不创建许可证文件",
	} {
		if strings.Contains(header, stale) {
			errs = append(errs, fmt.Sprintf("抬头残留过期初稿文案: %q", stale))
		}
	}

	// 2. 全文禁止把 CurrentVersion 写成非代码真源值（历史迁移节用 v1/v2 描述兼容格式，不误杀）。
	curVerRe := regexp.MustCompile(`CurrentVersion\s*=\s*(\d+)`)
	curVerMatches := curVerRe.FindAllStringSubmatch(doc, -1)
	if len(curVerMatches) == 0 {
		errs = append(errs, fmt.Sprintf("文档缺少 CurrentVersion = %d 声明", config.CurrentVersion))
	}
	for _, m := range curVerMatches {
		got, err := strconv.Atoi(m[1])
		if err != nil || got != config.CurrentVersion {
			errs = append(errs, fmt.Sprintf("CurrentVersion 漂移: 文档写 %s，代码真源为 %d", m[1], config.CurrentVersion))
		}
	}

	// 3. 第 2 节现行配置与历史迁移节分离校验，确保保留 v1/v2 历史迁移说明不误报。
	sec2, ok := sectionBetween(doc, "## 2.", "## 3.")
	if !ok {
		errs = append(errs, "缺少 ## 2. 配置章节")
	} else {
		curConfigSec, _, hasHistory := strings.Cut(sec2, "### 2.3 历史迁移说明")
		if !hasHistory {
			errs = append(errs, "缺少 ### 2.3 历史迁移说明 小节")
		}
		wantMaxCfg := fmt.Sprintf("MaxConfigBytes = %d", config.MaxConfigBytes)
		if !strings.Contains(curConfigSec, wantMaxCfg) {
			errs = append(errs, fmt.Sprintf("第 2 节现行配置缺少 %q", wantMaxCfg))
		}
		wantCurVerJSON := fmt.Sprintf(`"version": %d`, config.CurrentVersion)
		if !strings.Contains(curConfigSec, wantCurVerJSON) {
			errs = append(errs, fmt.Sprintf("第 2 节现行配置示例缺少 %s", wantCurVerJSON))
		}
		// 现行配置与统一设置小节中不得残留旧的 "version": 2 示例（v1/v2 迁移说明仅在 2.3）。
		jsonVerRe := regexp.MustCompile(`"version"\s*:\s*(\d+)`)
		for _, m := range jsonVerRe.FindAllStringSubmatch(curConfigSec, -1) {
			got, _ := strconv.Atoi(m[1])
			if got != config.CurrentVersion && got != settings.Version {
				errs = append(errs, fmt.Sprintf("第 2 节现行配置出现漂移 JSON version: %s", m[1]))
			}
		}
		// 验证统一设置文档外层 kind/version 与关键分区动态对齐 settings 真源。
		wantKind := fmt.Sprintf(`kind = "%s"`, settings.Kind)
		if !strings.Contains(curConfigSec, wantKind) {
			errs = append(errs, fmt.Sprintf("第 2.2 节缺少外层文档标识 %s", wantKind))
		}
		wantSettingsVer := fmt.Sprintf("version = %d", settings.Version)
		if !strings.Contains(curConfigSec, wantSettingsVer) {
			errs = append(errs, fmt.Sprintf("第 2.2 节缺少外层文档版本 %s", wantSettingsVer))
		}
		wantHistoryRange := fmt.Sprintf("%d–%d", settings.MinHistoryMaxSteps, settings.MaxHistoryMaxSteps)
		if !strings.Contains(curConfigSec, wantHistoryRange) {
			errs = append(errs, fmt.Sprintf("第 2.2 节缺少 history_max_steps 范围 %s", wantHistoryRange))
		}
		for _, field := range []string{"rules", "schedules", "hotkeys", "logging", "history_max_steps", "displaykvmd.log", "desktop.log", "update", "auto_check", "auto_install", "include_prerelease", "check_interval_days"} {
			if !strings.Contains(curConfigSec, field) {
				errs = append(errs, fmt.Sprintf("第 2.2 节缺少统一设置字段或日志说明 %q", field))
			}
		}
		wantUpdateIntervals := fmt.Sprintf("`%d` / `%d` / `%d`",
			settings.AllowedUpdateCheckIntervalDays[0],
			settings.AllowedUpdateCheckIntervalDays[1],
			settings.AllowedUpdateCheckIntervalDays[2],
		)
		if !strings.Contains(curConfigSec, wantUpdateIntervals) {
			errs = append(errs, fmt.Sprintf("第 2.2 节缺少 update.check_interval_days 白名单 %s", wantUpdateIntervals))
		}
		defUpdate := settings.DefaultUpdateSettings()
		wantDefaultInterval := fmt.Sprintf("默认 `%d`", defUpdate.CheckIntervalDays)
		if !strings.Contains(curConfigSec, wantDefaultInterval) || !strings.Contains(curConfigSec, "向后降级友好") {
			errs = append(errs, "第 2.2 节缺少 update 分区默认周期或向后降级省略说明")
		}
		for _, dir := range []string{"~/.config/displaykvm/settings.json", "os.UserConfigDir()/DisplayKVM", "endpoint.json", "settings-locks", "history", "DisplayKVM/update", "update-state.json"} {
			if !strings.Contains(curConfigSec, dir) {
				errs = append(errs, fmt.Sprintf("第 2.2 节缺少目录说明 %q", dir))
			}
		}
		if hasHistory {
			_, histSec, _ := strings.Cut(sec2, "### 2.3 历史迁移说明")
			if !strings.Contains(histSec, "v1") || !strings.Contains(histSec, "v2") {
				errs = append(errs, "### 2.3 历史迁移说明 必须保留 v1 与 v2 迁移语义")
			}
		}
	}

	// 4. 第 3 节错误码表动态对照 internal/model 全部 18 个 ErrorCode。
	sec3, ok := sectionBetween(doc, "## 3.", "## 4.")
	if !ok {
		errs = append(errs, "缺少 ## 3. 请求与错误章节")
	} else {
		codes := extractTableFirstColCodes(sec3)
		allErrorCodes := []model.ErrorCode{
			model.CodeInvalidConfig,
			model.CodeInvalidRequest,
			model.CodeUnsupportedVersion,
			model.CodeUnsupportedProtocol,
			model.CodeIdentityAmbiguous,
			model.CodeNotFound,
			model.CodeUnsupportedOperation,
			model.CodePermissionDenied,
			model.CodeUnreachable,
			model.CodeBackendUnavailable,
			model.CodeCanceled,
			model.CodeTimeout,
			model.CodeTransport,
			model.CodeIO,
			model.CodeAuthenticationFailed,
			model.CodeMessageTooLarge,
			model.CodeDaemonUnavailable,
			model.CodeInternal,
		}
		for _, code := range allErrorCodes {
			if !codes[string(code)] {
				errs = append(errs, fmt.Sprintf("第 3 节错误码表缺少 %q", code))
			}
		}
	}

	// 5. 第 4 节平台后端边界：协议常量 + Windows AMD ADL / 实验性 NVIDIA NVAPI 禁静默回退。
	sec4, ok := sectionBetween(doc, "## 4.", "## 5.")
	if !ok {
		errs = append(errs, "缺少 ## 4. 后端接口章节")
	} else {
		for _, token := range []string{
			string(model.ProtocolVCP),
			string(model.ProtocolLGInputAlt),
			"DXVA2",
			"AMD ADL",
			"NVIDIA NVAPI",
			"静默回退",
			"VCPController",
		} {
			if !strings.Contains(sec4, token) {
				errs = append(errs, fmt.Sprintf("第 4 节缺少平台控制后端关键声明 %q", token))
			}
		}
	}

	// 6. 第 6 节 IPC 操作表与管理动作枚举动态对照 internal/model 真源。
	sec6, ok := sectionBetween(doc, "## 6.", "## 7.")
	if !ok {
		errs = append(errs, "缺少 ## 6. 本机IPC章节")
	} else {
		wantMaxMsg := fmt.Sprintf("`MaxMessageBytes` | %d", model.MaxMessageBytes)
		if !strings.Contains(sec6, wantMaxMsg) {
			errs = append(errs, fmt.Sprintf("第 6 节缺少 %q", wantMaxMsg))
		}
		wantProtoVer := fmt.Sprintf("均为%d，配置版本%d与协议版本独立", model.ProtocolVersion, config.CurrentVersion)
		if model.ProtocolVersion != model.EndpointVersion || !strings.Contains(sec6, wantProtoVer) {
			errs = append(errs, fmt.Sprintf("第 6 节协议/配置版本说明漂移，期望包含 %q", wantProtoVer))
		}
		opTableOps := extractTableFirstColCodes(sec6)
		allOps := []model.Operation{
			model.OperationSwitch,
			model.OperationEnumerate,
			model.OperationEventCapabilities,
			model.OperationEmitEvent,
			model.OperationManagementCapabilities,
			model.OperationManagement,
		}
		for _, op := range allOps {
			if !opTableOps[string(op)] {
				errs = append(errs, fmt.Sprintf("第 6 节 IPC 操作表缺少 %q", op))
			}
		}

		mgmtCodes := extractAllBacktickCodes(sec6)
		allActions := []model.ManagementAction{
			model.ManagementSnapshotAction,
			model.ManagementDiagnose,
			model.ManagementCalibrationBegin,
			model.ManagementTrialBegin,
			model.ManagementTrialStep,
			model.ManagementTrialStop,
			model.ManagementPrepareConfig,
			model.ManagementPrepareRules,
			model.ManagementPrepareCalibration,
			model.ManagementPrepareSchedules,
			model.ManagementApplyCommit,
			model.ManagementCommitStatus,
			model.ManagementPreviewRules,
			model.ManagementRuleRecords,
			model.ManagementSchedulesState,
			model.ManagementPreviewStart,
			model.ManagementPreviewStatus,
			model.ManagementVCPGet,
			model.ManagementVCPSet,
			model.ManagementActionInputTest,
			model.ManagementLoggingGet,
			model.ManagementLoggingSet,
			model.ManagementLoggingClean,
			model.ManagementHistoryList,
			model.ManagementHistoryUndo,
			model.ManagementHistoryRestore,
			model.ManagementHistorySetConfig,
			model.ManagementSettingsSet,
			model.ManagementUpdateGet,
			model.ManagementUpdateTrigger,
			model.ManagementActionShutdown,
		}
		for _, action := range allActions {
			if !mgmtCodes[string(action)] {
				errs = append(errs, fmt.Sprintf("第 6 节缺少管理动作枚举 %q", action))
			}
		}

		for _, invariant := range []string{"自动拉起", "隐藏至系统托盘", "保持 `displaykvmd` 后台继续运行"} {
			if !strings.Contains(sec6, invariant) {
				errs = append(errs, fmt.Sprintf("第 6 节缺少桌面端生命周期语义 %q", invariant))
			}
		}
	}

	return errs
}

func TestContractsDocMatchesCode(t *testing.T) {
	t.Parallel()
	doc := loadContractsDoc(t)
	if errs := validateContractsDoc(doc); len(errs) > 0 {
		t.Fatalf("docs/contracts.md 与代码真源发生漂移:\n- %s", strings.Join(errs, "\n- "))
	}
}

func runContractsDocDriftSuite(t *testing.T, base string) {
	t.Helper()
	if errs := validateContractsDoc(base); len(errs) > 0 {
		t.Fatalf("基线文档校验未通过: %v", errs)
	}

	tests := []struct {
		name      string
		mutate    func(string) string
		wantError string
	}{
		{
			name: "保留v1和v2历史迁移说明不误杀",
			mutate: func(s string) string {
				return strings.Replace(s, "### 2.3 历史迁移说明（v1 / v2 → v3）", "### 2.3 历史迁移说明（v1 / v2 → v3，兼容示例 \"version\": 2）", 1)
			},
			wantError: "",
		},
		{
			name: "抬头残留任务03初稿文案",
			mutate: func(s string) string {
				return strings.Replace(s, "本文件是 DisplayKVM 现行有效的核心领域", "本文件是任务03的唯一共享契约，", 1)
			},
			wantError: "抬头残留过期初稿文案",
		},
		{
			name: "当前节写回CurrentVersion为2",
			mutate: func(s string) string {
				return strings.Replace(s, fmt.Sprintf("CurrentVersion = %d", config.CurrentVersion), "CurrentVersion = 2", 1)
			},
			wantError: "CurrentVersion 漂移",
		},
		{
			name: "现行配置JSON示例退回version2",
			mutate: func(s string) string {
				return strings.Replace(s, fmt.Sprintf(`"version": %d`, config.CurrentVersion), `"version": 2`, 1)
			},
			wantError: "第 2 节现行配置示例缺少",
		},
		{
			name: "settings外层kind漂移",
			mutate: func(s string) string {
				return strings.Replace(s, fmt.Sprintf(`kind = "%s"`, settings.Kind), `kind = "legacy-settings"`, 1)
			},
			wantError: "第 2.2 节缺少外层文档标识",
		},
		{
			name: "settings历史步数范围漂移",
			mutate: func(s string) string {
				return strings.Replace(s, fmt.Sprintf("%d–%d", settings.MinHistoryMaxSteps, settings.MaxHistoryMaxSteps), "0–20", 1)
			},
			wantError: "history_max_steps 范围",
		},
		{
			name: "update检查周期白名单漂移",
			mutate: func(s string) string {
				return strings.ReplaceAll(s, "`1` / `7` / `15`", "`1` / `3` / `30`")
			},
			wantError: "update.check_interval_days 白名单",
		},
		{
			name: "update分区字段缺失",
			mutate: func(s string) string {
				return strings.ReplaceAll(s, "include_prerelease", "beta_channel")
			},
			wantError: `第 2.2 节缺少统一设置字段或日志说明 "include_prerelease"`,
		},
		{
			name: "IPC操作表缺失management_capabilities",
			mutate: func(s string) string {
				return strings.Replace(s, "| `management_capabilities` | 无 | `accepted:true`，仅确认当前后台支持管理操作协议 |\n", "", 1)
			},
			wantError: `IPC 操作表缺少 "management_capabilities"`,
		},
		{
			name: "管理动作枚举缺失vcp_get",
			mutate: func(s string) string {
				return strings.Replace(s, "`vcp_get`、", "", 1)
			},
			wantError: `缺少管理动作枚举 "vcp_get"`,
		},
		{
			name: "错误码表缺失daemon_unavailable",
			mutate: func(s string) string {
				return strings.Replace(s, "`daemon_unavailable`", "", 1)
			},
			wantError: `错误码表缺少 "daemon_unavailable"`,
		},
		{
			name: "缺少Windows NVIDIA NVAPI说明",
			mutate: func(s string) string {
				return strings.Replace(s, "NVIDIA NVAPI", "NV", 1)
			},
			wantError: `缺少平台控制后端关键声明 "NVIDIA NVAPI"`,
		},
		{
			name: "缺少桌面端退出不停后台语义",
			mutate: func(s string) string {
				return strings.Replace(s, "保持 `displaykvmd` 后台继续运行", "退出时停止后台", 1)
			},
			wantError: "缺少桌面端生命周期语义",
		},
		{
			name: "缺少历史迁移说明小节",
			mutate: func(s string) string {
				return strings.Replace(s, "### 2.3 历史迁移说明", "### 2.3 其他说明", 1)
			},
			wantError: "缺少 ### 2.3 历史迁移说明 小节",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mutated := tc.mutate(base)
			if tc.wantError != "" && mutated == base {
				t.Fatalf("突变夹具未生效: %s", tc.name)
			}
			errs := validateContractsDoc(mutated)
			if tc.wantError == "" {
				if len(errs) > 0 {
					t.Fatalf("期望通过，但报错: %v", errs)
				}
				return
			}
			for _, err := range errs {
				if strings.Contains(err, tc.wantError) {
					return
				}
			}
			t.Fatalf("期望包含 %q 的漂移错误，实际得到: %v", tc.wantError, errs)
		})
	}
}

func TestContractsDocDetectsDrift(t *testing.T) {
	t.Parallel()
	base := loadContractsDoc(t)

	crlfPath := filepath.Join(t.TempDir(), "contracts-crlf.md")
	crlfContent := strings.ReplaceAll(base, "\n", "\r\n")
	if crlfContent == base {
		t.Fatal("CRLF 转换夹具未生效")
	}
	if err := os.WriteFile(crlfPath, []byte(crlfContent), 0o600); err != nil {
		t.Fatalf("写入 CRLF 副本失败: %v", err)
	}
	crlfBase := loadContractsDocFrom(t, crlfPath)
	if crlfBase != base {
		t.Fatal("CRLF 副本归一化后与 LF 基线不一致")
	}

	t.Run("lf", func(t *testing.T) {
		t.Parallel()
		runContractsDocDriftSuite(t, base)
	})
	t.Run("crlf", func(t *testing.T) {
		t.Parallel()
		runContractsDocDriftSuite(t, crlfBase)
	})
}

func TestContractsDocRejectsBOMAndLoneCR(t *testing.T) {
	t.Parallel()
	base := loadContractsDoc(t)

	cases := []struct {
		name      string
		mutate    func(string) string
		wantError string
	}{
		{
			name: "前导UTF8_BOM",
			mutate: func(s string) string {
				return "\xef\xbb\xbf" + s
			},
			wantError: "UTF-8 BOM",
		},
		{
			name: "孤立CR字符",
			mutate: func(s string) string {
				// 避免命中空行 "\n\n" 误造出合法 "\r\n"；将正文词内插入孤立 \r。
				return strings.Replace(s, "DisplayKVM", "Display\rKVM", 1)
			},
			wantError: "孤立 CR",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mutated := tc.mutate(base)
			if mutated == base {
				t.Fatalf("负测夹具未生效: %s", tc.name)
			}
			// 写入磁盘并经 loadContractsDocFrom 读回，同时护住加载层不误剥 BOM / 不误替孤立 CR 与校验层显式拦截。
			mutatedPath := filepath.Join(t.TempDir(), "mutated.md")
			if err := os.WriteFile(mutatedPath, []byte(mutated), 0o600); err != nil {
				t.Fatalf("写入负测夹具失败: %v", err)
			}
			loaded := loadContractsDocFrom(t, mutatedPath)
			errs := validateContractsDoc(loaded)
			for _, err := range errs {
				if strings.Contains(err, tc.wantError) {
					return
				}
			}
			t.Fatalf("期望包含 %q 的错误，实际得到: %v", tc.wantError, errs)
		})
	}
}
