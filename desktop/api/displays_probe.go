package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/orzlee/displayKvm/internal/diagnostics"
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

// formatInputSchemeLabel 根据协议返回可读输入口名称；标准 VCP 沿用 formatInputPortLabel，
// LG 专用协议展示常见端口映射与十六进制值，便于核对硬件实测参数。
func formatInputSchemeLabel(protocol model.InputProtocol, value uint16) string {
	if protocol != model.ProtocolLGInputAlt {
		return formatInputPortLabel(value)
	}
	switch value {
	case 144:
		return "LG HDMI 1 (144 / 0x90)"
	case 145:
		return "LG HDMI 2 (145 / 0x91)"
	case 208:
		return "LG DisplayPort 1 (208 / 0xD0)"
	case 209:
		return "LG DisplayPort 2 (209 / 0xD1)"
	default:
		return fmt.Sprintf("LG 输入值 %d (0x%X)", value, value)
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
		if isTransientBusyOrUnavailable(err) {
			return nil, nil, err
		}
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
		if isTransientBusyOrUnavailable(diag.BackendIssue) {
			return nil, nil, diag.BackendIssue
		}
		snap.DDCStatus = classifyDDCStatus(diag.BackendIssue)
		snap.DDCMessage = diag.BackendIssue.Message
		return snap, &diagCopy, nil //nolint:nilerr // 诊断结果已记录至快照字段，按契约返回诊断快照而非调用失败
	}
	if diag.IdentityIssue != nil {
		snap.DDCStatus = classifyDDCStatus(diag.IdentityIssue)
		snap.DDCMessage = diag.IdentityIssue.Message
		return snap, &diagCopy, nil //nolint:nilerr // 诊断结果已记录至快照字段，按契约返回诊断快照而非调用失败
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
		if isTransientBusyOrUnavailable(diag.ObservationIssue) {
			return nil, nil, diag.ObservationIssue
		}
		snap.DDCStatus = classifyDDCStatus(diag.ObservationIssue)
		snap.DDCMessage = diag.ObservationIssue.Message
		return snap, &diagCopy, nil //nolint:nilerr // 诊断结果已记录至快照字段，按契约返回诊断快照而非调用失败
	}

	// DiagnoseDisplay 在 schemeID 为空时按契约不执行 ReadInput；主动通过标准 VCP 0x60 读回当前输入源。
	vcpRes, _, vcpErr := m.service.ReadVCP(ctx, gen, model.VCPReadRequest{
		DisplayID: displayID,
		Code:      0x60,
	})
	if vcpErr != nil {
		if isTransientBusyOrUnavailable(vcpErr) {
			return nil, nil, vcpErr
		}
		snap.DDCStatus = classifyDDCStatus(vcpErr)
		snap.DDCMessage = vcpErr.Error()
		return snap, &diagCopy, nil //nolint:nilerr // VCP 读回失败已记录至快照字段，按契约返回诊断快照而非调用失败
	}
	if vcpRes.Error != nil {
		if isTransientBusyOrUnavailable(vcpRes.Error) {
			return nil, nil, vcpRes.Error
		}
		snap.DDCStatus = classifyDDCStatus(vcpRes.Error)
		snap.DDCMessage = vcpRes.Error.Message
		return snap, &diagCopy, nil //nolint:nilerr // VCP 读回错误已记录至快照字段，按契约返回诊断快照而非调用失败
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
	m.devicesLoaded = true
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
		snap, _, err := m.probeDisplay(r.Context(), gen, d.ID, "")
		if err != nil && isTransientBusyOrUnavailable(err) {
			// 活跃预览或本地忙态等瞬态前置拒绝不覆写既有健康 DDC 缓存。
			continue
		}
		if snap != nil {
			m.mu.Lock()
			m.diagnostics[d.ID] = snap
			m.mu.Unlock()
		}
	}
	s.BroadcastState()
	s.writeJSON(w, http.StatusOK, m.view())
}
