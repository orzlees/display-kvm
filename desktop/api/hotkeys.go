package api

import (
	"net/http"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func (s *Server) registerHotkeyRoutes() {
	s.mux.HandleFunc("GET /api/v1/hotkeys", s.handleHotkeysGet)
	s.mux.HandleFunc("PUT /api/v1/hotkeys", s.handleHotkeysPut)
	s.mux.HandleFunc("POST /api/v1/hotkeys/pause", s.handleHotkeysPause)
	s.mux.HandleFunc("POST /api/v1/hotkeys/resume", s.handleHotkeysResume)
}

type hotkeysResponse struct {
	Revision  uint64                   `json:"revision"`
	Bindings  []settings.HotkeyBinding `json:"bindings"`
	Statuses  []HotkeyStatus           `json:"statuses"`
	Paused    bool                     `json:"paused"`
	Supported bool                     `json:"supported"`
	Persisted bool                     `json:"persisted"`
	Targets   []ruleOption             `json:"targets"`
	Groups    []ruleOption             `json:"groups"`
	Displays  []ruleOption             `json:"displays"`
}

func (s *Server) currentHotkeyStatuses() []HotkeyStatus {
	if s.hotkeys != nil {
		statuses := s.hotkeys.Statuses()
		if statuses == nil {
			return []HotkeyStatus{}
		}
		return statuses
	}
	return []HotkeyStatus{}
}

func (s *Server) mergeHotkeyStatuses(bindings []settings.HotkeyBinding) []HotkeyStatus {
	if s.hotkeys != nil {
		live := s.hotkeys.Statuses()
		byID := make(map[string]HotkeyStatus, len(live))
		for _, st := range live {
			byID[st.ID] = st
		}
		out := make([]HotkeyStatus, 0, len(bindings))
		for _, b := range bindings {
			if st, ok := byID[b.ID]; ok {
				out = append(out, st)
				continue
			}
			state := HotkeyStatusDisabled
			if b.Enabled {
				state = HotkeyStatusUnsupported
			}
			out = append(out, HotkeyStatus{
				ID:          b.ID,
				Accelerator: b.Accelerator,
				Enabled:     b.Enabled,
				State:       state,
			})
		}
		return out
	}
	out := make([]HotkeyStatus, 0, len(bindings))
	for _, b := range bindings {
		if !b.Enabled {
			out = append(out, HotkeyStatus{
				ID:          b.ID,
				Accelerator: b.Accelerator,
				Enabled:     false,
				State:       HotkeyStatusDisabled,
			})
		} else {
			out = append(out, HotkeyStatus{
				ID:          b.ID,
				Accelerator: b.Accelerator,
				Enabled:     true,
				State:       HotkeyStatusUnsupported,
				Reason:      "全局快捷键宿主桥未绑定",
			})
		}
	}
	return out
}

func (s *Server) resolveHotkeyCatalogConfig(docCfg config.Config) config.Config {
	if s.service != nil {
		if liveCfg, _, connected := s.service.ConfigSnapshot(); connected {
			return liveCfg
		}
	}
	return docCfg
}

func buildHotkeysResponse(
	revision uint64,
	bindings []settings.HotkeyBinding,
	statuses []HotkeyStatus,
	cfg config.Config,
	paused, supported, persisted bool,
) hotkeysResponse {
	if bindings == nil {
		bindings = []settings.HotkeyBinding{}
	}
	if statuses == nil {
		statuses = []HotkeyStatus{}
	}
	resp := hotkeysResponse{
		Revision:  revision,
		Bindings:  bindings,
		Statuses:  statuses,
		Paused:    paused,
		Supported: supported,
		Persisted: persisted,
		Targets:   make([]ruleOption, 0, len(cfg.Targets)),
		Groups:    make([]ruleOption, 0, len(cfg.Groups)),
		Displays:  make([]ruleOption, 0, len(cfg.Displays)),
	}
	for _, t := range cfg.Targets {
		resp.Targets = append(resp.Targets, ruleOption{ID: string(t.ID), Name: t.Name})
	}
	for _, g := range cfg.Groups {
		resp.Groups = append(resp.Groups, ruleOption{ID: string(g.ID), Name: g.Name})
	}
	for _, d := range cfg.Displays {
		resp.Displays = append(resp.Displays, ruleOption{ID: string(d.ID), Name: d.Name})
	}
	return resp
}

func (s *Server) handleHotkeysGet(w http.ResponseWriter, r *http.Request) {
	bindings, docCfg, persisted, rev := s.settingsMod.hotkeysSnapshot(r.Context())
	if bindings == nil {
		bindings = []settings.HotkeyBinding{}
	}
	cfg := s.resolveHotkeyCatalogConfig(docCfg)
	s.writeJSON(w, http.StatusOK, buildHotkeysResponse(
		rev,
		bindings,
		s.mergeHotkeyStatuses(bindings),
		cfg,
		s.hotkeys != nil && s.hotkeys.Paused(),
		s.hotkeys != nil,
		persisted,
	))
}

func (s *Server) handleHotkeysPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hotkeys []settings.HotkeyBinding `json:"hotkeys"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.Hotkeys == nil {
		req.Hotkeys = []settings.HotkeyBinding{}
	}
	var liveCfg *config.Config
	if s.service != nil {
		if cfg, _, connected := s.service.ConfigSnapshot(); connected {
			liveCfg = &cfg
		}
	}
	saved, docCfg, persisted, rev, err := s.settingsMod.saveHotkeys(r.Context(), req.Hotkeys, liveCfg)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	var statuses []HotkeyStatus
	if s.hotkeys != nil {
		statuses = s.hotkeys.Sync(saved)
	} else {
		statuses = s.mergeHotkeyStatuses(saved)
	}

	cfg := s.resolveHotkeyCatalogConfig(docCfg)
	s.writeJSON(w, http.StatusOK, buildHotkeysResponse(
		rev,
		saved,
		statuses,
		cfg,
		s.hotkeys != nil && s.hotkeys.Paused(),
		s.hotkeys != nil,
		persisted,
	))
	// 严格在释放业务锁且写出 HTTP 响应后广播，与响应体 revision/statuses 对齐，避免客户端 SSE 抢跑。
	s.Broadcast("desktop:hotkeys", statuses)
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": rev,
	})
}

func (s *Server) handleHotkeysPause(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	if s.hotkeys != nil {
		if err := s.hotkeys.Pause(); err != nil {
			s.writeError(w, http.StatusInternalServerError, &apiError{
				status:  http.StatusInternalServerError,
				code:    model.CodeInternal,
				message: "暂停全局快捷键失败",
				cause:   err,
			})
			return
		}
	}
	statuses := s.currentHotkeyStatuses()
	s.Broadcast("desktop:hotkeys", statuses)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"paused":    true,
		"supported": s.hotkeys != nil,
		"statuses":  statuses,
	})
}

func (s *Server) handleHotkeysResume(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	if s.hotkeys != nil {
		if err := s.hotkeys.Resume(); err != nil {
			s.writeError(w, http.StatusInternalServerError, &apiError{
				status:  http.StatusInternalServerError,
				code:    model.CodeInternal,
				message: "恢复全局快捷键失败",
				cause:   err,
			})
			return
		}
	}
	statuses := s.currentHotkeyStatuses()
	s.Broadcast("desktop:hotkeys", statuses)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"paused":    false,
		"supported": s.hotkeys != nil,
		"statuses":  statuses,
	})
}
