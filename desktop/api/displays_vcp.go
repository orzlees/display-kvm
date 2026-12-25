package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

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
	if req.Code == 0x60 && result.Error == nil {
		m := s.displays
		if result.Observation != nil && result.Observation.Value > 0 {
			val := result.Observation.Value
			label := formatInputPortLabel(val)
			m.mu.Lock()
			existing := m.diagnostics[displayID]
			if existing == nil {
				existing = &DisplayDiagnosticSnapshot{
					DisplayID: displayID,
					Protocols: []string{},
				}
				m.diagnostics[displayID] = existing
			}
			existing.ProbedAt = time.Now().UTC()
			existing.DDCStatus = "ok"
			existing.DDCMessage = ""
			existing.Readable = true
			existing.CurrentInputCode = 0x60
			vCopy := val
			existing.CurrentInputValue = &vCopy
			existing.CurrentInputLabel = label
			m.mu.Unlock()
			s.BroadcastState()
		} else if *req.Value > 0 {
			m.mu.Lock()
			if existing := m.diagnostics[displayID]; existing != nil {
				existing.ProbedAt = time.Now().UTC()
				existing.CurrentInputValue = nil
				existing.CurrentInputLabel = ""
			}
			m.mu.Unlock()
			s.BroadcastState()
		}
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
	if m.hasOpenTrialLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在进行中的试切会话，请先完成或停止试切"})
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
	if m.hasOpenTrialLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在进行中的试切会话，请先完成或停止试切"})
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
