package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type statelessUpdateClientStub struct {
	lastReq model.ManagementRequest
	resp    model.ManagementResponse
	err     error
	calls   int
}

func (c *statelessUpdateClientStub) Configuration() (config.Config, error) {
	return config.Config{Version: config.CurrentVersion}, nil
}

func (c *statelessUpdateClientStub) Enumerate(context.Context) ([]model.Device, error) {
	return nil, nil
}

func (c *statelessUpdateClientStub) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}

func (c *statelessUpdateClientStub) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.calls++
	c.lastReq = req
	return c.resp, c.err
}

func TestServiceUpdateIPC_IgnoresBusyAndPreservesMessageError(t *testing.T) {
	rawStatus, _ := json.Marshal(model.ManagementUpdateStatusData{
		DaemonVersion:        "v26.01.01",
		UpdaterSchemaVersion: 1,
		Topology:             "macos-app",
		TrustedKeyIDs:        []string{"prod-1"},
		BusyForRestart:       true,
		BusyReason:           "active_preview",
		Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
		State:                model.ManagementUpdateState{SchemaVersion: 1, Status: "available", TargetVersion: "v26.02.01"},
	})
	stub := &statelessUpdateClientStub{
		resp: model.ManagementResponse{Generation: "run-1", Data: rawStatus},
	}

	svc := New(func() (Client, error) { return stub, nil })
	defer svc.Close()

	// 即使 s.busy == true 且存在既有 s.messageError，UpdateGet/UpdateTrigger 仍须穿透且零污染。
	origErr := errors.New("keep-existing-error")
	svc.mu.Lock()
	svc.busy = true
	svc.messageError = origErr
	svc.mu.Unlock()

	dir := filepath.Join(t.TempDir(), "DisplayKVM")
	got, err := svc.UpdateGet(context.Background(), dir)
	if err != nil {
		t.Fatalf("s.busy=true 时 UpdateGet 不应被阻断: %v", err)
	}
	if got.DaemonVersion != "v26.01.01" || !got.BusyForRestart || got.BusyReason != "active_preview" {
		t.Fatalf("UpdateGet 返回内容不符: %+v", got)
	}

	if _, err := svc.UpdateTrigger(context.Background(), model.ManagementUpdateTriggerRequest{
		Mode: model.UpdateTriggerModeCheckOnly, Force: true, DesktopInstallDir: dir,
	}); err != nil {
		t.Fatalf("s.busy=true 时 UpdateTrigger 不应被阻断: %v", err)
	}

	// 即使无状态调用报错，也不得改写 s.busy 或 s.messageError。
	stub.err = model.NewError(model.CodeDaemonUnavailable, "offline", nil)
	if _, err := svc.UpdateGet(context.Background(), ""); err == nil {
		t.Fatal("预期返回连接失败错误")
	}

	svc.mu.Lock()
	busyAfter, errAfter := svc.busy, svc.messageError
	svc.mu.Unlock()
	if !busyAfter || errAfter != origErr {
		t.Fatalf("UpdateGet/UpdateTrigger 污染了共享状态: busy=%v messageError=%v", busyAfter, errAfter)
	}
}
