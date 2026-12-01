package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"strconv"
	"strings"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func (r *runner) rules(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "rules", failure(usageError("command", "规则命令必须指定list、records、preview、prepare、apply或query；使用help查看用法"))
	}
	command := "rules " + args[0]
	switch args[0] {
	case "list":
		return command, r.listRules(ctx, args[1:])
	case "records":
		return command, r.ruleRecords(ctx, args[1:])
	case "preview":
		return command, r.previewRules(ctx, args[1:])
	case "prepare":
		return command, r.prepareRules(ctx, args[1:])
	case "apply":
		return command, r.applyCommit(ctx, "rules", model.ManagementPrepareRules, "", args[1:])
	case "query":
		return command, r.queryCommit(ctx, "rules", args[1:])
	default:
		return command, failure(usageError("command", "未知规则命令；只允许list、records、preview、prepare、apply或query"))
	}
}

func (r *runner) listRules(ctx context.Context, args []string) outcome {
	if err := parse(r.flags("rules list"), args); err != nil {
		return r.parseFailure(err)
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	snapshot, err := managementSnapshot(ctx, c)
	if err != nil {
		return failure(err)
	}
	rules, err := automation.LoadRules(bytes.NewReader(snapshot.Snapshot.Rules))
	if err != nil {
		return failure(model.NewError(model.CodeTransport, "后台快照中的规则文档无效", err))
	}
	if rules == nil {
		rules = []automation.Rule{}
	}
	return outcome{data: struct {
		Generation      model.RuntimeGeneration `json:"generation"`
		Rules           []automation.Rule       `json:"rules"`
		Writable        bool                    `json:"writable"`
		EngineAvailable bool                    `json:"engine_available"`
	}{
		Generation:      snapshot.Generation,
		Rules:           rules,
		Writable:        snapshot.Snapshot.RulesWritable,
		EngineAvailable: snapshot.Snapshot.EngineAvailable,
	}}
}

func (r *runner) ruleRecords(ctx context.Context, args []string) outcome {
	fs := r.flags("rules records")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	limit := fs.Int("limit", 0, "最多返回最近N条记录，0表示全部")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	if *limit < 0 {
		return failure(usageError("limit", "--limit必须为非负整数"))
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, _, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementRuleRecords,
		ExpectedGeneration: gen,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "规则记录响应运行代与请求不符", nil))
	}
	records, err := decodeJSONSlice[automation.Record](response.Data)
	if err != nil {
		return failure(model.NewError(model.CodeTransport, "规则记录载荷无效", err))
	}
	if *limit > 0 && len(records) > *limit {
		records = records[len(records)-*limit:]
	}
	return outcome{data: struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Records    []automation.Record     `json:"records"`
	}{
		Generation: response.Generation,
		Records:    records,
	}}
}

func (r *runner) previewRules(ctx context.Context, args []string) outcome {
	fs := r.flags("rules preview")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	eventFile := fs.String("event-file", "", "包含单个model.Event对象的JSON文件，与行内事件参数互斥")
	kind := fs.String("kind", "", "事件类型(custom|usb_added|usb_removed|resume|session_started|timer)")
	source := fs.String("source", "cli", "事件来源标识")
	name := fs.String("name", "", "事件名称(custom/timer必填)")
	usbVID := fs.String("usb-vid", "", "USB厂商ID(十进制或0x十六进制)")
	usbPID := fs.String("usb-pid", "", "USB产品ID(十进制或0x十六进制)")
	usbSerial := fs.String("usb-serial", "", "USB序列号")
	usbPath := fs.String("usb-path", "", "USB设备路径")
	var attributes repeated
	fs.Var(&attributes, "attribute", "事件属性KEY=VALUE，可重复")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	visited := make(map[string]bool)
	fs.Visit(func(entry *flag.Flag) { visited[entry.Name] = true })

	event, err := r.buildPreviewEvent(visited, *eventFile, *kind, *source, *name, *usbVID, *usbPID, *usbSerial, *usbPath, attributes)
	if err != nil {
		result := failure(err)
		if model.CodeOf(err) != model.CodeIO && model.CodeOf(err) != model.CodeInternal {
			result.code = ExitUsage
		}
		return result
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, _, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	payload, err := json.Marshal(model.ManagementPreviewRulesData{Event: event})
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "无法编码规则预览请求", err))
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementPreviewRules,
		ExpectedGeneration: gen,
		Data:               payload,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "规则预览响应运行代与请求不符", nil))
	}
	decisions, err := decodeJSONSlice[automation.Decision](response.Data)
	if err != nil {
		return failure(model.NewError(model.CodeTransport, "规则预览载荷无效", err))
	}
	return outcome{data: struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Event      model.Event             `json:"event"`
		Decisions  []automation.Decision   `json:"decisions"`
		Note       string                  `json:"note"`
	}{
		Generation: response.Generation,
		Event:      event,
		Decisions:  decisions,
		Note:       "规则预览为只读模拟，未实际触发切换或修改规则引擎状态",
	}}
}

func (r *runner) buildPreviewEvent(visited map[string]bool, eventFile, kind, source, name, usbVID, usbPID, usbSerial, usbPath string, attributes repeated) (model.Event, error) {
	inlineFlags := []string{"kind", "source", "name", "attribute", "usb-vid", "usb-pid", "usb-serial", "usb-path"}
	hasInline := false
	for _, flagName := range inlineFlags {
		if visited[flagName] {
			hasInline = true
			break
		}
	}
	if visited["event-file"] {
		if hasInline {
			return model.Event{}, usageError("event-file", "--event-file不能与行内事件参数混用")
		}
		if eventFile == "" {
			return model.Event{}, usageError("event-file", "--event-file路径不能为空")
		}
		raw, err := readLimitedDocument(eventFile)
		if err != nil {
			return model.Event{}, err
		}
		var event model.Event
		if err := model.DecodeJSON(raw, &event); err != nil {
			return model.Event{}, usageError("event-file", "事件JSON结构或字段无效")
		}
		if event.ID == "" {
			id, err := r.opts.NewID()
			if err != nil {
				return model.Event{}, err
			}
			event.ID = id
		}
		if event.ObservedAt.IsZero() {
			event.ObservedAt = r.opts.Now()
		}
		if err := event.Validate(); err != nil {
			return model.Event{}, err
		}
		return event, nil
	}
	if kind == "" {
		return model.Event{}, usageError("kind", "规则预览必须指定--event-file或--kind")
	}
	event := model.Event{
		ID:         "cli-validation",
		Kind:       model.EventKind(kind),
		Source:     source,
		ObservedAt: r.opts.Now(),
		Name:       name,
	}
	if len(attributes) > 0 {
		event.Attributes = make(map[string]string, len(attributes))
		for _, attribute := range attributes {
			key, value, found := strings.Cut(attribute, "=")
			if _, duplicate := event.Attributes[key]; !found || duplicate {
				return model.Event{}, usageError("attribute", "属性必须为不重复的KEY=VALUE")
			}
			event.Attributes[key] = value
		}
	}
	hasUSB := visited["usb-vid"] || visited["usb-pid"] || visited["usb-serial"] || visited["usb-path"]
	if event.Kind == model.EventUSBAdded || event.Kind == model.EventUSBRemoved || hasUSB {
		var device model.USBDevice
		if visited["usb-vid"] {
			parsed, err := strconv.ParseUint(strings.TrimSpace(usbVID), 0, 16)
			if err != nil {
				return model.Event{}, usageError("usb-vid", "--usb-vid必须为0至65535（支持十进制或0x十六进制）")
			}
			device.VendorID = uint16(parsed)
		}
		if visited["usb-pid"] {
			parsed, err := strconv.ParseUint(strings.TrimSpace(usbPID), 0, 16)
			if err != nil {
				return model.Event{}, usageError("usb-pid", "--usb-pid必须为0至65535（支持十进制或0x十六进制）")
			}
			device.ProductID = uint16(parsed)
		}
		device.Serial = usbSerial
		device.Path = usbPath
		event.USB = &device
	}
	if err := event.Validate(); err != nil {
		return model.Event{}, err
	}
	id, err := r.opts.NewID()
	if err != nil {
		return model.Event{}, err
	}
	event.ID = id
	if err := event.Validate(); err != nil {
		return model.Event{}, err
	}
	return event, nil
}

func (r *runner) prepareRules(ctx context.Context, args []string) outcome {
	fs := r.flags("rules prepare")
	file := fs.String("file", "", "待提交的规则JSON文件（version:1, rules:[...]）")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *file == "" {
		return failure(usageError("file", "准备提交规则必须显式指定--file"))
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	raw, err := readLimitedDocument(*file)
	if err != nil {
		return failure(err)
	}
	loaded, err := automation.LoadRules(bytes.NewReader(raw))
	if err != nil {
		result := failure(err)
		if model.CodeOf(err) != model.CodeIO {
			result.code = ExitUsage
		}
		return result
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, snap, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	if snap != nil {
		cfg, cfgErr := config.Load(bytes.NewReader(snap.Configuration))
		if cfgErr != nil {
			return failure(cfgErr)
		}
		if err := automation.ValidateRules(cfg, loaded); err != nil {
			result := failure(err)
			result.code = ExitUsage
			return result
		}
	}
	return r.submitPrepare(ctx, c, "rules", model.ManagementPrepareRules, gen, raw)
}
