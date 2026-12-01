package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// DisplayDiagnosticSnapshot 缓存单台显示器最近一次探测结果与可读当前输入源（进程内常驻，跨热重载保留）。
type DisplayDiagnosticSnapshot struct {
	DisplayID         model.DisplayID         `json:"display_id"`
	ProbedAt          time.Time               `json:"probed_at"`
	DDCStatus         string                  `json:"ddc_status"` // "ok" | "read_unsupported" | "error"
	DDCMessage        string                  `json:"ddc_message,omitempty"`
	Readable          bool                    `json:"readable"`
	Protocols         []string                `json:"protocols"`
	CurrentInputCode  uint8                   `json:"current_input_code,omitempty"`
	CurrentInputValue *uint16                 `json:"current_input_value,omitempty"`
	CurrentInputLabel string                  `json:"current_input_label,omitempty"`
	Diagnostic        *diagnostics.Diagnostic `json:"diagnostic,omitempty"`
}

func (s *DisplayDiagnosticSnapshot) clone() *DisplayDiagnosticSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Protocols = append([]string{}, s.Protocols...)
	if s.CurrentInputValue != nil {
		v := *s.CurrentInputValue
		cp.CurrentInputValue = &v
	}
	if s.Diagnostic != nil {
		d := *s.Diagnostic
		cp.Diagnostic = &d
	}
	return &cp
}

// formatInputPortLabel 将标准 MCCS VCP 0x60 输入源数值映射为可读端口名；非标准值如实展示原始数值。
func formatInputPortLabel(value uint16) string {
	switch value {
	case 1:
		return "VGA 1 (1)"
	case 2:
		return "VGA 2 (2)"
	case 3:
		return "DVI 1 (3)"
	case 4:
		return "DVI 2 (4)"
	case 15:
		return "DisplayPort 1 (15)"
	case 16:
		return "DisplayPort 2 (16)"
	case 17:
		return "HDMI 1 (17)"
	case 18:
		return "HDMI 2 (18)"
	case 27:
		return "USB-C (27)"
	default:
		return fmt.Sprintf("输入值 %d", value)
	}
}

type displaysModule struct {
	service *app.Service
	opMu    sync.Mutex
	mu      sync.Mutex

	generation     model.RuntimeGeneration
	cfg            config.Config
	devices        []model.Device
	diagnostic     *diagnostics.Diagnostic
	diagnostics    map[model.DisplayID]*DisplayDiagnosticSnapshot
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
		service:     service,
		diagnostics: make(map[model.DisplayID]*DisplayDiagnosticSnapshot),
		observed:    make(map[string]bool),
	}
}

func (m *displaysModule) diagnosticsSnapshot() map[model.DisplayID]*DisplayDiagnosticSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[model.DisplayID]*DisplayDiagnosticSnapshot, len(m.diagnostics))
	for id, snap := range m.diagnostics {
		if snap != nil {
			out[id] = snap.clone()
		}
	}
	return out
}

func (m *displaysModule) pruneDiagnosticsLocked(displays []model.Display) {
	if len(m.diagnostics) == 0 {
		return
	}
	keep := make(map[model.DisplayID]bool, len(displays))
	for _, d := range displays {
		keep[d.ID] = true
	}
	for id := range m.diagnostics {
		if !keep[id] {
			delete(m.diagnostics, id)
		}
	}
}

func (m *displaysModule) clearTrialLocked() {
	m.trial = nil
	m.progress = diagnostics.TrialProgress{}
	m.trialInFlight = false
	m.trialUncertain = false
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
	s.mux.HandleFunc("POST /api/v1/displays/probe-all", s.handleDisplaysProbeAll)
	s.mux.HandleFunc("POST /api/v1/displays/bind", s.handleDisplaysBind)
	s.mux.HandleFunc("POST /api/v1/displays/quick-bind", s.handleDisplaysQuickBind)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/inspect", s.handleDisplayInspect)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/schemes", s.handleDisplaySchemeUpsert)
	s.mux.HandleFunc("DELETE /api/v1/displays/{id}/schemes/{schemeId}", s.handleDisplaySchemeDelete)
	s.mux.HandleFunc("POST /api/v1/displays/{id}/test-input", s.handleDisplayTestInput)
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
	ID                model.DisplayID              `json:"id"`
	Name              string                       `json:"name"`
	Identity          model.IdentityHints          `json:"identity"`
	Binding           *model.Binding               `json:"binding,omitempty"`
	MatchStatus       string                       `json:"match_status"` // matched, ambiguous, missing, unconfirmed
	DDCStatus         string                       `json:"ddc_status,omitempty"`
	DDCMessage        string                       `json:"ddc_message,omitempty"`
	CurrentInputValue *uint16                      `json:"current_input_value,omitempty"`
	CurrentInputLabel string                       `json:"current_input_label,omitempty"`
	ProbedAt          *time.Time                   `json:"probed_at,omitempty"`
	Diagnostic        *presentation.Diagnostic     `json:"diagnostic,omitempty"`
	MappedTargets     []model.TargetID             `json:"mapped_targets"`
	Calibrations      []config.CalibrationMetadata `json:"calibrations"`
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
	Connected    bool                                           `json:"connected"`
	Busy         bool                                           `json:"busy"`
	Generation   model.RuntimeGeneration                        `json:"generation"`
	Displays     []displayItemView                              `json:"displays"`
	Candidates   []displayCandidateView                         `json:"candidates"`
	Targets      []model.Target                                 `json:"targets"`
	InputSchemes []model.InputScheme                            `json:"input_schemes"`
	InputPresets []inputPreset                                  `json:"input_presets"`
	Diagnostic   *diagnostics.Diagnostic                        `json:"diagnostic,omitempty"`
	Diagnostics  map[model.DisplayID]*DisplayDiagnosticSnapshot `json:"diagnostics"`
	Calibration  *displayCalibrationState                       `json:"calibration,omitempty"`
	Trial        *displayTrialState                             `json:"trial,omitempty"`
	Commit       *displayCommitState                            `json:"commit,omitempty"`
	CanScan      bool                                           `json:"can_scan"`
	CanBind      bool                                           `json:"can_bind"`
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
		// 后台重建后，枚举候选、校准与旧试切会话均已由 displaykvmd 清理，同步清空本地状态以杜绝僵尸试切；
		// 逐屏内存诊断缓存跨热重载保留（仅裁剪已删除显示器），提交记录保留以便查询原 CommitID。
		m.devices = nil
		m.diagnostic = nil
		m.calibration = nil
		m.calibrationEv = nil
		m.clearTrialLocked()
	}
	if m.commit != nil && m.commit.Phase == model.CommitApplied &&
		m.commit.PreparedGeneration != "" && m.commit.PreparedGeneration != snapshot.Generation {
		// 原提交已确认在新运行代生效，清空旧代际提交记录以便后续编辑/绑定。
		m.commit = nil
		m.commitKnown = false
		m.applyAttempted = false
	}
	m.generation, m.cfg = snapshot.Generation, cfg
	m.pruneDiagnosticsLocked(cfg.Displays)
	return nil
}

func (m *displaysModule) view() displaysStateResponse {
	var shared app.View
	if m.service != nil {
		shared = m.service.Snapshot()
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	diagMap := make(map[model.DisplayID]*DisplayDiagnosticSnapshot, len(m.diagnostics))
	for id, snap := range m.diagnostics {
		if snap != nil {
			diagMap[id] = snap.clone()
		}
	}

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
		Diagnostics:  diagMap,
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
		if snap := diagMap[d.ID]; snap != nil {
			item.DDCStatus = snap.DDCStatus
			item.DDCMessage = snap.DDCMessage
			item.CurrentInputLabel = snap.CurrentInputLabel
			if snap.CurrentInputValue != nil {
				v := *snap.CurrentInputValue
				item.CurrentInputValue = &v
			}
			if !snap.ProbedAt.IsZero() {
				ts := snap.ProbedAt
				item.ProbedAt = &ts
			}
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
	snap, diag, err := m.probeDisplay(r.Context(), gen, displayID, req.SchemeID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	m.diagnostic = diag
	if snap != nil {
		m.diagnostics[displayID] = snap
	}
	m.mu.Unlock()
	s.BroadcastState()
	s.writeJSON(w, http.StatusOK, map[string]any{
		"diagnostic":         *diag,
		"display_diagnostic": snap,
		"state":              m.view(),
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

func classifyDDCStatus(err error) string {
	switch model.CodeOf(err) {
	case model.CodeUnsupportedOperation, model.CodeUnsupportedProtocol:
		return "read_unsupported"
	default:
		return "error"
	}
}

// probeDisplay 执行单屏身份/协议能力诊断，并在 schemeID 为空且 DiagnoseDisplay 未带读回观测时
// 自动通过 VCP 0x60 读取当前输入源，确保可读显示器始终缓存可读端口名（如 DisplayPort 1 (15)），
// 不可读或通信失败的显示器明确记录 read_unsupported / error 与具体原因。
func (m *displaysModule) probeDisplay(
	ctx context.Context,
	gen model.RuntimeGeneration,
	displayID model.DisplayID,
	schemeID model.SchemeID,
) (*DisplayDiagnosticSnapshot, *diagnostics.Diagnostic, error) {
	now := time.Now().UTC()
	diag, _, err := m.service.DiagnoseDisplay(ctx, gen, displayID, schemeID)
	if err != nil {
		snap := &DisplayDiagnosticSnapshot{
			DisplayID:  displayID,
			ProbedAt:   now,
			DDCStatus:  classifyDDCStatus(err),
			DDCMessage: err.Error(),
			Readable:   false,
			Protocols:  []string{},
		}
		return snap, nil, err
	}

	protocols := make([]string, 0, len(diag.Capabilities.Protocols))
	for _, p := range diag.Capabilities.Protocols {
		protocols = append(protocols, string(p))
	}
	diagCopy := diag
	snap := &DisplayDiagnosticSnapshot{
		DisplayID:  displayID,
		ProbedAt:   now,
		Protocols:  protocols,
		Diagnostic: &diagCopy,
	}

	if diag.BackendIssue != nil {
		snap.DDCStatus = classifyDDCStatus(diag.BackendIssue)
		snap.DDCMessage = diag.BackendIssue.Message
		return snap, &diagCopy, nil
	}
	if diag.IdentityIssue != nil {
		snap.DDCStatus = classifyDDCStatus(diag.IdentityIssue)
		snap.DDCMessage = diag.IdentityIssue.Message
		return snap, &diagCopy, nil
	}

	if diag.Observation != nil && diag.Observation.Value != nil && *diag.Observation.Value > 0 {
		val := *diag.Observation.Value
		snap.DDCStatus = "ok"
		snap.Readable = true
		snap.CurrentInputCode = 0x60
		snap.CurrentInputValue = &val
		snap.CurrentInputLabel = formatInputPortLabel(val)
		return snap, &diagCopy, nil
	}
	if diag.ObservationIssue != nil {
		snap.DDCStatus = classifyDDCStatus(diag.ObservationIssue)
		snap.DDCMessage = diag.ObservationIssue.Message
		return snap, &diagCopy, nil
	}

	// DiagnoseDisplay 在 schemeID 为空时按契约不执行 ReadInput；主动通过标准 VCP 0x60 读回当前输入源。
	vcpRes, _, vcpErr := m.service.ReadVCP(ctx, gen, model.VCPReadRequest{
		DisplayID: displayID,
		Code:      0x60,
	})
	if vcpErr != nil {
		snap.DDCStatus = classifyDDCStatus(vcpErr)
		snap.DDCMessage = vcpErr.Error()
		return snap, &diagCopy, nil
	}
	if vcpRes.Error != nil {
		snap.DDCStatus = classifyDDCStatus(vcpRes.Error)
		snap.DDCMessage = vcpRes.Error.Message
		return snap, &diagCopy, nil
	}
	if vcpRes.Observation != nil && vcpRes.Observation.Value > 0 {
		val := vcpRes.Observation.Value
		snap.DDCStatus = "ok"
		snap.Readable = true
		snap.CurrentInputCode = 0x60
		snap.CurrentInputValue = &val
		snap.CurrentInputLabel = formatInputPortLabel(val)
		return snap, &diagCopy, nil
	}
	snap.DDCStatus = "read_unsupported"
	snap.DDCMessage = "显示器未返回有效当前输入源（VCP 0x60 读回为 0）"
	return snap, &diagCopy, nil
}

// commitConfigOneClick 在单次原子请求内执行 Validate -> PrepareConfig -> ApplyCommit -> settleHotReloadCommit -> HotReloadSync，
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
	commitID, err := coreclient.NewCommitID(gen)
	if err != nil {
		return err
	}
	prepResp, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementPrepareConfig,
		ExpectedGeneration: gen,
		CommitID:           commitID,
		Confirmed:          true,
		Data:               encoded.Bytes(),
	})
	if err != nil {
		return err
	}
	if prepResp.Commit == nil || prepResp.Commit.ID != commitID || prepResp.Commit.Phase != model.CommitAccepted {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的预备提交回执"}
	}
	applyResp, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: gen,
		CommitID:           commitID,
		Confirmed:          true,
	})
	if err != nil {
		return err
	}
	if applyResp.Commit == nil || applyResp.Commit.ID != commitID {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的应用提交回执"}
	}
	settled, synced := settleHotReloadCommit(ctx, m.service, commitID, applyResp)
	if settled.Commit != nil && settled.Commit.ID == commitID {
		applyResp = settled
	}
	if applyResp.Commit != nil && applyResp.Commit.Phase == model.CommitFailed {
		if applyResp.Commit.Error != nil {
			return applyResp.Commit.Error
		}
		return &apiError{status: http.StatusInternalServerError, code: model.CodeIO, message: "配置保存未生效"}
	}
	m.syncAfterSave(ctx, applyResp, synced)
	return nil
}

func (m *displaysModule) syncAfterSave(ctx context.Context, response model.ManagementResponse, synced bool) {
	if !synced && m.service != nil && m.service.Snapshot().Connected {
		if err := m.service.HotReloadSync(ctx); err == nil {
			synced = true
		}
	}
	if synced && m.service != nil {
		if newCfg, _, ok := m.service.ConfigSnapshot(); ok {
			newGen := m.service.ManagementGeneration()
			if newGen == "" && response.Commit != nil && response.Commit.EffectiveGeneration != "" {
				newGen = response.Commit.EffectiveGeneration
			}
			m.mu.Lock()
			if newGen != "" && m.generation != newGen {
				m.diagnostic = nil
				m.calibration = nil
				m.calibrationEv = nil
				m.clearTrialLocked()
				m.generation = newGen
			}
			m.cfg = newCfg
			m.commit = nil
			m.commitKnown = false
			m.applyAttempted = false
			m.pruneDiagnosticsLocked(newCfg.Displays)
			if devs := m.service.DevicesSnapshot(); len(devs) > 0 {
				m.devices = devs
			}
			m.mu.Unlock()
			return
		}
	}
	_ = m.loadSnapshot(ctx)
	m.mu.Lock()
	m.commit = nil
	m.commitKnown = false
	m.applyAttempted = false
	m.clearTrialLocked()
	m.mu.Unlock()
}

func (s *Server) handleDisplaysProbeAll(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Force bool `json:"force,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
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
	displays := append([]model.Display(nil), m.cfg.Displays...)
	cached := make(map[model.DisplayID]bool, len(m.diagnostics))
	for id, snap := range m.diagnostics {
		if snap != nil {
			cached[id] = true
		}
	}
	m.mu.Unlock()

	for _, d := range displays {
		if r.Context().Err() != nil {
			break
		}
		if !req.Force && cached[d.ID] {
			continue
		}
		snap, _, _ := m.probeDisplay(r.Context(), gen, d.ID, "")
		if snap != nil {
			m.mu.Lock()
			m.diagnostics[d.ID] = snap
			m.mu.Unlock()
		}
	}
	s.BroadcastState()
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

func (s *Server) handleDisplaySchemeUpsert(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	var req struct {
		SchemeID model.SchemeID      `json:"scheme_id,omitempty"`
		Name     string              `json:"name,omitempty"`
		Protocol model.InputProtocol `json:"protocol"`
		VCPCode  *uint8              `json:"vcp_code,omitempty"`
		Value    uint16              `json:"value"`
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
	if m.hasPendingCommitLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未完成的提交，请先处理原提交"})
		return
	}
	baseCfg := m.cfg
	m.mu.Unlock()

	if !hasConfiguredDisplay(baseCfg.Displays, displayID) {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "display_id", message: "未找到指定的已绑定显示器"})
		return
	}
	cfg, err := cloneFullConfig(baseCfg)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	protocol := req.Protocol
	if protocol == "" {
		protocol = model.ProtocolVCP
	}
	schemeID := req.SchemeID
	if schemeID == "" {
		schemeID, err = generateSchemeID(displayID, req.Name, protocol, req.Value, cfg.InputSchemes)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	scheme := model.InputScheme{
		ID:       schemeID,
		Protocol: protocol,
		Value:    req.Value,
	}
	if req.VCPCode != nil {
		scheme.VCPCode = *req.VCPCode
	} else if protocol == model.ProtocolVCP {
		scheme.VCPCode = 0x60
	}
	if err := scheme.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	updated := false
	for i := range cfg.InputSchemes {
		if cfg.InputSchemes[i].ID == scheme.ID {
			cfg.InputSchemes[i] = scheme
			updated = true
			break
		}
	}
	if !updated {
		cfg.InputSchemes = append(cfg.InputSchemes, scheme)
	}
	if err := m.commitConfigOneClick(r.Context(), cfg); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

func (s *Server) handleDisplaySchemeDelete(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	displayID := model.DisplayID(r.PathValue("id"))
	schemeID := model.SchemeID(r.PathValue("schemeId"))
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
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
	if m.hasPendingCommitLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未完成的提交，请先处理原提交"})
		return
	}
	baseCfg := m.cfg
	m.mu.Unlock()

	if !hasConfiguredDisplay(baseCfg.Displays, displayID) {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "display_id", message: "未找到指定的已绑定显示器"})
		return
	}
	cfg, err := cloneFullConfig(baseCfg)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	var refs []string
	for _, target := range cfg.Targets {
		for _, in := range target.Inputs {
			if in.SchemeID == schemeID {
				label := target.Name
				if label == "" {
					label = string(target.ID)
				}
				refs = append(refs, label)
				break
			}
		}
	}
	if len(refs) > 0 {
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "scheme_id",
			message: fmt.Sprintf("输入方案 %s 正被目标主机（%s）引用，请先在目标映射中取消引用后再删除", schemeID, strings.Join(refs, "、")),
		})
		return
	}
	filtered := make([]model.InputScheme, 0, len(cfg.InputSchemes))
	found := false
	for _, sc := range cfg.InputSchemes {
		if sc.ID == schemeID {
			found = true
			continue
		}
		filtered = append(filtered, sc)
	}
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "scheme_id", message: "未找到指定的输入方案"})
		return
	}
	cfg.InputSchemes = filtered
	if err := m.commitConfigOneClick(r.Context(), cfg); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.view())
}

type displayTestInputResponse struct {
	DisplayID         model.DisplayID         `json:"display_id"`
	State             model.ExecutionState    `json:"state"`
	SentAt            *time.Time              `json:"sent_at,omitempty"`
	Observation       *model.InputObservation `json:"observation,omitempty"`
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

	var (
		protocol model.InputProtocol
		vcpCode  uint8
		value    uint16
	)
	if req.SchemeID != "" {
		found := false
		for _, sc := range cfg.InputSchemes {
			if sc.ID == req.SchemeID {
				protocol, vcpCode, value = sc.Protocol, sc.VCPCode, sc.Value
				found = true
				break
			}
		}
		if !found {
			s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "scheme_id", message: "未找到指定的输入方案"})
			return
		}
	} else {
		protocol = req.Protocol
		if protocol == "" {
			protocol = model.ProtocolVCP
		}
		if req.Value == nil || *req.Value == 0 {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "value", message: "输入值必须为 1 至 65535"})
			return
		}
		value = *req.Value
		if req.VCPCode != nil {
			vcpCode = *req.VCPCode
		} else if protocol == model.ProtocolVCP {
			vcpCode = 0x60
		}
	}
	if err := (model.InputScheme{ID: "test-input", Protocol: protocol, VCPCode: vcpCode, Value: value}).Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	if protocol == model.ProtocolVCP {
		vcpRes, _, err := m.service.SetVCP(r.Context(), gen, model.VCPWriteRequest{
			DisplayID: displayID,
			Code:      vcpCode,
			Value:     value,
		})
		if err != nil {
			s.writeJSON(w, http.StatusOK, displayTestInputResponse{
				DisplayID: displayID,
				State:     model.StateFailed,
				Message:   err.Error(),
			})
			return
		}
		resp := displayTestInputResponse{
			DisplayID:         displayID,
			State:             model.StateSent,
			SentAt:            vcpRes.SentAt,
			CurrentInputLabel: formatInputPortLabel(value),
			Message:           fmt.Sprintf("已发送输入切换指令（%s），请目视确认屏幕画面变化", formatInputPortLabel(value)),
		}
		// 写入成功后尝试一次非致命读回，若读回匹配则升级为 confirmed 并刷新缓存；切走失联时仍保持 sent。
		if vcpCode == 0x60 {
			readCtx, cancelRead := context.WithTimeout(r.Context(), 2*time.Second)
			readRes, _, readErr := m.service.ReadVCP(readCtx, gen, model.VCPReadRequest{
				DisplayID: displayID,
				Code:      0x60,
			})
			cancelRead()
			if readErr == nil && readRes.Error == nil && readRes.Observation != nil && readRes.Observation.Value > 0 {
				obsVal := readRes.Observation.Value
				obs := &model.InputObservation{
					Value:      &obsVal,
					ObservedAt: readRes.Observation.ObservedAt,
				}
				label := formatInputPortLabel(obsVal)
				resp.Observation = obs
				resp.CurrentInputLabel = label
				if obsVal == value && (resp.SentAt == nil || !obs.ObservedAt.Before(*resp.SentAt)) {
					resp.State = model.StateConfirmed
					resp.Message = fmt.Sprintf("已发送并读回确认输入源为 %s（仍请目视确认画面）", label)
				}
				m.mu.Lock()
				if existing := m.diagnostics[displayID]; existing != nil {
					existing.ProbedAt = time.Now().UTC()
					existing.DDCStatus = "ok"
					existing.DDCMessage = ""
					existing.Readable = true
					existing.CurrentInputCode = 0x60
					vCopy := obsVal
					existing.CurrentInputValue = &vCopy
					existing.CurrentInputLabel = label
				}
				m.mu.Unlock()
				s.BroadcastState()
			}
		}
		s.writeJSON(w, http.StatusOK, resp)
		return
	}

	// LG 专用协议（lg_input_alt）：查找当前配置中映射到该显示器及方案的目标，借由后台唯一队列单步试切执行。
	schemeByID := make(map[model.SchemeID]model.InputScheme, len(cfg.InputSchemes))
	for _, sc := range cfg.InputSchemes {
		schemeByID[sc.ID] = sc
	}
	var matchedTarget model.TargetID
	for _, t := range cfg.Targets {
		for _, in := range t.Inputs {
			if in.DisplayID != displayID {
				continue
			}
			if req.SchemeID != "" && in.SchemeID == req.SchemeID {
				matchedTarget = t.ID
				break
			}
			if sc, ok := schemeByID[in.SchemeID]; ok && sc.Protocol == protocol && sc.Value == value {
				matchedTarget = t.ID
				break
			}
		}
		if matchedTarget != "" {
			break
		}
	}
	if matchedTarget == "" {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeUnsupportedOperation,
			field:   "protocol",
			message: "LG 专用输入协议（lg_input_alt）需先将该方案关联到目标主机后再执行单屏测试；标准 VCP 0x60 协议可直接即时测试",
		})
		return
	}

	reqID, err := freshID("test-")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	beginResp, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             model.ManagementTrialBegin,
		ExpectedGeneration: gen,
	}, model.ManagementTrialBeginData{
		Requests: []model.SwitchRequest{{
			ID:         model.RequestID(reqID),
			TargetID:   matchedTarget,
			DisplayIDs: []model.DisplayID{displayID},
		}},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if beginResp.Session == nil {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效测试会话"})
		return
	}
	sessionID := beginResp.Session.ID
	defer func() {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelStop()
		_, _ = m.manage(stopCtx, model.ManagementRequest{
			Action:             model.ManagementTrialStop,
			ExpectedGeneration: gen,
			SessionID:          sessionID,
		}, nil)
	}()

	stepResp, err := m.manage(r.Context(), model.ManagementRequest{
		Action:             model.ManagementTrialStep,
		ExpectedGeneration: gen,
		SessionID:          sessionID,
		Confirmed:          true,
	}, nil)
	if err != nil {
		s.writeJSON(w, http.StatusOK, displayTestInputResponse{
			DisplayID: displayID,
			State:     model.StateFailed,
			Message:   err.Error(),
		})
		return
	}
	var progress diagnostics.TrialProgress
	if stepResp.Session == nil || json.Unmarshal(stepResp.Session.Progress, &progress) != nil || len(progress.Results) == 0 {
		s.writeJSON(w, http.StatusOK, displayTestInputResponse{
			DisplayID: displayID,
			State:     model.StateUnknown,
			Message:   "测试切换已提交但后台未返回逐屏结果，请观察显示器画面",
		})
		return
	}
	for _, dr := range progress.Results[0].Displays {
		if dr.DisplayID == displayID {
			resp := displayTestInputResponse{
				DisplayID:   displayID,
				State:       dr.State,
				SentAt:      dr.SentAt,
				Observation: dr.Observation,
				Message:     diagnostics.ExplainResult(dr),
			}
			if dr.Observation != nil && dr.Observation.Value != nil {
				resp.CurrentInputLabel = formatInputPortLabel(*dr.Observation.Value)
			}
			if dr.Error != nil && dr.Error.Message != "" {
				resp.Message = dr.Error.Message
			}
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
	}
	s.writeJSON(w, http.StatusOK, displayTestInputResponse{
		DisplayID: displayID,
		State:     model.StateUnknown,
		Message:   "未在测试结果中找到目标显示器记录",
	})
}

func generateSchemeID(displayID model.DisplayID, name string, protocol model.InputProtocol, value uint16, existing []model.InputScheme) (model.SchemeID, error) {
	taken := make(map[model.SchemeID]bool, len(existing))
	for _, sc := range existing {
		taken[sc.ID] = true
	}
	var slug strings.Builder
	for _, ch := range strings.ToLower(strings.TrimSpace(name)) {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			slug.WriteRune(ch)
		} else if ch == '-' || ch == '_' || ch == ' ' {
			if slug.Len() > 0 && !strings.HasSuffix(slug.String(), "-") {
				slug.WriteByte('-')
			}
		}
		if slug.Len() >= 24 {
			break
		}
	}
	base := strings.Trim(slug.String(), "-")
	if base == "" {
		if protocol == model.ProtocolLGInputAlt {
			base = fmt.Sprintf("lg-%d", value)
		} else {
			base = fmt.Sprintf("vcp-%d", value)
		}
	}
	candidate := model.SchemeID(fmt.Sprintf("%s-%s", displayID, base))
	if model.ValidID(string(candidate)) && !taken[candidate] {
		return candidate, nil
	}
	generated, err := freshID("scheme-")
	if err != nil {
		return "", err
	}
	return model.SchemeID(generated), nil
}
