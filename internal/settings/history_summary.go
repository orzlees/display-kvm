package settings

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func sliceEqual[T any](a, b []T) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// SummarizeChange 对比变更前后的完整配置文档，生成面向用户的人类可读中文改动摘要。
func SummarizeChange(before, after Document) string {
	var parts []string

	displaysChanged := !sliceEqual(before.Configuration.Displays, after.Configuration.Displays)
	schemesChanged := !sliceEqual(before.Configuration.InputSchemes, after.Configuration.InputSchemes)
	calibrationsChanged := !sliceEqual(before.Configuration.Calibrations, after.Configuration.Calibrations)
	if displaysChanged || schemesChanged {
		parts = append(parts, "修改显示器与端口")
	} else if calibrationsChanged {
		parts = append(parts, "更新显示器输入校准")
	}

	targetsChanged := !sliceEqual(before.Configuration.Targets, after.Configuration.Targets)
	groupsChanged := !sliceEqual(before.Configuration.Groups, after.Configuration.Groups)
	switch {
	case targetsChanged && groupsChanged:
		parts = append(parts, "调整目标主机与分组")
	case targetsChanged:
		parts = append(parts, "修改目标主机配置")
	case groupsChanged:
		parts = append(parts, "修改显示器分组")
	}

	if ruleSummary := summarizeItemsChange(before.Rules, after.Rules, func(r automation.Rule) string { return r.ID }, "事件规则"); ruleSummary != "" {
		parts = append(parts, ruleSummary)
	}
	if scheduleSummary := summarizeItemsChange(before.Schedules, after.Schedules, func(s scheduler.Schedule) string { return s.ID }, "定时日程"); scheduleSummary != "" {
		parts = append(parts, scheduleSummary)
	}
	if before.Logging.Effective() != after.Logging.Effective() {
		parts = append(parts, "调整日志配置")
	}

	beforeLang := before.Desktop.Language
	if beforeLang == "" {
		beforeLang = "system"
	}
	afterLang := after.Desktop.Language
	if afterLang == "" {
		afterLang = "system"
	}
	if beforeLang != afterLang {
		parts = append(parts, "切换桌面语言")
	}
	if before.Desktop.Theme != after.Desktop.Theme {
		parts = append(parts, "切换外观主题")
	}
	if !sliceEqual(before.Desktop.Hotkeys, after.Desktop.Hotkeys) {
		parts = append(parts, fmt.Sprintf("更新全局快捷键（%d 项）", len(after.Desktop.Hotkeys)))
	}
	if before.Runtime != after.Runtime {
		parts = append(parts, "修改运行工具路径")
	}
	if before.EffectiveHistoryMaxSteps() != after.EffectiveHistoryMaxSteps() {
		parts = append(parts, fmt.Sprintf("调整历史保存步数（%d 步）", after.EffectiveHistoryMaxSteps()))
	}

	if len(parts) == 0 {
		return "更新配置文档"
	}
	return strings.Join(parts, " / ")
}

func summarizeItemsChange[T any](before, after []T, idOf func(T) string, label string) string {
	if sliceEqual(before, after) {
		return ""
	}
	beforeMap := make(map[string]T, len(before))
	for _, item := range before {
		beforeMap[idOf(item)] = item
	}
	afterMap := make(map[string]T, len(after))
	for _, item := range after {
		afterMap[idOf(item)] = item
	}
	added, modified, removed := 0, 0, 0
	for id, afterItem := range afterMap {
		beforeItem, ok := beforeMap[id]
		if !ok {
			added++
		} else if !reflect.DeepEqual(beforeItem, afterItem) {
			modified++
		}
	}
	for id := range beforeMap {
		if _, ok := afterMap[id]; !ok {
			removed++
		}
	}
	total := added + modified + removed
	if total == 0 {
		total = len(after)
		if total == 0 {
			total = 1
		}
		return fmt.Sprintf("调整 %d 条%s顺序", total, label)
	}
	switch {
	case added > 0 && modified == 0 && removed == 0:
		return fmt.Sprintf("新增 %d 条%s", added, label)
	case removed > 0 && added == 0 && modified == 0:
		return fmt.Sprintf("删除 %d 条%s", removed, label)
	default:
		return fmt.Sprintf("更新 %d 条%s", total, label)
	}
}
