// Package settings聚合完整配置文档；业务规则仍由原模块校验，避免配置基础包
// 反向依赖规则和日程。读取失败绝不转为空文档后覆盖磁盘。
package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const (
	Kind     = "displaykvm-settings"
	Version  = 1
	MaxBytes = config.MaxConfigBytes
	// 复用 internal/model 中的唯一真源常量，保留包内导出名以兼容既有调用方。
	DefaultHistoryMaxSteps = model.HistoryDefaultMaxSteps
	MinHistoryMaxSteps     = model.HistoryMinMaxSteps
	MaxHistoryMaxSteps     = model.HistoryMaxMaxSteps
	maxHotkeys             = 256
)

func intPtr(v int) *int { return &v }

// ValidateHistoryMaxSteps 严格校验配置历史保存步数范围（0–50，0 表示禁用快照）。
func ValidateHistoryMaxSteps(steps int) error {
	if steps < MinHistoryMaxSteps || steps > MaxHistoryMaxSteps {
		return documentError("history_max_steps", fmt.Sprintf("配置历史保存步数必须在%d至%d之间", MinHistoryMaxSteps, MaxHistoryMaxSteps), nil)
	}
	return nil
}

type RuntimeSettings = controltools.Paths

type HotkeyBinding struct {
	ID          string              `json:"id"`
	Enabled     bool                `json:"enabled"`
	Accelerator string              `json:"accelerator"`
	Action      model.SwitchRequest `json:"action"`
}

type DesktopSettings struct {
	Language string          `json:"language"`
	Theme    string          `json:"theme,omitempty"` // "", "system", "light", "dark"
	Hotkeys  []HotkeyBinding `json:"hotkeys,omitempty"`
}

// LoggingSettings 描述完整配置文档中的持久化日志策略。
// Dir 为空字符串代表运行时动态解析为 <os.TempDir()>/displaykvm/logs，不把具体 OS 临时路径写死进配置文件。
type LoggingSettings struct {
	Dir           string `json:"dir"`
	Level         string `json:"level"`
	MaxSizeMB     int    `json:"max_size_mb"`
	AutoClean     bool   `json:"auto_clean"`
	RetentionDays int    `json:"retention_days"`
}

// DefaultLoggingSettings 返回与 internal/logging.DefaultConfig 对齐的默认日志策略。
func DefaultLoggingSettings() LoggingSettings {
	def := logging.DefaultConfig()
	return LoggingSettings{
		Dir:           def.Dir,
		Level:         def.Level,
		MaxSizeMB:     def.MaxSizeMB,
		AutoClean:     def.AutoClean,
		RetentionDays: def.RetentionDays,
	}
}

func (l LoggingSettings) isZero() bool {
	return l == (LoggingSettings{})
}

// Effective 返回生效的日志策略；未填写新增分区的内存零值自动回退默认策略。
func (l LoggingSettings) Effective() LoggingSettings {
	if l.isZero() {
		return DefaultLoggingSettings()
	}
	return l
}

// ToLoggingConfig 将持久化日志策略转换为指定进程文件基名（如 displaykvmd / desktop）的运行时 logging.Config。
func (l LoggingSettings) ToLoggingConfig(fileBase string) logging.Config {
	eff := l.Effective()
	return logging.Config{
		Dir:           eff.Dir,
		Level:         eff.Level,
		MaxSizeMB:     eff.MaxSizeMB,
		AutoClean:     eff.AutoClean,
		RetentionDays: eff.RetentionDays,
		FileBase:      fileBase,
	}
}

// Validate 严格校验日志策略字段；非空目录必须为绝对路径，避免后台守护进程工作目录不确定时落盘到不可控位置。
func (l LoggingSettings) Validate() error {
	if l.Dir != "" {
		if strings.TrimSpace(l.Dir) != l.Dir || strings.ContainsAny(l.Dir, "\x00\r\n") || !filepath.IsAbs(l.Dir) {
			return documentError("logging.dir", "非空日志目录必须是有效绝对路径", nil)
		}
	}
	switch l.Level {
	case logging.LevelDebug, logging.LevelInfo, logging.LevelWarn, logging.LevelError:
	default:
		return documentError("logging.level", "日志等级只接受debug、info、warn或error", nil)
	}
	if l.MaxSizeMB < logging.MinMaxSizeMB || l.MaxSizeMB > logging.MaxMaxSizeMB {
		return documentError("logging.max_size_mb", fmt.Sprintf("单文件日志大小上限必须在%d至%dMB之间", logging.MinMaxSizeMB, logging.MaxMaxSizeMB), nil)
	}
	if l.RetentionDays < logging.MinRetentionDays {
		return documentError("logging.retention_days", "历史日志保留天数不能为负数", nil)
	}
	if err := l.ToLoggingConfig(logging.DefaultFileBase).Validate(); err != nil {
		return documentError("logging", "日志配置无效", err)
	}
	return nil
}

type Document struct {
	Kind            string               `json:"kind"`
	Version         int                  `json:"version"`
	Configuration   config.Config        `json:"configuration"`
	Rules           []automation.Rule    `json:"rules"`
	Schedules       []scheduler.Schedule `json:"schedules"`
	Runtime         RuntimeSettings      `json:"runtime"`
	Desktop         DesktopSettings      `json:"desktop"`
	Logging         LoggingSettings      `json:"logging"`
	HistoryMaxSteps *int                 `json:"history_max_steps,omitempty"`
	Update          *UpdateSettings      `json:"update,omitempty"`
}

// documentEnvelope 与 Document 的全部 10 个顶层字段完全一致，仅将 Configuration 延后为
// json.RawMessage，使阶段 1 能先严格校验其余分区与重复键，又避免 DisallowUnknownFields
// 在识别 configuration.version != 3 前就把废弃或未来字段掩盖为 CodeInvalidConfig。
type documentEnvelope struct {
	Kind            string               `json:"kind"`
	Version         int                  `json:"version"`
	Configuration   json.RawMessage      `json:"configuration"`
	Rules           []automation.Rule    `json:"rules"`
	Schedules       []scheduler.Schedule `json:"schedules"`
	Runtime         RuntimeSettings      `json:"runtime"`
	Desktop         DesktopSettings      `json:"desktop"`
	Logging         LoggingSettings      `json:"logging"`
	HistoryMaxSteps *int                 `json:"history_max_steps,omitempty"`
	Update          *UpdateSettings      `json:"update,omitempty"`
}

// EffectiveHistoryMaxSteps 返回生效的配置历史保存步数；缺省或旧文档未填写时默认 10 步。
func (d Document) EffectiveHistoryMaxSteps() int {
	if d.HistoryMaxSteps == nil {
		return DefaultHistoryMaxSteps
	}
	return *d.HistoryMaxSteps
}

// SetHistoryMaxSteps 分配独立指针设置历史保存步数，避免浅拷贝 Document 共享指针被意外联动修改。
func (d *Document) SetHistoryMaxSteps(steps int) {
	d.HistoryMaxSteps = intPtr(steps)
}

func NewDocument() Document {
	return Document{
		Kind: Kind, Version: Version,
		Configuration: config.Config{
			Version:  config.CurrentVersion,
			Displays: []model.Display{}, InputSchemes: []model.InputScheme{},
			Targets: []model.Target{}, Groups: []model.Group{},
		},
		Rules: []automation.Rule{}, Schedules: []scheduler.Schedule{},
		Desktop:         DesktopSettings{Language: "system"},
		Logging:         DefaultLoggingSettings(),
		HistoryMaxSteps: intPtr(DefaultHistoryMaxSteps),
	}
}

func Load(reader io.Reader) (Document, error) {
	if reader == nil {
		return Document{}, documentError("", "完整配置读取器不能为空", nil)
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxBytes+1))
	if err != nil {
		return Document{}, model.NewError(model.CodeIO, "读取完整配置失败", err)
	}
	if len(data) > MaxBytes {
		return Document{}, model.NewError(model.CodeMessageTooLarge, "完整配置超过1MiB", nil)
	}
	var env documentEnvelope
	if err := model.DecodeJSON(data, &env); err != nil {
		return Document{}, documentError("", "完整配置JSON字段或结构无效", err)
	}
	// Go结构体解码会接受大小写别名，并将缺失/null标量化为零值。完整文档的
	// 原有分区和tool_path必须显式出现，不能把拼写错误或丢失字段解释为空设置。
	root, err := documentFields(data, []string{"kind", "version", "configuration", "rules", "schedules", "runtime"}, []string{"desktop", "logging", "history_max_steps", "update"})
	if err != nil {
		return Document{}, err
	}
	if _, err := documentFields(root["runtime"], []string{"tool_path"}, []string{"busctl_path", "udevadm_path"}); err != nil {
		return Document{}, documentError("runtime", "运行工具字段无效", err)
	}
	if env.Kind != Kind {
		return Document{}, documentError("kind", "不是DisplayKVM完整配置文档", nil)
	}
	if env.Version != Version {
		return Document{}, model.NewError(model.CodeUnsupportedVersion, "只接受完整配置版本1", nil)
	}
	// 显式校验 configuration 为非空 JSON 对象，避免 null 或非对象被误报为版本不支持。
	cfgRaw := bytes.TrimSpace(env.Configuration)
	if len(cfgRaw) == 0 || cfgRaw[0] != '{' {
		return Document{}, documentError("configuration", "configuration必须是非null对象", nil)
	}
	if err := probeConfigurationVersion(cfgRaw); err != nil {
		return Document{}, err
	}
	// 阶段 2：确认 configuration.version == config.CurrentVersion 后，再执行严格递归解码。
	var cfg config.Config
	if err := model.DecodeJSON(cfgRaw, &cfg); err != nil {
		return Document{}, documentError("configuration", "完整配置configuration字段或结构无效", err)
	}
	doc := Document{
		Kind:            env.Kind,
		Version:         env.Version,
		Configuration:   cfg,
		Rules:           env.Rules,
		Schedules:       env.Schedules,
		Runtime:         env.Runtime,
		Desktop:         env.Desktop,
		Logging:         env.Logging,
		HistoryMaxSteps: env.HistoryMaxSteps,
		Update:          env.Update,
	}
	// 新增桌面偏好前的完整文档没有desktop分区，只在内存补默认，不自动改写原件。
	// 一旦显式提供分区，就必须给出有效语言；不能把{}或空字符串当作旧格式缺省，
	// 否则损坏或拼写错误的偏好会被静默覆盖。内存字段构造的零值在Encode边界另行规范。
	if desktop, present := root["desktop"]; present {
		// theme/hotkeys为向后兼容的可选扩展字段：旧文档省略时继续合法，显式给出null或未知键仍严格拒绝。
		if _, err := documentFields(desktop, []string{"language"}, []string{"theme", "hotkeys"}); err != nil {
			return Document{}, documentError("desktop", "桌面设置字段无效", err)
		}
		if doc.Desktop.Language == "" {
			return Document{}, documentError("desktop.language", "明确的桌面语言不能为空", nil)
		}
	} else {
		doc.Desktop.Language = "system"
	}
	// 旧版不含logging分区的完整文档在内存自动补齐默认策略，不改写磁盘原件；
	// 一旦显式出现logging分区，则要求全部5个字段完整、非null且无未知键，避免静默把缺省项覆盖为零值。
	if loggingRaw, present := root["logging"]; present {
		if _, err := documentFields(loggingRaw, []string{"dir", "level", "max_size_mb", "auto_clean", "retention_days"}, nil); err != nil {
			return Document{}, documentError("logging", "日志设置字段无效", err)
		}
		if err := doc.Logging.Validate(); err != nil {
			return Document{}, err
		}
	} else {
		doc.Logging = DefaultLoggingSettings()
	}
	// 旧版不含 history_max_steps 的完整文档在内存自动补齐默认 10 步，不改写磁盘原件；
	// 显式提供时允许 0–50（含 0 禁用快照），null 或越界值在 documentFields/Validate 严格拒绝。
	if _, present := root["history_max_steps"]; present {
		if doc.HistoryMaxSteps == nil {
			return Document{}, documentError("history_max_steps", "配置历史保存步数无效", nil)
		}
		if err := ValidateHistoryMaxSteps(*doc.HistoryMaxSteps); err != nil {
			return Document{}, err
		}
	} else {
		doc.HistoryMaxSteps = intPtr(DefaultHistoryMaxSteps)
	}
	// 旧版不含 update 分区的文档保持 doc.Update == nil（向后降级友好，Encode 省略顶层 update 键）；
	// 显式出现时严格要求全部 4 个子字段齐备、非 null 且无未知键。
	if updateRaw, present := root["update"]; present {
		if err := validateUpdateSection(updateRaw, doc.Update); err != nil {
			return Document{}, err
		}
	}
	if err := doc.Validate(); err != nil {
		return Document{}, err
	}
	return doc, nil
}

// probeConfigurationVersion 在阶段 2 严格解码前轻量探测精确小写的 configuration.version。
// 仅合法的非当前整数版本立即返回 CodeUnsupportedVersion（明确说明不支持隐式迁移）；
// 缺失、null、大小写别名、非整型或溢出值统一返回 CodeInvalidConfig。
func probeConfigurationVersion(cfgRaw []byte) error {
	var cfgFields map[string]json.RawMessage
	if err := json.Unmarshal(cfgRaw, &cfgFields); err != nil || cfgFields == nil {
		return documentError("configuration", "configuration必须是非null对象", err)
	}
	versionRaw, ok := cfgFields["version"]
	if !ok {
		return documentError("configuration.version", "configuration缺少必填字段version", nil)
	}
	trimmedVer := bytes.TrimSpace(versionRaw)
	if len(trimmedVer) == 0 || bytes.Equal(trimmedVer, []byte("null")) {
		return documentError("configuration.version", "configuration.version不能为null", nil)
	}
	var version *int
	if err := json.Unmarshal(trimmedVer, &version); err != nil || version == nil {
		return documentError("configuration.version", "configuration.version必须是有效整数", err)
	}
	if *version != config.CurrentVersion {
		return unsupportedConfigurationVersionError(*version)
	}
	return nil
}

func unsupportedConfigurationVersionError(version int) error {
	return model.NewError(
		model.CodeUnsupportedVersion,
		fmt.Sprintf("完整配置仅支持内嵌configuration版本%d，收到版本%d（不支持隐式迁移）", config.CurrentVersion, version),
		nil,
	)
}

// documentFields只补充文档根对象、运行工具和桌面设置对象的必填/非null与准确键名检查；重复键、
// 深度及各业务类型的未知字段仍统一交给model.DecodeJSON，避免另建解析规则。
func documentFields(data []byte, required, optional []string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, documentError("", "配置分区必须是非null对象", err)
	}
	allowed := make(map[string]bool, len(required)+len(optional))
	for _, name := range required {
		allowed[name] = true
		if raw, ok := fields[name]; !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, documentError(name, "完整配置缺少必填字段或字段为null", nil)
		}
	}
	for _, name := range optional {
		allowed[name] = true
	}
	for name, raw := range fields {
		if !allowed[name] || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, documentError(name, "完整配置包含未知字段或null字段", nil)
		}
	}
	return fields, nil
}

func (d Document) Validate() error {
	if d.Kind != Kind {
		return documentError("kind", "不是DisplayKVM完整配置文档", nil)
	}
	if d.Version != Version {
		return model.NewError(model.CodeUnsupportedVersion, "只接受完整配置版本1", nil)
	}
	if d.Configuration.Version != config.CurrentVersion {
		return unsupportedConfigurationVersionError(d.Configuration.Version)
	}
	if err := d.Configuration.Validate(); err != nil {
		return err
	}
	if err := automation.ValidateRules(d.Configuration, d.Rules); err != nil {
		return err
	}
	if err := scheduler.ValidateSchedulesWithConfig(d.Configuration, d.Schedules); err != nil {
		return err
	}
	// Prepare及既有字段构造可能未填写新增桌面分区；内存零值按system处理，
	// 统一编码时补成明确值。文件输入的空语言已由Load拒绝，不能在这里放宽坏JSON。
	switch d.Desktop.Language {
	case "", "system", "zh-CN", "en":
	default:
		return documentError("desktop.language", "桌面语言只接受system、zh-CN或en", nil)
	}
	// 主题允许为空以兼容旧文档及未显式设置的草稿；非空时只接受已知枚举。
	switch d.Desktop.Theme {
	case "", "system", "light", "dark":
	default:
		return documentError("desktop.theme", "桌面主题只接受system、light或dark", nil)
	}
	if err := validateHotkeys(d.Configuration, d.Desktop.Hotkeys); err != nil {
		return err
	}
	runtimePaths := []struct {
		field string
		path  string
	}{
		{field: "tool_path", path: d.Runtime.ToolPath},
		{field: "busctl_path", path: d.Runtime.BusctlPath},
		{field: "udevadm_path", path: d.Runtime.UdevadmPath},
	}
	for _, item := range runtimePaths {
		if item.path == "" {
			continue
		}
		if strings.TrimSpace(item.path) != item.path || strings.ContainsAny(item.path, "\x00\r\n") || !filepath.IsAbs(item.path) {
			return documentError("runtime."+item.field, "非空运行工具位置必须是有效绝对路径", nil)
		}
	}
	// 内存直接构造的旧草稿可能未填写新增logging分区，仅在全零值时放行并交由Encode补齐默认；
	// 文件输入的坏logging已在Load阶段严格拒绝。
	if !d.Logging.isZero() {
		if err := d.Logging.Validate(); err != nil {
			return err
		}
	}
	if d.HistoryMaxSteps != nil {
		if err := ValidateHistoryMaxSteps(*d.HistoryMaxSteps); err != nil {
			return err
		}
	}
	if d.Update != nil {
		if err := ValidateUpdateSettings(*d.Update); err != nil {
			return err
		}
	}
	return nil
}

// validateHotkeys对全部热键绑定（含已停用项）统一执行ID唯一性、规范化快捷键查重及动作引用核验，
// 避免停用项在后续启用时突然暴露重复快捷键或失效目标。
func validateHotkeys(cfg config.Config, hotkeys []HotkeyBinding) error {
	if len(hotkeys) > maxHotkeys {
		return documentError("desktop.hotkeys", fmt.Sprintf("快捷键绑定数量不能超过%d", maxHotkeys), nil)
	}
	seenIDs := make(map[string]bool, len(hotkeys))
	seenAccelerators := make(map[string]bool, len(hotkeys))
	for i, hk := range hotkeys {
		field := fmt.Sprintf("desktop.hotkeys[%d]", i)
		if !model.ValidID(hk.ID) || seenIDs[hk.ID] {
			return documentError(field+".id", "快捷键绑定ID无效或重复", nil)
		}
		seenIDs[hk.ID] = true
		normalized, err := normalizeAccelerator(hk.Accelerator)
		if err != nil {
			return documentError(field+".accelerator", "快捷键格式无效", err)
		}
		if seenAccelerators[normalized] {
			return documentError(field+".accelerator", "快捷键绑定重复", nil)
		}
		seenAccelerators[normalized] = true
		if hk.Action.ID != "" {
			return documentError(field+".action.id", "快捷键动作不能预置请求关联ID", nil)
		}
		request := hk.Action
		request.ID = "settings:hotkey:validation"
		if err := request.Validate(); err != nil {
			return documentError(field+".action", "快捷键动作无效", err)
		}
		if err := validateActionScope(cfg, hk.Action); err != nil {
			return documentError(field+".action", "快捷键动作引用或显示器选择无效", err)
		}
	}
	return nil
}

// normalizeAccelerator按修饰键别名与固定顺序规范化快捷键，仅用于配置内查重，不改写用户保存的原始写法。
func normalizeAccelerator(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", documentError("accelerator", "快捷键不能为空", nil)
	}
	if strings.ContainsAny(raw, "\x00\r\n\t") {
		return "", documentError("accelerator", "快捷键不能包含控制字符", nil)
	}
	parts := strings.Split(raw, "+")
	modifierPresent := make(map[string]bool, 6)
	var key string
	for _, seg := range parts {
		part := strings.TrimSpace(seg)
		if part == "" {
			return "", documentError("accelerator", "快捷键包含空键位片段", nil)
		}
		if strings.ContainsAny(part, " \v\f") {
			return "", documentError("accelerator", "快捷键键位不能包含空白字符", nil)
		}
		token := strings.ToLower(part)
		if mod, isMod := canonicalModifier(token); isMod {
			if modifierPresent[mod] {
				return "", documentError("accelerator", "快捷键包含重复修饰键", nil)
			}
			modifierPresent[mod] = true
			continue
		}
		if key != "" {
			return "", documentError("accelerator", "快捷键只能包含一个主键", nil)
		}
		key = canonicalKey(token)
	}
	if key == "" {
		return "", documentError("accelerator", "快捷键必须包含主键", nil)
	}
	order := []string{"cmdorctrl", "cmd", "ctrl", "alt", "shift", "super"}
	normalized := make([]string, 0, len(modifierPresent)+1)
	for _, mod := range order {
		if modifierPresent[mod] {
			normalized = append(normalized, mod)
		}
	}
	normalized = append(normalized, key)
	return strings.Join(normalized, "+"), nil
}

func canonicalModifier(token string) (string, bool) {
	switch token {
	case "cmdorctrl", "commandorcontrol":
		return "cmdorctrl", true
	case "cmd", "command":
		return "cmd", true
	case "ctrl", "control":
		return "ctrl", true
	case "alt", "option", "opt":
		return "alt", true
	case "shift":
		return "shift", true
	case "super", "meta", "win":
		return "super", true
	default:
		return "", false
	}
}

func canonicalKey(token string) string {
	switch token {
	case "esc":
		return "escape"
	case "return":
		return "enter"
	case "del":
		return "delete"
	case "spacebar":
		return "space"
	default:
		return token
	}
}

func validateActionScope(cfg config.Config, action model.SwitchRequest) error {
	var target *model.Target
	for i := range cfg.Targets {
		if cfg.Targets[i].ID == action.TargetID {
			target = &cfg.Targets[i]
			break
		}
	}
	if target == nil {
		return documentError("target_id", "目标不存在", nil)
	}
	scope := append([]model.DisplayID(nil), action.DisplayIDs...)
	if action.GroupID != "" {
		found := false
		for _, group := range cfg.Groups {
			if group.ID == action.GroupID {
				scope, found = append([]model.DisplayID(nil), group.DisplayIDs...), true
				break
			}
		}
		if !found {
			return documentError("group_id", "分组不存在", nil)
		}
	}
	if len(scope) == 0 {
		for _, input := range target.Inputs {
			scope = append(scope, input.DisplayID)
		}
	}
	mapped := make(map[model.DisplayID]bool, len(target.Inputs))
	for _, input := range target.Inputs {
		mapped[input.DisplayID] = true
	}
	for _, id := range scope {
		if !mapped[id] {
			return documentError("display_ids", "目标未映射所选显示器", nil)
		}
	}
	return nil
}

func (d Document) ValidateForService(resolver controltools.Resolver) (controltools.Paths, error) {
	if err := d.Validate(); err != nil {
		return controltools.Paths{}, err
	}
	// 草稿保存不依赖工具已安装；真正启动时才由唯一解析器定位并核对随包工具。
	// 返回的安装绝对路径只供本次运行使用，不回写文档，否则移动应用会留下过期路径。
	return resolver.Resolve(d.Runtime)
}

func Encode(writer io.Writer, doc Document) error {
	if writer == nil {
		return documentError("", "完整配置写入器不能为空", nil)
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	// Prepare/Clone可把合法的零长度切片变成nil；内存校验沿用原业务语义。
	// 只在统一编码边界规范根列表，保证磁盘rules/schedules始终为[]而非null，
	// 不把数组补齐责任分散到各消费者，也不修改调用者持有的草稿或业务配置。
	if doc.Rules == nil {
		doc.Rules = []automation.Rule{}
	}
	if doc.Schedules == nil {
		doc.Schedules = []scheduler.Schedule{}
	}
	// 只规范局部副本，兼容未填写新增字段的内存草稿；不让每个分区保存方各补默认，
	// 也不修改仍由界面持有的草稿。Load对显式空语言的严格检查保持独立。
	if doc.Desktop.Language == "" {
		doc.Desktop.Language = "system"
	}
	if doc.Logging.isZero() {
		doc.Logging = DefaultLoggingSettings()
	}
	if doc.HistoryMaxSteps == nil {
		doc.HistoryMaxSteps = intPtr(DefaultHistoryMaxSteps)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return documentError("", "完整配置编码失败", err)
	}
	data = append(data, '\n')
	if len(data) > MaxBytes {
		return model.NewError(model.CodeMessageTooLarge, "完整配置超过1MiB", nil)
	}
	written, err := writer.Write(data)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return model.NewError(model.CodeIO, "写入完整配置失败", err)
	}
	return nil
}

func documentError(field, message string, cause error) *model.Error {
	err := model.NewError(model.CodeInvalidConfig, message, cause)
	err.Field = field
	return err
}
