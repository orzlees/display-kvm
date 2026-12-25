package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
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
	s.mux.HandleFunc("POST /api/v1/diagnostics/export", s.handleDiagnosticsExportSave)
}

type diagnosticsStateResponse struct {
	Platform     string                                     `json:"platform"`
	Connected    bool                                       `json:"connected"`
	Generation   model.RuntimeGeneration                    `json:"generation,omitempty"`
	Health       string                                     `json:"health"` // healthy, degraded, disconnected
	Capabilities []model.EventCapability                    `json:"capabilities"`
	Timer        model.TimerRuntimeState                    `json:"timer"`
	Displays     []ruleOption                               `json:"displays"`
	Backend      *diagnostics.BackendDiagnostic             `json:"backend,omitempty"`
	PerDisplay   map[model.DisplayID]diagnostics.Diagnostic `json:"per_display"`
	LastRunAt    *time.Time                                 `json:"last_run_at,omitempty"`
	CanSaveFile  bool                                       `json:"can_save_file"`
	Error        *presentation.Diagnostic                   `json:"error,omitempty"`
}

type diagnosticsExportSaveResponse struct {
	Saved    bool   `json:"saved"`
	Canceled bool   `json:"canceled"`
	Path     string `json:"path,omitempty"`
	Bytes    int    `json:"bytes,omitempty"`
	Filename string `json:"filename,omitempty"`
}

func (s *Server) handleDiagnosticsGet(w http.ResponseWriter, r *http.Request) {
	m := s.diagnostics
	resp := diagnosticsStateResponse{
		Platform:     runtime.GOOS,
		Health:       "disconnected",
		Capabilities: []model.EventCapability{},
		Displays:     []ruleOption{},
		PerDisplay:   make(map[model.DisplayID]diagnostics.Diagnostic),
		CanSaveFile:  s.dialogBridge() != nil,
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
		if diag.BackendIssue != nil || diag.IdentityIssue != nil || diag.CapabilityIssue != nil || diag.ObservationIssue != nil {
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
	m := s.diagnostics
	m.mu.Lock()
	startGen := m.generation
	m.mu.Unlock()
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

	now := time.Now().UTC()
	if req.DisplayID == "" {
		backend, gen, err := s.service.DiagnoseBackend(r.Context(), snapshot.Generation)
		if err != nil {
			if snapshot.Generation != "" && gen != "" && gen != snapshot.Generation {
				s.writeError(w, http.StatusConflict, &apiError{
					status:  http.StatusConflict,
					code:    model.CodeInvalidRequest,
					field:   "generation",
					message: "诊断期间后台运行代已变更，请刷新诊断页后重试",
					cause:   err,
				})
				return
			}
			s.writeError(w, 0, err)
			return
		}
		effectiveGen := gen
		if effectiveGen == "" {
			effectiveGen = snapshot.Generation
		}
		m.mu.Lock()
		if (snapshot.Generation != "" && gen != "" && gen != snapshot.Generation) ||
			(m.generation != startGen && m.generation != "" && m.generation != effectiveGen) {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeInvalidRequest,
				field:   "generation",
				message: "诊断期间后台运行代已变更，请刷新诊断页后重试",
			})
			return
		}
		if m.generation != "" && m.generation != effectiveGen {
			m.backend = nil
			m.displays = make(map[model.DisplayID]diagnostics.Diagnostic)
		}
		m.generation = effectiveGen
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
		if snapshot.Generation != "" && gen != "" && gen != snapshot.Generation {
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeInvalidRequest,
				field:   "generation",
				message: "诊断期间后台运行代已变更，请刷新诊断页后重试",
				cause:   err,
			})
			return
		}
		s.writeError(w, 0, err)
		return
	}
	effectiveGen := gen
	if effectiveGen == "" {
		effectiveGen = snapshot.Generation
	}
	m.mu.Lock()
	if (snapshot.Generation != "" && gen != "" && gen != snapshot.Generation) ||
		(m.generation != startGen && m.generation != "" && m.generation != effectiveGen) {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "generation",
			message: "诊断期间后台运行代已变更，请刷新诊断页后重试",
		})
		return
	}
	if m.generation != "" && m.generation != effectiveGen {
		m.backend = nil
		m.displays = make(map[model.DisplayID]diagnostics.Diagnostic)
	}
	m.generation = effectiveGen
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

func (s *Server) buildSanitizedDiagnosticsBundle() ([]byte, error) {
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
		return nil, err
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

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(bundle); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func suggestedDiagnosticsExportPath(requestedFilename string) string {
	name := strings.TrimSpace(requestedFilename)
	if name != "" {
		base := filepath.Base(name)
		if base == name && !strings.ContainsAny(base, "/\\\x00\r\n") && strings.HasSuffix(strings.ToLower(base), ".json") {
			name = base
		} else {
			name = ""
		}
	}
	if name == "" {
		name = fmt.Sprintf("displaykvm-diagnostics-%s.json", time.Now().Format("20060102-150405"))
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		desktopDir := filepath.Join(homeDir, "Desktop")
		if info, statErr := os.Stat(desktopDir); statErr == nil && info.IsDir() {
			return filepath.Join(desktopDir, name)
		}
		return filepath.Join(homeDir, name)
	}
	return filepath.Join(os.TempDir(), name)
}

// writeDiagnosticsFileAtomically 原子写入脱敏诊断 JSON，强制 .json 后缀、末端父目录非软链且已存在目标必须为普通文件，避免误写敏感链接或特殊节点。
func writeDiagnosticsFileAtomically(targetPath string, data []byte) error {
	cleaned := filepath.Clean(targetPath)
	if !strings.HasSuffix(strings.ToLower(cleaned), ".json") {
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "path",
			message: "导出目标必须是 .json 文件",
		}
	}
	if info, err := os.Lstat(cleaned); err == nil {
		if !info.Mode().IsRegular() {
			return &apiError{
				status:  http.StatusBadRequest,
				code:    model.CodeInvalidRequest,
				field:   "path",
				message: "导出目标必须是普通文件，不能是目录、符号链接或特殊设备节点",
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeIO,
			field:   "path",
			message: "无法访问导出目标路径",
			cause:   err,
		}
	}
	parent := filepath.Dir(cleaned)
	// 使用 os.Lstat 仅校验末端父目录非软链，兼容 macOS /var -> /private/var 等系统祖先软链。
	parentInfo, err := os.Lstat(parent)
	if err != nil || parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "path",
			message: "导出目标所在目录不存在、为符号链接或不可访问",
			cause:   err,
		}
	}
	tmp, err := os.CreateTemp(parent, ".displaykvm-diagnostics-*.tmp")
	if err != nil {
		return &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: "创建诊断报告临时文件失败",
			cause:   err,
		}
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		slog.Debug("设置诊断报告临时文件权限失败，继续写入", "path", tmpPath, "error", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: "写入脱敏诊断报告失败",
			cause:   err,
		}
	}
	if err := tmp.Sync(); err != nil {
		slog.Debug("同步诊断报告临时文件至磁盘失败", "path", tmpPath, "error", err)
	}
	if err := tmp.Close(); err != nil {
		return &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: "关闭脱敏诊断报告临时文件失败",
			cause:   err,
		}
	}
	if err := os.Rename(tmpPath, cleaned); err != nil {
		return &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: "保存脱敏诊断报告至目标路径失败",
			cause:   err,
		}
	}
	cleanupTmp = false
	return nil
}

func (s *Server) handleDiagnosticsExport(w http.ResponseWriter, r *http.Request) {
	data, err := s.buildSanitizedDiagnosticsBundle()
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="displaykvm-diagnostics.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleDiagnosticsExportSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path     string `json:"path,omitempty"`
		Filename string `json:"filename,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}

	data, err := s.buildSanitizedDiagnosticsBundle()
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}

	if strings.TrimSpace(req.Path) != "" {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "path",
			message: "导出路径必须通过原生保存对话框选择，不允许请求直接指定",
		})
		return
	}

	dialogs := s.dialogBridge()
	if dialogs == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用原生保存文件对话框",
		})
		return
	}
	suggestion := suggestedDiagnosticsExportPath(req.Filename)
	chosen, canceled, dlgErr := dialogs.SaveFile(r.Context(), suggestion)
	if dlgErr != nil {
		s.writeError(w, http.StatusServiceUnavailable, dlgErr)
		return
	}
	if canceled || strings.TrimSpace(chosen) == "" {
		s.writeJSON(w, http.StatusOK, diagnosticsExportSaveResponse{
			Saved:    false,
			Canceled: true,
		})
		return
	}
	targetPath := strings.TrimSpace(chosen)

	if !filepath.IsAbs(targetPath) || strings.ContainsAny(targetPath, "\x00\r\n") {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "path",
			message: "诊断报告导出路径必须是有效的绝对路径",
		})
		return
	}
	targetPath = filepath.Clean(targetPath)
	if err := writeDiagnosticsFileAtomically(targetPath, data); err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}

	slog.Info("已通过原生保存导出脱敏诊断报告", "path", targetPath, "bytes", len(data))
	s.writeJSON(w, http.StatusOK, diagnosticsExportSaveResponse{
		Saved:    true,
		Canceled: false,
		Path:     targetPath,
		Bytes:    len(data),
		Filename: filepath.Base(targetPath),
	})
}
