package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/client"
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

func TestRuntimeHistoryConcurrentListRollbackLoggingAndConfigRace(t *testing.T) {
	ctx := context.Background()
	m, initDoc, root := unifiedRuntimeFixture(t)

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history-race")})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = histStore

	logDir := filepath.Join(root, "logs-race")
	initDoc.Logging = settings.LoggingSettings{
		Dir:           logDir,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	initDoc.SetHistoryMaxSteps(4)
	managementSetDocument(t, m, initDoc)

	logMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer logMgr.Close()
	m.settingsMu.Lock()
	m.logManager = logMgr
	m.settingsMu.Unlock()

	conn, _ := managementStart(t, m, initDoc.Configuration, initDoc.Rules, root)

	// 先预置两条有效历史快照，随后并发压测日志更新、步数变更、列表查询与撤销。
	for _, level := range []string{logging.LevelInfo, logging.LevelDebug} {
		if _, err := conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
			Dir:           logDir,
			Level:         level,
			MaxSizeMB:     12,
			AutoClean:     true,
			RetentionDays: 7,
		}); err != nil {
			t.Fatalf("预置日志变更失败: %v", err)
		}
	}

	startGate := make(chan struct{})
	errCh := make(chan error, 64)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startGate
		levels := []string{logging.LevelInfo, logging.LevelWarn, logging.LevelDebug, logging.LevelError}
		for i := 0; i < 12; i++ {
			_, err := conn.UpdateLogging(ctx, model.ManagementLoggingConfig{
				Dir:           logDir,
				Level:         levels[i%len(levels)],
				MaxSizeMB:     10 + i%5,
				AutoClean:     true,
				RetentionDays: 7,
			})
			if err != nil && model.CodeOf(err) != model.CodeBackendUnavailable {
				errCh <- err
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startGate
		steps := []int{2, 4, 3, 2}
		for i := 0; i < 12; i++ {
			if _, err := conn.HistorySetConfig(ctx, steps[i%len(steps)]); err != nil && model.CodeOf(err) != model.CodeBackendUnavailable {
				errCh <- err
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startGate
		for i := 0; i < 20; i++ {
			list, err := conn.HistoryList(ctx)
			if err != nil {
				if model.CodeOf(err) != model.CodeBackendUnavailable {
					errCh <- err
					return
				}
				continue
			}
			if len(list.Items) > list.MaxSteps {
				errCh <- errors.New("并发历史列表越界：len(Items) > MaxSteps")
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startGate
		for i := 0; i < 6; i++ {
			_, err := conn.HistoryUndo(ctx)
			if err != nil && model.CodeOf(err) != model.CodeNotFound && model.CodeOf(err) != model.CodeBackendUnavailable {
				errCh <- err
				return
			}
		}
	}()

	close(startGate)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发历史操作出现异常: %v", err)
	}

	finalList, err := conn.HistoryList(ctx)
	if err != nil {
		t.Fatalf("压测结束后读取历史列表失败: %v", err)
	}
	if len(finalList.Items) > finalList.MaxSteps {
		t.Fatalf("最终历史列表超出 MaxSteps 约束: len=%d max=%d", len(finalList.Items), finalList.MaxSteps)
	}
}

func TestRuntimeHistoryUndoWithLowerTargetMaxStepsPreservesOlderSnapshot(t *testing.T) {
	ctx := context.Background()
	m, initDoc, root := unifiedRuntimeFixture(t)

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history-max1")})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = histStore

	// 构造 3 份不同目标名称的文档：
	// doc0（较旧快照，MaxSteps=5） -> doc1（栈顶快照，MaxSteps=1） -> doc2（当前运行配置，MaxSteps=5）。
	doc0 := initDoc
	doc0.Configuration.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	doc0.Configuration.Targets[0].Name = "Host-Step-0"
	doc0.SetHistoryMaxSteps(5)

	doc1 := initDoc
	doc1.Configuration.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	doc1.Configuration.Targets[0].Name = "Host-Step-1"
	doc1.SetHistoryMaxSteps(1)

	doc2 := initDoc
	doc2.Configuration.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	doc2.Configuration.Targets[0].Name = "Host-Step-2"
	doc2.SetHistoryMaxSteps(5)

	managementSetDocument(t, m, doc2)
	settingsPath := m.settingsSnapshot.Path

	olderEntry, recorded, err := histStore.Record(ctx, settingsPath, doc0, doc1, "config", 5)
	if err != nil || !recorded || olderEntry == nil {
		t.Fatalf("写入较旧快照失败: entry=%+v recorded=%v err=%v", olderEntry, recorded, err)
	}
	topEntry, recorded, err := histStore.Record(ctx, settingsPath, doc1, doc2, "config", 5)
	if err != nil || !recorded || topEntry == nil {
		t.Fatalf("写入栈顶快照失败: entry=%+v recorded=%v err=%v", topEntry, recorded, err)
	}

	conn, _ := managementStart(t, m, doc2.Configuration, doc2.Rules, root)

	beforeList, err := conn.HistoryList(ctx)
	if err != nil || len(beforeList.Items) != 2 || beforeList.Items[0].ID != topEntry.ID || beforeList.Items[1].ID != olderEntry.ID {
		t.Fatalf("撤销前应有 2 条快照: %+v err=%v", beforeList, err)
	}

	undoRes, err := conn.HistoryUndo(ctx)
	if err != nil || !undoRes.Changed || undoRes.MaxSteps != 1 {
		t.Fatalf("撤销至 HistoryMaxSteps=1 快照失败: %+v err=%v", undoRes, err)
	}

	// 严格先 Delete 栈顶再 Prune(1)，必须保留 1 条较旧快照而非被双重误裁成 0 条。
	afterList, err := conn.HistoryList(ctx)
	if err != nil || afterList.MaxSteps != 1 || len(afterList.Items) != 1 || afterList.Items[0].ID != olderEntry.ID {
		t.Fatalf("撤销后应保留 1 条较旧快照 (%s): got=%+v err=%v", olderEntry.ID, afterList, err)
	}
	loadedCfg, err := conn.Configuration()
	if err != nil || loadedCfg.Targets[0].Name != "Host-Step-1" {
		t.Fatalf("撤销后运行配置未切换为栈顶文档: %+v err=%v", loadedCfg.Targets, err)
	}
}

func TestRuntimeHistoryUndoPublishFailurePreservesTopSnapshotAndRejectsDispatch(t *testing.T) {
	ctx := context.Background()
	m, initDoc, root := unifiedRuntimeFixture(t)

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history-pub-fail")})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = histStore

	// 栈顶快照自身带有 HistoryMaxSteps=0；若提前在 PublishRuntime 之前执行 Delete 或 Prune(0)，
	// 发布失败后栈顶快照会被误删/清空。
	targetDoc := initDoc
	targetDoc.Configuration.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	targetDoc.Configuration.Targets[0].Name = "Snapshot-MaxSteps-Zero"
	targetDoc.SetHistoryMaxSteps(0)

	currentDoc := initDoc
	currentDoc.Configuration.Targets = append([]model.Target(nil), initDoc.Configuration.Targets...)
	currentDoc.Configuration.Targets[0].Name = "Current-Before-Undo"
	currentDoc.SetHistoryMaxSteps(5)

	managementSetDocument(t, m, currentDoc)
	settingsPath := m.settingsSnapshot.Path

	topEntry, recorded, err := histStore.Record(ctx, settingsPath, targetDoc, currentDoc, "config", 5)
	if err != nil || !recorded || topEntry == nil {
		t.Fatalf("预置栈顶快照失败: entry=%+v recorded=%v err=%v", topEntry, recorded, err)
	}

	persistEntered := make(chan struct{})
	releasePersist := make(chan struct{})
	var persistOnce sync.Once
	m.saveSettings = func(ctx context.Context, document settings.Document, revision settings.Revision) (settings.SaveResult, error) {
		persistOnce.Do(func() { close(persistEntered) })
		<-releasePersist
		res, saveErr := m.settingsWriter.Save(ctx, document, revision)
		if saveErr != nil {
			return res, saveErr
		}
		// 落盘成功后关闭实例锁，确保随后的 PublishRuntime 确定性失败。
		_ = m.instance.Close()
		return res, nil
	}
	t.Cleanup(func() {
		select {
		case <-releasePersist:
		default:
			close(releasePersist)
		}
	})

	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- m.run(runCtx, currentDoc.Configuration, currentDoc.Rules) }()
	stopped := false
	t.Cleanup(func() {
		cancelRun()
		if !stopped {
			select {
			case <-runDone:
			case <-time.After(3 * time.Second):
				t.Error("PublishRuntime 失败测试未关停")
			}
		}
	})

	var conn *client.Client
	managementWait(t, func() bool {
		var err error
		conn, err = client.Connect(root)
		if err != nil {
			return false
		}
		resp, err := conn.Management(ctx, model.ManagementRequest{Action: model.ManagementSnapshotAction})
		return err == nil && resp.Snapshot != nil
	})

	// 发起 history_undo（注意仅发 Management 请求，不阻塞在 client.HistoryUndo 轮询里）。
	undoResp, err := conn.Management(ctx, model.ManagementRequest{Action: model.ManagementHistoryUndo})
	if err != nil || undoResp.Commit == nil {
		t.Fatalf("受理 history_undo 失败: resp=%+v err=%v", undoResp, err)
	}

	select {
	case <-persistEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("未进入 history_undo 落盘阶段")
	}

	// 在 reloadDone 屏障阻塞期间发起一次 dispatch 请求，验证屏障释放后唤醒的请求收到 CodeBackendUnavailable。
	dispatchRespCh := make(chan model.Response, 1)
	go func() {
		dispatchRespCh <- m.dispatch(context.Background(), model.Request{
			Version:   model.ProtocolVersion,
			ID:        "dispatch-after-pub-fail",
			Operation: model.OperationEnumerate,
		})
	}()
	// 确认此时处于 reloadDone 屏障且 m.current 已置 nil。
	managementWait(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.reloadDone != nil && m.current == nil
	})

	close(releasePersist)

	select {
	case runErr := <-runDone:
		stopped = true
		if runErr == nil {
			t.Fatal("PublishRuntime 失败后后台应返回错误退出")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("PublishRuntime 失败后后台未退出")
	}

	select {
	case resp := <-dispatchRespCh:
		if resp.Error == nil || resp.Error.Code != model.CodeBackendUnavailable {
			t.Fatalf("PublishRuntime 失败唤醒的 dispatch 应返 CodeBackendUnavailable，实际得到: %+v", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("屏障内 dispatch 未被唤醒")
	}

	entries, err := histStore.List(settingsPath)
	if err != nil {
		t.Fatalf("读取历史列表失败: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != topEntry.ID {
		t.Fatalf("PublishRuntime 失败不得消费或清空栈顶快照: got=%+v want=%s", entries, topEntry.ID)
	}
}

func TestPersistHistoryRollbackClassifiesLoggingError(t *testing.T) {
	ctx := context.Background()
	m, initDoc, root := unifiedRuntimeFixture(t)

	goodLogDir := filepath.Join(root, "logs-ok")
	initDoc.Logging = settings.LoggingSettings{
		Dir:           goodLogDir,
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

	t.Run("符号链接日志目录映射为CodePermissionDenied", func(t *testing.T) {
		targetDir := filepath.Join(root, "symlink-target")
		if err := os.MkdirAll(targetDir, 0o700); err != nil {
			t.Fatal(err)
		}
		symlinkDir := filepath.Join(root, "logs-symlink")
		if err := os.Symlink(targetDir, symlinkDir); err != nil {
			// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
			if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
				(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
				t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
			}
			t.Fatalf("创建符号链接失败: %v", err)
		}
		targetDoc := initDoc
		targetDoc.Logging.Dir = symlinkDir
		commit := &managedCommit{
			status: model.CommitStatus{ID: "hist-unsafe-log", Kind: model.ManagementHistoryRestore},
			doc:    &targetDoc,
		}
		res := m.persistHistoryRollback(ctx, commit)
		if res.saved == nil || *res.saved || model.CodeOf(res.err) != model.CodePermissionDenied {
			t.Fatalf("ErrUnsafePath 应映射为 CodePermissionDenied 且 saved=false: saved=%v err=%v", res.saved, res.err)
		}
	})

	t.Run("非法日志等级映射为CodeInvalidConfig", func(t *testing.T) {
		targetDoc := initDoc
		targetDoc.Logging.Level = "not-a-valid-level"
		commit := &managedCommit{
			status: model.CommitStatus{ID: "hist-invalid-log", Kind: model.ManagementHistoryRestore},
			doc:    &targetDoc,
		}
		res := m.persistHistoryRollback(ctx, commit)
		if res.saved == nil || *res.saved || model.CodeOf(res.err) != model.CodeInvalidConfig {
			t.Fatalf("ErrInvalidConfig 应映射为 CodeInvalidConfig 且 saved=false: saved=%v err=%v", res.saved, res.err)
		}
	})
}
