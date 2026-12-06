package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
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
