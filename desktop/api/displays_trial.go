package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

func (m *displaysModule) clearTrialLocked() {
	m.trial = nil
	m.progress = diagnostics.TrialProgress{}
	m.trialInFlight = false
	m.trialUncertain = false
	m.observed = make(map[string]bool)
}

func (m *displaysModule) hasOpenTrialLocked() bool {
	return m.trialInFlight || m.trialUncertain || m.trial != nil && !m.progress.Stopped && m.progress.Next < m.progress.Total
}

func (s *Server) handleDisplayTrialStart(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		TargetID   model.TargetID          `json:"target_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "开始试切需要明确确认"})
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
	gen, cfg := m.generation, m.cfg
	devices := append([]model.Device(nil), m.devices...)
	m.mu.Unlock()

	resolved, err := identity.Resolve(cfg.Displays, devices)
	if err != nil {
		s.writeError(w, http.StatusConflict, err)
		return
	}
	known := false
	for _, res := range resolved {
		if res.DisplayID == displayID && res.Error == nil && res.Device != nil {
			known = true
			break
		}
	}
	if !known {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeIdentityAmbiguous, message: "请先扫描并确认该显示器身份唯一后再试切"})
		return
	}
	mapped := false
	for _, target := range cfg.Targets {
		if target.ID == req.TargetID {
			for _, in := range target.Inputs {
				if in.DisplayID == displayID {
					mapped = true
					break
				}
			}
		}
	}
	if !mapped {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "target_id", message: "所选目标未映射当前显示器"})
		return
	}
	requestID, err := freshID("trial-")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	switchReq := model.SwitchRequest{
		ID:         model.RequestID(requestID),
		TargetID:   req.TargetID,
		DisplayIDs: []model.DisplayID{displayID},
	}
	response, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             model.ManagementTrialBegin,
		ExpectedGeneration: gen,
	}, model.ManagementTrialBeginData{Requests: []model.SwitchRequest{switchReq}})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if err := validCalibrationSession(response.Session, gen); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	var progress diagnostics.TrialProgress
	if err := json.Unmarshal(response.Session.Progress, &progress); err != nil ||
		progress.Total != 1 || progress.Next != 0 || len(progress.Results) != 0 || progress.Running || progress.Stopped {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台试切计划回执无效"})
		return
	}
	m.mu.Lock()
	m.trial = response.Session
	m.progress = progress
	m.trialUncertain = false
	m.observed = make(map[string]bool)
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayTrialStep(w http.ResponseWriter, r *http.Request) {
	s.handleDisplayTrialAction(w, r, false)
}

func (s *Server) handleDisplayTrialStop(w http.ResponseWriter, r *http.Request) {
	s.handleDisplayTrialAction(w, r, true)
}

func (s *Server) handleDisplayTrialAction(w http.ResponseWriter, r *http.Request, stop bool) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		SessionID  string                  `json:"session_id,omitempty"`
		Confirmed  bool                    `json:"confirmed,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	// trial/stop 允许在 trial/step 阻塞等待期间并发进入以取消同一后台试切会话。
	if !stop {
		if !m.opMu.TryLock() {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
			return
		}
		defer m.opMu.Unlock()
	}

	m.mu.Lock()
	session, gen := m.trial, m.generation
	if session == nil {
		if stop {
			// 无活跃试切或后台热重载已清理会话时，Stop 始终幂等归零并返回干净视图，避免用户被僵尸状态卡死。
			m.clearTrialLocked()
			m.mu.Unlock()
			s.writeJSON(w, http.StatusOK, m.view())
			return
		}
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前没有活跃的试切会话"})
		return
	}
	if req.SessionID != "" && req.SessionID != session.ID {
		if stop {
			m.clearTrialLocked()
			m.mu.Unlock()
			s.writeJSON(w, http.StatusOK, m.view())
			return
		}
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "session_id", message: "试切会话编号不匹配"})
		return
	}
	if !stop {
		if !req.Confirmed || m.trialInFlight || m.trialUncertain || m.progress.Running || m.progress.Stopped || m.progress.Next >= m.progress.Total {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前试切不可步进，请确认状态"})
			return
		}
		if req.Generation != "" && req.Generation != gen {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变更"})
			return
		}
		if err := validCalibrationSession(session, gen); err != nil {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, err)
			return
		}
		m.trialInFlight = true
	}
	m.mu.Unlock()

	action := model.ManagementTrialStep
	if stop {
		action = model.ManagementTrialStop
	}
	response, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             action,
		ExpectedGeneration: session.Generation,
		SessionID:          session.ID,
		Confirmed:          !stop,
	}, nil)

	m.mu.Lock()
	if !stop {
		m.trialInFlight = false
	}
	if err != nil {
		if stop {
			code := model.CodeOf(err)
			if code == model.CodeInvalidRequest || code == model.CodeNotFound || code == model.CodeBackendUnavailable {
				// 后台会话已过期或随热重载清除，清空本地试切状态并返回干净视图。
				m.clearTrialLocked()
				m.mu.Unlock()
				s.writeJSON(w, http.StatusOK, m.view())
				return
			}
		}
		if !stop && !isAmbiguousTransportErr(err) {
			// 本地忙态或后台执行前确定性业务拒绝：未派发硬件切换，不误置 trialUncertain，按真实状态码透传。
			m.mu.Unlock()
			s.writeError(w, 0, err)
			return
		}
		m.trialUncertain = true
		m.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	var progress diagnostics.TrialProgress
	if response.Session == nil || response.Session.ID != session.ID ||
		json.Unmarshal(response.Session.Progress, &progress) != nil ||
		progress.Total != m.progress.Total || progress.Next < 0 || progress.Next > progress.Total {
		m.trialUncertain = true
		m.mu.Unlock()
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "试切进度回执不完整"})
		return
	}
	for _, res := range progress.Results {
		if res.Validate() != nil {
			m.trialUncertain = true
			m.mu.Unlock()
			s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "试切逐屏证据无效"})
			return
		}
	}
	// Stop 可能早于正在返回的 Step 落回；仅接受单调递增进度并保留 Stopped 标记，避免丢失已回收的硬件证据。
	if progress.Next >= m.progress.Next && len(progress.Results) >= len(m.progress.Results) {
		progress.Stopped = progress.Stopped || m.progress.Stopped || stop
		m.progress = progress
	} else if stop {
		m.progress.Stopped = true
	}
	m.trial = response.Session
	m.trialUncertain = false
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayTrialConfirm(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		RequestID model.RequestID `json:"request_id"`
		DisplayID model.DisplayID `json:"display_id"`
		Confirmed bool            `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "记录画面确认需要 confirmed=true"})
		return
	}
	m.mu.Lock()
	found := false
	hasSent := false
	for _, res := range m.progress.Results {
		if res.RequestID != req.RequestID {
			continue
		}
		for _, d := range res.Displays {
			if d.DisplayID == req.DisplayID {
				found = true
				if d.SentAt != nil && !d.SentAt.IsZero() {
					hasSent = true
					m.observed[string(res.RequestID)+"/"+string(d.DisplayID)] = true
				}
				break
			}
		}
	}
	m.mu.Unlock()
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, message: "未找到对应的试切结果记录"})
		return
	}
	if !hasSent {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "该试切项尚无有效发送证据，无法确认画面"})
		return
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

type displayTestInputResponse struct {
	DisplayID         model.DisplayID         `json:"display_id"`
	State             model.ExecutionState    `json:"state"`
	SentAt            *time.Time              `json:"sent_at,omitempty"`
	BeforeValue       *uint16                 `json:"before_value,omitempty"`
	ObservedValue     *uint16                 `json:"observed_value,omitempty"`
	Observation       *model.InputObservation `json:"observation,omitempty"`
	ReadbackUnchanged bool                    `json:"readback_unchanged,omitempty"`
	CurrentInputLabel string                  `json:"current_input_label,omitempty"`
	Message           string                  `json:"message"`
}

func (s *Server) handleDisplayTestInput(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req struct {
		SchemeID model.SchemeID      `json:"scheme_id,omitempty"`
		Protocol model.InputProtocol `json:"protocol,omitempty"`
		VCPCode  *uint8              `json:"vcp_code,omitempty"`
		Value    *uint16             `json:"value,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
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
	cfg := m.cfg
	m.mu.Unlock()

	if !hasConfiguredDisplay(cfg.Displays, displayID) {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "display_id", message: "请先绑定该显示器后再执行输入测试"})
		return
	}

	var scheme model.InputScheme
	if req.SchemeID != "" {
		found := false
		for _, sc := range cfg.InputSchemes {
			if sc.ID == req.SchemeID {
				scheme = sc
				found = true
				break
			}
		}
		if !found {
			s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "scheme_id", message: "未找到指定的输入方案"})
			return
		}
	} else {
		protocol := req.Protocol
		if protocol == "" {
			protocol = model.ProtocolVCP
		}
		if req.Value == nil || *req.Value == 0 {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "value", message: "输入值必须为 1 至 65535"})
			return
		}
		var vcpCode uint8
		if req.VCPCode != nil {
			vcpCode = *req.VCPCode
		} else if protocol == model.ProtocolVCP {
			vcpCode = 0x60
		}
		scheme = model.InputScheme{
			ID:       "test-input",
			Protocol: protocol,
			VCPCode:  vcpCode,
			Value:    *req.Value,
		}
	}
	if err := scheme.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	// 统一走单屏 input_test 管理 RPC，无论标准 VCP 0x60 还是 LG 专用协议（lg_input_alt）
	// 均无需预先绑定目标主机即可即时测试。
	testRes, _, err := m.service.TestDisplayInput(r.Context(), gen, displayID, scheme)
	if err != nil {
		s.writeJSON(w, http.StatusOK, displayTestInputResponse{
			DisplayID: displayID,
			State:     model.StateFailed,
			Message:   err.Error(),
		})
		return
	}

	targetLabel := formatInputSchemeLabel(scheme.Protocol, scheme.Value)
	resp := displayTestInputResponse{
		DisplayID:         displayID,
		State:             testRes.State,
		SentAt:            testRes.SentAt,
		BeforeValue:       testRes.BeforeValue,
		ObservedValue:     testRes.ObservedValue,
		Observation:       testRes.Observation,
		ReadbackUnchanged: testRes.ReadbackUnchanged,
		CurrentInputLabel: targetLabel,
	}
	var observedVal *uint16
	if testRes.ObservedValue != nil && *testRes.ObservedValue > 0 {
		v := *testRes.ObservedValue
		observedVal = &v
	} else if testRes.Observation != nil && testRes.Observation.Value != nil && *testRes.Observation.Value > 0 {
		v := *testRes.Observation.Value
		observedVal = &v
		resp.ObservedValue = &v
	}

	switch {
	case testRes.State == model.StateConfirmed:
		label := targetLabel
		if observedVal != nil {
			label = formatInputSchemeLabel(scheme.Protocol, *observedVal)
		}
		resp.CurrentInputLabel = label
		resp.Message = fmt.Sprintf("已发送并读回确认输入源为 %s（仍请目视确认画面）", label)
	case testRes.ReadbackUnchanged:
		observedLabel := targetLabel
		if observedVal != nil {
			observedLabel = formatInputSchemeLabel(scheme.Protocol, *observedVal)
		}
		resp.CurrentInputLabel = observedLabel
		if scheme.Protocol == model.ProtocolVCP {
			resp.Message = fmt.Sprintf("已发送输入切换指令（目标 %s），但写后读回仍为 %s。请检查端口编号是否正确，若为 LG 显示器建议改试「LG 专用输入协议（lg_input_alt）」", targetLabel, observedLabel)
		} else {
			resp.Message = fmt.Sprintf("已发送输入切换指令（目标 %s），但写后读回仍为 %s，请检查端口编号并目视确认屏幕画面", targetLabel, observedLabel)
		}
	case testRes.State == model.StateSent:
		if scheme.Protocol == model.ProtocolLGInputAlt {
			resp.Message = fmt.Sprintf("已通过 LG 专用输入协议（lg_input_alt）发送输入切换指令（%s）；该协议不支持自动读回，请目视确认屏幕画面变化", targetLabel)
		} else {
			resp.Message = fmt.Sprintf("已发送输入切换指令（%s），请目视确认屏幕画面变化", targetLabel)
		}
	default:
		if testRes.Message != "" {
			resp.Message = testRes.Message
		} else if testRes.Error != nil && testRes.Error.Message != "" {
			resp.Message = testRes.Error.Message
		} else {
			resp.Message = "测试切换已提交但结果未知，请目视确认屏幕画面"
		}
	}

	// 标准 VCP 0x60 读回有效时同步刷新内存诊断缓存并广播状态。
	if scheme.Protocol == model.ProtocolVCP && observedVal != nil {
		label := formatInputPortLabel(*observedVal)
		m.mu.Lock()
		if existing := m.diagnostics[displayID]; existing != nil {
			existing.ProbedAt = time.Now().UTC()
			existing.DDCStatus = "ok"
			existing.DDCMessage = ""
			existing.Readable = true
			existing.CurrentInputCode = 0x60
			vCopy := *observedVal
			existing.CurrentInputValue = &vCopy
			existing.CurrentInputLabel = label
		}
		m.mu.Unlock()
		s.BroadcastState()
	}

	s.writeJSON(w, http.StatusOK, resp)
}
