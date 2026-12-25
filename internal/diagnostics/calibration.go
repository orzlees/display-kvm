package diagnostics

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

// CalibrationRequest必须明确给出人工选择的协议、输入值和名称；数值在合法范围
// 内仍不证明设备支持。新端口应使用新Scheme.ID，不能暗改其他目标共用的方案。
type CalibrationRequest struct {
	DisplayID model.DisplayID
	TargetID  model.TargetID
	PortName  string
	Scheme    model.InputScheme
}

// CalibrationEvidence与配置一起交给持久化回调，保留端口名称和校准依据。
// BasisReadback只代表本次有效读回，BasisManual代表读回不可用时的人工核对；
// 两种依据均须ConfirmedAt存在才表示明确人工确认，均不承诺视觉成功。
type CalibrationEvidence struct {
	DisplayID        model.DisplayID         `json:"display_id"`
	TargetID         model.TargetID          `json:"target_id"`
	PortName         string                  `json:"port_name"`
	Scheme           model.InputScheme       `json:"scheme"`
	Basis            EvidenceBasis           `json:"basis"`
	Observation      *model.InputObservation `json:"observation,omitempty"`
	ObservationIssue *model.Error            `json:"observation_issue,omitempty"`
	ConfirmedAt      *time.Time              `json:"confirmed_at,omitempty"`
}

// Calibration是进程内不可编辑的预览。调用者只能取得依据副本，不能在人工
// 确认前偷偷替换显示器、名称或输入值，也不能把别的Service的预览拿来保存。
type Calibration struct {
	owner    *Service
	cfg      config.Config
	evidence CalibrationEvidence
	mu       sync.Mutex
}

func (c *Calibration) Evidence() CalibrationEvidence {
	c.mu.Lock()
	defer c.mu.Unlock()
	return copyEvidence(c.evidence)
}

func (s *Service) BeginCalibration(ctx context.Context, request CalibrationRequest) (*Calibration, error) {
	portName := strings.TrimSpace(request.PortName)
	if !model.ValidID(string(request.DisplayID)) || !model.ValidID(string(request.TargetID)) || portName == "" || len(portName) > 256 || strings.ContainsAny(request.PortName, "\x00\r\n") {
		return nil, model.NewError(model.CodeInvalidRequest, "人工校准需要有效显示器ID、目标ID和不超过256字节且不含控制字符的非空端口名称", nil)
	}
	if err := request.Scheme.Validate(); err != nil {
		return nil, err
	}
	for _, scheme := range s.cfg.InputSchemes {
		if scheme.ID == request.Scheme.ID && scheme != request.Scheme {
			return nil, model.NewError(model.CodeInvalidConfig, "已有方案可能被其他目标引用，新参数必须使用新的输入方案ID", nil)
		}
	}
	diagnostic, err := s.inspect(ctx, request.DisplayID, &request.Scheme)
	if err != nil {
		return nil, err
	}
	if diagnostic.BackendIssue != nil {
		return nil, diagnostic.BackendIssue
	}
	if diagnostic.IdentityIssue != nil {
		return nil, diagnostic.IdentityIssue
	}
	if !diagnostic.CanCalibrate {
		return nil, model.NewError(model.CodeIdentityAmbiguous, "设备身份尚未确认，不能校准", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, explainError(err)
	}
	// 仅在后端明确报告协议不支持时拦截；能力缺失或读取报错仍允许人工核对并走 BasisManual。
	if diagnostic.ObservationIssue != nil && diagnostic.ObservationIssue.Code == model.CodeUnsupportedProtocol {
		return nil, diagnostic.ObservationIssue
	}
	if diagnostic.CapabilityIssue == nil && len(diagnostic.Capabilities.Protocols) > 0 && !containsProtocol(diagnostic.Capabilities.Protocols, request.Scheme.Protocol) {
		return nil, model.NewError(model.CodeUnsupportedProtocol, "当前显示器后端明确不支持所选输入协议", nil)
	}
	if diagnostic.InputConfidence == BasisReadback && *diagnostic.Observation.Value != request.Scheme.Value {
		return nil, model.NewError(model.CodeInvalidRequest, "本次输入读回与人工填写值冲突，须核对当前端口后重新校准", nil)
	}
	updated, err := copyConfig(s.cfg)
	if err != nil {
		return nil, err
	}
	foundScheme := false
	for _, scheme := range updated.InputSchemes {
		if scheme.ID == request.Scheme.ID {
			foundScheme = true
			break
		}
	}
	if !foundScheme {
		updated.InputSchemes = append(updated.InputSchemes, request.Scheme)
	}
	targetIndex := -1
	for i, target := range updated.Targets {
		if target.ID == request.TargetID {
			targetIndex = i
			break
		}
	}
	if targetIndex < 0 {
		updated.Targets = append(updated.Targets, model.Target{ID: request.TargetID, Name: portName})
		targetIndex = len(updated.Targets) - 1
	}
	// 现有目标可能覆盖多屏，不能为单屏端口改名而重命名整个目标；每屏人工名称
	// 由校准依据单独保存，仅替换这一屏的映射，其他屏及分组保持原样。
	target := &updated.Targets[targetIndex]
	var oldSchemeID model.SchemeID
	foundInput := false
	for i, input := range target.Inputs {
		if input.DisplayID == request.DisplayID {
			if input.SchemeID != request.Scheme.ID {
				oldSchemeID = input.SchemeID
			}
			target.Inputs[i].SchemeID = request.Scheme.ID
			foundInput = true
			break
		}
	}
	if !foundInput {
		target.Inputs = append(target.Inputs, model.TargetInput{DisplayID: request.DisplayID, SchemeID: request.Scheme.ID})
	}
	// 仅回收被本次校准替换且在全部 Targets 中已无引用的旧方案，避免留下孤儿方案或误删共用方案。
	if oldSchemeID != "" && !schemeReferenced(updated.Targets, oldSchemeID) {
		filtered := make([]model.InputScheme, 0, len(updated.InputSchemes))
		for _, scheme := range updated.InputSchemes {
			if scheme.ID != oldSchemeID {
				filtered = append(filtered, scheme)
			}
		}
		updated.InputSchemes = filtered
	}
	if err := updated.Validate(); err != nil {
		return nil, err
	}
	basis := BasisManual
	if diagnostic.InputConfidence == BasisReadback {
		basis = BasisReadback
	}
	return &Calibration{owner: s, cfg: updated, evidence: CalibrationEvidence{
		DisplayID: request.DisplayID, TargetID: request.TargetID, PortName: portName,
		Scheme: request.Scheme, Basis: basis, Observation: copyObservation(diagnostic.Observation),
		ObservationIssue: diagnostic.ObservationIssue,
	}}, nil
}

// SaveCalibration的confirmed必须来自针对本预览的明确人工确认，不能用“已发送”
// 或读回一致替代。persist负责原子、私有权限保存配置及依据；本包不假定文件位置。
// 先停用并Close旧队列，再调用persist，保证调用方重建队列前没有第二个后端所有者。
// 保存失败可能已经产生文件副作用，旧服务仍停用，不自动重试；调用方须核对落盘
// 实际状态，再用确认后的配置恢复唯一队列。回调不得把旧Service当成仍可用的队列。
func (s *Service) SaveCalibration(ctx context.Context, calibration *Calibration, confirmed bool, persist func(context.Context, config.Config, CalibrationEvidence) error) (config.Config, error) {
	if calibration == nil || calibration.owner != s || !confirmed || persist == nil {
		return config.Config{}, model.NewError(model.CodeInvalidRequest, "必须明确人工确认本服务生成的校准预览，并提供配置及依据保存函数", nil)
	}
	if err := ctx.Err(); err != nil {
		return config.Config{}, explainError(err)
	}
	s.mu.Lock()
	if s.retired {
		s.mu.Unlock()
		return config.Config{}, model.NewError(model.CodeBackendUnavailable, "旧配置已停用，不能重复保存或继续使用其他旧预览", nil)
	}
	s.mu.Unlock()
	updated, err := copyConfig(calibration.cfg)
	if err != nil {
		return config.Config{}, err
	}
	// 在停用服务和关闭旧队列前，先用探测时间戳按 (DisplayID, TargetID) 幂等 upsert v3 元数据
	// 并执行完整 Validate()（含 1024 上限等校验），避免校验失败却已不可逆地关闭旧队列。
	probeAt := time.Now()
	calibration.mu.Lock()
	probeEvidence := copyEvidence(calibration.evidence)
	calibration.mu.Unlock()
	probeEvidence.ConfirmedAt = &probeAt
	upsertCalibrationMetadata(&updated, probeEvidence)
	if err := updated.Validate(); err != nil {
		return config.Config{}, err
	}
	forWriter, err := copyConfig(updated)
	if err != nil {
		return config.Config{}, err
	}
	s.mu.Lock()
	if s.retired {
		s.mu.Unlock()
		return config.Config{}, model.NewError(model.CodeBackendUnavailable, "旧配置已停用，不能重复保存或继续使用其他旧预览", nil)
	}
	s.retired = true
	s.mu.Unlock()
	if err := s.queue.Close(); err != nil {
		return config.Config{}, explainError(err)
	}
	if err := ctx.Err(); err != nil {
		return config.Config{}, explainError(err)
	}
	now := time.Now()
	calibration.mu.Lock()
	calibration.evidence.ConfirmedAt = &now
	evidence := copyEvidence(calibration.evidence)
	calibration.mu.Unlock()
	upsertCalibrationMetadata(&updated, evidence)
	upsertCalibrationMetadata(&forWriter, evidence)
	if err := persist(ctx, forWriter, evidence); err != nil {
		slog.Warn("保存显示器人工校准失败", "display_id", evidence.DisplayID, "target_id", evidence.TargetID, "code", model.CodeOf(err), "error", explainError(err))
		return config.Config{}, model.NewError(model.CodeIO, "校准保存失败，旧队列已关闭，须核对实际配置后恢复；不会自动重试", err)
	}
	slog.Info("显示器人工校准已保存",
		"display_id", evidence.DisplayID,
		"target_id", evidence.TargetID,
		"scheme_id", evidence.Scheme.ID,
		"basis", evidence.Basis,
	)
	return updated, nil
}

func containsProtocol(protocols []model.InputProtocol, target model.InputProtocol) bool {
	for _, protocol := range protocols {
		if protocol == target {
			return true
		}
	}
	return false
}

func schemeReferenced(targets []model.Target, id model.SchemeID) bool {
	for _, target := range targets {
		for _, input := range target.Inputs {
			if input.SchemeID == id {
				return true
			}
		}
	}
	return false
}

// upsertCalibrationMetadata 按 (DisplayID, TargetID) 幂等写入或替换 v3 校准依据，
// 与 cmd/displaykvmd/runtime_commit.go 保持一致，避免重复追加触及 1024 上限。
func upsertCalibrationMetadata(cfg *config.Config, evidence CalibrationEvidence) {
	metadata := config.CalibrationMetadata{
		DisplayID:        evidence.DisplayID,
		TargetID:         evidence.TargetID,
		PortName:         evidence.PortName,
		Scheme:           evidence.Scheme,
		Basis:            string(evidence.Basis),
		Observation:      copyObservation(evidence.Observation),
		ObservationIssue: copyModelError(evidence.ObservationIssue),
		ConfirmedAt:      copyTime(evidence.ConfirmedAt),
	}
	found := false
	for i, old := range cfg.Calibrations {
		if old.DisplayID == metadata.DisplayID && old.TargetID == metadata.TargetID {
			cfg.Calibrations[i] = metadata
			found = true
		}
	}
	if !found {
		cfg.Calibrations = append(cfg.Calibrations, metadata)
	}
}

func copyModelError(issue *model.Error) *model.Error {
	if issue == nil {
		return nil
	}
	copied := *issue
	return &copied
}

func copyTime(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	copied := *at
	return &copied
}

func copyEvidence(evidence CalibrationEvidence) CalibrationEvidence {
	evidence.Observation = copyObservation(evidence.Observation)
	evidence.ObservationIssue = copyModelError(evidence.ObservationIssue)
	evidence.ConfirmedAt = copyTime(evidence.ConfirmedAt)
	return evidence
}
