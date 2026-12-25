package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

type displaysModule struct {
	service *app.Service
	commits *commitPipeline
	opMu    sync.Mutex
	mu      sync.Mutex

	generation     model.RuntimeGeneration
	cfg            config.Config
	devices        []model.Device
	devicesLoaded  bool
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

func newDisplaysModule(service *app.Service, commits *commitPipeline) *displaysModule {
	return &displaysModule{
		service:     service,
		commits:     commits,
		diagnostics: make(map[model.DisplayID]*DisplayDiagnosticSnapshot),
		observed:    make(map[string]bool),
	}
}

func (m *displaysModule) hasPendingCommitLocked() bool {
	return m.commit != nil && m.commit.Phase != model.CommitApplied && m.commit.Phase != model.CommitFailed
}

func (s *Server) registerDisplayRoutes() {
	s.mux.HandleFunc("GET /api/v1/displays", s.handleDisplaysState)
	s.mux.HandleFunc("POST /api/v1/displays/scan", s.handleDisplaysScan)
	s.mux.HandleFunc("POST /api/v1/displays/probe-all", s.handleDisplaysProbeAll)
	s.mux.HandleFunc("POST /api/v1/displays/bind", s.handleDisplaysBind)
	s.mux.HandleFunc("POST /api/v1/displays/bind-batch", s.handleDisplaysBatchBind)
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
	devs, devsOK := m.service.DevicesSnapshotState()
	m.mu.Lock()
	defer m.mu.Unlock()
	genChanged := m.generation != "" && m.generation != snapshot.Generation
	if genChanged {
		// 后台重建后，枚举候选、校准与旧试切会话均已由 displaykvmd 清理，同步清空本地状态以杜绝僵尸试切；
		// 逐屏内存诊断缓存跨热重载保留（仅裁剪已删除显示器），提交记录保留以便查询原 CommitID。
		m.devices = nil
		m.devicesLoaded = false
		m.diagnostic = nil
		m.calibration = nil
		m.calibrationEv = nil
		m.clearTrialLocked()
	}
	if !m.devicesLoaded || genChanged {
		if devsOK {
			m.devices = devs
			m.devicesLoaded = true
		} else {
			m.devicesLoaded = false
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

	var resolved []identity.Resolution
	var resolveErr error
	if m.devicesLoaded {
		resolved, resolveErr = identity.Resolve(m.cfg.Displays, m.devices)
	}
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
		if m.devicesLoaded && resolveErr == nil && i < len(resolved) {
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
			if err := m.loadSnapshot(r.Context()); err != nil {
				slog.Debug("刷新显示器状态快照失败，返回已有缓存视图", "error", err)
			}
		}
	}
	s.writeJSON(w, http.StatusOK, m.view())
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

func (m *displaysModule) applySyncedServiceStateLocked(newCfg config.Config, newGen model.RuntimeGeneration, devs []model.Device, devsOK bool) {
	if newGen != "" && m.generation != newGen {
		m.devices = nil
		m.devicesLoaded = false
		m.diagnostic = nil
		m.calibration = nil
		m.calibrationEv = nil
		m.clearTrialLocked()
		m.generation = newGen
	}
	m.cfg = newCfg
	m.pruneDiagnosticsLocked(newCfg.Displays)
	if devsOK {
		m.devices = devs
		m.devicesLoaded = true
	} else {
		m.devices = nil
		m.devicesLoaded = false
	}
}

func (m *displaysModule) syncAfterSave(ctx context.Context, response model.ManagementResponse, synced bool) {
	if !synced && m.service != nil && m.service.Snapshot().Connected {
		if err := m.service.HotReloadSync(ctx); err == nil {
			synced = true
		} else {
			slog.Warn("显示器配置保存后触发热重载同步失败", "error", err)
		}
	}
	if synced && m.service != nil {
		if newCfg, _, ok := m.service.ConfigSnapshot(); ok {
			newGen := m.service.ManagementGeneration()
			if newGen == "" && response.Commit != nil && response.Commit.EffectiveGeneration != "" {
				newGen = response.Commit.EffectiveGeneration
			}
			devs, devsOK := m.service.DevicesSnapshotState()
			m.mu.Lock()
			m.applySyncedServiceStateLocked(newCfg, newGen, devs, devsOK)
			m.commit = nil
			m.commitKnown = false
			m.applyAttempted = false
			m.mu.Unlock()
			return
		}
	}
	if err := m.loadSnapshot(ctx); err != nil {
		slog.Warn("显示器配置保存后回退重读快照失败", "error", err)
	}
	m.mu.Lock()
	m.commit = nil
	m.commitKnown = false
	m.applyAttempted = false
	m.clearTrialLocked()
	m.mu.Unlock()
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
