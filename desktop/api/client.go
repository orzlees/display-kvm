package api

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/internal/model"
)

type workbenchTargetCard struct {
	TargetID      model.TargetID `json:"target_id"`
	TargetName    string         `json:"target_name"`
	Ready         bool           `json:"ready"`
	BlockedReason string         `json:"blocked_reason,omitempty"`
	DisplayCount  int            `json:"display_count"`
}

type workbenchGroup struct {
	ID         model.GroupID         `json:"id"`
	Name       string                `json:"name"`
	DisplayIDs []model.DisplayID     `json:"display_ids"`
	Targets    []workbenchTargetCard `json:"targets"`
}

type workbenchDisplay struct {
	ID                model.DisplayID          `json:"id"`
	Name              string                   `json:"name"`
	Available         bool                     `json:"available"`
	Reason            string                   `json:"reason"`
	Selected          bool                     `json:"selected"`
	DDCStatus         string                   `json:"ddc_status,omitempty"`
	DDCMessage        string                   `json:"ddc_message,omitempty"`
	CurrentInputValue *uint16                  `json:"current_input_value,omitempty"`
	CurrentInputLabel string                   `json:"current_input_label,omitempty"`
	Diagnostic        *presentation.Diagnostic `json:"diagnostic,omitempty"`
	Targets           []workbenchTargetCard    `json:"targets"`
}

type workbenchResponse struct {
	View              app.View           `json:"view"`
	Groups            []workbenchGroup   `json:"groups"`
	Displays          []workbenchDisplay `json:"displays"`
	UnconfiguredCount int                `json:"unconfigured_count"`
	StartCommands     []string           `json:"start_commands"`
}

func (s *Server) registerWorkbenchRoutes() {
	s.mux.HandleFunc("GET /api/v1/workbench", s.handleWorkbenchGet)
	s.mux.HandleFunc("GET /api/v1/overview", s.handleWorkbenchGet)
	s.mux.HandleFunc("POST /api/v1/selection", s.handleWorkbenchSelection)
	s.mux.HandleFunc("POST /api/v1/switch", s.handleWorkbenchSwitch)
	s.mux.HandleFunc("POST /api/v1/switch/confirm", s.handleWorkbenchConfirm)
	s.mux.HandleFunc("POST /api/v1/reconnect", s.handleWorkbenchReconnect)
	s.mux.HandleFunc("POST /api/v1/refresh", s.handleWorkbenchRefresh)
	s.mux.HandleFunc("POST /api/v1/daemon/start", s.handleDaemonStart)
	s.mux.HandleFunc("POST /api/v1/daemon/stop", s.handleDaemonStop)
}

func (s *Server) workbenchSnapshot() workbenchResponse {
	resp := workbenchResponse{
		Groups:        []workbenchGroup{},
		Displays:      []workbenchDisplay{},
		StartCommands: platformStartCommands(runtime.GOOS),
	}
	if s.service == nil {
		resp.View = app.View{
			Appearance: "system",
			Displays:   []app.DisplayView{},
			Groups:     []app.Option{},
			Targets:    []app.Option{},
			Results:    []app.ResultView{},
		}
		return resp
	}
	view := s.service.Snapshot()
	resp.View = view
	resp.UnconfiguredCount = view.UnconfiguredCount

	cfg, generation, connected := s.service.ConfigSnapshot()
	displayViews := make(map[model.DisplayID]app.DisplayView, len(view.Displays))
	for _, d := range view.Displays {
		displayViews[d.ID] = d
	}
	targetMappings := make(map[model.TargetID]map[model.DisplayID]bool, len(cfg.Targets))
	targetNames := make(map[model.TargetID]string, len(cfg.Targets))
	for _, t := range cfg.Targets {
		m := make(map[model.DisplayID]bool, len(t.Inputs))
		for _, in := range t.Inputs {
			m[in.DisplayID] = true
		}
		targetMappings[t.ID] = m
		name := t.Name
		if name == "" {
			name = string(t.ID)
		}
		targetNames[t.ID] = name
	}

	if connected {
		for _, g := range cfg.Groups {
			name := g.Name
			if name == "" {
				name = string(g.ID)
			}
			wg := workbenchGroup{
				ID:         g.ID,
				Name:       name,
				DisplayIDs: append([]model.DisplayID{}, g.DisplayIDs...),
				Targets:    []workbenchTargetCard{},
			}
			for _, t := range cfg.Targets {
				mapped := targetMappings[t.ID]
				allMapped := len(g.DisplayIDs) > 0
				for _, did := range g.DisplayIDs {
					if !mapped[did] {
						allMapped = false
						break
					}
				}
				if !allMapped {
					continue
				}
				blocked := s.service.Preview(app.Selection{
					Kind:       "group",
					GroupID:    g.ID,
					TargetID:   t.ID,
					Generation: generation,
				})
				wg.Targets = append(wg.Targets, workbenchTargetCard{
					TargetID:      t.ID,
					TargetName:    targetNames[t.ID],
					Ready:         blocked == "",
					BlockedReason: blocked,
					DisplayCount:  len(g.DisplayIDs),
				})
			}
			resp.Groups = append(resp.Groups, wg)
		}
	}

	var diagCache map[model.DisplayID]*DisplayDiagnosticSnapshot
	if s.displays != nil {
		diagCache = s.displays.diagnosticsSnapshot()
	}

	for _, d := range view.Displays {
		wd := workbenchDisplay{
			ID:         d.ID,
			Name:       d.Name,
			Available:  d.Available,
			Reason:     d.Reason,
			Selected:   d.Selected,
			Diagnostic: d.Diagnostic,
			Targets:    []workbenchTargetCard{},
		}
		if snap := diagCache[d.ID]; snap != nil {
			wd.DDCStatus = snap.DDCStatus
			wd.DDCMessage = snap.DDCMessage
			wd.CurrentInputLabel = snap.CurrentInputLabel
			if snap.CurrentInputValue != nil {
				v := *snap.CurrentInputValue
				wd.CurrentInputValue = &v
			}
		}
		if connected {
			for _, t := range cfg.Targets {
				if !targetMappings[t.ID][d.ID] {
					continue
				}
				blocked := s.service.Preview(app.Selection{
					Kind:       "display",
					DisplayID:  d.ID,
					TargetID:   t.ID,
					Generation: generation,
				})
				wd.Targets = append(wd.Targets, workbenchTargetCard{
					TargetID:      t.ID,
					TargetName:    targetNames[t.ID],
					Ready:         blocked == "",
					BlockedReason: blocked,
					DisplayCount:  1,
				})
			}
		}
		resp.Displays = append(resp.Displays, wd)
	}
	return resp
}

func platformStartCommands(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"displaykvmd --config ~/Library/Application\\ Support/DisplayKVM/settings.json"}
	case "windows":
		return []string{`displaykvmd.exe --config "%APPDATA%\DisplayKVM\settings.json"`}
	default:
		return []string{"displaykvmd --config ~/.config/DisplayKVM/settings.json"}
	}
}

func (s *Server) handleWorkbenchGet(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

type switchSelectionRequest struct {
	Kind       string          `json:"kind"`
	DisplayID  model.DisplayID `json:"display_id,omitempty"`
	GroupID    model.GroupID   `json:"group_id,omitempty"`
	TargetID   model.TargetID  `json:"target_id,omitempty"`
	Generation uint64          `json:"generation"`
}

func (req switchSelectionRequest) toSelection() app.Selection {
	return app.Selection{
		Kind:       req.Kind,
		DisplayID:  req.DisplayID,
		GroupID:    req.GroupID,
		TargetID:   req.TargetID,
		Generation: req.Generation,
	}
}

func (s *Server) handleWorkbenchSelection(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var req switchSelectionRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if err := s.service.SetSelection(req.toSelection()); err != nil {
		s.writeError(w, http.StatusConflict, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

func (s *Server) handleWorkbenchSwitch(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var req switchSelectionRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	// BeginSwitch 校验快照代际、映射完整性与设备可达性后异步派发，不自动重试。
	if err := s.service.BeginSwitch(req.toSelection()); err != nil {
		s.writeError(w, http.StatusConflict, err)
		return
	}
	s.writeJSON(w, http.StatusAccepted, s.workbenchSnapshot())
}

func (s *Server) handleWorkbenchConfirm(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var req struct {
		RequestID model.RequestID `json:"request_id"`
		DisplayID model.DisplayID `json:"display_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if err := s.service.Confirm(req.RequestID, req.DisplayID); err != nil {
		s.writeError(w, http.StatusConflict, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

func (s *Server) handleWorkbenchReconnect(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	if err := s.service.Reconnect(r.Context()); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

func (s *Server) handleWorkbenchRefresh(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	if err := s.service.Refresh(r.Context()); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

func (s *Server) handleDaemonStart(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	if s.host == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前运行模式不支持内置启动后台服务，请手动运行 displaykvmd",
		})
		return
	}
	if err := s.host.StartDaemon(r.Context()); err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			s.writeError(w, http.StatusNotImplemented, &apiError{
				status:  http.StatusNotImplemented,
				code:    model.CodeUnsupportedOperation,
				message: "当前宿主未启用内置后台启动器",
				cause:   err,
			})
			return
		}
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.workbenchSnapshot())
}

type daemonStopResponse struct {
	workbenchResponse
	Stopped        bool         `json:"stopped"`
	AlreadyStopped bool         `json:"already_stopped"`
	Message        string       `json:"message"`
	Daemon         daemonStatus `json:"daemon"`
}

func (s *Server) handleDaemonStop(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		})
		return
	}
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}

	var (
		alreadyStopped bool
		err            error
	)
	if s.host != nil {
		alreadyStopped, err = s.host.StopDaemon(r.Context())
	} else {
		alreadyStopped, err = s.service.StopDaemon(r.Context())
	}
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			s.writeError(w, http.StatusNotImplemented, &apiError{
				status:  http.StatusNotImplemented,
				code:    model.CodeUnsupportedOperation,
				message: "当前宿主未启用内置后台停止能力",
				cause:   err,
			})
			return
		}
		if errors.Is(err, app.ErrBusy) {
			s.writeError(w, http.StatusConflict, &apiError{
				status:    http.StatusConflict,
				code:      model.CodeBackendUnavailable,
				retryable: true,
				message:   err.Error(),
				cause:     err,
			})
			return
		}
		var me *model.Error
		if errors.As(err, &me) && me != nil {
			switch me.Code {
			case model.CodeUnsupportedOperation:
				msg := me.Message
				if msg == "" {
					msg = "当前后台版本不支持客户端远程停止，请升级 displaykvmd 或手动停止后台进程"
				}
				s.writeError(w, http.StatusNotImplemented, &apiError{
					status:  http.StatusNotImplemented,
					code:    model.CodeUnsupportedOperation,
					message: msg,
					cause:   err,
				})
				return
			case model.CodeBackendUnavailable:
				msg := me.Message
				if msg == "" {
					msg = "后台正在执行关键操作，暂不可停止，请稍后重试"
				}
				s.writeError(w, http.StatusConflict, &apiError{
					status:    http.StatusConflict,
					code:      model.CodeBackendUnavailable,
					retryable: true,
					message:   msg,
					cause:     err,
				})
				return
			}
		}
		s.writeError(w, 0, err)
		return
	}

	wb := s.workbenchSnapshot()
	msg := "后台服务已停止"
	if alreadyStopped {
		msg = "后台服务当前未运行"
	}
	s.writeJSON(w, http.StatusOK, daemonStopResponse{
		workbenchResponse: wb,
		Stopped:           true,
		AlreadyStopped:    alreadyStopped,
		Message:           msg,
		Daemon: daemonStatus{
			Connected:  wb.View.Connected,
			Connecting: wb.View.Connecting,
			Busy:       wb.View.Busy,
			Message:    wb.View.ConnectionMessage,
			Diagnostic: wb.View.ConnectionDiagnostic,
		},
	})
}

// settleHotReloadCommit 在常驻后台模式下于 ApplyCommit 成功受理后，沿用同一活连接
// 有界只读轮询 ManagementCommitStatus（常驻后台的 reloadDone 屏障通常使首次查询即返回终态），
// 并在确认 CommitApplied 后执行只读 HotReloadSync，确保 HTTP Apply 响应即刻返回 applied 与新运行代，
// 且全程不闪烁断连、绝不重放任何写提交。若查询遇错或超时则安全保留当前已知回执，交由前端有界兜底。
func settleHotReloadCommit(
	ctx context.Context,
	service *app.Service,
	commitID model.RequestID,
	initial model.ManagementResponse,
) (model.ManagementResponse, bool) {
	current := initial
	if service == nil || !service.Snapshot().Connected {
		return current, false
	}
	pollDelays := [...]time.Duration{
		0,
		20 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		150 * time.Millisecond,
		250 * time.Millisecond,
	}
	for _, delay := range pollDelays {
		if current.Commit != nil && (current.Commit.Phase == model.CommitApplied || current.Commit.Phase == model.CommitFailed) {
			break
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return current, false
			case <-timer.C:
			}
		}
		resp, err := service.Management(ctx, model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: commitID,
		})
		if err != nil {
			return current, false
		}
		if resp.Commit != nil && resp.Commit.ID == commitID {
			current = resp
		}
	}
	synced := false
	if current.Commit != nil && current.Commit.Phase == model.CommitApplied {
		if err := service.HotReloadSync(ctx); err == nil {
			synced = true
		}
	}
	return current, synced
}
