package model

import (
	"path/filepath"
	"strings"
	"time"
)

const (
	ManagementUpdateGet     ManagementAction = "update_get"
	ManagementUpdateTrigger ManagementAction = "update_trigger"
)

const (
	UpdateTriggerModeCheckOnly    = "check_only"
	UpdateTriggerModeStageInstall = "stage_install"
)

// ManagementUpdateGetRequest 描述 update_get 管理动作的可选负载（桌面端可上报自身安装目录）。
type ManagementUpdateGetRequest struct {
	DesktopInstallDir string `json:"desktop_install_dir,omitempty"`
}

func (r ManagementUpdateGetRequest) Validate() error {
	return validateOptionalAbsDir("desktop_install_dir", r.DesktopInstallDir)
}

// ManagementUpdateTriggerRequest 描述 update_trigger 异步非阻塞触发请求。
type ManagementUpdateTriggerRequest struct {
	Mode              string `json:"mode"`
	Force             bool   `json:"force,omitempty"`
	DesktopInstallDir string `json:"desktop_install_dir,omitempty"`
}

func (r ManagementUpdateTriggerRequest) Validate() error {
	switch r.Mode {
	case UpdateTriggerModeCheckOnly, UpdateTriggerModeStageInstall:
	default:
		return invalid("mode", "更新触发模式只接受check_only或stage_install")
	}
	return validateOptionalAbsDir("desktop_install_dir", r.DesktopInstallDir)
}

// ManagementUpdateSettingsPatch 描述 settings_set 请求中针对 update 分区的局部补丁。
type ManagementUpdateSettingsPatch struct {
	AutoCheck         *bool `json:"auto_check,omitempty"`
	AutoInstall       *bool `json:"auto_install,omitempty"`
	IncludePrerelease *bool `json:"include_prerelease,omitempty"`
	CheckIntervalDays *int  `json:"check_interval_days,omitempty"`
}

func (p ManagementUpdateSettingsPatch) Validate() error {
	if p.AutoCheck == nil && p.AutoInstall == nil && p.IncludePrerelease == nil && p.CheckIntervalDays == nil {
		return invalid("update", "更新设置补丁至少需要指定一个字段")
	}
	if p.CheckIntervalDays != nil {
		switch *p.CheckIntervalDays {
		case 1, 7, 15:
		default:
			return invalid("update.check_interval_days", "更新检查间隔天数仅支持1、7或15")
		}
	}
	return nil
}

// ManagementUpdateConfig 与 settings.UpdateSettings 保持 JSON 同形，避免 internal/model 反向依赖 internal/settings。
type ManagementUpdateConfig struct {
	AutoCheck         bool `json:"auto_check"`
	AutoInstall       bool `json:"auto_install"`
	IncludePrerelease bool `json:"include_prerelease"`
	CheckIntervalDays int  `json:"check_interval_days"`
}

func (c ManagementUpdateConfig) Validate() error {
	switch c.CheckIntervalDays {
	case 1, 7, 15:
		return nil
	default:
		return invalid("config.check_interval_days", "更新检查间隔天数仅支持1、7或15")
	}
}

// ManagementUpdateHolder 与 update.HolderLease 保持 JSON 同形。
type ManagementUpdateHolder struct {
	PID               int    `json:"pid"`
	StartedAtUnixNano int64  `json:"started_at_unix_nano"`
	Role              string `json:"role"`
}

// ManagementUpdateState 与 update.State 保持 JSON 同形，避免 internal/model 反向依赖 internal/update。
type ManagementUpdateState struct {
	SchemaVersion         int                     `json:"schema_version"`
	Status                string                  `json:"status"`
	Reason                string                  `json:"reason,omitempty"`
	DiagnosticCode        string                  `json:"diagnostic_code,omitempty"`
	Topology              string                  `json:"topology,omitempty"`
	InstallDir            string                  `json:"install_dir,omitempty"`
	LastDesktopInstallDir string                  `json:"last_desktop_install_dir,omitempty"`
	ETag                  string                  `json:"etag,omitempty"`
	ETagIncludePrerelease bool                    `json:"etag_include_prerelease,omitempty"`
	LastCheckedAt         *time.Time              `json:"last_checked_at,omitempty"`
	NextAllowedCheckAt    *time.Time              `json:"next_allowed_check_at,omitempty"`
	TargetVersion         string                  `json:"target_version,omitempty"`
	TargetPrerelease      bool                    `json:"target_prerelease,omitempty"`
	PublishedAt           string                  `json:"published_at,omitempty"`
	ReleaseURL            string                  `json:"release_url,omitempty"`
	ReleaseNotes          string                  `json:"release_notes,omitempty"`
	AssetNames            []string                `json:"asset_names,omitempty"`
	StagedDir             string                  `json:"staged_dir,omitempty"`
	StagedMetaSHA256      string                  `json:"staged_meta_sha256,omitempty"`
	Holder                *ManagementUpdateHolder `json:"holder,omitempty"`
	LastErrorCode         string                  `json:"last_error_code,omitempty"`
	LastErrorMessage      string                  `json:"last_error_message,omitempty"`
	LastErrorAt           *time.Time              `json:"last_error_at,omitempty"`
}

// ManagementUpdateStatusData 为 update_get 与 update_trigger 的统一响应载荷。
type ManagementUpdateStatusData struct {
	DaemonVersion        string                 `json:"daemon_version"`
	DaemonCommit         string                 `json:"daemon_commit,omitempty"`
	UpdaterSchemaVersion int                    `json:"updater_schema_version"`
	SettingsPath         string                 `json:"settings_path,omitempty"`
	Topology             string                 `json:"topology"`
	TrustedKeyIDs        []string               `json:"trusted_key_ids"`
	BusyForRestart       bool                   `json:"busy_for_restart"`
	BusyReason           string                 `json:"busy_reason,omitempty"`
	TriggerSeq           uint64                 `json:"trigger_seq,omitempty"`
	CompletedTriggerSeq  uint64                 `json:"completed_trigger_seq,omitempty"`
	LastTriggerErrorCode string                 `json:"last_trigger_error_code,omitempty"`
	LastTriggerError     string                 `json:"last_trigger_error,omitempty"`
	Config               ManagementUpdateConfig `json:"config"`
	State                ManagementUpdateState  `json:"state"`
}

func (d ManagementUpdateStatusData) Validate() error {
	if strings.TrimSpace(d.DaemonVersion) == "" {
		return invalid("daemon_version", "后台版本号不能为空")
	}
	if d.UpdaterSchemaVersion < 1 {
		return invalid("updater_schema_version", "更新模式版本无效")
	}
	if d.SettingsPath != "" && strings.ContainsAny(d.SettingsPath, "\x00\r\n") {
		return invalid("settings_path", "配置文件路径不能包含控制字符")
	}
	if d.CompletedTriggerSeq > d.TriggerSeq {
		return invalid("completed_trigger_seq", "已完成触发序号不能大于当前触发序号")
	}
	if err := d.Config.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(d.State.Status) == "" {
		return invalid("state.status", "更新状态不能为空")
	}
	if d.BusyForRestart && strings.TrimSpace(d.BusyReason) == "" {
		return invalid("busy_reason", "忙态阻止重启时必须说明忙态原因")
	}
	if !d.BusyForRestart && d.BusyReason != "" {
		return invalid("busy_reason", "非忙态响应不能附带忙态原因")
	}
	return nil
}

func validateOptionalAbsDir(field, value string) error {
	if value == "" {
		return nil
	}
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") || !filepath.IsAbs(value) {
		return invalid(field, "目录必须为有效绝对路径且不含控制字符或首尾空白")
	}
	return nil
}

func validateUpdateManagementRequest(r ManagementRequest) error {
	switch r.Action {
	case ManagementUpdateGet:
		if !hasManagementData(r.Data) {
			return nil
		}
		var req ManagementUpdateGetRequest
		if err := DecodeJSON(r.Data, &req); err != nil {
			return NewError(CodeInvalidRequest, "update_get负载格式无效", err)
		}
		return req.Validate()
	case ManagementUpdateTrigger:
		if !hasManagementData(r.Data) {
			return invalid("data", "update_trigger必须提供非空触发参数")
		}
		var req ManagementUpdateTriggerRequest
		if err := DecodeJSON(r.Data, &req); err != nil {
			return NewError(CodeInvalidRequest, "update_trigger负载格式无效", err)
		}
		return req.Validate()
	default:
		return nil
	}
}
