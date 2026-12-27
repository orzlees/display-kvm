package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestDaemonLoggingOnlineHotReconfigureNoLockConflictAndClean(t *testing.T) {
	m, wanted, root := unifiedRuntimeFixture(t)

	dir1 := filepath.Join(root, "logs-initial")
	dir2 := filepath.Join(root, "logs-hot-switched")
	wanted.Logging = settings.LoggingSettings{
		Dir:           dir1,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	managementSetDocument(t, m, wanted)

	logMgr, err := logging.New(wanted.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatalf("初始化日志管理器失败: %v", err)
	}
	defer logMgr.Close()
	m.logManager = logMgr

	connection, snapshot := managementStart(t, m, wanted.Configuration, wanted.Rules, root)
	initialGen := snapshot.Generation

	// 证明守护进程在线期间确实持有 settings.json 排他写锁，外部直写会被拒绝。
	externalStore, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	lockCtx, cancelLock := context.WithTimeout(context.Background(), 150*time.Millisecond)
	_, lockErr := externalStore.OpenWriter(lockCtx, m.opts.settingsPath)
	cancelLock()
	if lockErr == nil {
		t.Fatal("守护进程在线持锁期间，外部直接 OpenWriter 必须冲突失败")
	}

	// 1. 读取当前日志状态。
	state, err := connection.LoggingState(context.Background())
	if err != nil {
		t.Fatalf("LoggingState 失败: %v", err)
	}
	if state.Config.Level != "warn" || state.EffectiveDir != dir1 || state.ActivePath != filepath.Join(dir1, "displaykvmd.log") {
		t.Fatalf("初始日志状态异常: %+v", state)
	}

	// 2. 经 IPC 热更新到新目录 + debug 等级，验证不换代（不重启进程）、原子落盘且立即生效。
	updated, err := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Dir:           dir2,
		Level:         "debug",
		MaxSizeMB:     25,
		AutoClean:     false,
		RetentionDays: 3,
	})
	if err != nil {
		t.Fatalf("UpdateLogging 失败: %v", err)
	}
	if updated.EffectiveDir != dir2 || updated.ActivePath != filepath.Join(dir2, "displaykvmd.log") || updated.Config.Level != "debug" {
		t.Fatalf("热更新返回状态异常: %+v", updated)
	}

	// 确认运行代保持不变（原地热切换，无重建队列或重启）。
	afterSnap, err := connection.Management(context.Background(), model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil || afterSnap.Generation != initialGen {
		t.Fatalf("日志热更新不应重启运行代: before=%s after=%s err=%v", initialGen, afterSnap.Generation, err)
	}

	// 确认新目录 displaykvmd.log 能立即记录 debug 日志。
	logMgr.Logger().Debug("hot-reconfigured-debug-event", "token", "secret-should-redact")
	rawLog, err := os.ReadFile(filepath.Join(dir2, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("读取新目录 displaykvmd.log 失败: %v", err)
	}
	if !strings.Contains(string(rawLog), "hot-reconfigured-debug-event") {
		t.Fatalf("新目录日志未写入热切换后的 debug 记录: %s", string(rawLog))
	}
	if strings.Contains(string(rawLog), "secret-should-redact") {
		t.Fatalf("日志未脱敏敏感 token: %s", string(rawLog))
	}

	// 确认磁盘 settings.json 已更新且保留原有配置与桌面偏好。
	persistedSnap, err := externalStore.ReadFile(m.opts.settingsPath)
	if err != nil {
		t.Fatalf("读取落盘 settings.json 失败: %v", err)
	}
	if persistedSnap.Document.Logging.Dir != dir2 || persistedSnap.Document.Logging.Level != "debug" || persistedSnap.Document.Logging.MaxSizeMB != 25 || persistedSnap.Document.Logging.AutoClean || persistedSnap.Document.Logging.RetentionDays != 3 {
		t.Fatalf("落盘 logging 分区不一致: %+v", persistedSnap.Document.Logging)
	}
	if persistedSnap.Document.Desktop.Language != "en" || len(persistedSnap.Document.Schedules) != len(wanted.Schedules) {
		t.Fatalf("更新 logging 破坏了其他配置分区: %+v", persistedSnap.Document)
	}

	// 3. 并发调用 UpdateLogging 在 -race 下串行安全。
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		level := "info"
		if i%2 == 0 {
			level = "debug"
		}
		go func(lvl string) {
			defer wg.Done()
			_, callErr := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
				Dir:           dir2,
				Level:         lvl,
				MaxSizeMB:     20,
				AutoClean:     true,
				RetentionDays: 5,
			})
			if callErr != nil {
				errs <- callErr
			}
		}(level)
	}
	wg.Wait()
	close(errs)
	for callErr := range errs {
		t.Fatalf("并发 UpdateLogging 出错: %v", callErr)
	}

	// 4. 立即清理仅删除受控白名单归档（displaykvmd / desktop），绝不误删活跃日志或无关文件。
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	daemonArchive := filepath.Join(dir2, "displaykvmd-20200101-010203.log")
	desktopArchive := filepath.Join(dir2, "desktop-20200101-010203.log")
	unrelatedFile := filepath.Join(dir2, "unrelated-20200101-010203.log")
	userNotes := filepath.Join(dir2, "notes.txt")
	desktopActive := filepath.Join(dir2, "desktop.log")
	for _, p := range []string{daemonArchive, desktopArchive, unrelatedFile, userNotes, desktopActive} {
		if err := os.WriteFile(p, []byte("sample-log-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	cleanRes, err := connection.CleanLogs(context.Background(), nil)
	if err != nil {
		t.Fatalf("CleanLogs 失败: %v", err)
	}
	if cleanRes.RemovedFiles != 2 || cleanRes.Dir != dir2 || cleanRes.FreedBytes != int64(2*len("sample-log-data")) {
		t.Fatalf("CleanLogs 统计异常: %+v", cleanRes)
	}
	for _, shouldGone := range []string{daemonArchive, desktopArchive} {
		if _, err := os.Stat(shouldGone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("受控过期归档未被清理: %s", shouldGone)
		}
	}
	for _, shouldKeep := range []string{filepath.Join(dir2, "displaykvmd.log"), desktopActive, unrelatedFile, userNotes} {
		if _, err := os.Stat(shouldKeep); err != nil {
			t.Fatalf("活跃日志或无关文件被误删: %s (%v)", shouldKeep, err)
		}
	}
}

func TestDaemonLoggingUpdateRollsBackOnPersistFailure(t *testing.T) {
	m, wanted, root := unifiedRuntimeFixture(t)
	dir1 := filepath.Join(root, "logs-origin")
	dir2 := filepath.Join(root, "logs-rollback")
	wanted.Logging = settings.LoggingSettings{
		Dir:           dir1,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	managementSetDocument(t, m, wanted)

	logMgr, err := logging.New(wanted.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer logMgr.Close()
	m.logManager = logMgr

	// 模拟磁盘落盘失败，验证 logManager 自动回滚至 dir1 + warn。
	m.saveSettings = func(context.Context, settings.Document, settings.Revision) (settings.SaveResult, error) {
		return settings.SaveResult{Saved: known(false)}, model.NewError(model.CodeIO, "模拟磁盘写入失败", nil)
	}

	connection, _ := managementStart(t, m, wanted.Configuration, wanted.Rules, root)
	if _, err := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Dir:           dir2,
		Level:         "debug",
		MaxSizeMB:     20,
		AutoClean:     false,
		RetentionDays: 1,
	}); err == nil {
		t.Fatal("磁盘保存失败时 UpdateLogging 必须返回错误")
	}

	if got := logMgr.EffectiveConfig(); got.Dir != dir1 || got.Level != logging.LevelWarn {
		t.Fatalf("保存失败后 logManager 未回滚至原配置: got=%+v", got)
	}

	// 若目标目录实为普通文件，必须在落盘前被拒绝。
	blockingFile := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Dir:           blockingFile,
		Level:         "info",
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}); err == nil {
		t.Fatal("目标路径为普通文件时必须拒绝切换")
	}
}

func TestDaemonBootstrapAndLoadedLoggingFallback(t *testing.T) {
	// 启动兜底初始化 -> 加载自定义配置后热切换 -> 无需 stdout/stderr 即可落盘 displaykvmd.log。
	mgr, cleanup := initBootstrapLogging("displaykvmd")
	defer func() {
		cleanup()
		if mgr != nil {
			_ = mgr.Close()
		}
	}()
	if mgr == nil {
		t.Fatal("兜底日志管理器初始化失败")
	}
	if mgr.EffectiveConfig().Dir != logging.DefaultDir() || mgr.EffectiveConfig().Level != logging.LevelWarn {
		t.Fatalf("兜底配置不符合默认临时目录+warn策略: %+v", mgr.EffectiveConfig())
	}

	targetDir := filepath.Join(t.TempDir(), "daemon-run-logs")
	loadedCfg := settings.LoggingSettings{
		Dir:           targetDir,
		Level:         logging.LevelInfo,
		MaxSizeMB:     15,
		AutoClean:     true,
		RetentionDays: 7,
	}
	mgr = applyLoadedLogging(mgr, loadedCfg, "displaykvmd")
	mgr.Logger().Info("daemon-detached-bootstrap-ok")

	data, err := os.ReadFile(filepath.Join(targetDir, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("读取热切换后的 displaykvmd.log 失败: %v", err)
	}
	if !strings.Contains(string(data), "daemon-detached-bootstrap-ok") {
		t.Fatalf("未在 displaykvmd.log 中找到预期日志: %s", string(data))
	}
}

func TestDaemonPrepareConfigConcurrentWithUpdateLoggingRace(t *testing.T) {
	m, wanted, root := unifiedRuntimeFixture(t)
	logDir := filepath.Join(root, "logs-race")
	wanted.Logging = settings.LoggingSettings{
		Dir:           logDir,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	managementSetDocument(t, m, wanted)

	logMgr, err := logging.New(wanted.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatalf("初始化日志管理器失败: %v", err)
	}
	defer logMgr.Close()
	m.logManager = logMgr

	connection, snapshot := managementStart(t, m, wanted.Configuration, wanted.Rules, root)
	encodedCfg, err := encodeManagedConfig(wanted.Configuration)
	if err != nil {
		t.Fatalf("序列化配置失败: %v", err)
	}

	const iterations = 10
	var wg sync.WaitGroup
	errs := make(chan error, iterations*4)

	// 并发触发 ManagementPrepareConfig（读 m.settingsSnapshot.Document）与 UpdateLogging（写 m.settingsSnapshot），
	// 在 -race 下验证两者严格共用 m.settingsMu，不存在数据竞争。
	for worker := 0; worker < 2; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				commitID, cidErr := client.NewCommitID(snapshot.Generation)
				if cidErr != nil {
					errs <- fmt.Errorf("prepare worker=%d iter=%d commitID: %w", id, i, cidErr)
					return
				}
				if _, callErr := connection.Management(context.Background(), model.ManagementRequest{
					Action:             model.ManagementPrepareConfig,
					ExpectedGeneration: snapshot.Generation,
					CommitID:           commitID,
					Data:               encodedCfg,
				}); callErr != nil {
					errs <- fmt.Errorf("prepare worker=%d iter=%d: %w", id, i, callErr)
					return
				}
			}
		}(worker)
	}
	for worker := 0; worker < 2; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				lvl := "info"
				if (id+i)%2 == 0 {
					lvl = "debug"
				}
				if _, callErr := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
					Dir:           logDir,
					Level:         lvl,
					MaxSizeMB:     10 + (i % 5),
					AutoClean:     i%2 == 0,
					RetentionDays: 7,
				}); callErr != nil {
					errs <- fmt.Errorf("updateLogging worker=%d iter=%d: %w", id, i, callErr)
					return
				}
			}
		}(worker)
	}

	wg.Wait()
	close(errs)
	for callErr := range errs {
		t.Fatalf("并发 PrepareConfig 与 UpdateLogging 失败: %v", callErr)
	}
}

func TestRuntimeManagerCloseLoggingClosesDynamicallyCreatedManager(t *testing.T) {
	m, wanted, root := unifiedRuntimeFixture(t)
	logDir := filepath.Join(root, "logs-dynamic")
	managementSetDocument(t, m, wanted)
	// 模拟启动阶段日志初始化失败（manager.logManager 为 nil），由运行期 updateLogging 动态创建。
	m.logManager = nil

	connection, _ := managementStart(t, m, wanted.Configuration, wanted.Rules, root)
	if _, err := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Dir:           logDir,
		Level:         "info",
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}); err != nil {
		t.Fatalf("动态创建 logManager 的 UpdateLogging 失败: %v", err)
	}

	m.settingsMu.Lock()
	created := m.logManager
	m.settingsMu.Unlock()
	if created == nil {
		t.Fatal("UpdateLogging 后 manager.logManager 应已被创建")
	}

	m.closeLogging()

	m.settingsMu.Lock()
	after := m.logManager
	m.settingsMu.Unlock()
	if after != nil {
		t.Fatal("closeLogging 后 manager.logManager 应置空")
	}
	if err := created.Reconfigure(logging.DefaultConfig()); !errors.Is(err, logging.ErrClosed) {
		t.Fatalf("closeLogging 未实际关闭运行期新建的 logManager: got=%v want=%v", err, logging.ErrClosed)
	}
}

func TestDaemonLoggingErrorClassificationAndRequireJSONFields(t *testing.T) {
	// 1. classifyLoggingError 哨兵错误映射与既有公共错误透传。
	cases := []struct {
		name     string
		err      error
		wantCode model.ErrorCode
		wantMsg  string
	}{
		{
			name:     "unsafe_path",
			err:      fmt.Errorf("wrap: %w", logging.ErrUnsafePath),
			wantCode: model.CodePermissionDenied,
			wantMsg:  "固定脱敏消息",
		},
		{
			name:     "os_permission",
			err:      fmt.Errorf("wrap: %w", os.ErrPermission),
			wantCode: model.CodePermissionDenied,
			wantMsg:  "固定脱敏消息",
		},
		{
			name:     "invalid_config",
			err:      fmt.Errorf("wrap: %w", logging.ErrInvalidConfig),
			wantCode: model.CodeInvalidConfig,
			wantMsg:  "固定脱敏消息",
		},
		{
			name:     "existing_model_error",
			err:      model.NewError(model.CodeBackendUnavailable, "既有公共错误", nil),
			wantCode: model.CodeBackendUnavailable,
			wantMsg:  "既有公共错误",
		},
		{
			name:     "fallback_io",
			err:      errors.New("disk full"),
			wantCode: model.CodeIO,
			wantMsg:  "固定脱敏消息",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLoggingError("固定脱敏消息", tc.err)
			if model.CodeOf(got) != tc.wantCode {
				t.Fatalf("code=%s want=%s err=%v", model.CodeOf(got), tc.wantCode, got)
			}
			var modelErr *model.Error
			if !errors.As(got, &modelErr) || modelErr.Message != tc.wantMsg {
				t.Fatalf("message=%v want=%s", got, tc.wantMsg)
			}
		})
	}

	// 2. requireJSONFields 单次解码与 requireJSONField 薄包装正负向用例。
	if err := requireJSONFields(json.RawMessage(`{"dir":"","level":"warn","max_size_mb":1,"auto_clean":false,"retention_days":0}`), "dir", "level", "max_size_mb", "auto_clean", "retention_days"); err != nil {
		t.Fatalf("合法零值字段应通过校验: %v", err)
	}
	for _, bad := range []struct {
		name      string
		raw       string
		fields    []string
		wantField string
	}{
		{name: "missing_field", raw: `{"dir":"","level":"warn"}`, fields: []string{"dir", "level", "auto_clean"}, wantField: "auto_clean"},
		{name: "null_field", raw: `{"dir":"","level":null}`, fields: []string{"dir", "level"}, wantField: "level"},
		{name: "invalid_json", raw: `{not-json`, fields: []string{"dir", "level"}, wantField: "data"},
		{name: "array_json", raw: `["dir"]`, fields: []string{"dir", "level"}, wantField: "data"},
		{name: "single_wrapper_invalid", raw: `{not-json`, fields: []string{"value"}, wantField: "value"},
	} {
		t.Run("requireJSONFields/"+bad.name, func(t *testing.T) {
			var err error
			if len(bad.fields) == 1 {
				err = requireJSONField(json.RawMessage(bad.raw), bad.fields[0])
			} else {
				err = requireJSONFields(json.RawMessage(bad.raw), bad.fields...)
			}
			if model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("code=%s want=%s err=%v", model.CodeOf(err), model.CodeInvalidRequest, err)
			}
			var modelErr *model.Error
			if !errors.As(err, &modelErr) || modelErr.Field != bad.wantField {
				t.Fatalf("field=%+v want=%s", err, bad.wantField)
			}
		})
	}

	// 3. IPC 端到端验证：符号链接与 0777 弱权限目录返回 CodePermissionDenied，缺字段/null 返回 CodeInvalidRequest。
	m, wanted, root := unifiedRuntimeFixture(t)
	safeDir := filepath.Join(root, "logs-safe")
	wanted.Logging = settings.LoggingSettings{
		Dir:           safeDir,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	managementSetDocument(t, m, wanted)

	logMgr, err := logging.New(wanted.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatalf("初始化日志管理器失败: %v", err)
	}
	defer logMgr.Close()
	m.logManager = logMgr

	connection, _ := managementStart(t, m, wanted.Configuration, wanted.Rules, root)

	// 缺字段、null 字段与非对象 JSON 在 UpdateLogging 入口即拒绝（合法 JSON 才可通过客户端序列化发出）。
	for _, raw := range []string{
		`{"dir":"","level":"warn","max_size_mb":10,"retention_days":7}`,
		`{"dir":"","level":"warn","max_size_mb":10,"auto_clean":null,"retention_days":7}`,
		`["dir"]`,
		`{}`,
	} {
		_, callErr := connection.Management(context.Background(), model.ManagementRequest{
			Action: model.ManagementLoggingSet,
			Data:   json.RawMessage(raw),
		})
		if model.CodeOf(callErr) != model.CodeInvalidRequest {
			t.Fatalf("payload=%s code=%s want=%s err=%v", raw, model.CodeOf(callErr), model.CodeInvalidRequest, callErr)
		}
	}

	// 符号链接目录拒绝并返回 CodePermissionDenied。
	t.Run("symlink_rejected", func(t *testing.T) {
		realDir := filepath.Join(root, "logs-real")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(root, "logs-symlink")
		if err := os.Symlink(realDir, symDir); err != nil {
			// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
			if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
				(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
				t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
			}
			t.Fatalf("创建符号链接失败: %v", err)
		}
		_, symErr := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
			Dir:           symDir,
			Level:         "warn",
			MaxSizeMB:     10,
			AutoClean:     true,
			RetentionDays: 7,
		})
		if model.CodeOf(symErr) != model.CodePermissionDenied {
			t.Fatalf("symlink UpdateLogging code=%s want=%s err=%v", model.CodeOf(symErr), model.CodePermissionDenied, symErr)
		}
	})

	// 0777 弱权限目录拒绝并返回 CodePermissionDenied（UpdateLogging 与 CleanLogs）。
	// Windows 不使用 POSIX 0777 权限模型（os.Geteuid 恒为 -1 且 chmod 无法构造 POSIX 弱权限），仅在非 root Unix 上校验。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		weakDir := filepath.Join(root, "logs-weak")
		if err := os.MkdirAll(weakDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(weakDir, 0o777); err != nil {
			t.Fatal(err)
		}
		_, weakErr := connection.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
			Dir:           weakDir,
			Level:         "warn",
			MaxSizeMB:     10,
			AutoClean:     true,
			RetentionDays: 7,
		})
		if model.CodeOf(weakErr) != model.CodePermissionDenied {
			t.Fatalf("0777 UpdateLogging code=%s want=%s err=%v", model.CodeOf(weakErr), model.CodePermissionDenied, weakErr)
		}

		// 将当前生效目录改为 0777 后，CleanLogs 同样返回 CodePermissionDenied。
		if err := os.Chmod(safeDir, 0o777); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(safeDir, 0o700)
		_, cleanErr := connection.CleanLogs(context.Background(), nil)
		if model.CodeOf(cleanErr) != model.CodePermissionDenied {
			t.Fatalf("0777 CleanLogs code=%s want=%s err=%v", model.CodeOf(cleanErr), model.CodePermissionDenied, cleanErr)
		}
	}
}
