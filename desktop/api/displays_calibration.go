package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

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

func (m *displaysModule) resolveDevicesForBind(ctx context.Context, gen model.RuntimeGeneration, cached []model.Device, requiredIDs []string) []model.Device {
	hasAll := func(list []model.Device) bool {
		if len(requiredIDs) == 0 {
			return true
		}
		seen := make(map[string]bool, len(list))
		for _, dev := range list {
			seen[dev.BackendID] = true
		}
		for _, id := range requiredIDs {
			if !seen[id] {
				return false
			}
		}
		return true
	}
	if hasAll(cached) || m.service == nil {
		return cached
	}
	if snapDevs, ok := m.service.DevicesSnapshotState(); ok && hasAll(snapDevs) {
		m.mu.Lock()
		m.devices = append([]model.Device(nil), snapDevs...)
		m.devicesLoaded = true
		m.mu.Unlock()
		return snapDevs
	}
	if backend, _, bErr := m.service.DiagnoseBackend(ctx, gen); bErr == nil && backend.Available {
		devs := append([]model.Device(nil), backend.Devices...)
		m.mu.Lock()
		m.devices = append([]model.Device(nil), devs...)
		m.devicesLoaded = true
		m.mu.Unlock()
		return devs
	}
	return cached
}

type displayBatchBindItem struct {
	DisplayID model.DisplayID `json:"display_id"`
	Name      string          `json:"name,omitempty"`
	BackendID string          `json:"backend_id"`
}

func bindDisplaysBatch(baseCfg config.Config, devices []model.Device, items []displayBatchBindItem) (config.Config, error) {
	devByID := make(map[string]model.Device, len(devices))
	pathCount := make(map[string]int, len(devices))
	for _, dev := range devices {
		devByID[dev.BackendID] = dev
		if strings.TrimSpace(dev.Identity.Path) != "" {
			pathCount[dev.Identity.Path]++
		}
	}
	participating := make(map[model.DisplayID]bool, len(items))
	for _, item := range items {
		participating[item.DisplayID] = true
		dev, ok := devByID[item.BackendID]
		if !ok {
			return config.Config{}, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "bindings", message: fmt.Sprintf("批量绑定选择的设备 %s 不在当前枚举中", item.BackendID)}
		}
		if strings.TrimSpace(dev.Identity.Path) == "" {
			return config.Config{}, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("设备 %s 缺少可保存的物理路径，不能绑定", item.BackendID)}
		}
		if pathCount[dev.Identity.Path] != 1 {
			return config.Config{}, &apiError{status: http.StatusConflict, code: model.CodeIdentityAmbiguous, field: "bindings", message: fmt.Sprintf("设备 %s 的物理路径对应多个枚举对象，不能唯一绑定", item.BackendID)}
		}
	}
	nonParticipatingPaths := make(map[string]model.DisplayID, len(baseCfg.Displays))
	for _, d := range baseCfg.Displays {
		if participating[d.ID] {
			continue
		}
		occupied := d.Identity.Path
		if d.Binding != nil && strings.TrimSpace(d.Binding.Path) != "" {
			occupied = d.Binding.Path
		}
		if strings.TrimSpace(occupied) != "" {
			nonParticipatingPaths[occupied] = d.ID
		}
	}
	for _, item := range items {
		targetPath := devByID[item.BackendID].Identity.Path
		if owner, taken := nonParticipatingPaths[targetPath]; taken {
			return config.Config{}, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeIdentityAmbiguous,
				field:   "bindings",
				message: fmt.Sprintf("目标路径已由未参与本批的显示器 %s 占用，请将其一并纳入批量重绑", owner),
			}
		}
	}
	cfg, err := cloneFullConfig(baseCfg)
	if err != nil {
		return config.Config{}, err
	}
	origNames := make(map[model.DisplayID]string, len(cfg.Displays))
	existing := make(map[model.DisplayID]bool, len(cfg.Displays))
	for i := range cfg.Displays {
		d := &cfg.Displays[i]
		existing[d.ID] = true
		origNames[d.ID] = d.Name
		if participating[d.ID] {
			// 在克隆副本上先释放参与本批显示器的旧路径占位，再委托 identity.Bind 校验一对一身份与路径约束。
			d.Binding = nil
			d.Identity.Path = ""
		}
	}
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if !existing[item.DisplayID] {
			if name == "" {
				return config.Config{}, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "name", message: fmt.Sprintf("新增显示器 %s 时名称不能为空", item.DisplayID)}
			}
			cfg.Displays = append(cfg.Displays, model.Display{ID: item.DisplayID, Name: name})
			existing[item.DisplayID] = true
			origNames[item.DisplayID] = name
		}
	}
	displays := cfg.Displays
	for _, item := range items {
		displays, err = identity.Bind(displays, devices, item.DisplayID, item.BackendID)
		if err != nil {
			return config.Config{}, err
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = origNames[item.DisplayID]
		}
		for i := range displays {
			if displays[i].ID == item.DisplayID {
				displays[i].Name = name
			}
		}
	}
	cfg.Displays = displays
	if err := cfg.Validate(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func (s *Server) handleDisplaysBatchBind(w http.ResponseWriter, r *http.Request) {
	m := s.displays
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Confirmed  bool                    `json:"confirmed"`
		Bindings   []displayBatchBindItem  `json:"bindings"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "批量身份绑定需要明确确认"})
		return
	}
	if len(req.Bindings) == 0 {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: "请至少提供一条绑定项"})
		return
	}
	if len(req.Bindings) > 64 {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: "批量绑定数量超过上限 64"})
		return
	}
	seenDisplays := make(map[model.DisplayID]bool, len(req.Bindings))
	seenBackends := make(map[string]bool, len(req.Bindings))
	requiredIDs := make([]string, 0, len(req.Bindings))
	for i := range req.Bindings {
		item := &req.Bindings[i]
		item.BackendID = strings.TrimSpace(item.BackendID)
		item.Name = strings.TrimSpace(item.Name)
		if !model.ValidID(string(item.DisplayID)) {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "display_id", message: "显示器逻辑ID无效"})
			return
		}
		if item.BackendID == "" {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "backend_id", message: "扫描设备标识不能为空"})
			return
		}
		if len(item.Name) > 256 {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "name", message: "显示器名称长度不能超过256字节"})
			return
		}
		if seenDisplays[item.DisplayID] {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("批量绑定包含重复的显示器逻辑ID：%s", item.DisplayID)})
			return
		}
		if seenBackends[item.BackendID] {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("批量绑定包含重复的扫描设备标识：%s", item.BackendID)})
			return
		}
		seenDisplays[item.DisplayID] = true
		seenBackends[item.BackendID] = true
		requiredIDs = append(requiredIDs, item.BackendID)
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
	if err := m.ensureReadyForEdit(req.Generation); err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	gen := m.generation
	devices := append([]model.Device(nil), m.devices...)
	baseCfg := m.cfg
	m.mu.Unlock()

	devices = m.resolveDevicesForBind(r.Context(), gen, devices, requiredIDs)
	cfg, err := bindDisplaysBatch(baseCfg, devices, req.Bindings)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if err := m.commitConfigOneClick(r.Context(), cfg); err != nil {
		s.writeError(w, 0, err)
		return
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
	if m.hasOpenTrialLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在进行中的试切会话，请先完成或停止试切"})
		return
	}
	devices := append([]model.Device(nil), m.devices...)
	baseCfg := m.cfg
	m.mu.Unlock()

	devices = m.resolveDevicesForBind(r.Context(), gen, devices, []string{req.BackendID})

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
	// 优先尊重显式传入的 vcp_code，仅在标准 VCP 协议省略时默认 0x60；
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
	if !m.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "已有显示器管理操作正在执行"})
		return
	}
	defer m.opMu.Unlock()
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

	commitCopy := *commit
	response, synced, err := m.commits.apply(r.Context(), commitApplyOptions{
		Scope:             "displays",
		Generation:        gen,
		CommitID:          commit.ID,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "应用提交结果未知，请查询原提交编号而非重试",
		InvalidReceiptMsg: "后台未返回匹配的提交回执",
		BeforeSend: func() {
			// 发送 Apply 前即关闭可应用开关并标记 applyAttempted，防止断连、超时或双击造成重放。
			m.mu.Lock()
			m.commitKnown = false
			m.applyAttempted = true
			m.commit = &model.CommitStatus{ID: commit.ID, Kind: commit.Kind, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.mu.Unlock()
		},
		OnRejected: func() {
			// 本地 app.ErrBusy 或后台执行前确定性拒绝：未消费预备单，核对归属后恢复为可重试的 CommitAccepted。
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == commit.ID {
				restored := commitCopy
				restored.Phase = model.CommitAccepted
				m.commit = &restored
				m.commitKnown = true
				m.applyAttempted = false
			}
			m.mu.Unlock()
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	var newCfg config.Config
	var newGen model.RuntimeGeneration
	var cfgOK bool
	var devs []model.Device
	var devsOK bool
	if synced && m.service != nil {
		if c, _, ok := m.service.ConfigSnapshot(); ok {
			newCfg, cfgOK = c, true
			newGen = m.service.ManagementGeneration()
			if newGen == "" && response.Commit != nil && response.Commit.EffectiveGeneration != "" {
				newGen = response.Commit.EffectiveGeneration
			}
			devs, devsOK = m.service.DevicesSnapshotState()
		}
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	if cfgOK {
		m.applySyncedServiceStateLocked(newCfg, newGen, devs, devsOK)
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
	response, err := m.commits.query(r.Context(), "displays", commit.ID, "", "后台未返回匹配的提交状态", nil)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	switch {
	case !m.applyAttempted && copyCommit.Phase == model.CommitUnknown && copyCommit.Kind == "" && response.Generation == m.generation:
		// 同代活连接确认后台未登记该 Prepare 提交（孤儿 CommitUnknown），自动清除本地锁解锁页面。
		m.commit = nil
		m.commitKnown = false
		m.applyAttempted = false
	case copyCommit.Phase == model.CommitAccepted && response.Generation == m.generation &&
		((copyCommit.PreparedGeneration == "" && (m.commit == nil || m.commit.PreparedGeneration == "" || m.commit.PreparedGeneration == m.generation)) ||
			copyCommit.PreparedGeneration == m.generation):
		// 同代活连接权威确认提交仍处于 CommitAccepted（说明此前 Apply 在到达后台前超时或被拒未被消费），
		// 复位 applyAttempted 允许重新应用；CommitUnknown / CommitApplying / CommitApplied / CommitFailed 绝不重开 CanApply。
		if copyCommit.PreparedGeneration == "" {
			copyCommit.PreparedGeneration = m.generation
		}
		m.commit = &copyCommit
		m.applyAttempted = false
		m.commitKnown = true
	default:
		m.commit = &copyCommit
		m.commitKnown = false
	}
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, m.view())
}

func (m *displaysModule) prepareCommit(ctx context.Context, gen model.RuntimeGeneration, action model.ManagementAction, sessionID string, data any) error {
	var encoded json.RawMessage
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		encoded = raw
	}
	response, err := m.commits.prepare(ctx, commitPrepareOptions{
		Scope:             "displays",
		Action:            action,
		Generation:        gen,
		SessionID:         sessionID,
		Confirmed:         true,
		Data:              encoded,
		RequireAccepted:   true,
		CheckResponseGen:  true,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "提交预备结果未知，请查询原提交编号而非重试",
		InvalidReceiptMsg: "后台预备回执不完整或运行代不匹配",
		BeforeSend: func(id model.RequestID) {
			// 发送 Prepare 前先登记本地原提交 ID，即使应答丢失也只允许查询该 ID，绝不重发第二次 Prepare。
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: action, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = false
			m.mu.Unlock()
		},
		OnRejected: func(id model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == id {
				m.commit = nil
				m.commitKnown = false
				m.applyAttempted = false
			}
			m.mu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	m.commitKnown = true
	m.mu.Unlock()
	return nil
}

// commitConfigOneClick 通过共享提交流水线在单次原子请求内执行
// Validate -> PrepareConfig -> ApplyCommit -> settleHotReloadCommit -> HotReloadSync，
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
	applyResp, synced, err := m.commits.executeOneClick(ctx, oneClickCommitOptions{
		Scope:             "displays",
		PrepareAction:     model.ManagementPrepareConfig,
		Generation:        gen,
		Data:              encoded.Bytes(),
		PrepareConfirmed:  true,
		PrepareInvalidMsg: "后台未返回有效的预备提交回执",
		ApplyInvalidMsg:   "后台未返回匹配的应用提交回执",
		FailedFallbackMsg: "配置保存未生效",
		BeforePrepare: func(id model.RequestID) {
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: model.ManagementPrepareConfig, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = false
			m.mu.Unlock()
		},
		BeforeApply: func(id model.RequestID) {
			m.mu.Lock()
			m.commit = &model.CommitStatus{ID: id, Kind: model.ManagementPrepareConfig, Phase: model.CommitUnknown, PreparedGeneration: gen}
			m.commitKnown = false
			m.applyAttempted = true
			m.mu.Unlock()
		},
		OnRejected: func(id model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == id {
				m.commit = nil
				m.commitKnown = false
				m.applyAttempted = false
			}
			m.mu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	m.syncAfterSave(ctx, applyResp, synced)
	return nil
}

func validCalibrationSession(session *model.CalibrationSession, generation model.RuntimeGeneration) error {
	if session == nil || session.Generation != generation || !session.ExpiresAt.After(time.Now()) {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "校准或试切会话已过期，请重新开始"}
	}
	return nil
}
