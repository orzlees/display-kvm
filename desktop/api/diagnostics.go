package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
)

type diagnosticsModule struct {
	mu           sync.Mutex
	service      *app.Service
	generation   model.RuntimeGeneration
	backend      *diagnostics.BackendDiagnostic
	displays     map[model.DisplayID]diagnostics.Diagnostic
	capabilities []model.EventCapability
	timer        model.TimerRuntimeState
	lastRunAt    *time.Time
}

func newDiagnosticsModule(service *app.Service) *diagnosticsModule {
	return &diagnosticsModule{
		service:  service,
		displays: make(map[model.DisplayID]diagnostics.Diagnostic),
	}
}

func (s *Server) registerDiagnosticRoutes() {
	s.mux.HandleFunc("GET /api/v1/diagnostics", s.handleDiagnosticsGet)
	s.mux.HandleFunc("POST /api/v1/diagnostics/run", s.handleDiagnosticsRun)
	s.mux.HandleFunc("GET /api/v1/diagnostics/export", s.handleDiagnosticsExport)
}

type diagnosticsStateResponse struct {
	Platform     string                                   `json:"platform"`
	Connected    bool                                     `json:"connected"`
	Generation   model.RuntimeGeneration                  `json:"generation,omitempty"`
	Health       string                                   `json:"health"` // healthy, degraded, disconnected
	Capabilities []model.EventCapability                  `json:"capabilities"`
	Timer        model.TimerRuntimeState                  `json:"timer"`
	Displays     []ruleOption                             `json:"displays"`
	Backend      *diagnostics.BackendDiagnostic           `json:"backend,omitempty"`
	PerDisplay   map[model.DisplayID]diagnostics.Diagnostic `json:"per_display"`
	LastRunAt    *time.Time                               `json:"last_run_at,omitempty"`
	Error        *presentation.Diagnostic                 `json:"error,omitempty"`
}

func (s *Server) handleDiagnosticsGet(w http.ResponseWriter, r *http.Request) {
	m := s.diagnostics
	resp := diagnosticsStateResponse{
		Platform:     runtime.GOOS,
		Health:       "disconnected",
		Capabilities: []model.EventCapability{},
		Displays:     []ruleOption{},
		PerDisplay:   make(map[model.DisplayID]diagnostics.Diagnostic),
	}
	if s.service != nil {
		shared := s.service.Snapshot()
		resp.Connected = shared.Connected
		if shared.Connected {
			resp.Health = "healthy"
			if snapshot, err := s.service.ManagementSnapshot(r.Context()); err == nil {
				m.mu.Lock()
				if m.generation != "" && m.generation != snapshot.Generation {
					m.backend = nil
					m.displays = make(map[model.DisplayID]diagnostics.Diagnostic)
				}
				m.generation = snapshot.Generation
				m.capabilities = append([]model.EventCapability{}, snapshot.Capabilities...)
				m.timer = snapshot.Timer
				m.mu.Unlock()

				resp.Generation = snapshot.Generation
				resp.Capabilities = append([]model.EventCapability{}, snapshot.Capabilities...)
				resp.Timer = snapshot.Timer
				if cfg, cfgErr := config.Load(bytes.NewReader(snapshot.Configuration)); cfgErr == nil {
					for _, d := range cfg.Displays {
						resp.Displays = append(resp.Displays, ruleOption{ID: string(d.ID), Name: d.Name})
					}
				}
			} else {
				resp.Health = "degraded"
				resp.Error = presentation.DiagnosticFromError(err)
			}
		} else {
			resp.Error = shared.ConnectionDiagnostic
		}
	}

	m.mu.Lock()
	if m.backend != nil {
		b := *m.backend
		b.Devices = append([]model.Device(nil), m.backend.Devices...)
		resp.Backend = &b
		if !b.Available || b.Issue != nil {
			resp.Health = "degraded"
		}
	}
	for id, diag := range m.displays {
		resp.PerDisplay[id] = diag
		if diag.BackendIssue != nil || diag.IdentityIssue != nil || diag.CapabilityIssue != nil {
			if resp.Connected {
				resp.Health = "degraded"
			}
		}
	}
	if m.lastRunAt != nil {
		ts := *m.lastRunAt
		resp.LastRunAt = &ts
	}
	m.mu.Unlock()

	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDiagnosticsRun(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		DisplayID  model.DisplayID         `json:"display_id,omitempty"`
		SchemeID   model.SchemeID          `json:"scheme_id,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	snapshot, err := s.service.ManagementSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "generation",
			message: "后台运行代已变更，请刷新诊断页后重试",
		})
		return
	}

	m := s.diagnostics
	now := time.Now().UTC()
	if req.DisplayID == "" {
		backend, gen, err := s.service.DiagnoseBackend(r.Context(), snapshot.Generation)
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
		m.mu.Lock()
		if m.generation != "" && m.generation != gen {
			m.displays = make(map[model.DisplayID]diagnostics.Diagnostic)
		}
		m.generation = gen
		bCopy := backend
		bCopy.Devices = append([]model.Device(nil), backend.Devices...)
		m.backend = &bCopy
		m.capabilities = append([]model.EventCapability{}, snapshot.Capabilities...)
		m.timer = snapshot.Timer
		m.lastRunAt = &now
		m.mu.Unlock()

		s.writeJSON(w, http.StatusOK, map[string]any{
			"scope":        "backend",
			"generation":   gen,
			"backend":      backend,
			"capabilities": snapshot.Capabilities,
			"timer":        snapshot.Timer,
			"ran_at":       now,
		})
		return
	}

	diag, gen, err := s.service.DiagnoseDisplay(r.Context(), snapshot.Generation, req.DisplayID, req.SchemeID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	if m.generation != "" && m.generation != gen {
		m.backend = nil
		m.displays = make(map[model.DisplayID]diagnostics.Diagnostic)
	}
	m.generation = gen
	m.displays[req.DisplayID] = diag
	m.capabilities = append([]model.EventCapability{}, snapshot.Capabilities...)
	m.timer = snapshot.Timer
	m.lastRunAt = &now
	m.mu.Unlock()

	s.writeJSON(w, http.StatusOK, map[string]any{
		"scope":      "display",
		"generation": gen,
		"display_id": req.DisplayID,
		"diagnostic": diag,
		"ran_at":     now,
	})
}

func (s *Server) handleDiagnosticsExport(w http.ResponseWriter, r *http.Request) {
	m := s.diagnostics
	connected := false
	if s.service != nil {
		connected = s.service.Snapshot().Connected
	}

	m.mu.Lock()
	report := diagnostics.Report{}
	if m.backend != nil {
		b := *m.backend
		b.Devices = append([]model.Device(nil), m.backend.Devices...)
		report.Backend = &b
	}
	ids := make([]string, 0, len(m.displays))
	for id := range m.displays {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	for _, id := range ids {
		report.Diagnostics = append(report.Diagnostics, m.displays[model.DisplayID(id)])
	}
	caps := append([]model.EventCapability{}, m.capabilities...)
	timer := m.timer
	m.mu.Unlock()

	// 核心 diagnostics.EncodeReport 使用字段白名单强制脱敏，剥离设备名、序列号、EDID、路径及原始报错消息，
	// 外层仅附带不含任何令牌、路径或用户数据的结构化平台与能力摘要。
	var reportBuf bytes.Buffer
	if err := diagnostics.EncodeReport(&reportBuf, report); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}

	type sanitizedCapability struct {
		Kind         model.EventKind `json:"kind"`
		Available    bool            `json:"available"`
		FilterFields []string        `json:"filter_fields"`
	}
	sanitizedCaps := make([]sanitizedCapability, 0, len(caps))
	for _, c := range caps {
		sanitizedCaps = append(sanitizedCaps, sanitizedCapability{
			Kind:         c.Kind,
			Available:    c.Available,
			FilterFields: append([]string{}, c.FilterFields...),
		})
	}
	sanitizedTimer := struct {
		Configured      bool `json:"configured"`
		Running         bool `json:"running"`
		ResumeAvailable bool `json:"resume_available"`
		SkipGuaranteed  bool `json:"skip_guaranteed"`
	}{
		Configured:      timer.Configured,
		Running:         timer.Running,
		ResumeAvailable: timer.ResumeAvailable,
		SkipGuaranteed:  timer.SkipGuaranteed,
	}

	bundle := struct {
		Redacted        bool                  `json:"redacted"`
		ExportedAt      time.Time             `json:"exported_at"`
		Platform        string                `json:"platform"`
		DaemonConnected bool                  `json:"daemon_connected"`
		Capabilities    []sanitizedCapability `json:"capabilities"`
		Timer           any                   `json:"timer"`
		Report          json.RawMessage       `json:"report"`
	}{
		Redacted:        true,
		ExportedAt:      time.Now().UTC(),
		Platform:        runtime.GOOS,
		DaemonConnected: connected,
		Capabilities:    sanitizedCaps,
		Timer:           sanitizedTimer,
		Report:          json.RawMessage(bytes.TrimSpace(reportBuf.Bytes())),
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="displaykvm-diagnostics.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(bundle)
}
