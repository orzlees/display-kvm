package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
)

func (r *runner) list(ctx context.Context, args []string) outcome {
	if err := parse(r.flags("list"), args); err != nil {
		return r.parseFailure(err)
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	devices, err := c.Enumerate(ctx)
	if err != nil {
		return failure(err)
	}
	if devices == nil {
		devices = []model.Device{}
	}
	return outcome{data: struct {
		Devices []model.Device `json:"devices"`
	}{devices}}
}

type statusObservation struct {
	DisplayID        model.DisplayID         `json:"display_id"`
	SchemeID         model.SchemeID          `json:"scheme_id,omitempty"`
	Observation      *model.InputObservation `json:"observation,omitempty"`
	ObservationIssue *model.Error            `json:"observation_issue,omitempty"`
	IdentityIssue    *model.Error            `json:"identity_issue,omitempty"`
	CapabilityIssue  *model.Error            `json:"capability_issue,omitempty"`
	BackendIssue     *model.Error            `json:"backend_issue,omitempty"`
}

// statusData保留全部既有基础字段并按omitempty追加管理层可选信息（运行代、定时状态、
// 实时探测观测与最近自动化记录），确保旧脚本解析与旧后台降级保持100%向后兼容。
type statusData struct {
	Daemon            string                   `json:"daemon"`
	Generation        model.RuntimeGeneration  `json:"generation,omitempty"`
	Configuration     *config.Config           `json:"configuration"`
	Devices           []model.Device           `json:"devices"`
	EventCapabilities []model.EventCapability  `json:"event_capabilities"`
	Timer             *model.TimerRuntimeState `json:"timer,omitempty"`
	Observations      []statusObservation      `json:"observations,omitempty"`
	LastRecord        *automation.Record       `json:"last_record,omitempty"`
	CurrentInput      string                   `json:"current_input"`
	LastSwitch        string                   `json:"last_switch"`
	Note              string                   `json:"note"`
}

func (r *runner) status(ctx context.Context, args []string) outcome {
	fs := r.flags("status")
	probe := fs.Bool("probe", false, "通过后台诊断实时探测已配置显示器输入观测")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	data := statusData{Daemon: "unknown", CurrentInput: "unknown", LastSwitch: "unknown", Note: "当前接口未提供输入或历史切换观测；目标映射不能证明当前画面"}
	c, err := r.connect(ctx)
	if err != nil {
		result := failure(err)
		result.data = data
		return result
	}
	cfg, err := c.Configuration()
	if err == nil {
		data.Configuration = &cfg
		data.Devices, err = c.Enumerate(ctx)
	}
	if err == nil {
		data.Daemon = "reachable"
		if data.Devices == nil {
			data.Devices = []model.Device{}
		}
		data.EventCapabilities, err = c.EventCapabilities(ctx)
		if err == nil && data.EventCapabilities == nil {
			data.EventCapabilities = []model.EventCapability{}
		}
	}
	if err != nil {
		result := failure(err)
		result.data = data
		return result
	}
	// 管理快照、最近规则记录与--probe实时探测均为增强信息：仅在旧版后台明确返回
	// unsupported_operation（或规则记录暂不可用/跨热重载代过期）时平滑降级保留基础状态；超时、取消及
	// 其他真实错误必须透传，避免掩盖故障返回ExitOK。
	snap, snapErr := managementSnapshot(ctx, c)
	if snapErr != nil {
		if ctx.Err() != nil || model.CodeOf(snapErr) != model.CodeUnsupportedOperation {
			result := failure(snapErr)
			result.data = data
			return result
		}
		if *probe {
			data.Note += "；当前后台不支持管理接口或实时探测，已降级仅返回基础状态"
		}
		return outcome{data: data}
	}
	data.Generation = snap.Generation
	timer := snap.Snapshot.Timer
	data.Timer = &timer
	if snap.Snapshot.EngineAvailable {
		recResp, recErr := managementCall(ctx, c, model.ManagementRequest{
			Action:             model.ManagementRuleRecords,
			ExpectedGeneration: snap.Generation,
		})
		if recErr != nil {
			code := model.CodeOf(recErr)
			var modelErr *model.Error
			// 并发热重载跨越 reloadDone 屏障时，可选的规则记录查询可能因运行代过期返回 expected_generation；
			// 仅在 ctx 未结束时按增强信息平滑降级忽略 LastRecord，仍透传超时、取消及其他非降级错误。
			isStaleGeneration := code == model.CodeInvalidRequest && errors.As(recErr, &modelErr) && modelErr != nil && modelErr.Field == "expected_generation"
			if ctx.Err() != nil || (code != model.CodeUnsupportedOperation && code != model.CodeBackendUnavailable && !isStaleGeneration) {
				result := failure(recErr)
				result.data = data
				return result
			}
		} else if records, decErr := decodeJSONSlice[automation.Record](recResp.Data); decErr == nil && len(records) > 0 {
			latest := records[len(records)-1]
			data.LastRecord = &latest
		}
	}
	if *probe {
		observations, degraded, probeErr := probeDisplayObservations(ctx, c, snap.Generation, cfg)
		if probeErr != nil {
			result := failure(probeErr)
			result.data = data
			return result
		}
		if degraded {
			data.Note += "；当前后台不支持诊断探测动作，已降级忽略--probe"
		} else {
			data.Observations = observations
			data.Note = "已通过后台诊断读取已配置方案的输入观测；读回一致仍不证明目标主机画面"
		}
	}
	return outcome{data: data}
}

// probeDisplayObservations仅使用配置中已显式映射的方案触发诊断读回，不猜测或枚举输入码。
func probeDisplayObservations(ctx context.Context, c Client, generation model.RuntimeGeneration, cfg config.Config) ([]statusObservation, bool, error) {
	schemeForDisplay := selectProbeSchemes(cfg)
	observations := make([]statusObservation, 0, len(cfg.Displays))
	for _, display := range cfg.Displays {
		schemeID := schemeForDisplay[display.ID]
		payload, err := json.Marshal(model.ManagementDiagnoseData{DisplayID: display.ID, SchemeID: schemeID})
		if err != nil {
			return nil, false, model.NewError(model.CodeInternal, "无法编码状态探测参数", err)
		}
		resp, err := managementCall(ctx, c, model.ManagementRequest{
			Action:             model.ManagementDiagnose,
			ExpectedGeneration: generation,
			Data:               payload,
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err
			}
			if model.CodeOf(err) == model.CodeUnsupportedOperation {
				return nil, true, nil
			}
			observations = append(observations, statusObservation{
				DisplayID:    display.ID,
				SchemeID:     schemeID,
				BackendIssue: publicError(err),
			})
			continue
		}
		var diag diagnostics.Diagnostic
		if err := model.DecodeJSON(resp.Data, &diag); err != nil {
			observations = append(observations, statusObservation{
				DisplayID:    display.ID,
				SchemeID:     schemeID,
				BackendIssue: model.NewError(model.CodeTransport, "诊断探测载荷无效", nil),
			})
			continue
		}
		observations = append(observations, statusObservation{
			DisplayID:        display.ID,
			SchemeID:         schemeID,
			Observation:      diag.Observation,
			ObservationIssue: diag.ObservationIssue,
			IdentityIssue:    diag.IdentityIssue,
			CapabilityIssue:  diag.CapabilityIssue,
			BackendIssue:     diag.BackendIssue,
		})
	}
	return observations, false, nil
}

func selectProbeSchemes(cfg config.Config) map[model.DisplayID]model.SchemeID {
	schemes := make(map[model.SchemeID]model.InputScheme, len(cfg.InputSchemes))
	for _, scheme := range cfg.InputSchemes {
		schemes[scheme.ID] = scheme
	}
	selected := make(map[model.DisplayID]model.SchemeID, len(cfg.Displays))
	for _, target := range cfg.Targets {
		for _, input := range target.Inputs {
			current, exists := selected[input.DisplayID]
			if !exists {
				selected[input.DisplayID] = input.SchemeID
				continue
			}
			// 同一显示器绑定多种协议时优先选用已配置的标准VCP方案以便读取当前输入。
			if schemes[current].Protocol != model.ProtocolVCP && schemes[input.SchemeID].Protocol == model.ProtocolVCP {
				selected[input.DisplayID] = input.SchemeID
			}
		}
	}
	return selected
}

func (r *runner) checkConfig(args []string) outcome {
	if len(args) == 0 || args[0] != "check" {
		return failure(usageError("command", "配置检查用法为config check --file PATH"))
	}
	fs := r.flags("config check")
	file := fs.String("file", "", "待检查的配置文件")
	if err := parse(fs, args[1:]); err != nil {
		return r.parseFailure(err)
	}
	if r.directory != "" {
		return failure(usageError("config-dir", "config不接受IPC配置目录参数，离线操作请通过--file指定配置文件"))
	}
	if *file == "" {
		return failure(usageError("file", "配置检查必须显式指定--file"))
	}
	store, err := r.settingsStore()
	if err != nil {
		return failure(err)
	}
	// 检查只读打开完整文档；即使版本或内容无效，也不能重置或覆盖原文件。
	snapshot, loadErr := store.ReadFile(*file)
	if loadErr != nil {
		if errors.Is(loadErr, os.ErrNotExist) {
			return failure(model.NewError(model.CodeIO, "无法打开待检查的配置文件", loadErr))
		}
		result := failure(loadErr)
		// 未知版本、超长或格式错误均是此命令的配置输入错误，不冒充后台操作失败。
		if model.CodeOf(loadErr) != model.CodeIO {
			result.code = ExitUsage
		}
		return result
	}
	return outcome{data: struct {
		Valid         bool          `json:"valid"`
		Saved         bool          `json:"saved"`
		Configuration config.Config `json:"configuration"`
	}{true, false, snapshot.Document.Configuration}}
}

type repeated []string

func (values *repeated) String() string { return strings.Join(*values, ",") }
func (values *repeated) Set(value string) error {
	*values = append(*values, value)
	return nil
}

func (r *runner) emit(ctx context.Context, args []string) outcome {
	if len(args) == 0 || args[0] != "emit" {
		return failure(usageError("command", "自定义事件用法为event emit --name NAME"))
	}
	fs := r.flags("event emit")
	name := fs.String("name", "", "自定义事件名称")
	var attributes repeated
	fs.Var(&attributes, "attribute", "事件属性KEY=VALUE，可重复")
	if err := parse(fs, args[1:]); err != nil {
		return r.parseFailure(err)
	}
	event := model.Event{ID: "cli-validation", Kind: model.EventCustom, Source: "cli", ObservedAt: r.opts.Now(), Name: *name}
	if len(attributes) != 0 {
		event.Attributes = make(map[string]string, len(attributes))
		for _, attribute := range attributes {
			key, value, found := strings.Cut(attribute, "=")
			if _, duplicate := event.Attributes[key]; !found || duplicate {
				return failure(usageError("attribute", "属性必须为不重复的KEY=VALUE"))
			}
			event.Attributes[key] = value
		}
	}
	if err := event.Validate(); err != nil {
		return failure(err)
	}
	id, err := r.opts.NewID()
	if err != nil {
		return failure(err)
	}
	event.ID = id
	if err := event.Validate(); err != nil {
		return failure(err)
	}
	c, err := r.connect(ctx)
	if err == nil {
		err = c.EmitEvent(ctx, event)
	}
	if err != nil {
		return failure(err)
	}
	return outcome{data: struct {
		EventID  string `json:"event_id"`
		Accepted bool   `json:"accepted"`
		Note     string `json:"note"`
	}{id, true, "仅确认事件已受理，不代表规则匹配或显示器已切换"}}
}
