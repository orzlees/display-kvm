package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/identity"
	"github.com/orzlee/displayKvm/internal/model"
)

type displayBatchBindItem struct {
	DisplayID model.DisplayID `json:"display_id"`
	Name      string          `json:"name,omitempty"`
	BackendID string          `json:"backend_id"`
}

func resolveOrGenerateDisplayID(requested model.DisplayID) (model.DisplayID, error) {
	id := requested
	if id == "" {
		generated, err := freshID("display-")
		if err != nil {
			return "", err
		}
		id = model.DisplayID(generated)
	}
	if !model.ValidID(string(id)) {
		return "", &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "display_id", message: "显示器逻辑ID无效"}
	}
	return id, nil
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
	id, err := resolveOrGenerateDisplayID(req.DisplayID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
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

func validateBatchBindDevices(baseCfg config.Config, devices []model.Device, items []displayBatchBindItem) (map[model.DisplayID]bool, error) {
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
			return nil, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "bindings", message: fmt.Sprintf("批量绑定选择的设备 %s 不在当前枚举中", item.BackendID)}
		}
		if strings.TrimSpace(dev.Identity.Path) == "" {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("设备 %s 缺少可保存的物理路径，不能绑定", item.BackendID)}
		}
		if pathCount[dev.Identity.Path] != 1 {
			return nil, &apiError{status: http.StatusConflict, code: model.CodeIdentityAmbiguous, field: "bindings", message: fmt.Sprintf("设备 %s 的物理路径对应多个枚举对象，不能唯一绑定", item.BackendID)}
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
			return nil, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeIdentityAmbiguous,
				field:   "bindings",
				message: fmt.Sprintf("目标路径已由未参与本批的显示器 %s 占用，请将其一并纳入批量重绑", owner),
			}
		}
	}
	return participating, nil
}

func bindDisplaysBatch(baseCfg config.Config, devices []model.Device, items []displayBatchBindItem) (config.Config, error) {
	participating, err := validateBatchBindDevices(baseCfg, devices, items)
	if err != nil {
		return config.Config{}, err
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

func normalizeAndValidateBatchBindItems(items []displayBatchBindItem) ([]string, error) {
	if len(items) == 0 {
		return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: "请至少提供一条绑定项"}
	}
	if len(items) > 64 {
		return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: "批量绑定数量超过上限 64"}
	}
	seenDisplays := make(map[model.DisplayID]bool, len(items))
	seenBackends := make(map[string]bool, len(items))
	requiredIDs := make([]string, 0, len(items))
	for i := range items {
		item := &items[i]
		item.BackendID = strings.TrimSpace(item.BackendID)
		item.Name = strings.TrimSpace(item.Name)
		if !model.ValidID(string(item.DisplayID)) {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "display_id", message: "显示器逻辑ID无效"}
		}
		if item.BackendID == "" {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "backend_id", message: "扫描设备标识不能为空"}
		}
		if len(item.Name) > 256 {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "name", message: "显示器名称长度不能超过256字节"}
		}
		if seenDisplays[item.DisplayID] {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("批量绑定包含重复的显示器逻辑ID：%s", item.DisplayID)}
		}
		if seenBackends[item.BackendID] {
			return nil, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "bindings", message: fmt.Sprintf("批量绑定包含重复的扫描设备标识：%s", item.BackendID)}
		}
		seenDisplays[item.DisplayID] = true
		seenBackends[item.BackendID] = true
		requiredIDs = append(requiredIDs, item.BackendID)
	}
	return requiredIDs, nil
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
	requiredIDs, err := normalizeAndValidateBatchBindItems(req.Bindings)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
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

func (m *displaysModule) snapshotForQuickBindLocked(expectedGen model.RuntimeGeneration) (model.RuntimeGeneration, []model.Device, config.Config, error) {
	gen := m.generation
	if expectedGen != "" && expectedGen != gen {
		return "", nil, config.Config{}, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已过期，请刷新后重试"}
	}
	if m.hasPendingCommitLocked() {
		return "", nil, config.Config{}, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未完成的提交，请先处理原提交"}
	}
	if m.hasOpenTrialLocked() {
		return "", nil, config.Config{}, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在进行中的试切会话，请先完成或停止试切"}
	}
	return gen, append([]model.Device(nil), m.devices...), m.cfg, nil
}

func (m *displaysModule) probeDisplayAfterQuickBind(ctx context.Context, id model.DisplayID) {
	// 一键绑定并热重载成功后立即探测该屏并写入内存缓存，免去用户二次手动点检测。
	m.mu.Lock()
	newGen := m.generation
	m.mu.Unlock()
	if newGen == "" {
		return
	}
	if snap, _, _ := m.probeDisplay(ctx, newGen, id, ""); snap != nil {
		m.mu.Lock()
		m.diagnostics[id] = snap
		m.mu.Unlock()
	}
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
	gen, devices, baseCfg, err := m.snapshotForQuickBindLocked(req.Generation)
	m.mu.Unlock()
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	devices = m.resolveDevicesForBind(r.Context(), gen, devices, []string{req.BackendID})
	id, err := resolveOrGenerateDisplayID(req.DisplayID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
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

	m.probeDisplayAfterQuickBind(r.Context(), id)
	s.BroadcastState()
	s.writeJSON(w, http.StatusOK, m.view())
}
