package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

func (s *Server) handleDisplaysBind(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		DisplayID  model.DisplayID         `json:"display_id,omitempty"`
		Name       string                  `json:"name"`
		BackendID  string                  `json:"backend_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "身份绑定需要明确确认"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 256 || req.BackendID == "" {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, message: "显示器名称和扫描设备标识不能为空"})
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	if err := m.ensureReadyForEdit(req.Generation); err != nil {
		s.writeError(w, 0, err)
		return
	}
	id := req.DisplayID
	if id == "" {
		generated, err := freshID("display-")
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		id = model.DisplayID(generated)
	}
	if !model.ValidID(string(id)) {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "display_id", message: "显示器逻辑ID无效"})
		return
	}
	m.mu.Lock()
	cfg := m.cfg
	cfg.Displays = append([]model.Display(nil), m.cfg.Displays...)
	devices := append([]model.Device(nil), m.devices...)
	gen := m.generation
	m.mu.Unlock()
	if !hasConfiguredDisplay(cfg.Displays, id) {
		cfg.Displays = append(cfg.Displays, model.Display{ID: id, Name: name})
	}
	// 严格委托核心 identity.Bind 校验一对一身份与路径绑定，绝不自动合并歧义设备。
	displays, err := identity.Bind(cfg.Displays, devices, id, req.BackendID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	for i := range displays {
		if displays[i].ID == id {
			displays[i].Name = name
		}
	}
	cfg.Displays = displays
	if err := cfg.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := m.prepareCommit(r.Context(), gen, model.ManagementPrepareConfig, "", cfg); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplaysQuickBind(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		DisplayID  model.DisplayID         `json:"display_id,omitempty"`
		BackendID  string                  `json:"backend_id"`
		Name       string                  `json:"name"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 256 || strings.TrimSpace(req.BackendID) == "" {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, message: "显示器名称和扫描设备标识不能为空"})
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	if err := m.loadSnapshot(r.Context()); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	gen := m.generation
	if req.Generation != "" && req.Generation != gen {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已过期，请刷新后重试"})
		return
	}
	if m.hasPendingCommitLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未完成的提交，请先处理原提交"})
		return
	}
	devices := append([]model.Device(nil), m.devices...)
	baseCfg := m.cfg
	m.mu.Unlock()

	hasBackendDevice := func(list []model.Device, bid string) bool {
		for _, dev := range list {
			if dev.BackendID == bid {
				return true
			}
		}
		return false
	}
	if !hasBackendDevice(devices, req.BackendID) && m.service != nil {
		if snapDevs := m.service.DevicesSnapshot(); hasBackendDevice(snapDevs, req.BackendID) {
			devices = snapDevs
		} else if backend, _, bErr := m.service.DiagnoseBackend(r.Context(), gen); bErr == nil && backend.Available {
			devices = append([]model.Device(nil), backend.Devices...)
			m.mu.Lock()
			m.devices = append([]model.Device(nil), devices...)
			m.mu.Unlock()
		}
	}

	id := req.DisplayID
	if id == "" {
		generated, err := freshID("display-")
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		id = model.DisplayID(generated)
	}
	if !model.ValidID(string(id)) {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "display_id", message: "显示器逻辑ID无效"})
		return
	}
	cfg, err := cloneFullConfig(baseCfg)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !hasConfiguredDisplay(cfg.Displays, id) {
		cfg.Displays = append(cfg.Displays, model.Display{ID: id, Name: name})
	}
	displays, err := identity.Bind(cfg.Displays, devices, id, req.BackendID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	for i := range displays {
		if displays[i].ID == id {
			displays[i].Name = name
		}
	}
	cfg.Displays = displays
	if err := m.commitConfigOneClick(r.Context(), cfg); err != nil {
		s.writeError(w, 0, err)
		return
	}

	// 一键绑定并热重载成功后立即探测该屏并写入内存缓存，免去用户二次手动点检测。
	m.mu.Lock()
	newGen := m.generation
	m.mu.Unlock()
	if newGen != "" {
		if snap, _, _ := m.probeDisplay(r.Context(), newGen, id, ""); snap != nil {
			m.mu.Lock()
			m.diagnostics[id] = snap
			m.mu.Unlock()
		}
	}
	s.BroadcastState()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayCalibrationBegin(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		TargetID   model.TargetID          `json:"target_id,omitempty"`
		PortName   string                  `json:"port_name"`
		Protocol   model.InputProtocol     `json:"protocol"`
		VCPCode    *uint8                  `json:"vcp_code,omitempty"`
		Value      uint16                  `json:"value"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	portName := strings.TrimSpace(req.PortName)
	if portName == "" || len(portName) > 256 {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "port_name", message: "端口名称不能为空且不超过256字节"})
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	if err := m.ensureReadyForEdit(req.Generation); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	diag := m.diagnostic
	gen := m.generation
	targets := m.cfg.Targets
	m.calibration = nil
	m.calibrationEv = nil
	m.mu.Unlock()

	if diag == nil || diag.Display.ID != displayID || !diag.CanCalibrate || diag.IdentityIssue != nil || diag.BackendIssue != nil {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "请先对当前显示器执行诊断并确认唯一身份后再校准"})
		return
	}
	targetID := req.TargetID
	if targetID == "" {
		generated, err := freshID("target-")
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		targetID = model.TargetID(generated)
	} else {
		found := false
		for _, t := range targets {
			if t.ID == targetID {
				found = true
				break
			}
		}
		if !found {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeNotFound, field: "target_id", message: "目标主机不存在"})
			return
		}
	}
	schemeID, err := freshID("input-")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	// 优先尊重显式传入的 vcp_code，仅在标准 VCP 协议省略时默认 0x60；
	// LG 原生协议严禁附带非零标准 VCP 码，最终统一交由 scheme.Validate() 核验协议契约。
	scheme := model.InputScheme{
		ID:       model.SchemeID(schemeID),
		Protocol: req.Protocol,
		Value:    req.Value,
	}
	if req.VCPCode != nil {
		scheme.VCPCode = *req.VCPCode
	} else if scheme.Protocol == model.ProtocolVCP {
		scheme.VCPCode = 0x60
	}
	if err := scheme.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	payload := model.ManagementCalibrationBeginData{
		DisplayID: displayID,
		TargetID:  targetID,
		PortName:  portName,
		Scheme:    scheme,
	}
	response, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             model.ManagementCalibrationBegin,
		ExpectedGeneration: gen,
	}, payload)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if err := validCalibrationSession(response.Session, gen); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	var evidence diagnostics.CalibrationEvidence
	if err := json.Unmarshal(response.Session.Evidence, &evidence); err != nil ||
		evidence.DisplayID != displayID || evidence.TargetID != targetID ||
		evidence.PortName != portName || evidence.Scheme != scheme ||
		(evidence.Basis != diagnostics.BasisManual && evidence.Basis != diagnostics.BasisReadback) {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "校准回执依据与请求参数不一致"})
		return
	}
	m.mu.Lock()
	m.calibration = response.Session
	m.calibrationEv = &evidence
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayCalibrationCancel(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.displays
	m.mu.Lock()
	m.calibration = nil
	m.calibrationEv = nil
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayCalibrationPrepare(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		SessionID  string                  `json:"session_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "保存校准前需要明确人工确认"})
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	if err := m.ensureReadyForEdit(req.Generation); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	session := m.calibration
	gen := m.generation
	m.mu.Unlock()
	if err := validCalibrationSession(session, gen); err != nil {
		s.writeError(w, http.StatusConflict, err)
		return
	}
	if req.SessionID != "" && req.SessionID != session.ID {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "session_id", message: "校准会话已变更，请重新校准"})
		return
	}
	if err := m.prepareCommit(r.Context(), gen, model.ManagementPrepareCalibration, session.ID, nil); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplaysCommitApply(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	m.mu.Lock()
	commit, known, attempted, gen := m.commit, m.commitKnown, m.applyAttempted, m.generation
	m.mu.Unlock()
	if !req.Confirmed || commit == nil || !known || attempted || commit.Phase != model.CommitAccepted ||
		commit.PreparedGeneration != gen || req.Generation != gen || req.CommitID != commit.ID {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前提交不可应用，请核对提交编号与确认状态"})
		return
	}

	response, synced, err := m.commits.apply(r.Context(), commitApplyOptions{
		Scope:             "displays",
		Generation:        gen,
		CommitID:          commit.ID,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "应用提交结果未知，请查询原提交编号而非重试",
		InvalidReceiptMsg: "后台未返回匹配的提交回执",
		BeforeSend: func() {
			// 发送 Apply 前即关闭可应用开关并标记 applyAttempted，防止断连、超时或双击造成重放。
			m.mu.Lock()
			m.commitKnown = false
			m.applyAttempted = true
			m.commit = &model.CommitStatus{ID: commit.ID, Kind: commit.Kind, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.mu.Unlock()
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	if synced && m.service != nil {
		if newCfg, _, ok := m.service.ConfigSnapshot(); ok {
			newGen := m.service.ManagementGeneration()
			if newGen == "" && copyCommit.EffectiveGeneration != "" {
				newGen = copyCommit.EffectiveGeneration
			}
			if newGen != "" && m.generation != newGen {
				m.diagnostic = nil
				m.calibration = nil
				m.calibrationEv = nil
				m.clearTrialLocked()
				m.generation = newGen
			}
			m.cfg = newCfg
			m.pruneDiagnosticsLocked(newCfg.Displays)
			if devs := m.service.DevicesSnapshot(); len(devs) > 0 {
				m.devices = devs
			}
		}
	}
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplaysCommitQuery(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		CommitID model.RequestID `json:"commit_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	m.mu.Lock()
	commit := m.commit
	m.mu.Unlock()
	if commit == nil || req.CommitID != commit.ID {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "commit_id", message: "只能查询本页面已登记的原提交编号"})
		return
	}
	response, err := m.commits.query(r.Context(), "displays", commit.ID, "", "后台未返回匹配的提交状态", nil)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	// 查询可恢复 Prepare 丢失的 accepted 回执，但 Apply 一旦发起就永不重新开放 Apply。
	m.commitKnown = copyCommit.Phase == model.CommitAccepted && !m.applyAttempted
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (m *displaysModule) prepareCommit(ctx context.Context, gen model.RuntimeGeneration, action model.ManagementAction, sessionID string, data any) error {
	var encoded json.RawMessage
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		encoded = raw
	}
	response, err := m.commits.prepare(ctx, commitPrepareOptions{
		Scope:             "displays",
		Action:            action,
		Generation:        gen,
		SessionID:         sessionID,
		Confirmed:         true,
		Data:              encoded,
		RequireAccepted:   true,
		CheckResponseGen:  true,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "提交预备结果未知，请查询原提交编号而非重试",
		InvalidReceiptMsg: "后台预备回执不完整或运行代不匹配",
		BeforeSend: func(id model.RequestID) {
			// 发送 Prepare 前先登记本地原提交 ID，即使应答丢失也只允许查询该 ID，绝不重发第二次 Prepare。
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: action, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = false
			m.mu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	m.commitKnown = true
	m.mu.Unlock()
	return nil
}

// commitConfigOneClick 通过共享提交流水线在单次原子请求内执行
// Validate -> PrepareConfig -> ApplyCommit -> settleHotReloadCommit -> HotReloadSync，
// 并同步刷新 displaysModule 状态（保留存活显示器的内存诊断缓存并清除旧代试切状态）。
func (m *displaysModule) commitConfigOneClick(ctx context.Context, cfg config.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	var encoded bytes.Buffer
	if err := config.Encode(&encoded, cfg); err != nil {
		return err
	}
	m.mu.Lock()
	gen := m.generation
	m.mu.Unlock()
	if gen == "" {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "尚未读取后台运行代，请先刷新"}
	}
	applyResp, synced, err := m.commits.executeOneClick(ctx, oneClickCommitOptions{
		Scope:             "displays",
		PrepareAction:     model.ManagementPrepareConfig,
		Generation:        gen,
		Data:              encoded.Bytes(),
		PrepareConfirmed:  true,
		PrepareInvalidMsg: "后台未返回有效的预备提交回执",
		ApplyInvalidMsg:   "后台未返回匹配的应用提交回执",
		FailedFallbackMsg: "配置保存未生效",
	})
	if err != nil {
		return err
	}
	m.syncAfterSave(ctx, applyResp, synced)
	return nil
}

func validCalibrationSession(session *model.CalibrationSession, generation model.RuntimeGeneration) error {
	if session == nil || session.Generation != generation || !session.ExpiresAt.After(time.Now()) {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "校准或试切会话已过期，请重新开始"}
	}
	return nil
}
