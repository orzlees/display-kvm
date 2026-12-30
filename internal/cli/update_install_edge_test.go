package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

func TestUpdateInstall_NonReadyTerminalStatesMustNotReturnOK(t *testing.T) {
	t.Run("离线退避跳过留存available不得假成功", func(t *testing.T) {
		root := testRealDir(t)
		stateDir := filepath.Join(root, "update")
		cfgPath := filepath.Join(root, "settings.json")
		writeTestSettingsFile(t, cfgPath, settings.NewDocument())

		nextAllowed := fixedTime.Add(time.Hour)
		if err := update.WriteStateAtomic(stateDir, update.State{
			SchemaVersion:      update.StateSchemaVersion,
			Status:             update.StatusAvailable,
			TargetVersion:      "v99.0.0",
			NextAllowedCheckAt: &nextAllowed,
		}); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"update", "install", "--json"}, Options{
			Stdout:          &out,
			Stderr:          &errBuf,
			Connect:         func(string) (Client, error) { return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil) },
			NewSettings:     newTestSettingsStore(t, root),
			SettingsPath:    func() string { return cfgPath },
			UpdateStateDir:  func() (string, error) { return stateDir, nil },
			NewUpdateClient: func() (update.ReleaseFetcher, error) { return &stubReleaseFetcher{}, nil },
			Now:             func() time.Time { return fixedTime },
		})
		if code == ExitOK {
			t.Fatalf("退避跳过停留在 available 时绝不可返回 ExitOK，实际 out=%s", out.String())
		}
		env := decodeEnvelope(t, out.String())
		if string(env["ok"]) != "false" {
			t.Fatalf("envelope.ok 应为 false，实际 %s", out.String())
		}
		var data updateInstallData
		if err := json.Unmarshal(env["data"], &data); err != nil {
			t.Fatal(err)
		}
		if data.ReadyForRestart || data.State.Status != update.StatusAvailable {
			t.Fatalf("非就绪状态数据异常: %+v", data)
		}
	})

	t.Run("在线终态回退idle(canceled)不得假成功", func(t *testing.T) {
		stateDir := filepath.Join(testRealDir(t), "update")
		f := &fakeClient{
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				switch req.Action {
				case model.ManagementUpdateTrigger:
					return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
						DaemonVersion:        "v26.01.01",
						UpdaterSchemaVersion: 1,
						Topology:             string(update.TopologyCoreOnly),
						TrustedKeyIDs:        []string{"prod-2026-01"},
						Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
						State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusStaging), TargetVersion: "v99.0.0"},
					}), nil
				case model.ManagementUpdateGet:
					return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
						DaemonVersion:        "v26.01.01",
						UpdaterSchemaVersion: 1,
						Topology:             string(update.TopologyCoreOnly),
						TrustedKeyIDs:        []string{"prod-2026-01"},
						Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
						State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusIdle), Reason: "canceled"},
					}), nil
				default:
					t.Fatalf("未预期动作: %s", req.Action)
					return model.ManagementResponse{}, nil
				}
			},
		}

		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"update", "install", "--json"}, Options{
			Stdout:             &out,
			Stderr:             &errBuf,
			Connect:            func(string) (Client, error) { return f, nil },
			UpdateStateDir:     func() (string, error) { return stateDir, nil },
			UpdatePollInterval: 5 * time.Millisecond,
		})
		if code == ExitOK {
			t.Fatalf("在线终态回退 idle(canceled) 绝不可返回 ExitOK，实际 out=%s", out.String())
		}
		env := decodeEnvelope(t, out.String())
		if string(env["ok"]) != "false" {
			t.Fatalf("envelope.ok 应为 false，实际 %s", out.String())
		}
		var data updateInstallData
		if err := json.Unmarshal(env["data"], &data); err != nil {
			t.Fatal(err)
		}
		if data.ReadyForRestart || data.State.Status != update.StatusIdle {
			t.Fatalf("回退 idle 数据异常: %+v", data)
		}
	})
}

func TestUpdateConfigOnlineSave_ReadBackFailureMergesPatch(t *testing.T) {
	root := testRealDir(t)
	cfgPath := filepath.Join(root, "settings.json")
	stateDir := filepath.Join(root, "update")
	doc := settings.NewDocument()
	doc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: false, AutoInstall: false, IncludePrerelease: true, CheckIntervalDays: 7})
	writeTestSettingsFile(t, cfgPath, doc)

	f := &fakeClient{
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSettingsSet:
				raw, _ := json.Marshal(model.ManagementSettingsUpdateResult{HistoryMaxSteps: 10})
				return model.ManagementResponse{Generation: "run-cli", Data: raw}, nil
			case model.ManagementUpdateGet:
				return model.ManagementResponse{}, model.NewError(model.CodeDaemonUnavailable, "readback disconnect", nil)
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update", "config", "--interval-days", "15", "--json"}, Options{
		Stdout:         &out,
		Stderr:         &errBuf,
		Connect:        func(string) (Client, error) { return f, nil },
		NewSettings:    newTestSettingsStore(t, root),
		SettingsPath:   func() string { return cfgPath },
		UpdateStateDir: func() (string, error) { return stateDir, nil },
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("在线保存后回读失败仍应成功返回合并配置: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
	var saveData updateConfigSaveData
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &saveData); err != nil {
		t.Fatal(err)
	}
	want := settings.UpdateSettings{AutoCheck: false, AutoInstall: false, IncludePrerelease: true, CheckIntervalDays: 15}
	if saveData.Config != want {
		t.Fatalf("回读失败时应基于本地基线合并本次补丁，got=%+v want=%+v", saveData.Config, want)
	}
}
