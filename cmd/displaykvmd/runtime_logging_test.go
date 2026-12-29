package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type lockedLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func installRuntimeLogCapture(t *testing.T, level slog.Level) *lockedLogBuf {
	t.Helper()
	buf := &lockedLogBuf{}
	handler := logging.NewRedactHandler(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestRuntimeHotReloadAndVCPLoggingLevels(t *testing.T) {
	m, wanted, root := unifiedRuntimeFixture(t)
	managementSetDocument(t, m, wanted)

	buf := installRuntimeLogCapture(t, slog.LevelDebug)
	connection, snapshot := managementStart(t, m, wanted.Configuration, wanted.Rules, root)

	// Prepare + Apply config hot-reload to verify structured INFO reload logs.
	updatedCfg := wanted.Configuration
	updatedCfg.Targets[0].Name = "Updated Target Name"
	rawCfg, err := encodeManagedConfig(updatedCfg)
	if err != nil {
		t.Fatal(err)
	}
	commitID, err := client.NewCommitID(snapshot.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementPrepareConfig,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Data:               rawCfg,
	}); err != nil {
		t.Fatalf("prepare config failed: %v", err)
	}
	if _, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
	}); err != nil {
		t.Fatalf("apply config failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var newGen model.RuntimeGeneration
	for time.Now().Before(deadline) {
		resp, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: commitID,
		})
		if err == nil && resp.Commit != nil && resp.Commit.Phase == model.CommitApplied {
			newGen = resp.Commit.EffectiveGeneration
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if newGen == "" || newGen == snapshot.Generation {
		t.Fatalf("expected hot-reload to publish new generation, old=%q new=%q", snapshot.Generation, newGen)
	}

	// Verify VCP get error logs at WARN (fake backend does not implement VCPController).
	rawVCP, _ := json.Marshal(model.VCPReadRequest{DisplayID: "main", Code: model.VCPBrightness})
	if _, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementVCPGet,
		ExpectedGeneration: newGen,
		Data:               rawVCP,
	}); err == nil {
		t.Fatal("expected VCP get error on non-VCP stub backend")
	}

	out := buf.String()
	for _, want := range []string{
		`"level":"INFO"`,
		`"commit_id":"` + string(commitID) + `"`,
		`"from_generation":"` + string(snapshot.Generation) + `"`,
		`"to_generation":"` + string(newGen) + `"`,
		`"level":"WARN"`,
		`"vcp_code":"0x10"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected runtime log to contain %s, got:\n%s", want, out)
		}
	}
}

func TestLoggingRollbackFailureEmitsStructuredWarning(t *testing.T) {
	t.Run("update_logging", func(t *testing.T) {
		m, doc, root := unifiedRuntimeFixture(t)
		prevDir := filepath.Join(root, "logs-prev")
		nextDir := filepath.Join(root, "logs-next")
		doc.Logging = settings.LoggingSettings{
			Dir:           prevDir,
			Level:         logging.LevelInfo,
			MaxSizeMB:     10,
			AutoClean:     false,
			RetentionDays: 7,
		}
		managementSetDocument(t, m, doc)

		logMgr, err := logging.New(doc.Logging.ToLoggingConfig("displaykvmd"))
		if err != nil {
			t.Fatal(err)
		}
		defer logMgr.Close()
		m.settingsMu.Lock()
		m.logManager = logMgr
		m.settingsMu.Unlock()

		// 模拟落盘失败且旧日志目录已变为普通文件，强制触发回滚 Reconfigure 失败。
		m.saveSettings = func(context.Context, settings.Document, settings.Revision) (settings.SaveResult, error) {
			if rmErr := os.RemoveAll(prevDir); rmErr != nil {
				return settings.SaveResult{Saved: known(false)}, rmErr
			}
			if writeErr := os.WriteFile(prevDir, []byte("blocker"), 0o600); writeErr != nil {
				return settings.SaveResult{Saved: known(false)}, writeErr
			}
			return settings.SaveResult{Saved: known(false)}, model.NewError(model.CodeIO, "模拟保存失败", nil)
		}

		buf := installRuntimeLogCapture(t, slog.LevelWarn)
		raw, err := json.Marshal(model.ManagementLoggingConfig{
			Dir:           nextDir,
			Level:         logging.LevelDebug,
			MaxSizeMB:     10,
			AutoClean:     false,
			RetentionDays: 7,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.updateLogging(context.Background(), raw); err == nil {
			t.Fatal("预期 updateLogging 在保存失败时返回错误")
		}

		out := buf.String()
		for _, want := range []string{
			`"level":"WARN"`,
			`配置保存失败后回滚后台日志策略失败`,
			`"action":"update_logging"`,
			`"target_dir":`,
			`"rollback_dir":`,
			`"error":`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("updateLogging 回滚失败告警缺少 %s，实际日志:\n%s", want, out)
			}
		}
	})

	t.Run("history_rollback", func(t *testing.T) {
		m, doc, root := unifiedRuntimeFixture(t)
		prevDir := filepath.Join(root, "hist-logs-prev")
		targetDir := filepath.Join(root, "hist-logs-target")
		doc.Logging = settings.LoggingSettings{
			Dir:           prevDir,
			Level:         logging.LevelInfo,
			MaxSizeMB:     10,
			AutoClean:     false,
			RetentionDays: 7,
		}
		managementSetDocument(t, m, doc)

		logMgr, err := logging.New(doc.Logging.ToLoggingConfig("displaykvmd"))
		if err != nil {
			t.Fatal(err)
		}
		defer logMgr.Close()
		m.settingsMu.Lock()
		m.logManager = logMgr
		m.settingsMu.Unlock()

		m.saveSettings = func(context.Context, settings.Document, settings.Revision) (settings.SaveResult, error) {
			if rmErr := os.RemoveAll(prevDir); rmErr != nil {
				return settings.SaveResult{Saved: known(false)}, rmErr
			}
			if writeErr := os.WriteFile(prevDir, []byte("blocker"), 0o600); writeErr != nil {
				return settings.SaveResult{Saved: known(false)}, writeErr
			}
			return settings.SaveResult{Saved: known(false)}, model.NewError(model.CodeIO, "模拟历史回退落盘失败", nil)
		}

		targetDoc := doc
		targetDoc.Logging.Dir = targetDir
		commit := &managedCommit{
			status: model.CommitStatus{Kind: model.ManagementHistoryUndo},
			doc:    &targetDoc,
			isUndo: true,
		}

		buf := installRuntimeLogCapture(t, slog.LevelWarn)
		res := m.persistHistoryRollback(context.Background(), commit)
		if res.err == nil {
			t.Fatal("预期 persistHistoryRollback 返回保存失败错误")
		}

		out := buf.String()
		for _, want := range []string{
			`"level":"WARN"`,
			`配置保存失败后回滚后台日志策略失败`,
			`"action":"history_undo"`,
			`"target_dir":`,
			`"rollback_dir":`,
			`"error":`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("persistHistoryRollback 回滚失败告警缺少 %s，实际日志:\n%s", want, out)
			}
		}
	})
}
