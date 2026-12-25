package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"

	appclient "github.com/orzlee/displayKvm/desktop/app/client"
	"github.com/orzlee/displayKvm/desktop/i18n"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
)

// Page由纯Go页面构造；原生宿主只在最终入口做同形类型转换，页面测试不加载原生库。
type Page struct {
	Route        string
	Handler      func(*Service) http.Handler
	ResourcePath string
	Resources    fs.FS
}

func (s *Service) ManagementSnapshot(ctx context.Context) (model.ManagementSnapshot, error) {
	response, err := s.Management(ctx, model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil {
		return model.ManagementSnapshot{}, err
	}
	if response.Snapshot == nil {
		return model.ManagementSnapshot{}, s.languageError("app.management.snapshot_missing", nil)
	}
	return *response.Snapshot, nil
}

// 所有页面共用原有busy门禁。停止只取消同一后台试切，不声称撤销已发操作，
// 因此允许在试切等待期间进入；其余管理调用不能与桌面切换并发派发。
func (s *Service) Management(ctx context.Context, request model.ManagementRequest) (model.ManagementResponse, error) {
	if err := request.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	s.mu.Lock()
	stopTrial := request.Action == model.ManagementTrialStop
	allowedStop := stopTrial && s.managementAction == model.ManagementTrialStep && s.managementSession == request.SessionID
	if s.closed || s.connecting || s.busy && !allowedStop {
		s.mu.Unlock()
		return model.ManagementResponse{}, s.languageError("app.wait.operation", nil)
	}
	client, ok := s.client.(appclient.ManagementClient)
	if !s.connected || !ok {
		s.mu.Unlock()
		return model.ManagementResponse{}, model.NewError(model.CodeUnsupportedOperation, s.language.Snapshot().Text("app.management.unsupported", nil), nil)
	}
	if !stopTrial {
		s.busy = true
		s.managementAction, s.managementSession = request.Action, request.SessionID
	}
	s.changedLocked()
	s.mu.Unlock()
	bounded, cancel := context.WithTimeout(ctx, model.ResponseTimeout)
	stop := context.AfterFunc(s.ctx, cancel)
	defer cancel()
	defer stop()
	response, err := client.Management(bounded, request)
	// 先基于后台调用本身返回的错误判定确定性拒绝；若 err == nil 但本地 response.Validate() 失败，
	// 说明请求已发出且回包契约非法，不得按“执行前确定性拒单”跳过断连与 CommitUnknown 保护。
	daemonRejected := err != nil && isDeterministicDaemonRejection(err)
	if err == nil {
		err = response.Validate()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !stopTrial {
		s.busy = false
		s.managementAction, s.managementSession = "", ""
	}
	if err != nil {
		s.message, s.messageError = messageForError(err), err
		// 确定性业务拒绝表明后台在执行前已明确拒单，保持当前连接在线且不写入孤儿 CommitUnknown；
		// 真实传输/超时/未决错误、调用方取消及回包契约非法仍须记录 CommitUnknown 并在 Apply 时置断连。
		if !daemonRejected {
			if request.Action == model.ManagementApplyCommit || request.Action == model.ManagementPrepareConfig || request.Action == model.ManagementPrepareRules || request.Action == model.ManagementPrepareCalibration || request.Action == model.ManagementPrepareSchedules {
				s.managementCommit = &model.CommitStatus{ID: request.CommitID, Kind: request.Action, Phase: model.CommitUnknown, PreparedGeneration: request.ExpectedGeneration}
				if request.Action == model.ManagementApplyCommit {
					s.managementCommit.Kind = ""
				}
			}
			// Apply已可能被后台接受，不能把断连改写成保存失败，更不能自动重发。
			if request.Action == model.ManagementApplyCommit {
				s.connected = false
				s.connectionMessage, s.connectionError = i18n.Message{Key: "app.management.pending_query"}, err
			}
		}
	} else {
		if s.managementGeneration != "" && s.managementGeneration != response.Generation {
			s.generation++
			s.selection = Selection{Kind: "display", Generation: s.generation}
			s.managementSnapshot = nil
		}
		s.managementGeneration = response.Generation
		if response.Snapshot != nil {
			s.managementSnapshot = response.Snapshot
		}
		if response.Commit != nil {
			value := *response.Commit
			s.managementCommit = &value
		}
		// 常驻后台热重载下 Apply 成功受理不主动置断连接，保持 s.connected=true 与活客户端，
		// 供调用方立即通过同一连接查询 CommitStatus 并执行 HotReloadSync，杜绝断连闪烁。
		if request.Action == model.ManagementApplyCommit {
			s.connectionError = nil
			if response.Commit != nil && response.Commit.Phase == model.CommitApplied {
				s.message, s.messageError = i18n.Message{Key: "app.load.complete"}, nil
			} else {
				s.message, s.messageError = i18n.Message{Key: "app.management.applying"}, nil
			}
		}
	}
	s.changedLocked()
	return response, err
}

// StopDaemon 通过管理通道请求 displaykvmd 后台优雅退出，收到 ACK 后立即将本地服务重置为可恢复离线态。
// 遵守 s.busy 门禁，不在切换或管理提交在途时强行打断；当前离线时先探测外部后台，不可达则幂等返回 alreadyStopped=true。
func (s *Service) StopDaemon(ctx context.Context) (bool, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, s.languageError("app.closed", nil)
	}
	if s.busy || s.connecting {
		s.mu.Unlock()
		return false, s.languageError("app.wait.operation", nil)
	}
	current := s.client
	wasConnected := s.connected
	connectFn := s.connect
	s.busy = true
	s.changedLocked()
	s.mu.Unlock()

	bounded, cancel := context.WithTimeout(ctx, model.ResponseTimeout)
	stopCancel := context.AfterFunc(s.ctx, cancel)
	defer cancel()
	defer stopCancel()

	if err := bounded.Err(); err != nil {
		s.mu.Lock()
		s.busy = false
		s.changedLocked()
		s.mu.Unlock()
		return false, model.NewError(model.CodeCanceled, "停止后台请求已取消", err)
	}

	if !wasConnected || current == nil {
		probe := connectFn
		if probe == nil {
			probe = func() (Client, error) { return coreclient.Connect("") }
		}
		probed, err := probe()
		if err != nil {
			code := model.CodeOf(err)
			if code == model.CodePermissionDenied || code == model.CodeUnsupportedVersion || code == model.CodeCanceled {
				s.mu.Lock()
				s.busy = false
				s.message, s.messageError = messageForError(err), err
				s.changedLocked()
				s.mu.Unlock()
				return false, err
			}
			// 外部后台不可达时清理本地连接/管理状态并幂等返回 alreadyStopped=true。
			s.mu.Lock()
			s.busy = false
			if !s.closed {
				s.markDisconnectedLocked()
			}
			s.mu.Unlock()
			return true, nil //nolint:nilerr // 外部后台不可达按幂等契约视为已停止并返回 alreadyStopped=true 与 nil
		}
		if probed == nil {
			s.mu.Lock()
			s.busy = false
			if !s.closed {
				s.markDisconnectedLocked()
			}
			s.mu.Unlock()
			return true, nil
		}
		current = probed
	}

	mc, ok := current.(appclient.ManagementClient)
	if !ok {
		err := model.NewError(model.CodeUnsupportedOperation, "当前后台版本不支持客户端远程停止，请升级 displaykvmd 或手动停止后台进程", nil)
		s.mu.Lock()
		s.busy = false
		s.message, s.messageError = messageForError(err), err
		s.changedLocked()
		s.mu.Unlock()
		return false, err
	}

	response, err := mc.Management(bounded, model.ManagementRequest{Action: model.ManagementActionShutdown})
	if err == nil {
		err = response.Validate()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	if s.closed {
		return false, s.languageError("app.closed", nil)
	}
	if err != nil {
		if model.CodeOf(err) == model.CodeDaemonUnavailable {
			s.markDisconnectedLocked()
			return true, nil //nolint:nilerr // 后台已不可达按幂等契约视为已停止并返回 alreadyStopped=true 与 nil
		}
		if model.CodeOf(err) == model.CodeUnsupportedOperation {
			wrapped := model.NewError(model.CodeUnsupportedOperation, "当前后台版本不支持客户端远程停止，请升级 displaykvmd 或手动停止后台进程", err)
			s.message, s.messageError = messageForError(wrapped), wrapped
			s.changedLocked()
			return false, wrapped
		}
		s.message, s.messageError = messageForError(err), err
		s.changedLocked()
		return false, err
	}
	s.markDisconnectedLocked()
	return false, nil
}

// DevicesSnapshot 返回当前已连接设备枚举快照的浅拷贝副本，供显示器页在热重载同步后刷新匹配状态。
func (s *Service) DevicesSnapshot() []model.Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected {
		return nil
	}
	return append([]model.Device(nil), s.devices...)
}

// DevicesSnapshotState 返回当前已连接设备枚举快照副本及连接状态，
// 区分“未连接”(nil, false) 与“已连接但真实枚举为 0 台显示器”([], true)。
func (s *Service) DevicesSnapshotState() ([]model.Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected {
		return nil, false
	}
	out := make([]model.Device, len(s.devices))
	copy(out, s.devices)
	return out, true
}

// ConfigSnapshot 返回当前已连接配置快照的深拷贝及本地代际，供工作台投影屏组成员与目标映射，
// 避免调用方持有内部切片引用导致数据竞争或误改服务状态。
func (s *Service) ConfigSnapshot() (config.Config, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected {
		return config.Config{}, s.generation, false
	}
	return cloneConfig(s.cfg), s.generation, true
}

// isDeterministicDaemonRejection 判定错误是否属于后台在执行前明确拒绝的结构化协议错误。
// 对齐 desktop/api/commit_pipeline.go 确定性拒绝白名单，严禁包含 CodeCanceled/context.Canceled
// 或真实传输/超时/未决类错误，防止写操作可能已发帧时误跳过断连与 CommitUnknown 保护。
func isDeterministicDaemonRejection(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var classified *model.Error
	if !errors.As(err, &classified) || classified == nil {
		return false
	}
	switch classified.Code {
	case model.CodeBackendUnavailable,
		model.CodeInvalidRequest,
		model.CodeInvalidConfig,
		model.CodeUnsupportedOperation,
		model.CodeNotFound,
		model.CodePermissionDenied,
		model.CodeUnsupportedVersion,
		model.CodeUnsupportedProtocol,
		model.CodeIdentityAmbiguous:
		return true
	default:
		return false
	}
}

// cloneConfig 显式深拷贝配置切片与全部嵌套指针，避免 ConfigSnapshot 频繁 JSON 往返编解码开销。
func cloneConfig(cfg config.Config) config.Config {
	cloned := cfg
	if cfg.Displays != nil {
		cloned.Displays = make([]model.Display, len(cfg.Displays))
		copy(cloned.Displays, cfg.Displays)
		for i := range cloned.Displays {
			if cfg.Displays[i].Binding != nil {
				binding := *cfg.Displays[i].Binding
				cloned.Displays[i].Binding = &binding
			}
		}
	}
	if cfg.InputSchemes != nil {
		cloned.InputSchemes = make([]model.InputScheme, len(cfg.InputSchemes))
		copy(cloned.InputSchemes, cfg.InputSchemes)
	}
	if cfg.Targets != nil {
		cloned.Targets = make([]model.Target, len(cfg.Targets))
		copy(cloned.Targets, cfg.Targets)
		for i := range cloned.Targets {
			if cfg.Targets[i].Inputs != nil {
				cloned.Targets[i].Inputs = make([]model.TargetInput, len(cfg.Targets[i].Inputs))
				copy(cloned.Targets[i].Inputs, cfg.Targets[i].Inputs)
			}
		}
	}
	if cfg.Groups != nil {
		cloned.Groups = make([]model.Group, len(cfg.Groups))
		copy(cloned.Groups, cfg.Groups)
		for i := range cloned.Groups {
			if cfg.Groups[i].DisplayIDs != nil {
				cloned.Groups[i].DisplayIDs = make([]model.DisplayID, len(cfg.Groups[i].DisplayIDs))
				copy(cloned.Groups[i].DisplayIDs, cfg.Groups[i].DisplayIDs)
			}
		}
	}
	if cfg.Calibrations != nil {
		cloned.Calibrations = make([]config.CalibrationMetadata, len(cfg.Calibrations))
		copy(cloned.Calibrations, cfg.Calibrations)
		for i := range cloned.Calibrations {
			if cfg.Calibrations[i].Observation != nil {
				obs := *cfg.Calibrations[i].Observation
				if obs.Value != nil {
					value := *obs.Value
					obs.Value = &value
				}
				cloned.Calibrations[i].Observation = &obs
			}
			if cfg.Calibrations[i].ObservationIssue != nil {
				issue := *cfg.Calibrations[i].ObservationIssue
				cloned.Calibrations[i].ObservationIssue = &issue
			}
			if cfg.Calibrations[i].ConfirmedAt != nil {
				confirmedAt := *cfg.Calibrations[i].ConfirmedAt
				cloned.Calibrations[i].ConfirmedAt = &confirmedAt
			}
		}
	}
	return cloned
}

// ManagementGeneration 返回当前已记录的后台管理运行代（尚未读取管理快照时为空）。
func (s *Service) ManagementGeneration() model.RuntimeGeneration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.managementGeneration
}

// ReadVCP 通过唯一管理通道读取通用 DDC/CI VCP 特性（如亮度/对比度/音量/静音），
// 严格绑定 ExpectedGeneration 并核验响应与请求 DisplayID/Code 一致。
func (s *Service) ReadVCP(ctx context.Context, generation model.RuntimeGeneration, req model.VCPReadRequest) (model.VCPResult, model.RuntimeGeneration, error) {
	if err := req.Validate(); err != nil {
		return model.VCPResult{}, "", err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return model.VCPResult{}, "", err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementVCPGet,
		ExpectedGeneration: generation,
		Data:               data,
	})
	if err != nil {
		return model.VCPResult{}, "", err
	}
	if response.Generation != generation {
		return model.VCPResult{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台运行代已变更，请刷新后重试", nil)
	}
	var result model.VCPResult
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return model.VCPResult{}, response.Generation, err
	}
	if err := result.Validate(); err != nil {
		return model.VCPResult{}, response.Generation, err
	}
	if result.DisplayID != req.DisplayID || result.Code != req.Code {
		return model.VCPResult{}, response.Generation, model.NewError(model.CodeInvalidRequest, "VCP读回响应与请求的显示器或特性码不一致", nil)
	}
	return result, response.Generation, nil
}

// SetVCP 通过唯一管理通道写入通用 DDC/CI VCP 特性（合法支持 Value=0），
// 严格绑定 ExpectedGeneration 并核验返回结果契约。
func (s *Service) SetVCP(ctx context.Context, generation model.RuntimeGeneration, req model.VCPWriteRequest) (model.VCPResult, model.RuntimeGeneration, error) {
	if err := req.Validate(); err != nil {
		return model.VCPResult{}, "", err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return model.VCPResult{}, "", err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementVCPSet,
		ExpectedGeneration: generation,
		Data:               data,
	})
	if err != nil {
		return model.VCPResult{}, "", err
	}
	if response.Generation != generation {
		return model.VCPResult{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台运行代已变更，请刷新后重试", nil)
	}
	var result model.VCPResult
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return model.VCPResult{}, response.Generation, err
	}
	if err := result.Validate(); err != nil {
		return model.VCPResult{}, response.Generation, err
	}
	if result.DisplayID != req.DisplayID || result.Code != req.Code {
		return model.VCPResult{}, response.Generation, model.NewError(model.CodeInvalidRequest, "VCP写入响应与请求的显示器或特性码不一致", nil)
	}
	return result, response.Generation, nil
}

// TestDisplayInput 通过唯一管理通道对单台显示器执行即时输入切换测试（同时支持标准 vcp 与 lg_input_alt），
// 不要求预先绑定目标主机，严格绑定 ExpectedGeneration 并核验响应与请求 DisplayID/Scheme 一致。
func (s *Service) TestDisplayInput(ctx context.Context, generation model.RuntimeGeneration, displayID model.DisplayID, scheme model.InputScheme) (model.ManagementInputTestResponse, model.RuntimeGeneration, error) {
	req := model.ManagementInputTestRequest{
		DisplayID: displayID,
		Scheme:    scheme,
	}
	if err := req.Validate(); err != nil {
		return model.ManagementInputTestResponse{}, "", err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return model.ManagementInputTestResponse{}, "", err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementActionInputTest,
		ExpectedGeneration: generation,
		Data:               data,
	})
	if err != nil {
		return model.ManagementInputTestResponse{}, "", err
	}
	if response.Generation != generation {
		return model.ManagementInputTestResponse{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台运行代已变更，请刷新后重试", nil)
	}
	var result model.ManagementInputTestResponse
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return model.ManagementInputTestResponse{}, response.Generation, err
	}
	if err := result.Validate(); err != nil {
		return model.ManagementInputTestResponse{}, response.Generation, err
	}
	if result.DisplayID != req.DisplayID || result.Scheme != req.Scheme {
		return model.ManagementInputTestResponse{}, response.Generation, model.NewError(model.CodeInvalidRequest, "单屏输入测试响应与请求的显示器或输入方案不一致", nil)
	}
	return result, response.Generation, nil
}

// DiagnoseBackend 执行后台整体枚举与后端健康诊断，返回完整 BackendDiagnostic。
func (s *Service) DiagnoseBackend(ctx context.Context, generation model.RuntimeGeneration) (diagnostics.BackendDiagnostic, model.RuntimeGeneration, error) {
	data, err := json.Marshal(model.ManagementDiagnoseData{})
	if err != nil {
		return diagnostics.BackendDiagnostic{}, "", err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementDiagnose,
		ExpectedGeneration: generation,
		Data:               data,
	})
	if err != nil {
		return diagnostics.BackendDiagnostic{}, "", err
	}
	if response.Generation != generation {
		return diagnostics.BackendDiagnostic{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台运行代已变更，请刷新后重试", nil)
	}
	var result diagnostics.BackendDiagnostic
	if err := json.Unmarshal(response.Data, &result); err != nil {
		return diagnostics.BackendDiagnostic{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台诊断响应格式无效", err)
	}
	return result, response.Generation, nil
}

// DiagnoseDisplay 执行单台显示器的身份、协议能力及可选输入方案读回诊断。
func (s *Service) DiagnoseDisplay(ctx context.Context, generation model.RuntimeGeneration, displayID model.DisplayID, schemeID model.SchemeID) (diagnostics.Diagnostic, model.RuntimeGeneration, error) {
	if !model.ValidID(string(displayID)) {
		return diagnostics.Diagnostic{}, "", model.NewError(model.CodeInvalidRequest, "显示器逻辑ID无效", nil)
	}
	data, err := json.Marshal(model.ManagementDiagnoseData{DisplayID: displayID, SchemeID: schemeID})
	if err != nil {
		return diagnostics.Diagnostic{}, "", err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementDiagnose,
		ExpectedGeneration: generation,
		Data:               data,
	})
	if err != nil {
		return diagnostics.Diagnostic{}, "", err
	}
	if response.Generation != generation {
		return diagnostics.Diagnostic{}, response.Generation, model.NewError(model.CodeInvalidRequest, "后台运行代已变更，请刷新后重试", nil)
	}
	var result diagnostics.Diagnostic
	if err := json.Unmarshal(response.Data, &result); err != nil || result.Display.ID != displayID {
		return diagnostics.Diagnostic{}, response.Generation, model.NewError(model.CodeInvalidRequest, "单屏诊断响应格式无效或显示器不匹配", err)
	}
	return result, response.Generation, nil
}

// LoggingState 查询在线后台当前生效的日志配置与活跃日志路径。
func (s *Service) LoggingState(ctx context.Context) (model.ManagementLoggingState, error) {
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementLoggingGet,
	})
	if err != nil {
		return model.ManagementLoggingState{}, err
	}
	var state model.ManagementLoggingState
	if err := model.DecodeJSON(response.Data, &state); err != nil {
		return model.ManagementLoggingState{}, model.NewError(model.CodeInvalidRequest, "后台日志状态响应格式无效", err)
	}
	if err := state.Validate(); err != nil {
		return model.ManagementLoggingState{}, err
	}
	return state, nil
}

// UpdateLogging 经由在线后台唯一 settings.json 写锁协同落盘日志配置并原地热切换后台日志参数。
func (s *Service) UpdateLogging(ctx context.Context, cfg model.ManagementLoggingConfig) (model.ManagementLoggingState, error) {
	if err := cfg.Validate(); err != nil {
		return model.ManagementLoggingState{}, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return model.ManagementLoggingState{}, err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementLoggingSet,
		Data:   data,
	})
	if err != nil {
		return model.ManagementLoggingState{}, err
	}
	var state model.ManagementLoggingState
	if err := model.DecodeJSON(response.Data, &state); err != nil {
		return model.ManagementLoggingState{}, model.NewError(model.CodeInvalidRequest, "后台日志更新响应格式无效", err)
	}
	if err := state.Validate(); err != nil {
		return model.ManagementLoggingState{}, err
	}
	return state, nil
}

// CleanLogs 触发在线后台立即清理当前生效目录下的受控日志归档（displaykvmd / desktop）。
func (s *Service) CleanLogs(ctx context.Context, retentionDays *int) (model.ManagementLoggingCleanResult, error) {
	req := model.ManagementLoggingCleanRequest{RetentionDays: retentionDays}
	if err := req.Validate(); err != nil {
		return model.ManagementLoggingCleanResult{}, err
	}
	var data json.RawMessage
	if retentionDays != nil {
		encoded, err := json.Marshal(req)
		if err != nil {
			return model.ManagementLoggingCleanResult{}, err
		}
		data = encoded
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementLoggingClean,
		Data:   data,
	})
	if err != nil {
		return model.ManagementLoggingCleanResult{}, err
	}
	var result model.ManagementLoggingCleanResult
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return model.ManagementLoggingCleanResult{}, model.NewError(model.CodeInvalidRequest, "后台日志清理响应格式无效", err)
	}
	if err := result.Validate(); err != nil {
		return model.ManagementLoggingCleanResult{}, err
	}
	return result, nil
}

// HistoryList 查询在线后台当前配置改动历史列表与保存步数配置。
func (s *Service) HistoryList(ctx context.Context) (model.ManagementHistoryListResponse, error) {
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementHistoryList,
	})
	if err != nil {
		return model.ManagementHistoryListResponse{}, err
	}
	var out model.ManagementHistoryListResponse
	if err := model.DecodeJSON(response.Data, &out); err != nil {
		return model.ManagementHistoryListResponse{}, model.NewError(model.CodeInvalidRequest, "后台配置历史列表响应格式无效", err)
	}
	if err := out.Validate(); err != nil {
		return model.ManagementHistoryListResponse{}, err
	}
	if out.Items == nil {
		out.Items = []model.ManagementHistoryEntry{}
	}
	return out, nil
}

// HistorySetConfig 经由在线后台唯一写锁更新 history_max_steps（0–50）并立即裁剪历史快照。
func (s *Service) HistorySetConfig(ctx context.Context, maxSteps int) (model.ManagementHistoryConfig, error) {
	cfg := model.ManagementHistoryConfig{MaxSteps: maxSteps}
	if err := cfg.Validate(); err != nil {
		return model.ManagementHistoryConfig{}, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return model.ManagementHistoryConfig{}, err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementHistorySetConfig,
		Data:   data,
	})
	if err != nil {
		return model.ManagementHistoryConfig{}, err
	}
	var out model.ManagementHistoryConfig
	if err := model.DecodeJSON(response.Data, &out); err != nil {
		return model.ManagementHistoryConfig{}, model.NewError(model.CodeInvalidRequest, "后台配置历史步数响应格式无效", err)
	}
	if err := out.Validate(); err != nil {
		return model.ManagementHistoryConfig{}, err
	}
	return out, nil
}

// HistoryUndo 触发在线后台一键撤销上一步配置变更（返回完整 ManagementResponse 供调用方等待热重载终态）。
func (s *Service) HistoryUndo(ctx context.Context) (model.ManagementResponse, model.ManagementHistoryActionResult, error) {
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementHistoryUndo,
	})
	if err != nil {
		return model.ManagementResponse{}, model.ManagementHistoryActionResult{}, err
	}
	var out model.ManagementHistoryActionResult
	if err := model.DecodeJSON(response.Data, &out); err != nil {
		return response, model.ManagementHistoryActionResult{}, model.NewError(model.CodeInvalidRequest, "后台历史撤销响应格式无效", err)
	}
	if err := out.Validate(); err != nil {
		return response, model.ManagementHistoryActionResult{}, err
	}
	return response, out, nil
}

// HistoryRestore 触发在线后台按快照 ID 回退配置（返回完整 ManagementResponse 供调用方等待热重载终态）。
func (s *Service) HistoryRestore(ctx context.Context, snapshotID string) (model.ManagementResponse, model.ManagementHistoryActionResult, error) {
	req := model.ManagementHistoryRestoreRequest{SnapshotID: snapshotID}
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, model.ManagementHistoryActionResult{}, err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return model.ManagementResponse{}, model.ManagementHistoryActionResult{}, err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementHistoryRestore,
		Data:   data,
	})
	if err != nil {
		return model.ManagementResponse{}, model.ManagementHistoryActionResult{}, err
	}
	var out model.ManagementHistoryActionResult
	if err := model.DecodeJSON(response.Data, &out); err != nil {
		return response, model.ManagementHistoryActionResult{}, model.NewError(model.CodeInvalidRequest, "后台历史回退响应格式无效", err)
	}
	if err := out.Validate(); err != nil {
		return response, model.ManagementHistoryActionResult{}, err
	}
	return response, out, nil
}

// UpdateSettings 经由在线后台唯一 settings.json 写锁协同更新桌面与运行工具设置。
func (s *Service) UpdateSettings(ctx context.Context, req model.ManagementSettingsUpdateRequest) (model.ManagementSettingsUpdateResult, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}
	response, err := s.Management(ctx, model.ManagementRequest{
		Action: model.ManagementSettingsSet,
		Data:   data,
	})
	if err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}
	var out model.ManagementSettingsUpdateResult
	if err := model.DecodeJSON(response.Data, &out); err != nil {
		return model.ManagementSettingsUpdateResult{}, model.NewError(model.CodeInvalidRequest, "后台设置更新响应格式无效", err)
	}
	if err := out.Validate(); err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}
	return out, nil
}
