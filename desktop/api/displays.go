package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

// inputPreset 仅作为前端快捷输入参考列表，不替代硬件真实校准或自动填充映射。
type inputPreset struct {
	ID       string              `json:"id"`
	Label    string              `json:"label"`
	Protocol model.InputProtocol `json:"protocol"`
	VCPCode  uint8               `json:"vcp_code"`
	Value    uint16              `json:"value"`
}

var standardInputPresets = []inputPreset{
	{ID: "dp1", Label: "DisplayPort 1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15},
	{ID: "dp2", Label: "DisplayPort 2", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 16},
	{ID: "hdmi1", Label: "HDMI 1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
	{ID: "hdmi2", Label: "HDMI 2", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 18},
	{ID: "usbc", Label: "USB-C / Thunderbolt", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 27},
	{ID: "dvi1", Label: "DVI 1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 3},
	{ID: "dvi2", Label: "DVI 2", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 4},
	{ID: "vga1", Label: "VGA 1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 1},
}

type displaysModule struct {
	service *app.Service
	opMu    sync.Mutex
	mu      sync.Mutex

	generation     model.RuntimeGeneration
	cfg            config.Config
	devices        []model.Device
	diagnostic     *diagnostics.Diagnostic
	calibration    *model.CalibrationSession
	calibrationEv  *diagnostics.CalibrationEvidence
	trial          *model.CalibrationSession
	progress       diagnostics.TrialProgress
	trialInFlight  bool
	trialUncertain bool
	observed       map[string]bool
	commit         *model.CommitStatus
	commitKnown    bool
	applyAttempted bool
}

func newDisplaysModule(service *app.Service) *displaysModule {
	return &displaysModule{
		service:  service,
		observed: make(map[string]bool),
	}
}

func (m *displaysModule) hasOpenTrialLocked() bool {
	return m.trialInFlight || m.trialUncertain || m.trial != nil && !m.progress.Stopped && m.progress.Next < m.progress.Total
}

func (m *displaysModule) hasPendingCommitLocked() bool {
	return m.commit != nil && m.commit.Phase != model.CommitApplied && m.commit.Phase != model.CommitFailed
}

func (s *Server) registerDisplayRoutes() {
	s.mux.HandleFunc("GET /api/v1/displays", s.handleDisplaysState)
	s.mux.HandleFunc("POST /api/v1/displays/scan", s.handleDisplaysScan)
	s.mux.HandleFunc("POST /api/v1/displays/bind", s.handleDisplaysBind)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/inspect", s.handleDisplayInspect)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/calibration/begin", s.handleDisplayCalibrationBegin)
	s.mux.HandleFunc("POST /api/v1/displays/calibration/cancel", s.handleDisplayCalibrationCancel)
	s.mux.HandleFunc("POST /api/v1/displays/calibration/prepare", s.handleDisplayCalibrationPrepare)
	s.mux.HandleFunc("POST /api/v1/displays/commit/apply", s.handleDisplaysCommitApply)
	s.mux.HandleFunc("POST /api/v1/displays/commit/query", s.handleDisplaysCommitQuery)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/trial/start", s.handleDisplayTrialStart)
	s.mux.HandleFunc("POST /api/v1/displays/trial/step", s.handleDisplayTrialStep)
	s.mux.HandleFunc("POST /api/v1/displays/trial/stop", s.handleDisplayTrialStop)
	s.mux.HandleFunc("POST /api/v1/displays/trial/confirm", s.handleDisplayTrialConfirm)
	s.mux.HandleFunc("GET /api/v1/displays/{id}/vcp", s.handleDisplayVCPGet)
	s.mux.HandleFunc("PUT /api/v1/displays/{id}/vcp", s.handleDisplayVCPSet)
}

type displayItemView struct {
	ID            model.DisplayID          `json:"id"`
	Name          string                   `json:"name"`
	Identity      model.IdentityHints      `json:"identity"`
	Binding       *model.Binding           `json:"binding,omitempty"`
	MatchStatus   string                   `json:"match_status"` // matched, ambiguous, missing, unconfirmed
	Diagnostic    *presentation.Diagnostic `json:"diagnostic,omitempty"`
	MappedTargets []model.TargetID             `json:"mapped_targets"`
	Calibrations  []config.CalibrationMetadata `json:"calibrations"`
}

type displayCandidateView struct {
	BackendID string              `json:"backend_id"`
	Name      string              `json:"name"`
	Identity  model.IdentityHints `json:"identity"`
	Claimed   bool                `json:"claimed"`
}

type displayCalibrationState struct {
	Session  *model.CalibrationSession        `json:"session"`
	Evidence *diagnostics.CalibrationEvidence `json:"evidence,omitempty"`
	CanSave  bool                             `json:"can_save"`
}

type displayTrialState struct {
	Session   *model.CalibrationSession `json:"session"`
	Progress  diagnostics.TrialProgress `json:"progress"`
	Running   bool                      `json:"running"`
	Uncertain bool                      `json:"uncertain"`
	CanStep   bool                      `json:"can_step"`
	CanStop   bool                      `json:"can_stop"`
	Observed  map[string]bool           `json:"observed"`
}

type displayCommitState struct {
	*model.CommitStatus
	CanApply bool `json:"can_apply"`
	CanQuery bool `json:"can_query"`
}

type displaysStateResponse struct {
	Connected    bool                     `json:"connected"`
	Busy         bool                     `json:"busy"`
	Generation   model.RuntimeGeneration  `json:"generation"`
	Displays     []displayItemView        `json:"displays"`
	Candidates   []displayCandidateView   `json:"candidates"`
	Targets      []model.Target           `json:"targets"`
	InputSchemes []model.InputScheme      `json:"input_schemes"`
	InputPresets []inputPreset            `json:"input_presets"`
	Diagnostic   *diagnostics.Diagnostic  `json:"diagnostic,omitempty"`
	Calibration  *displayCalibrationState `json:"calibration,omitempty"`
	Trial        *displayTrialState       `json:"trial,omitempty"`
	Commit       *displayCommitState      `json:"commit,omitempty"`
	CanScan      bool                     `json:"can_scan"`
	CanBind      bool                     `json:"can_bind"`
}

func (m *displaysModule) loadSnapshot(ctx context.Context) error {
	if m.service == nil {
		return &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"}
	}
	snapshot, err := m.service.ManagementSnapshot(ctx)
	if err != nil {
		return err
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.generation != "" && m.generation != snapshot.Generation {
		// 后台重建后，枚举候选、单屏诊断与校准会话均绑定旧运行代，必须清空；
		// 提交记录保留以便查询原 CommitID，避免按新运行代重放保存。
		m.devices = nil
		m.diagnostic = nil
		m.calibration = nil
		m.calibrationEv = nil
		if m.trial != nil {
			m.trialUncertain = true
		}
	}
	if m.commit != nil && m.commit.Phase == model.CommitApplied &&
		m.commit.PreparedGeneration != "" && m.commit.PreparedGeneration != snapshot.Generation {
		// 原提交已确认在新运行代生效，清空旧代际提交记录以便后续编辑/绑定。
		m.commit = nil
		m.commitKnown = false
		m.applyAttempted = false
	}
	m.generation, m.cfg = snapshot.Generation, cfg
	return nil
}

func (m *displaysModule) view() displaysStateResponse {
	var shared app.View
	if m.service != nil {
		shared = m.service.Snapshot()
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	resp := displaysStateResponse{
		Connected:    shared.Connected,
		Busy:         shared.Busy,
		Generation:   m.generation,
		Displays:     []displayItemView{},
		Candidates:   []displayCandidateView{},
		Targets:      append([]model.Target{}, m.cfg.Targets...),
		InputSchemes: append([]model.InputScheme{}, m.cfg.InputSchemes...),
		InputPresets: append([]inputPreset{}, standardInputPresets...),
		Diagnostic:   m.diagnostic,
	}
	pending := m.hasPendingCommitLocked()
	trialActive := m.hasOpenTrialLocked()
	ready := shared.Connected && !shared.Busy && m.generation != ""
	resp.CanScan = ready && !pending && !trialActive
	resp.CanBind = ready && !pending && !trialActive && len(m.devices) > 0

	resolved, resolveErr := identity.Resolve(m.cfg.Displays, m.devices)
	claimed := make(map[string]bool)
	for i, d := range m.cfg.Displays {
		item := displayItemView{
			ID:            d.ID,
			Name:          d.Name,
			Identity:      d.Identity,
			Binding:       d.Binding,
			MatchStatus:   "unconfirmed",
			MappedTargets: []model.TargetID{},
			Calibrations:  []config.CalibrationMetadata{},
		}
		if resolveErr == nil && i < len(resolved) {
			res := resolved[i]
			if res.Error != nil {
				if model.CodeOf(res.Error) == model.CodeIdentityAmbiguous {
					item.MatchStatus = "ambiguous"
				} else {
					item.MatchStatus = "missing"
				}
				item.Diagnostic = presentation.DiagnosticFromError(res.Error)
			} else if res.Device != nil {
				item.MatchStatus = "matched"
				claimed[res.Device.BackendID] = true
			}
		}
		for _, target := range m.cfg.Targets {
			for _, in := range target.Inputs {
				if in.DisplayID == d.ID {
					item.MappedTargets = append(item.MappedTargets, target.ID)
					break
				}
			}
		}
		for _, cal := range m.cfg.Calibrations {
			if cal.DisplayID == d.ID {
				item.Calibrations = append(item.Calibrations, cal)
			}
		}
		resp.Displays = append(resp.Displays, item)
	}
	for _, dev := range m.devices {
		resp.Candidates = append(resp.Candidates, displayCandidateView{
			BackendID: dev.BackendID,
			Name:      dev.Name,
			Identity:  dev.Identity,
			Claimed:   claimed[dev.BackendID],
		})
	}
	if m.calibration != nil {
		sessionCopy := *m.calibration
		resp.Calibration = &displayCalibrationState{
			Session:  &sessionCopy,
			Evidence: m.calibrationEv,
			CanSave:  ready && !pending && !trialActive && m.calibration.Generation == m.generation && m.calibration.ExpiresAt.After(time.Now()),
		}
	}
	if m.trial != nil {
		sessionCopy := *m.trial
		obsCopy := make(map[string]bool, len(m.observed))
		for k, v := range m.observed {
			obsCopy[k] = v
		}
		resp.Trial = &displayTrialState{
			Session:   &sessionCopy,
			Progress:  m.progress,
			Running:   m.progress.Running || m.trialInFlight,
			Uncertain: m.trialUncertain,
			CanStep:   ready && !pending && !m.trialInFlight && !m.trialUncertain && !m.progress.Stopped && m.progress.Next < m.progress.Total && m.trial.Generation == m.generation && m.trial.ExpiresAt.After(time.Now()),
			CanStop:   m.progress.Running || m.trialInFlight || m.trialUncertain || !m.progress.Stopped && m.progress.Next < m.progress.Total,
			Observed:  obsCopy,
		}
	}
	if m.commit != nil {
		commitCopy := *m.commit
		resp.Commit = &displayCommitState{
			CommitStatus: &commitCopy,
			CanApply:     ready && m.commitKnown && !m.applyAttempted && m.commit.Phase == model.CommitAccepted && m.commit.PreparedGeneration == m.generation,
			CanQuery:     true,
		}
	}
	return resp
}

func (s *Server) handleDisplaysState(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	if m.opMu.TryLock() {
		defer m.opMu.Unlock()
		if s.service != nil && s.service.Snapshot().Connected {
			_ = m.loadSnapshot(r.Context())
		}
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplaysScan(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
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
	expectedGen := m.generation
	m.mu.Unlock()
	if err := m.loadSnapshot(r.Context()); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	currentGen := m.generation
	m.mu.Unlock()
	if expectedGen != "" && currentGen != expectedGen {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化，请刷新后再扫描"})
		return
	}
	backend, _, err := m.service.DiagnoseBackend(r.Context(), currentGen)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if !backend.Available {
		if backend.Issue != nil {
			s.writeError(w, 0, backend.Issue)
			return
		}
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "显示器控制后端当前不可用"})
		return
	}
	m.mu.Lock()
	m.devices = append([]model.Device(nil), backend.Devices...)
	m.diagnostic = nil
	m.calibration = nil
	m.calibrationEv = nil
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplayInspect(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		SchemeID   model.SchemeID          `json:"scheme_id,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()

	if err := m.ensureLoaded(r.Context(), req.Generation); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	gen := m.generation
	known := hasConfiguredDisplay(m.cfg.Displays, displayID)
	m.mu.Unlock()
	if !known {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "display_id", message: "请先完成显示器身份绑定再诊断"})
		return
	}
	diag, _, err := m.service.DiagnoseDisplay(r.Context(), gen, displayID, req.SchemeID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	m.diagnostic = &diag
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, map[string]any{
		"diagnostic": diag,
		"state":      m.view(),
	})
}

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
	// 不再写死 scheme.VCPCode = 0x60：优先尊重显式传入的 vcp_code，仅在标准 VCP 协议省略时默认 0x60；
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
	// 发送 Apply 前即关闭可应用开关并标记 applyAttempted，防止断连、超时或双击造成重放。
	m.mu.Lock()
	m.commitKnown = false
	m.applyAttempted = true
	m.commit = &model.CommitStatus{ID: commit.ID, Kind: commit.Kind, Phase: model.CommitUnknown, PreparedGeneration: gen}
	m.mu.Unlock()

	response, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: gen,
		CommitID:           commit.ID,
		Confirmed:          true,
	}, nil)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeOf(err), message: "应用提交结果未知，请查询原提交编号而非重试", cause: err})
		return
	}
	if response.Commit == nil || response.Commit.ID != commit.ID {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的提交回执"})
		return
	}
	settled, synced := settleHotReloadCommit(r.Context(), m.service, commit.ID, response)
	if settled.Commit != nil && settled.Commit.ID == commit.ID {
		response = settled
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	if synced {
		if newCfg, _, ok := m.service.ConfigSnapshot(); ok {
			newGen := m.service.ManagementGeneration()
			if newGen == "" && copyCommit.EffectiveGeneration != "" {
				newGen = copyCommit.EffectiveGeneration
			}
			if newGen != "" && m.generation != newGen {
				m.diagnostic = nil
				m.calibration = nil
				m.calibrationEv = nil
				if m.trial != nil {
					m.trialUncertain = true
				}
				m.generation = newGen
			}
			m.cfg = newCfg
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
	if m.service != nil && !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(r.Context()); err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	response, err := m.manage(r.Context(), model.ManagementRequest{
		Action:   model.ManagementCommitStatus,
		CommitID: commit.ID,
	}, nil)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if response.Commit == nil || response.Commit.ID != commit.ID {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的提交状态"})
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
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前没有活跃的试切会话"})
		return
	}
	if req.SessionID != "" && req.SessionID != session.ID {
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

func (s *Server) handleDisplayVCPGet(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	displayID := model.DisplayID(r.PathValue("id"))
	code, err := parseVCPCode(r.URL.Query().Get("code"))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	gen := model.RuntimeGeneration(r.URL.Query().Get("generation"))
	if gen == "" {
		gen, err = s.resolveManagementGeneration(r.Context())
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
	}
	result, returnedGen, err := s.service.ReadVCP(r.Context(), gen, model.VCPReadRequest{
		DisplayID: displayID,
		Code:      code,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": returnedGen,
		"result":     result,
	})
}

func (s *Server) handleDisplayVCPSet(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	displayID := model.DisplayID(r.PathValue("id"))
	// 使用指针接收 Value，既能拒绝缺省字段，又允许合法写入 0（0% 亮度、0 音量、取消静音）。
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Code       uint8                   `json:"code"`
		Value      *uint16                 `json:"value"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.Code == 0 {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "code", message: "VCP 特性码必须为 1 至 255"})
		return
	}
	if req.Value == nil {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "value", message: "必须显式提供 VCP 目标值（允许为 0）"})
		return
	}
	gen := req.Generation
	var err error
	if gen == "" {
		gen, err = s.resolveManagementGeneration(r.Context())
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
	}
	result, returnedGen, err := s.service.SetVCP(r.Context(), gen, model.VCPWriteRequest{
		DisplayID: displayID,
		Code:      req.Code,
		Value:     *req.Value,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": returnedGen,
		"result":     result,
	})
}

func (s *Server) resolveManagementGeneration(ctx context.Context) (model.RuntimeGeneration, error) {
	if gen := s.service.ManagementGeneration(); gen != "" {
		return gen, nil
	}
	snapshot, err := s.service.ManagementSnapshot(ctx)
	if err != nil {
		return "", err
	}
	return snapshot.Generation, nil
}

func parseVCPCode(raw string) (uint8, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "code", message: "缺少 VCP 特性码参数 code"}
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(raw), "0x") {
		base, raw = 16, raw[2:]
	}
	val, err := strconv.ParseUint(raw, base, 8)
	if err != nil || val == 0 {
		return 0, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "code", message: "VCP 特性码必须为 1 至 255（支持 0x 十六进制）"}
	}
	return uint8(val), nil
}

func (m *displaysModule) ensureLoaded(ctx context.Context, expected model.RuntimeGeneration) error {
	m.mu.Lock()
	gen := m.generation
	m.mu.Unlock()
	if gen == "" {
		if err := m.loadSnapshot(ctx); err != nil {
			return err
		}
		m.mu.Lock()
		gen = m.generation
		m.mu.Unlock()
	}
	if expected != "" && expected != gen {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已过期，请刷新显示器页面"}
	}
	return nil
}

func (m *displaysModule) ensureReadyForEdit(expected model.RuntimeGeneration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.generation == "" {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "请先读取后台配置快照"}
	}
	if expected != "" && expected != m.generation {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已过期，请刷新显示器页面"}
	}
	if m.hasPendingCommitLocked() {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未完成的提交，请先应用或查询原提交编号"}
	}
	if m.hasOpenTrialLocked() {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在进行中的试切会话，请先完成或停止试切"}
	}
	return nil
}

func (m *displaysModule) prepareCommit(ctx context.Context, gen model.RuntimeGeneration, action model.ManagementAction, sessionID string, data any) error {
	id, err := coreclient.NewCommitID(gen)
	if err != nil {
		return err
	}
	// 发送 Prepare 前先登记本地原提交 ID，即使应答丢失也只允许查询该 ID，绝不重发第二次 Prepare。
	m.mu.Lock()
	m.commit = &model.CommitStatus{ID: id, Kind: action, Phase: model.CommitUnknown, PreparedGeneration: gen}
	m.commitKnown = false
	m.applyAttempted = false
	m.mu.Unlock()

	response, err := m.manage(ctx, model.ManagementRequest{
		Action:             action,
		ExpectedGeneration: gen,
		CommitID:           id,
		SessionID:          sessionID,
		Confirmed:          true,
	}, data)
	if err != nil {
		return &apiError{status: http.StatusServiceUnavailable, code: model.CodeOf(err), message: "提交预备结果未知，请查询原提交编号而非重试", cause: err}
	}
	if response.Commit == nil || response.Commit.ID != id || response.Commit.Phase != model.CommitAccepted || response.Commit.PreparedGeneration != gen {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台预备回执不完整或运行代不匹配"}
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	m.commitKnown = true
	m.mu.Unlock()
	return nil
}

func (m *displaysModule) manage(ctx context.Context, request model.ManagementRequest, data any) (model.ManagementResponse, error) {
	if m.service == nil {
		return model.ManagementResponse{}, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"}
	}
	if data != nil {
		encoded, err := json.Marshal(data)
		if err != nil {
			return model.ManagementResponse{}, err
		}
		request.Data = encoded
	}
	response, err := m.service.Management(ctx, request)
	if err == nil && request.ExpectedGeneration != "" &&
		request.Action != model.ManagementApplyCommit &&
		request.Action != model.ManagementCommitStatus &&
		response.Generation != request.ExpectedGeneration {
		return model.ManagementResponse{}, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化，请刷新后重试"}
	}
	return response, err
}

func validCalibrationSession(session *model.CalibrationSession, generation model.RuntimeGeneration) error {
	if session == nil || session.Generation != generation || !session.ExpiresAt.After(time.Now()) {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "校准或试切会话已过期，请重新开始"}
	}
	return nil
}

func hasConfiguredDisplay(displays []model.Display, id model.DisplayID) bool {
	for _, d := range displays {
		if d.ID == id {
			return true
		}
	}
	return false
}

func freshID(prefix string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := prefix + hex.EncodeToString(raw[:])
	if !model.ValidID(id) {
		return "", &apiError{status: http.StatusInternalServerError, code: model.CodeInternal, message: "无法生成合法逻辑标识"}
	}
	return id, nil
}
