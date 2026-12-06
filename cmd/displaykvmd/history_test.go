package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestRuntimeHistoryAutoSnapshotOnlineUndoRestoreAndConfig(t *testing.T) {
	ctx := context.Background()
	m, initDoc, root := unifiedRuntimeFixture(t)

	histRoot := filepath.Join(root, "history-store")
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: histRoot})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = histStore

	logDir := filepath.Join(root, "logs")
	initDoc.Logging = settings.LoggingSettings{
		Dir:           logDir,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	managementSetDocument(t, m, initDoc)

	logMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer logMgr.Close()
	m.settingsMu.Lock()
	m.logManager = logMgr
	m.settingsMu.Unlock()

	logBuf := installRuntimeLogCapture(t, slog.LevelInfo)
	conn, snap0 := managementStart(t, m, initDoc.Configuration, initDoc.Rules, root)

	// 1. 初始历史为空，默认保留 10 步。
	list0, err := conn.HistoryList(ctx)
	if err != nil || list0.MaxSteps != 10 || !list0.Enabled || len(list0.Items) != 0 {
		t.Fatalf("初始历史列表异常: %+v %v", list0, err)
	}

	// 2. 第 1 次有效提交：修改目标名称 -> 自动记录 pre-save 快照。
	cfg1 := initDoc.Configuration
	cfg1.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	cfg1.Targets[0].Name = "Workstation-Edited"
	rawCfg1, err := encodeManagedConfig(cfg1)
	if err != nil {
		t.Fatal(err)
	}
	conn, commit1, gen1 := unifiedApply(t, conn, root, snap0.Generation, model.ManagementRequest{
		Action: model.ManagementPrepareConfig,
		Data:   rawCfg1,
	})
	if commit1.Phase != model.CommitApplied {
		t.Fatalf("配置提交未生效: %+v", commit1)
	}

	// 3. 第 2 次有效提交：新增 2 条自动化规则 -> 自动记录 pre-save 快照。
	rules2 := []automation.Rule{
		{ID: "rule-1", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "ev1"}, Action: model.SwitchRequest{TargetID: cfg1.Targets[0].ID}},
		{ID: "rule-2", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "ev2"}, Action: model.SwitchRequest{TargetID: cfg1.Targets[0].ID}},
	}
	rawRules2, err := encodeRules(cfg1, rules2)
	if err != nil {
		t.Fatal(err)
	}
	conn, commit2, gen2 := unifiedApply(t, conn, root, gen1, model.ManagementRequest{
		Action: model.ManagementPrepareRules,
		Data:   rawRules2,
	})
	if commit2.Phase != model.CommitApplied {
		t.Fatalf("规则提交未生效: %+v", commit2)
	}

	// 4. 第 3 次有效提交：热更新日志配置 warn -> debug。
	if _, err := conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
		Dir:           logDir,
		Level:         logging.LevelDebug,
		MaxSizeMB:     32,
		AutoClean:     true,
		RetentionDays: 14,
	}); err != nil {
		t.Fatalf("更新后台日志配置失败: %v", err)
	}
	if logMgr.EffectiveConfig().Level != logging.LevelDebug {
		t.Fatalf("后台日志热切换未生效: %+v", logMgr.EffectiveConfig())
	}

	// 5. 无变化重复保存日志配置不得新增重复空快照。
	if _, err := conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
		Dir:           logDir,
		Level:         logging.LevelDebug,
		MaxSizeMB:     32,
		AutoClean:     true,
		RetentionDays: 14,
	}); err != nil {
		t.Fatalf("无变化保存日志失败: %v", err)
	}

	list3, err := conn.HistoryList(ctx)
	if err != nil || len(list3.Items) != 3 {
		t.Fatalf("应记录 3 条去重后历史快照: got=%+v err=%v", list3, err)
	}
	if !strings.Contains(list3.Items[0].Summary, "调整日志配置") ||
		!strings.Contains(list3.Items[1].Summary, "事件规则") ||
		!strings.Contains(list3.Items[2].Summary, "目标主机") {
		t.Fatalf("历史改动摘要不符合预期: %+v", list3.Items)
	}

	// 6. 连续一键撤销 3 次：依次回退日志、规则、目标配置并实时热生效，第 4 次返回 CodeNotFound（无死循环）。
	undo1, err := conn.HistoryUndo(ctx)
	if err != nil || !undo1.Changed {
		t.Fatalf("第 1 次撤销失败: %+v %v", undo1, err)
	}
	if logMgr.EffectiveConfig().Level != logging.LevelWarn || logMgr.EffectiveConfig().MaxSizeMB != 10 {
		t.Fatalf("第 1 次撤销后后台日志未热恢复: %+v", logMgr.EffectiveConfig())
	}

	undo2, err := conn.HistoryUndo(ctx)
	if err != nil || !undo2.Changed || undo2.Generation == gen2 {
		t.Fatalf("第 2 次撤销失败或未触发新运行代: %+v %v", undo2, err)
	}
	snapAfterUndo2, err := conn.Management(ctx, model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil || snapAfterUndo2.Snapshot == nil {
		t.Fatalf("读取撤销后快照失败: %v", err)
	}
	loadedRules, err := automation.LoadRules(bytes.NewReader(snapAfterUndo2.Snapshot.Rules))
	if err != nil || len(loadedRules) != len(initDoc.Rules) {
		t.Fatalf("第 2 次撤销后规则未热恢复: got=%d want=%d err=%v", len(loadedRules), len(initDoc.Rules), err)
	}

	undo3, err := conn.HistoryUndo(ctx)
	if err != nil || !undo3.Changed {
		t.Fatalf("第 3 次撤销失败: %+v %v", undo3, err)
	}
	snapAfterUndo3, err := conn.Management(ctx, model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil || snapAfterUndo3.Snapshot == nil {
		t.Fatalf("读取第 3 次撤销后快照失败: %v", err)
	}
	loadedCfg, err := config.Load(bytes.NewReader(snapAfterUndo3.Snapshot.Configuration))
	if err != nil || loadedCfg.Targets[0].Name != initDoc.Configuration.Targets[0].Name {
		t.Fatalf("第 3 次撤销后目标配置未热恢复: got=%+v err=%v", loadedCfg.Targets, err)
	}

	// 第 4 次撤销：历史已耗尽，必须明确报 CodeNotFound，防止死循环。
	if _, err := conn.HistoryUndo(ctx); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("空历史再次撤销应返回 CodeNotFound: err=%v", err)
	}

	// 7. 指定快照 ID 回退与幂等校验、非法/损坏快照拒绝。
	_, err = conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
		Dir: logDir, Level: logging.LevelInfo, MaxSizeMB: 16, AutoClean: true, RetentionDays: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
		Dir: logDir, Level: logging.LevelError, MaxSizeMB: 24, AutoClean: false, RetentionDays: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	listBeforeRestore, err := conn.HistoryList(ctx)
	if err != nil || len(listBeforeRestore.Items) != 2 {
		t.Fatalf("回退前历史应有 2 条: %+v %v", listBeforeRestore, err)
	}
	oldestID := listBeforeRestore.Items[1].ID // warn / 10MB

	restoreRes, err := conn.HistoryRestore(ctx, oldestID)
	if err != nil || !restoreRes.Changed {
		t.Fatalf("指定快照回退失败: %+v %v", restoreRes, err)
	}
	if logMgr.EffectiveConfig().Level != logging.LevelWarn || logMgr.EffectiveConfig().MaxSizeMB != 10 {
		t.Fatalf("指定快照回退后日志未热生效: %+v", logMgr.EffectiveConfig())
	}
	// 再次回退到同一目标快照应幂等返回 Changed=false，不产生冗余快照。
	beforeIdemList, _ := conn.HistoryList(ctx)
	restoreAgain, err := conn.HistoryRestore(ctx, oldestID)
	if err != nil || restoreAgain.Changed {
		t.Fatalf("重复回退同一目标应幂等返回 Changed=false: %+v %v", restoreAgain, err)
	}
	afterIdemList, _ := conn.HistoryList(ctx)
	if len(afterIdemList.Items) != len(beforeIdemList.Items) {
		t.Fatalf("幂等回退不应增加快照数量: before=%d after=%d", len(beforeIdemList.Items), len(afterIdemList.Items))
	}

	// 不存在快照 ID 返回 CodeNotFound。
	if _, err := conn.HistoryRestore(ctx, "snap-does-not-exist"); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("不存在快照 ID 应报 CodeNotFound: err=%v", err)
	}

	// 损坏快照文件返回 CodeInvalidConfig，且不破坏当前配置。
	bucketDir, err := histStore.HistoryDir(m.settingsSnapshot.Path)
	if err != nil {
		t.Fatal(err)
	}
	corruptID := afterIdemList.Items[0].ID
	if err := os.WriteFile(filepath.Join(bucketDir, corruptID+".json"), []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.HistoryRestore(ctx, corruptID); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("损坏快照回退应报 CodeInvalidConfig: err=%v", err)
	}

	// 8. 修改保存步数：裁剪并支持 0 禁用清空，拒绝非法值。
	if _, err := conn.HistorySetConfig(ctx, 1); err != nil {
		t.Fatalf("设置历史步数为 1 失败: %v", err)
	}
	listTrimmed, err := conn.HistoryList(ctx)
	if err != nil || listTrimmed.MaxSteps != 1 || len(listTrimmed.Items) != 1 {
		t.Fatalf("设置步数为 1 后未裁剪历史: %+v %v", listTrimmed, err)
	}
	if _, err := conn.HistorySetConfig(ctx, 0); err != nil {
		t.Fatalf("设置历史步数为 0 失败: %v", err)
	}
	listDisabled, err := conn.HistoryList(ctx)
	if err != nil || listDisabled.MaxSteps != 0 || listDisabled.Enabled || len(listDisabled.Items) != 0 {
		t.Fatalf("设置步数为 0 后应清空并禁用历史: %+v %v", listDisabled, err)
	}
	// 禁用状态下再保存配置不应产生新快照。
	if _, err := conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
		Dir: logDir, Level: logging.LevelInfo, MaxSizeMB: 15, AutoClean: true, RetentionDays: 5,
	}); err != nil {
		t.Fatal(err)
	}
	listStillEmpty, err := conn.HistoryList(ctx)
	if err != nil || len(listStillEmpty.Items) != 0 {
		t.Fatalf("禁用状态下不应新增历史快照: %+v %v", listStillEmpty, err)
	}

	// 验证结构化日志包含关键快照与回退事件。
	logs := logBuf.String()
	for _, want := range []string{"已记录配置变更前历史快照", "已受理后台配置历史回退热重载请求", "后台配置历史回退已原子落盘", "后台配置历史保存步数已更新"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("结构化日志缺少关键事件 %q:\n%s", want, logs)
		}
	}
}
