package model

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestManagementUpdateRequestValidation(t *testing.T) {
	absDir := filepath.Join(t.TempDir(), "DisplayKVM")
	validGet, _ := json.Marshal(ManagementUpdateGetRequest{DesktopInstallDir: absDir})
	validTrigger, _ := json.Marshal(ManagementUpdateTriggerRequest{
		Mode:              UpdateTriggerModeStageInstall,
		Force:             true,
		DesktopInstallDir: absDir,
	})

	cases := []struct {
		name    string
		req     ManagementRequest
		wantErr bool
	}{
		{
			name: "update_get空负载放行",
			req:  ManagementRequest{Action: ManagementUpdateGet},
		},
		{
			name: "update_get字面null放行",
			req:  ManagementRequest{Action: ManagementUpdateGet, Data: json.RawMessage("null")},
		},
		{
			name: "update_get合法绝对路径放行",
			req:  ManagementRequest{Action: ManagementUpdateGet, Data: validGet},
		},
		{
			name:    "update_get相对路径拒绝",
			req:     ManagementRequest{Action: ManagementUpdateGet, Data: json.RawMessage(`{"desktop_install_dir":"relative/dir"}`)},
			wantErr: true,
		},
		{
			name:    "update_get未知字段拒绝",
			req:     ManagementRequest{Action: ManagementUpdateGet, Data: json.RawMessage(`{"unknown":1}`)},
			wantErr: true,
		},
		{
			name:    "update_get附带Confirmed拒绝",
			req:     ManagementRequest{Action: ManagementUpdateGet, Confirmed: true},
			wantErr: true,
		},
		{
			name: "update_trigger合法请求放行",
			req:  ManagementRequest{Action: ManagementUpdateTrigger, Data: validTrigger},
		},
		{
			name:    "update_trigger空负载拒绝",
			req:     ManagementRequest{Action: ManagementUpdateTrigger},
			wantErr: true,
		},
		{
			name:    "update_trigger非法mode拒绝",
			req:     ManagementRequest{Action: ManagementUpdateTrigger, Data: json.RawMessage(`{"mode":"apply_now"}`)},
			wantErr: true,
		},
		{
			name:    "update_trigger相对路径拒绝",
			req:     ManagementRequest{Action: ManagementUpdateTrigger, Data: json.RawMessage(`{"mode":"check_only","desktop_install_dir":"rel"}`)},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("期望校验失败，实际通过: %+v", tc.req)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("期望校验通过，实际失败: %v", err)
			}
		})
	}
}

func TestManagementUpdateSettingsPatchAndStatusValidation(t *testing.T) {
	days7 := 7
	days3 := 3
	autoFalse := false

	if err := (ManagementSettingsUpdateRequest{Update: &ManagementUpdateSettingsPatch{AutoCheck: &autoFalse, CheckIntervalDays: &days7}}).Validate(); err != nil {
		t.Fatalf("合法 update 补丁应通过: %v", err)
	}
	if err := (ManagementSettingsUpdateRequest{Update: &ManagementUpdateSettingsPatch{}}).Validate(); err == nil {
		t.Fatal("空 update 补丁应被拒绝")
	}
	if err := (ManagementSettingsUpdateRequest{Update: &ManagementUpdateSettingsPatch{CheckIntervalDays: &days3}}).Validate(); err == nil {
		t.Fatal("非法周期 3 天应被拒绝")
	}

	okStatus := ManagementUpdateStatusData{
		DaemonVersion:        "v26.01.01",
		UpdaterSchemaVersion: 1,
		SettingsPath:         filepath.Join(t.TempDir(), "settings.json"),
		Topology:             "core-only",
		TrustedKeyIDs:        []string{},
		BusyForRestart:       true,
		BusyReason:           "applying_commit",
		TriggerSeq:           3,
		CompletedTriggerSeq:  2,
		LastTriggerErrorCode: "lock_busy",
		LastTriggerError:     "更新锁已被其他进程占用",
		Config:               ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
		State:                ManagementUpdateState{SchemaVersion: 1, Status: "idle"},
	}
	if err := okStatus.Validate(); err != nil {
		t.Fatalf("合法状态载荷应通过: %v", err)
	}
	badSeq := okStatus
	badSeq.CompletedTriggerSeq = 4
	if err := badSeq.Validate(); err == nil {
		t.Fatal("CompletedTriggerSeq > TriggerSeq 应被拒绝")
	}
	badPath := okStatus
	badPath.SettingsPath = "/tmp/bad\nsettings.json"
	if err := badPath.Validate(); err == nil {
		t.Fatal("包含控制字符的 SettingsPath 应被拒绝")
	}
	badBusy := okStatus
	badBusy.BusyReason = ""
	if err := badBusy.Validate(); err == nil {
		t.Fatal("BusyForRestart=true 且缺少 BusyReason 应被拒绝")
	}
	badIdle := okStatus
	badIdle.BusyForRestart = false
	if err := badIdle.Validate(); err == nil {
		t.Fatal("BusyForRestart=false 且携带 BusyReason 应被拒绝")
	}
}
