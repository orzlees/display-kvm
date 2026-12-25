// Package startup 提供独立于后台连接的开机自启与完整配置文件持久化后端。
package startup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/settings"
)

// Known与Enabled分别表达能否确认状态和确认后的值；系统读取失败不能伪装成关闭。
type LoginState struct {
	Supported bool   `json:"supported"`
	Known     bool   `json:"known"`
	Enabled   bool   `json:"enabled"`
	Ready     *bool  `json:"ready,omitempty"`
	Error     string `json:"error,omitempty"`
}

type State struct {
	ConfigPath    string     `json:"config_path"`
	ConfigKnown   bool       `json:"config_known"`
	ProfileExists bool       `json:"profile_exists"`
	ConfigError   string     `json:"config_error,omitempty"`
	Service       LoginState `json:"service"`
	Desktop       LoginState `json:"desktop"`
	Version       string     `json:"version"`
}

// nil字段表示不改该项。禁用一个启动项不应重新保存历史参数或修改另一启动项，
// 否则旧路径已失效时会连关闭自动启动都被阻断。
type SaveRequest struct {
	ConfigPath     *string
	ServiceEnabled *bool
	DesktopEnabled *bool
	Expected       State
}

type Outcome struct {
	Attempted  bool                     `json:"attempted"`
	Succeeded  bool                     `json:"succeeded"`
	Unknown    bool                     `json:"unknown"`
	Message    string                   `json:"message,omitempty"`
	Diagnostic *presentation.Diagnostic `json:"diagnostic,omitempty"`
}

type Problem struct {
	Field      string                   `json:"field,omitempty"`
	Message    string                   `json:"message"`
	Diagnostic *presentation.Diagnostic `json:"diagnostic,omitempty"`
}

// 后端自身的已知故障保存消息键，延迟到当前语言快照呈现；它与系统返回的
// 原始诊断不同，不能把消息键当作后台原文展示，也不能预先固定为某一种语言。
type messageError string

func (err messageError) Error() string { return string(err) }

type SaveResult struct {
	Configuration Outcome   `json:"configuration"`
	Service       Outcome   `json:"service"`
	Desktop       Outcome   `json:"desktop"`
	Problems      []Problem `json:"problems,omitempty"`
	Warnings      []Problem `json:"warnings,omitempty"`
	Latest        *State    `json:"-"`
}

// Backend只操作以后登录使用的本地设置，不通过后台快照推断路径，
// 不包含立即启停服务的方法，桌面离线时也能使用同一能力。
type Backend interface {
	Read(context.Context) (State, error)
	Save(context.Context, SaveRequest) (SaveResult, error)
	ReadDocument(context.Context, string) (settings.Snapshot, error)
	SaveDocument(context.Context, string, settings.Document, settings.Revision) (settings.SaveResult, error)
}

// FileDialogs 保留打开/保存文件对话回调契约；canceled=true 仅表示用户取消选择。
type FileDialogs struct {
	Open func(context.Context, string) (string, bool, error)
	Save func(context.Context, string) (string, bool, error)
}

func boolValue(value bool) *bool { return &value }

func absolutePath(path string) error {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("settings.error.absolute_path")
	}
	return nil
}

// Manager只包含共用登录启动能力；适配器不能借保存设置启动或停止当前服务。
type Manager interface {
	Profile(context.Context) (loginstart.ServiceProfile, error)
	SaveProfile(context.Context, loginstart.ServiceProfile) (loginstart.Result, error)
	Status(context.Context) (loginstart.Status, error)
	Enable(context.Context, loginstart.Target, string) (loginstart.Result, error)
	Disable(context.Context, loginstart.Target) (loginstart.Result, error)
}

type backend struct {
	manager Manager
	files   *settings.Store
	appPath string
}

func NewBackend(manager Manager, files *settings.Store, appPath string) Backend {
	return &backend{manager: manager, files: files, appPath: appPath}
}

func (b *backend) Read(ctx context.Context) (State, error) {
	if b.manager == nil {
		return State{}, messageError("settings.error.backend")
	}
	// 核心返回汇总错误时仍保留逐项证据，例如服务参数损坏但桌面Enabled可信。
	// 不能因一项失败丢弃另一项状态，否则连关闭正常桌面启动都被错误封锁。
	status, statusErr := b.manager.Status(ctx)
	state, profileErr, err := b.stateFromStatus(ctx, status)
	if err != nil {
		return state, err
	}
	joinedErr := errors.Join(statusErr, profileErr)
	if joinedErr != nil {
		slog.Warn("读取本地开机自启与配置档案存在错误", "status_error", statusErr, "profile_error", profileErr)
	} else {
		slog.Debug("已读取本地开机自启与配置档案",
			"profile_exists", state.ProfileExists,
			"service_enabled", state.Service.Enabled,
			"desktop_enabled", state.Desktop.Enabled,
		)
	}
	return state, joinedErr
}

// stateFromStatus 依据 Status 构造 State；已携带 status.Profile 时直接复用，
// 避免再次调用 Profile(ctx) 触发冗余 launchctl 探测；为 nil 时回退调用兼容旧 stub。
func (b *backend) stateFromStatus(ctx context.Context, status loginstart.Status) (State, error, error) {
	state := State{Service: loginState(status.Service), Desktop: loginState(status.Desktop)}
	var profileErr error
	if status.Profile != nil {
		state.ConfigPath = status.Profile.ConfigPath
		state.ConfigKnown, state.ProfileExists = true, true
	} else {
		profile, err := b.manager.Profile(ctx)
		switch {
		case err == nil:
			state.ConfigPath = profile.ConfigPath
			state.ConfigKnown, state.ProfileExists = true, true
		case errors.Is(err, os.ErrNotExist):
			// 首次没有参数文件是可编辑状态；权限错误、格式损坏等不能当作首次安装，
			// 更不能根据状态消息的文字猜测后用空白配置覆盖原文件。
			state.ConfigKnown = true
		default:
			state.ConfigError = err.Error()
			profileErr = err
		}
	}
	// 文档保存会改变Ready和说明文字，但不会改变用户选择。版本只跟踪实际
	// 可编辑值及其可信性，避免本次文件写成功后被自身状态变化误判为外部冲突；
	// 文件内容的并发保护仍由独立Revision和存储锁负责，不能省略。
	type itemVersion struct{ Supported, Known, Enabled bool }
	encoded, err := json.Marshal(struct {
		ConfigPath                 string
		ConfigKnown, ProfileExists bool
		Service, Desktop           itemVersion
	}{state.ConfigPath, state.ConfigKnown, state.ProfileExists,
		itemVersion{state.Service.Supported, state.Service.Known, state.Service.Enabled},
		itemVersion{state.Desktop.Supported, state.Desktop.Known, state.Desktop.Enabled}})
	if err != nil {
		return state, profileErr, fmt.Errorf("无法确认设置版本：%w", err)
	}
	state.Version = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return state, profileErr, nil
}

func loginState(item loginstart.ItemStatus) LoginState {
	state := LoginState{Supported: true, Known: item.Enabled != nil, Ready: item.Ready, Error: item.Message}
	if item.Enabled != nil {
		state.Enabled = *item.Enabled
	}
	return state
}

func (b *backend) Save(ctx context.Context, request SaveRequest) (SaveResult, error) {
	result := SaveResult{}
	current, readErr := b.Read(ctx)
	// 先以本次读取快照兜底，确保版本冲突早退、前置校验拦截或全跳过时 Latest 非空。
	currentCopy := current
	result.Latest = &currentCopy
	var lastStatus *loginstart.Status
	// 这是第一步写入前的乐观检查，用于拒绝已知过期页面。核心各操作分别加锁，
	// 检查之后CLI仍可能操作，不能把多步保存描述成跨进程原子事务。
	if request.Expected.Version != "" && current.Version != request.Expected.Version {
		slog.Warn("拒绝保存版本过期的本地设置变更",
			"expected_version", request.Expected.Version,
			"current_version", current.Version,
		)
		result.Problems = []Problem{{Message: "settings.error.external_change"}}
		return result, nil
	}
	profileReady := current.ConfigKnown && current.ProfileExists
	if request.ConfigPath != nil {
		result.Configuration.Attempted = true
		// 配置选择只记录完整文档；控制程序由核心在启服务时解析并再次校验。
		// 仅禁用或只改桌面项不依赖文档有效，避免历史坏文件阻断安全关闭。
		if !current.ConfigKnown {
			result.Problems = []Problem{{Message: "settings.error.profile_unread"}, {Message: current.ConfigError}}
		} else if err := absolutePath(*request.ConfigPath); err != nil {
			result.Problems = []Problem{{Field: "config_path", Message: "settings.error.absolute_path"}}
		}
		if len(result.Problems) == 0 {
			profile := loginstart.ServiceProfile{Version: 2, ConfigPath: *request.ConfigPath}
			saved, saveErr := b.manager.SaveProfile(ctx, profile)
			statusCopy := saved.Status
			lastStatus = &statusCopy
			// 仅当回读档案路径匹配期望，或旧 stub 未填充 Profile 且无读回错误消息时视为确认；
			// 真实读回损坏（Profile==nil 且 ProfileMessage!=""）不得视为确认成功。
			confirmed := (saved.Status.Profile != nil && saved.Status.Profile.ConfigPath == *request.ConfigPath) ||
				(saved.Status.Profile == nil && saved.Status.ProfileMessage == "")
			contradicted := saved.Status.Profile != nil && saved.Status.Profile.ConfigPath != *request.ConfigPath
			var warn bool
			result.Configuration, warn = resolveTargetOutcome(saved, saveErr, confirmed, contradicted)
			if warn {
				result.Warnings = appendWarning(result.Warnings, "config_path", saveErr)
			}
			if result.Configuration.Unknown || !result.Configuration.Succeeded {
				slog.Warn("保存登录启动配置档案未确认成功",
					"path", *request.ConfigPath,
					"unknown", result.Configuration.Unknown,
					"error", saveErr,
				)
			} else {
				slog.Info("已更新登录启动配置档案", "path", *request.ConfigPath)
			}
		} else {
			slog.Warn("保存登录启动配置档案前校验未通过", "problems", len(result.Problems))
		}
		profileReady = result.Configuration.Succeeded && !result.Configuration.Unknown
		if !profileReady && result.Configuration.Message == "" {
			result.Configuration.Message = "settings.error.profile_unsaved"
		}
	}
	for _, item := range []struct {
		target  loginstart.Target
		desired *bool
		state   LoginState
		result  *Outcome
	}{
		{loginstart.Service, request.ServiceEnabled, current.Service, &result.Service},
		{loginstart.Desktop, request.DesktopEnabled, current.Desktop, &result.Desktop},
	} {
		if item.desired == nil {
			continue
		}
		item.result.Attempted = true
		if !item.state.Known || !item.state.Supported {
			item.result.Message = "settings.error.item_unknown"
			if readErr != nil {
				item.result.Diagnostic = presentation.DiagnosticFromError(readErr)
			}
			slog.Warn("跳过状态未知或不支持的开机自启项变更",
				"target", item.target,
				"desired", *item.desired,
				"supported", item.state.Supported,
				"known", item.state.Known,
			)
			continue
		}
		if item.target == loginstart.Service && *item.desired && !profileReady {
			item.result.Message = "settings.error.service_blocked"
			slog.Warn("启用后台开机自启被阻断：尚未就绪有效配置档案", "target", item.target)
			continue
		}
		var saved loginstart.Result
		var saveErr error
		if *item.desired {
			// 安装位置由宿主提供、核心验证，不在页面中搜索、复制应用或猜测路径。
			saved, saveErr = b.manager.Enable(ctx, item.target, b.appPath)
		} else {
			saved, saveErr = b.manager.Disable(ctx, item.target)
		}
		statusCopy := saved.Status
		lastStatus = &statusCopy
		actualItem := saved.Status.Desktop
		if item.target == loginstart.Service {
			actualItem = saved.Status.Service
		}
		confirmed := actualItem.Enabled != nil && *actualItem.Enabled == *item.desired
		contradicted := actualItem.Enabled != nil && *actualItem.Enabled != *item.desired
		var warn bool
		*item.result, warn = resolveTargetOutcome(saved, saveErr, confirmed, contradicted)
		if warn {
			result.Warnings = appendWarning(result.Warnings, string(item.target), saveErr)
		}
		if item.result.Unknown || !item.result.Succeeded {
			slog.Warn("变更开机自启状态未确认成功",
				"target", item.target,
				"desired", *item.desired,
				"unknown", item.result.Unknown,
				"error", saveErr,
			)
		} else {
			slog.Info("已更新开机自启状态",
				"target", item.target,
				"enabled", *item.desired,
			)
		}
	}
	if lastStatus != nil {
		if latest, profileErr, err := b.stateFromStatus(ctx, *lastStatus); err == nil {
			if profileErr != nil {
				slog.Warn("保存后构建最新开机自启状态存在档案读取错误", "profile_error", profileErr)
			}
			result.Latest = &latest
		} else {
			slog.Warn("保存后确认最新设置版本失败", "error", err)
		}
	}
	return result, nil
}

func (b *backend) ReadDocument(ctx context.Context, path string) (settings.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return settings.Snapshot{}, err
	}
	if b.files == nil {
		return settings.Snapshot{}, messageError("settings.error.files_unavailable")
	}
	return b.files.ReadFile(path)
}

func (b *backend) SaveDocument(ctx context.Context, path string, document settings.Document, revision settings.Revision) (result settings.SaveResult, err error) {
	if b.files == nil {
		return result, messageError("settings.error.files_unavailable")
	}
	writer, err := b.files.OpenWriter(ctx, path)
	if err != nil {
		slog.Warn("打开本地完整配置文档写入锁失败", "path", path, "error", err)
		return settings.SaveResult{Saved: boolValue(false)}, err
	}
	// 离线页面只在一次文档写入期间持锁；后台持锁时由共享存储拒绝覆盖。
	// Save负责Revision比较及原子保存，页面不复制持久化或竞争判断逻辑。
	defer func() { err = errors.Join(err, writer.Close()) }()
	result, err = writer.Save(ctx, document, revision)
	if err != nil {
		slog.Warn("写入本地完整配置文档失败", "path", path, "error", err)
	}
	return result, err
}

// resolveTargetOutcome 隔离已确认目标的跨目标错误：
//   - saved.Saved 为 nil/false 时沿用 outcome 语义；
//   - *saved.Saved == true 且 confirmed 时返回纯净成功，err 非空交由调用方记入 Warnings（禁入 Problems，避免触发 409）；
//   - *saved.Saved == true 但 !confirmed 时必须显式失败（Unknown = !contradicted），防止假成功绕过 HTTP 409。
func resolveTargetOutcome(saved loginstart.Result, err error, confirmed, contradicted bool) (Outcome, bool) {
	if saved.Saved == nil || !*saved.Saved {
		return outcome(saved, err), false
	}
	if confirmed {
		return Outcome{Attempted: true, Succeeded: true}, err != nil
	}
	value := Outcome{Attempted: true, Succeeded: false, Unknown: !contradicted}
	if err != nil {
		value.Message = err.Error()
		value.Diagnostic = presentation.DiagnosticFromError(err)
	} else if value.Unknown {
		value.Message = "settings.error.system_unknown"
	} else {
		value.Message = "settings.error.system_unsaved"
	}
	return value, false
}

// appendWarning 按 Message 去重追加非阻断告警，保留首个触发步骤的 Field。
func appendWarning(warnings []Problem, field string, err error) []Problem {
	if err == nil {
		return warnings
	}
	message := err.Error()
	for _, existing := range warnings {
		if existing.Message == message {
			return warnings
		}
	}
	return append(warnings, Problem{
		Field:      field,
		Message:    message,
		Diagnostic: presentation.DiagnosticFromError(err),
	})
}

func outcome(result loginstart.Result, err error) Outcome {
	value := Outcome{Attempted: true, Unknown: result.Saved == nil}
	if result.Saved != nil {
		value.Succeeded = *result.Saved
	}
	if err != nil {
		value.Message = err.Error()
		value.Diagnostic = presentation.DiagnosticFromError(err)
	} else if value.Unknown {
		value.Message = "settings.error.system_unknown"
	} else if !value.Succeeded {
		value.Message = "settings.error.system_unsaved"
	}
	return value
}
