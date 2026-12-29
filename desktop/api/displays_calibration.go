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
	"github.com/orzlee/displayKvm/internal/model"
)

type calibrationBeginRequest struct {
	Generation model.RuntimeGeneration `json:"generation"`
	TargetID   model.TargetID          `json:"target_id,omitempty"`
	PortName   string                  `json:"port_name"`
	Protocol   model.InputProtocol     `json:"protocol"`
	VCPCode    *uint8                  `json:"vcp_code,omitempty"`
	Value      uint16                  `json:"value"`
}

func resolveCalibrationTargetID(requested model.TargetID, targets []model.Target) (model.TargetID, error) {
	if requested == "" {
		generated, err := freshID("target-")
		if err != nil {
			return "", err
		}
		return model.TargetID(generated), nil
	}
	for _, t := range targets {
		if t.ID == requested {
			return requested, nil
		}
	}
	return "", &apiError{status: http.StatusBadRequest, code: model.CodeNotFound, field: "target_id", message: "目标主机不存在"}
}

func buildCalibrationScheme(req calibrationBeginRequest) (model.InputScheme, error) {
	schemeID, err := freshID("input-")
	if err != nil {
		return model.InputScheme{}, err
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
		return model.InputScheme{}, err
	}
	return scheme, nil
}

func decodeAndVerifyCalibrationEvidence(
	session *model.CalibrationSession,
	gen model.RuntimeGeneration,
	displayID model.DisplayID,
	targetID model.TargetID,
	portName string,
	scheme model.InputScheme,
) (*diagnostics.CalibrationEvidence, error) {
	if err := validCalibrationSession(session, gen); err != nil {
		return nil, err
	}
	var evidence diagnostics.CalibrationEvidence
	if err := json.Unmarshal(session.Evidence, &evidence); err != nil ||
		evidence.DisplayID != displayID || evidence.TargetID != targetID ||
		evidence.PortName != portName || evidence.Scheme != scheme ||
		(evidence.Basis != diagnostics.BasisManual && evidence.Basis != diagnostics.BasisReadback) {
		return nil, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "校准回执依据与请求参数不一致"}
	}
	return &evidence, nil
}

func (s *Server) handleDisplayCalibrationBegin(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req calibrationBeginRequest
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
	targetID, err := resolveCalibrationTargetID(req.TargetID, targets)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	scheme, err := buildCalibrationScheme(req)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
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
	evidence, err := decodeAndVerifyCalibrationEvidence(response.Session, gen, displayID, targetID, portName, scheme)
	if err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	m.mu.Lock()
	m.calibration = response.Session
	m.calibrationEv = evidence
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayCalibrationCancel(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.displays
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()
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

func (m *displaysModule) applySyncedCommitResult(response model.ManagementResponse, synced bool) {
	var (
		newCfg config.Config
		newGen model.RuntimeGeneration
		cfgOK  bool
		devs   []model.Device
		devsOK bool
	)
	if synced && m.service != nil {
		if c, _, ok := m.service.ConfigSnapshot(); ok {
			newCfg, cfgOK = c, true
			newGen = m.service.ManagementGeneration()
			if newGen == "" && response.Commit != nil && response.Commit.EffectiveGeneration != "" {
				newGen = response.Commit.EffectiveGeneration
			}
			devs, devsOK = m.service.DevicesSnapshotState()
		}
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	if cfgOK {
		m.applySyncedServiceStateLocked(newCfg, newGen, devs, devsOK)
	}
	m.mu.Unlock()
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

	commitCopy := *commit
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
		OnRejected: func() {
			// 本地 app.ErrBusy 或后台执行前确定性拒绝：未消费预备单，核对归属后恢复为可重试的 CommitAccepted。
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == commit.ID {
				restored := commitCopy
				restored.Phase = model.CommitAccepted
				m.commit = &restored
				m.commitKnown = true
				m.applyAttempted = false
			}
			m.mu.Unlock()
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	m.applySyncedCommitResult(response, synced)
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
	switch {
	case !m.applyAttempted && copyCommit.Phase == model.CommitUnknown && copyCommit.Kind == "" && response.Generation == m.generation:
		// 同代活连接确认后台未登记该 Prepare 提交（孤儿 CommitUnknown），自动清除本地锁解锁页面。
		m.commit = nil
		m.commitKnown = false
		m.applyAttempted = false
	case copyCommit.Phase == model.CommitAccepted && response.Generation == m.generation &&
		((copyCommit.PreparedGeneration == "" && (m.commit == nil || m.commit.PreparedGeneration == "" || m.commit.PreparedGeneration == m.generation)) ||
			copyCommit.PreparedGeneration == m.generation):
		// 同代活连接权威确认提交仍处于 CommitAccepted（说明此前 Apply 在到达后台前超时或被拒未被消费），
		// 复位 applyAttempted 允许重新应用；CommitUnknown / CommitApplying / CommitApplied / CommitFailed 绝不重开 CanApply。
		if copyCommit.PreparedGeneration == "" {
			copyCommit.PreparedGeneration = m.generation
		}
		m.commit = &copyCommit
		m.applyAttempted = false
		m.commitKnown = true
	default:
		m.commit = &copyCommit
		m.commitKnown = false
	}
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
		OnRejected: func(id model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == id {
				m.commit = nil
				m.commitKnown = false
				m.applyAttempted = false
			}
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
		BeforePrepare: func(id model.RequestID) {
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: model.ManagementPrepareConfig, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = false
			m.mu.Unlock()
		},
		BeforeApply: func(id model.RequestID) {
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: model.ManagementPrepareConfig, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = true
			m.mu.Unlock()
		},
		OnRejected: func(id model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == id {
				m.commit = nil
				m.commitKnown = false
				m.applyAttempted = false
			}
			m.mu.Unlock()
		},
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
