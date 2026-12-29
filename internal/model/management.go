package model

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

type RuntimeGeneration string
type ManagementAction string

const (
	ManagementSnapshotAction     ManagementAction = "snapshot"
	ManagementDiagnose           ManagementAction = "diagnose"
	ManagementCalibrationBegin   ManagementAction = "calibration_begin"
	ManagementTrialBegin         ManagementAction = "trial_begin"
	ManagementTrialStep          ManagementAction = "trial_step"
	ManagementTrialStop          ManagementAction = "trial_stop"
	ManagementPrepareConfig      ManagementAction = "prepare_config"
	ManagementPrepareRules       ManagementAction = "prepare_rules"
	ManagementPrepareCalibration ManagementAction = "prepare_calibration"
	ManagementApplyCommit        ManagementAction = "apply_commit"
	ManagementCommitStatus       ManagementAction = "commit_status"
	ManagementPreviewRules       ManagementAction = "preview_rules"
	ManagementRuleRecords        ManagementAction = "rule_records"
	ManagementSchedulesState     ManagementAction = "schedules_state"
	ManagementPrepareSchedules   ManagementAction = "prepare_schedules"
	ManagementPreviewStart       ManagementAction = "preview_start"
	ManagementPreviewStatus      ManagementAction = "preview_status"
	ManagementVCPGet             ManagementAction = "vcp_get"
	ManagementVCPSet             ManagementAction = "vcp_set"
	ManagementActionInputTest    ManagementAction = "input_test"
	ManagementActionShutdown     ManagementAction = "shutdown"
	ManagementLoggingGet         ManagementAction = "logging_get"
	ManagementLoggingSet         ManagementAction = "logging_set"
	ManagementLoggingClean       ManagementAction = "logging_clean"
	ManagementHistoryList        ManagementAction = "history_list"
	ManagementHistoryUndo        ManagementAction = "history_undo"
	ManagementHistoryRestore     ManagementAction = "history_restore"
	ManagementHistorySetConfig   ManagementAction = "history_set_config"
	ManagementSettingsSet        ManagementAction = "settings_set"
)

// Data的唯一线格式如下，所有字段由对应操作严格解码，不接受其他包裹层：
// diagnose: ManagementDiagnoseData；display_id与scheme_id都为空时调用InspectBackend，
// 响应Data为diagnostics.BackendDiagnostic（含本次完整Devices）；display_id非空时
// 响应Data为diagnostics.Diagnostic，scheme_id可空。响应Generation始终绑定该轮配置。
// calibration_begin: ManagementCalibrationBeginData（蛇形小写字段），后台转换为既有
// diagnostics.CalibrationRequest；Session.Evidence为diagnostics.CalibrationEvidence。
// trial_begin: ManagementTrialBeginData；Session.Progress为diagnostics.TrialProgress。
// trial_step/trial_stop: Data必须缺省，仅使用SessionID，step还须Confirmed=true。
// prepare_calibration: Data必须缺省，仅SessionID、CommitID、Confirmed=true。
// prepare_config: 完整config.Config对象；prepare_rules: 既有{version:1,rules:[...]}对象。
// preview_rules: ManagementPreviewRulesData（{event:Event}）；响应Data直接为
// []automation.Decision。rule_records无Data，响应Data直接为[]automation.Record。
// snapshot/apply_commit/commit_status无Data。所有Prepare的CommitID均须由客户端预生成；
// Prepare应答丢失仍只查询原ID，不能生成新ID重放保存。core client.NewCommitID提供生成入口。
// diagnostics既有结果使用其原生JSON字段（如Display、Candidates），不改写历史结果格式。
// Data保存既有配置、规则或诊断类型的JSON，避免底层模型反向依赖业务包。
// 各操作仍须在后台按唯一确定的结构严格解码，不能把RawMessage当作绕过验证的入口。
// schedules_state无Data且必须绑定已读运行代，响应Data为ManagementSchedulesData；
// prepare_schedules的Data是既有{version:1,schedules:[...]}文档，仍走原提交事务。
// 日程字段只通过新动作的Data传递，不扩展旧ManagementSnapshot：旧客户端严格拒绝
// 未知字段，直接给历史快照加字段会使原本可用的配置与规则页面无法解码。
// preview_start: ManagementPreviewStartData，仅允许已保存目标映射；Session.Kind为
// input_preview，Data为InputPreviewStatus。preview_status无Data，SessionID缺省查
// 当前运行代最近会话（含终态），没有会话则Session和Data均缺省。两个动作均校验
// ExpectedGeneration；启动请求的断开不会取消由后台轮次持有的预览和恢复责任。
// vcp_get: VCPReadRequest；响应Data为VCPResult（含Observation）。
// vcp_set: VCPWriteRequest（允许Value=0）；响应Data为VCPResult（含Value与SentAt）。
// input_test: ManagementInputTestRequest；响应Data为ManagementInputTestResponse。
// 三者均校验ExpectedGeneration，保证DisplayID绑定读取时的配置代次。
// shutdown: 无Data，不强制校验ExpectedGeneration，触发后台优雅停止并立即返回当前运行代ACK。
// logging_get: 无Data，不强制校验ExpectedGeneration，响应Data为ManagementLoggingState。
// logging_set: ManagementLoggingConfig（完整5字段），不强制校验ExpectedGeneration，由后台持有唯一
// settings.json写锁协同落盘并原地热切换日志参数（不重启运行代），响应Data为ManagementLoggingState。
// logging_clean: 可选ManagementLoggingCleanRequest，不强制校验ExpectedGeneration，仅清理受控白名单
// 归档（displaykvmd / desktop），响应Data为ManagementLoggingCleanResult。
// history_list: 无Data，不强制校验ExpectedGeneration，响应Data为ManagementHistoryListResponse。
// history_set_config: ManagementHistoryConfig（必须显式含max_steps，范围0-50），不强制校验ExpectedGeneration，
// 由后台持写锁原子落盘并按新上限裁剪历史，响应Data为ManagementHistoryConfig。
// history_undo: 无Data，不强制校验ExpectedGeneration，校验并原子回退到最新历史快照且触发全量热重载，
// 响应Commit为Applying状态（可查询CommitStatus等待Applied），Data为ManagementHistoryActionResult。
// history_restore: ManagementHistoryRestoreRequest（含snapshot_id），不强制校验ExpectedGeneration，
// 校验目标快照并原子落盘且触发全量热重载，响应Commit与Data同history_undo。
// settings_set: ManagementSettingsUpdateRequest（至少含一项待更新指针字段），不强制校验ExpectedGeneration，
// 由后台持唯一settings.json写锁协同落盘桌面与运行工具设置（在线改动Runtime须匹配activeRuntime），响应Data为ManagementSettingsUpdateResult。
type ManagementRequest struct {
	Action             ManagementAction  `json:"action"`
	ExpectedGeneration RuntimeGeneration `json:"expected_generation,omitempty"`
	CommitID           RequestID         `json:"commit_id,omitempty"`
	SessionID          string            `json:"session_id,omitempty"`
	Confirmed          bool              `json:"confirmed,omitempty"`
	Data               json.RawMessage   `json:"data,omitempty"`
}

type ManagementDiagnoseData struct {
	DisplayID DisplayID `json:"display_id,omitempty"`
	SchemeID  SchemeID  `json:"scheme_id,omitempty"`
}

type ManagementCalibrationBeginData struct {
	DisplayID DisplayID   `json:"display_id"`
	TargetID  TargetID    `json:"target_id"`
	PortName  string      `json:"port_name"`
	Scheme    InputScheme `json:"scheme"`
}

type ManagementTrialBeginData struct {
	Requests []SwitchRequest `json:"requests"`
}
type ManagementPreviewRulesData struct {
	Event Event `json:"event"`
}

type ManagementPreviewStartData struct {
	Request SwitchRequest `json:"request"`
}

// ManagementLoggingConfig 描述经由管理 IPC 传递的持久化日志策略。
// 与 settings.LoggingSettings 保持同形，避免 model 反向依赖 settings/logging 包。
type ManagementLoggingConfig struct {
	Dir           string `json:"dir"`
	Level         string `json:"level"`
	MaxSizeMB     int    `json:"max_size_mb"`
	AutoClean     bool   `json:"auto_clean"`
	RetentionDays int    `json:"retention_days"`
}

func (c ManagementLoggingConfig) Validate() error {
	if strings.ContainsAny(c.Dir, "\x00\r\n") {
		return invalid("dir", "日志目录不能包含控制字符")
	}
	if c.Dir != "" {
		if strings.TrimSpace(c.Dir) != c.Dir {
			return invalid("dir", "日志目录不能包含首尾空白")
		}
		if !filepath.IsAbs(c.Dir) {
			return invalid("dir", "日志目录必须为绝对路径或留空使用默认目录")
		}
	}
	switch c.Level {
	case "debug", "info", "warn", "error":
	default:
		return invalid("level", "日志等级只接受debug、info、warn或error")
	}
	if c.MaxSizeMB < 1 || c.MaxSizeMB > 500 {
		return invalid("max_size_mb", "单文件日志大小上限必须在1至500MB之间")
	}
	if c.RetentionDays < 0 {
		return invalid("retention_days", "历史日志保留天数不能为负数")
	}
	return nil
}

// ManagementLoggingState 返回后台当前生效日志策略、解析后实际目录与活跃日志文件路径。
type ManagementLoggingState struct {
	Config       ManagementLoggingConfig `json:"config"`
	EffectiveDir string                  `json:"effective_dir"`
	ActivePath   string                  `json:"active_path"`
	DefaultDir   string                  `json:"default_dir"`
}

func (s ManagementLoggingState) Validate() error {
	if err := s.Config.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(s.EffectiveDir) == "" {
		return invalid("effective_dir", "生效日志目录不能为空")
	}
	return nil
}

// ManagementLoggingCleanRequest 描述触发立即清理历史日志归档的可选参数。
// RetentionDays 为 nil 时沿用后台当前生效的保留天数；显式传 0 表示清理全部受控归档（保留活跃日志）。
type ManagementLoggingCleanRequest struct {
	RetentionDays *int `json:"retention_days,omitempty"`
}

func (r ManagementLoggingCleanRequest) Validate() error {
	if r.RetentionDays != nil && *r.RetentionDays < 0 {
		return invalid("retention_days", "清理保留天数不能为负数")
	}
	return nil
}

// ManagementLoggingCleanResult 描述单次立即清理日志归档的统计结果。
type ManagementLoggingCleanResult struct {
	Dir          string `json:"dir"`
	RemovedFiles int    `json:"removed_files"`
	FreedBytes   int64  `json:"freed_bytes"`
}

func (r ManagementLoggingCleanResult) Validate() error {
	if strings.TrimSpace(r.Dir) == "" {
		return invalid("dir", "清理目录不能为空")
	}
	if r.RemovedFiles < 0 || r.FreedBytes < 0 {
		return invalid("removed_files", "清理统计不能为负数")
	}
	return nil
}

const (
	HistoryMinMaxSteps     = 0
	HistoryMaxMaxSteps     = 50
	HistoryDefaultMaxSteps = 10
	maxManagementHotkeys   = 256
)

// ManagementHotkeyBinding 描述经由管理 IPC 传递的单条桌面全局快捷键绑定。
// 与 settings.HotkeyBinding 保持 JSON 4 字段同形，避免 model 反向依赖 settings 包。
type ManagementHotkeyBinding struct {
	ID          string        `json:"id"`
	Enabled     bool          `json:"enabled"`
	Accelerator string        `json:"accelerator"`
	Action      SwitchRequest `json:"action"`
}

// ManagementSettingsUpdateRequest 描述经由管理 IPC 协同更新的桌面与运行工具设置补丁。
// 全部业务字段均采用指针以区分“未提交”与“显式置空/置零”。
type ManagementSettingsUpdateRequest struct {
	Language        *string                    `json:"language,omitempty"`
	Theme           *string                    `json:"theme,omitempty"`
	Hotkeys         *[]ManagementHotkeyBinding `json:"hotkeys,omitempty"`
	HistoryMaxSteps *int                       `json:"history_max_steps,omitempty"`
	ToolPath        *string                        `json:"tool_path,omitempty"`
	BusctlPath      *string                        `json:"busctl_path,omitempty"`
	UdevadmPath     *string                        `json:"udevadm_path,omitempty"`
	Update          *ManagementUpdateSettingsPatch `json:"update,omitempty"`
	Source          string                         `json:"source,omitempty"`
}

func (r ManagementSettingsUpdateRequest) Validate() error {
	if r.Language == nil &&
		r.Theme == nil &&
		r.Hotkeys == nil &&
		r.HistoryMaxSteps == nil &&
		r.ToolPath == nil &&
		r.BusctlPath == nil &&
		r.UdevadmPath == nil &&
		r.Update == nil {
		return invalid("", "至少需要指定一项待更新的设置字段")
	}
	if r.Language != nil {
		switch *r.Language {
		case "system", "zh-CN", "en":
		default:
			return invalid("language", "桌面语言只接受system、zh-CN或en")
		}
	}
	if r.Theme != nil {
		switch *r.Theme {
		case "", "system", "light", "dark":
		default:
			return invalid("theme", "桌面主题只接受system、light或dark")
		}
	}
	if r.HistoryMaxSteps != nil {
		if *r.HistoryMaxSteps < HistoryMinMaxSteps || *r.HistoryMaxSteps > HistoryMaxMaxSteps {
			return invalid("history_max_steps", "配置历史保存步数必须在0至50之间")
		}
	}
	if r.Hotkeys != nil {
		hotkeys := *r.Hotkeys
		if len(hotkeys) > maxManagementHotkeys {
			return invalid("hotkeys", "快捷键绑定数量不能超过256")
		}
		seenIDs := make(map[string]bool, len(hotkeys))
		for _, hk := range hotkeys {
			if !ValidID(hk.ID) || seenIDs[hk.ID] {
				return invalid("hotkeys.id", "快捷键绑定ID无效或重复")
			}
			seenIDs[hk.ID] = true
			if strings.TrimSpace(hk.Accelerator) == "" || strings.ContainsAny(hk.Accelerator, "\x00\r\n\t") {
				return invalid("hotkeys.accelerator", "快捷键不能为空且不能包含控制字符")
			}
			if hk.Action.ID != "" {
				return invalid("hotkeys.action.id", "快捷键动作不能预置请求关联ID")
			}
			action := hk.Action
			action.ID = "settings:hotkey:validation"
			if err := action.Validate(); err != nil {
				return invalid("hotkeys.action", "快捷键动作无效")
			}
		}
	}
	runtimePaths := []struct {
		field string
		value *string
	}{
		{field: "tool_path", value: r.ToolPath},
		{field: "busctl_path", value: r.BusctlPath},
		{field: "udevadm_path", value: r.UdevadmPath},
	}
	for _, item := range runtimePaths {
		if item.value == nil || *item.value == "" {
			continue
		}
		p := *item.value
		if strings.TrimSpace(p) != p || strings.ContainsAny(p, "\x00\r\n") || !filepath.IsAbs(p) {
			return invalid(item.field, "非空运行工具位置必须是有效绝对路径")
		}
	}
	if r.Update != nil {
		if err := r.Update.Validate(); err != nil {
			return err
		}
	}
	if strings.ContainsAny(r.Source, "\x00\r\n") {
		return invalid("source", "设置变更来源不能包含控制字符")
	}
	return nil
}

// ManagementSettingsUpdateResult 描述 settings_set 协同落盘后的配置文件路径与生效历史步数。
type ManagementSettingsUpdateResult struct {
	SettingsPath    string `json:"settings_path,omitempty"`
	HistoryMaxSteps int    `json:"history_max_steps"`
}

func (r ManagementSettingsUpdateResult) Validate() error {
	if strings.ContainsAny(r.SettingsPath, "\x00\r\n") {
		return invalid("settings_path", "配置文件路径不能包含控制字符")
	}
	if r.HistoryMaxSteps < HistoryMinMaxSteps || r.HistoryMaxSteps > HistoryMaxMaxSteps {
		return invalid("history_max_steps", "配置历史保存步数必须在0至50之间")
	}
	return nil
}

// ManagementHistoryEntry 描述经由管理 IPC 传递的单条配置改动历史快照元数据。
type ManagementHistoryEntry struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Summary   string    `json:"summary"`
	Revision  string    `json:"revision"`
}

func (e ManagementHistoryEntry) Validate() error {
	if !ValidID(e.ID) {
		return invalid("id", "历史快照ID无效")
	}
	if e.CreatedAt.IsZero() {
		return invalid("created_at", "历史快照时间戳无效")
	}
	if strings.TrimSpace(e.Summary) == "" {
		return invalid("summary", "历史快照摘要不能为空")
	}
	return nil
}

// ManagementHistoryConfig 描述配置改动历史保存步数配置（0-50，0 表示禁用快照）。
type ManagementHistoryConfig struct {
	MaxSteps int `json:"max_steps"`
}

func (c ManagementHistoryConfig) Validate() error {
	if c.MaxSteps < HistoryMinMaxSteps || c.MaxSteps > HistoryMaxMaxSteps {
		return invalid("max_steps", "配置历史保存步数必须在0至50之间")
	}
	return nil
}

// ManagementHistoryListResponse 描述 history_list 返回的策略与历史快照列表。
type ManagementHistoryListResponse struct {
	MaxSteps     int                      `json:"max_steps"`
	Enabled      bool                     `json:"enabled"`
	SettingsPath string                   `json:"settings_path,omitempty"`
	Items        []ManagementHistoryEntry `json:"items"`
}

func (r ManagementHistoryListResponse) Validate() error {
	if r.MaxSteps < HistoryMinMaxSteps || r.MaxSteps > HistoryMaxMaxSteps {
		return invalid("max_steps", "配置历史保存步数必须在0至50之间")
	}
	for _, item := range r.Items {
		if err := item.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ManagementHistoryRestoreRequest 描述回退到指定历史快照 ID 的管理请求负载。
type ManagementHistoryRestoreRequest struct {
	SnapshotID string `json:"snapshot_id"`
}

func (r ManagementHistoryRestoreRequest) Validate() error {
	if !ValidID(r.SnapshotID) {
		return invalid("snapshot_id", "历史快照ID无效")
	}
	return nil
}

// ManagementHistoryActionResult 描述一次撤销上一步或指定步回退的执行结果。
type ManagementHistoryActionResult struct {
	Action           ManagementAction        `json:"action"`
	Changed          bool                    `json:"changed"`
	RestoredSnapshot *ManagementHistoryEntry `json:"restored_snapshot,omitempty"`
	BackupSnapshotID string                  `json:"backup_snapshot_id,omitempty"`
	MaxSteps         int                     `json:"max_steps"`
	Generation       RuntimeGeneration       `json:"generation,omitempty"`
	CommitID         RequestID               `json:"commit_id,omitempty"`
}

func (r ManagementHistoryActionResult) Validate() error {
	if r.Action != ManagementHistoryUndo && r.Action != ManagementHistoryRestore {
		return invalid("action", "历史回退动作类型无效")
	}
	if r.MaxSteps < HistoryMinMaxSteps || r.MaxSteps > HistoryMaxMaxSteps {
		return invalid("max_steps", "配置历史保存步数必须在0至50之间")
	}
	if r.RestoredSnapshot != nil {
		if err := r.RestoredSnapshot.Validate(); err != nil {
			return err
		}
	}
	if r.BackupSnapshotID != "" && !ValidID(r.BackupSnapshotID) {
		return invalid("backup_snapshot_id", "回退前备份快照ID无效")
	}
	if r.Generation != "" && !ValidID(string(r.Generation)) {
		return invalid("generation", "运行代标识无效")
	}
	if r.CommitID != "" && !ValidID(string(r.CommitID)) {
		return invalid("commit_id", "提交ID无效")
	}
	return nil
}

// ManagementInputTestRequest描述单屏即时输入切换测试请求，不要求预先绑定目标主机。
type ManagementInputTestRequest struct {
	DisplayID DisplayID   `json:"display_id"`
	Scheme    InputScheme `json:"scheme"`
}

func (r ManagementInputTestRequest) Validate() error {
	if !ValidID(string(r.DisplayID)) {
		return invalid("display_id", "显示器逻辑ID无效")
	}
	if err := r.Scheme.Validate(); err != nil {
		return err
	}
	return nil
}

// ManagementInputTestResponse封装单屏输入切换测试的执行证据。
// BeforeValue与ObservedValue均使用指针区分“未读回”与真实端口值；
// ReadbackUnchanged为true表示写后读回成功但仍不等于目标值（例如显示器静默忽略标准VCP 0x60）。
type ManagementInputTestResponse struct {
	DisplayID         DisplayID         `json:"display_id"`
	Scheme            InputScheme       `json:"scheme"`
	State             ExecutionState    `json:"state"`
	SentAt            *time.Time        `json:"sent_at,omitempty"`
	BeforeValue       *uint16           `json:"before_value,omitempty"`
	ObservedValue     *uint16           `json:"observed_value,omitempty"`
	Observation       *InputObservation `json:"observation,omitempty"`
	ReadbackUnchanged bool              `json:"readback_unchanged,omitempty"`
	Message           string            `json:"message,omitempty"`
	Error             *Error            `json:"error,omitempty"`
}

func (r ManagementInputTestResponse) Clone() ManagementInputTestResponse {
	if r.SentAt != nil {
		sentAt := *r.SentAt
		r.SentAt = &sentAt
	}
	if r.BeforeValue != nil {
		value := *r.BeforeValue
		r.BeforeValue = &value
	}
	if r.ObservedValue != nil {
		value := *r.ObservedValue
		r.ObservedValue = &value
	}
	if r.Observation != nil {
		obs := *r.Observation
		if obs.Value != nil {
			value := *obs.Value
			obs.Value = &value
		}
		r.Observation = &obs
	}
	if r.Error != nil {
		errCopy := *r.Error
		r.Error = &errCopy
	}
	return r
}

func (r ManagementInputTestResponse) Validate() error {
	if !ValidID(string(r.DisplayID)) {
		return invalid("display_id", "显示器逻辑ID无效")
	}
	if err := r.Scheme.Validate(); err != nil {
		return err
	}
	if r.SentAt != nil && r.SentAt.IsZero() {
		return invalid("sent_at", "输入测试发送时间无效")
	}
	if r.Observation != nil && r.Observation.ObservedAt.IsZero() {
		return invalid("observation.observed_at", "输入测试观测缺少有效时间戳")
	}
	if r.Error != nil {
		if err := r.Error.Validate(); err != nil {
			return err
		}
	}
	switch r.State {
	case StateSent, StateConfirmed:
		if r.SentAt == nil || r.SentAt.IsZero() || r.Error != nil {
			return invalid("state", "发送或确认状态需要发送证据且不能附带失败")
		}
		if r.State == StateConfirmed {
			if r.Observation == nil || r.Observation.Value == nil || r.Observation.ObservedAt.Before(*r.SentAt) || *r.Observation.Value != r.Scheme.Value {
				return invalid("observation", "确认需要发送后取得的相同输入读回证据")
			}
		}
	case StateFailed, StateUnknown:
		if r.Error == nil && strings.TrimSpace(r.Message) == "" {
			return invalid("error", "失败或未知状态必须保留原因")
		}
	default:
		return invalid("state", "未知输入测试执行状态")
	}
	return nil
}

type InputPreviewState string
type InputPreviewPhase string

type InputPreviewStatus struct {
	State           InputPreviewState           `json:"state"`
	Phase           InputPreviewPhase           `json:"phase"`
	TargetID        TargetID                    `json:"target_id"`
	ActiveDisplayID DisplayID                   `json:"active_display_id,omitempty"`
	StartedAt       time.Time                   `json:"started_at"`
	FinishedAt      *time.Time                  `json:"finished_at,omitempty"`
	HoldUntil       *time.Time                  `json:"hold_until,omitempty"`
	Displays        []InputPreviewDisplayResult `json:"displays"`
}

type InputPreviewDisplayResult struct {
	DisplayID     DisplayID `json:"display_id"`
	OriginalInput *uint16   `json:"original_input,omitempty"`
	TargetInput   uint16    `json:"target_input"`
	ObservedInput *uint16   `json:"observed_input,omitempty"`
	SwitchStatus  string    `json:"switch_status"`
	RestoreStatus string    `json:"restore_status"`
	Detail        string    `json:"detail,omitempty"`
}

// Clone隔离同步进度回调、后台会话和响应各自拥有的快照；仅复制切片仍会共享
// 观测值及时间指针，页面读状态或回调修改旧快照时就可能污染恢复依据并产生竞态。
func (s InputPreviewStatus) Clone() InputPreviewStatus {
	if s.FinishedAt != nil {
		at := *s.FinishedAt
		s.FinishedAt = &at
	}
	if s.HoldUntil != nil {
		at := *s.HoldUntil
		s.HoldUntil = &at
	}
	s.Displays = append([]InputPreviewDisplayResult{}, s.Displays...)
	for i := range s.Displays {
		if s.Displays[i].OriginalInput != nil {
			value := *s.Displays[i].OriginalInput
			s.Displays[i].OriginalInput = &value
		}
		if s.Displays[i].ObservedInput != nil {
			value := *s.Displays[i].ObservedInput
			s.Displays[i].ObservedInput = &value
		}
	}
	return s
}

// 业务文档及状态保留原生JSON，由消费端使用scheduler严格解码，避免model反向
// 依赖scheduler形成循环。Statuses只能来自当前真实实例，空列表不能伪造下次触发。
// Statuses的唯一结构为{"items":[...ScheduleStatus]}，items必须显式提供且非null；
// 无日程时为{"items":[]}。对象外壳用于复用DecodeJSON的严格对象入口，使嵌套列表
// 也保留重复键、未知字段与深度检查；不能直接发送顶层数组或改用宽松解码。
type ManagementSchedulesData struct {
	Document json.RawMessage   `json:"document"`
	Writable bool              `json:"writable"`
	Statuses json.RawMessage   `json:"statuses"`
	Timer    TimerRuntimeState `json:"timer"`
}

type ManagementResponse struct {
	Generation RuntimeGeneration   `json:"generation"`
	Snapshot   *ManagementSnapshot `json:"snapshot,omitempty"`
	Session    *CalibrationSession `json:"session,omitempty"`
	Commit     *CommitStatus       `json:"commit,omitempty"`
	Data       json.RawMessage     `json:"data,omitempty"`
}

type ManagementSnapshot struct {
	Generation      RuntimeGeneration `json:"generation"`
	Configuration   json.RawMessage   `json:"configuration"`
	Rules           json.RawMessage   `json:"rules"`
	RulesWritable   bool              `json:"rules_writable"`
	EngineAvailable bool              `json:"engine_available"`
	Capabilities    []EventCapability `json:"capabilities"`
	Timer           TimerRuntimeState `json:"timer"`
}

type TimerRuntimeState struct {
	Configured      bool   `json:"configured"`
	Running         bool   `json:"running"`
	ResumeAvailable bool   `json:"resume_available"`
	SkipGuaranteed  bool   `json:"skip_guaranteed"`
	Reason          string `json:"reason,omitempty"`
}

type CalibrationSession struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Generation RuntimeGeneration `json:"generation"`
	ExpiresAt  time.Time         `json:"expires_at"`
	Evidence   json.RawMessage   `json:"evidence,omitempty"`
	Progress   json.RawMessage   `json:"progress,omitempty"`
}

type CommitPhase string

const (
	CommitAccepted CommitPhase = "accepted"
	CommitSaving   CommitPhase = "saving"
	CommitSaved    CommitPhase = "saved"
	CommitApplying CommitPhase = "applying"
	CommitApplied  CommitPhase = "applied"
	CommitFailed   CommitPhase = "failed"
	CommitUnknown  CommitPhase = "unknown"
)

// Saved/Effective的nil表示证据不足；false只用于已确定未保存或未生效的结果。
// Prepare仅登记accepted，客户端必须收到该应答后才显式Apply；传输中断只查询ID。
type CommitStatus struct {
	ID                  RequestID         `json:"id"`
	Kind                ManagementAction  `json:"kind"`
	Phase               CommitPhase       `json:"phase"`
	PreparedGeneration  RuntimeGeneration `json:"prepared_generation,omitempty"`
	EffectiveGeneration RuntimeGeneration `json:"effective_generation,omitempty"`
	Saved               *bool             `json:"saved"`
	Effective           *bool             `json:"effective"`
	Error               *Error            `json:"error,omitempty"`
}

func hasManagementData(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func (r ManagementRequest) Validate() error {
	switch r.Action {
	case ManagementSnapshotAction, ManagementCommitStatus, ManagementActionShutdown,
		ManagementLoggingGet, ManagementLoggingSet, ManagementLoggingClean,
		ManagementHistoryList, ManagementHistoryUndo, ManagementHistoryRestore, ManagementHistorySetConfig,
		ManagementSettingsSet, ManagementUpdateGet, ManagementUpdateTrigger:
	case ManagementDiagnose, ManagementCalibrationBegin, ManagementTrialBegin,
		ManagementTrialStep, ManagementTrialStop, ManagementPrepareConfig,
		ManagementPrepareRules, ManagementPrepareCalibration, ManagementApplyCommit,
		ManagementPreviewRules, ManagementRuleRecords, ManagementSchedulesState, ManagementPrepareSchedules,
		ManagementPreviewStart, ManagementPreviewStatus,
		ManagementVCPGet, ManagementVCPSet, ManagementActionInputTest:
		if !ValidID(string(r.ExpectedGeneration)) {
			return invalid("expected_generation", "操作必须绑定读取时的运行代")
		}
	default:
		return NewError(CodeUnsupportedOperation, "不支持的管理操作", nil)
	}
	if len(r.Data) > MaxMessageBytes {
		return NewError(CodeMessageTooLarge, "管理负载超过1MiB", nil)
	}
	// 13个无Data动作禁止夹带非空负载；裁剪空白后的空切片及字面量null视为空Data。
	switch r.Action {
	case ManagementSnapshotAction, ManagementApplyCommit, ManagementCommitStatus,
		ManagementTrialStep, ManagementTrialStop, ManagementPrepareCalibration,
		ManagementRuleRecords, ManagementSchedulesState, ManagementPreviewStatus,
		ManagementActionShutdown, ManagementLoggingGet, ManagementHistoryList, ManagementHistoryUndo:
		if hasManagementData(r.Data) {
			return invalid("data", "该管理操作不接受负载数据")
		}
	case ManagementUpdateGet, ManagementUpdateTrigger:
		if err := validateUpdateManagementRequest(r); err != nil {
			return err
		}
	}
	// Confirmed仅允许显式确认动作：trial_step/prepare_calibration必填，
	// apply_commit/prepare_config可选（兼容既有CLI与桌面端调用方），其余动作禁传true。
	switch r.Action {
	case ManagementTrialStep, ManagementPrepareCalibration:
		if !r.Confirmed {
			return invalid("confirmed", "操作必须显式确认")
		}
	case ManagementApplyCommit, ManagementPrepareConfig:
	default:
		if r.Confirmed {
			return invalid("confirmed", "该管理操作不接受确认标志")
		}
	}
	switch r.Action {
	case ManagementPrepareConfig, ManagementPrepareRules, ManagementPrepareCalibration, ManagementPrepareSchedules:
		if !ValidID(string(r.CommitID)) || !strings.HasPrefix(string(r.CommitID), "commit-"+string(r.ExpectedGeneration)+"-") {
			return invalid("commit_id", "提交ID必须由客户端预生成并绑定当前运行代")
		}
	case ManagementApplyCommit, ManagementCommitStatus:
		if !ValidID(string(r.CommitID)) {
			return invalid("commit_id", "操作需要提交ID")
		}
	default:
		if r.CommitID != "" {
			return invalid("commit_id", "该管理操作不接受提交ID")
		}
	}
	switch r.Action {
	case ManagementTrialStep, ManagementTrialStop, ManagementPrepareCalibration:
		if !ValidID(r.SessionID) {
			return invalid("session_id", "操作需要后台会话ID")
		}
	case ManagementPreviewStatus:
		if r.SessionID != "" && !ValidID(r.SessionID) {
			return invalid("session_id", "会话ID无效")
		}
	default:
		if r.SessionID != "" {
			return invalid("session_id", "该管理操作不接受会话ID")
		}
	}
	return nil
}

func (r ManagementResponse) Validate() error {
	if !ValidID(string(r.Generation)) {
		return invalid("generation", "管理响应缺少有效运行代")
	}
	if r.Snapshot != nil {
		if r.Snapshot.Generation != r.Generation || !json.Valid(r.Snapshot.Configuration) || !json.Valid(r.Snapshot.Rules) {
			return invalid("snapshot", "管理快照不完整或运行代不一致")
		}
		for _, c := range r.Snapshot.Capabilities {
			if err := c.Validate(); err != nil {
				return err
			}
		}
	}
	if r.Session != nil && (!ValidID(r.Session.ID) || r.Session.Generation != r.Generation || r.Session.ExpiresAt.IsZero()) {
		return invalid("session", "管理会话无效")
	}
	if r.Commit != nil {
		if !ValidID(string(r.Commit.ID)) {
			return invalid("commit_id", "提交响应ID无效")
		}
		if r.Commit.PreparedGeneration != "" && !ValidID(string(r.Commit.PreparedGeneration)) {
			return invalid("prepared_generation", "预备运行代标识无效")
		}
		if r.Commit.EffectiveGeneration != "" && !ValidID(string(r.Commit.EffectiveGeneration)) {
			return invalid("effective_generation", "生效运行代标识无效")
		}
		if r.Commit.Error != nil {
			if err := r.Commit.Error.Validate(); err != nil {
				return err
			}
		}
		switch r.Commit.Phase {
		case CommitAccepted, CommitSaving, CommitSaved, CommitApplying:
		case CommitApplied:
			// Applied允许Saved/Effective为nil（兼容历史响应），也允许保留Error诊断
			// （cmd/displaykvmd/runtime_loop.go在已替换生效但目录同步报错时会合法返回CommitApplied并附带Error）；
			// 仅禁止显式否定保存或生效证据。
			if r.Commit.Saved != nil && !*r.Commit.Saved {
				return invalid("saved", "已生效提交的保存证据不能为false")
			}
			if r.Commit.Effective != nil && !*r.Commit.Effective {
				return invalid("effective", "已生效提交的生效证据不能为false")
			}
		case CommitFailed:
			if r.Commit.Error == nil {
				return invalid("error", "失败提交必须说明错误原因")
			}
		case CommitUnknown:
			// Unknown不限制Effective/Error，兼容运行时证据不足时置Effective=false并带错误原因。
		default:
			return invalid("phase", "提交阶段无效")
		}
	}
	return nil
}
