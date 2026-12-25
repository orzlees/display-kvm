// Package loginstart管理下一次用户登录时的两个独立任务，不管理当前进程生命周期。
package loginstart

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

const defaultCommandTimeout = 5 * time.Second

type cappedCommandBuffer struct {
	buf    bytes.Buffer
	limit  int
	over   bool
	cancel context.CancelFunc
}

func (b *cappedCommandBuffer) Write(p []byte) (int, error) {
	if b.over {
		return 0, model.NewError(model.CodeMessageTooLarge, "登录启动命令输出超过1MiB", nil)
	}
	if b.buf.Len()+len(p) > b.limit {
		b.over = true
		if b.cancel != nil {
			b.cancel()
		}
		return 0, model.NewError(model.CodeMessageTooLarge, "登录启动命令输出超过1MiB", nil)
	}
	return b.buf.Write(p)
}

func defaultCommandRunner(timeout time.Duration, maxBytes int) CommandRunner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		childCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(childCtx, name, args...)
		// 防止子进程或孙进程持续持有 stdout/stderr 管道导致 Wait 无限挂起。
		cmd.WaitDelay = 250 * time.Millisecond
		out := &cappedCommandBuffer{limit: maxBytes + 1, cancel: cancel}
		cmd.Stdout, cmd.Stderr = out, out
		err := cmd.Run()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if out.over || out.buf.Len() > maxBytes {
			return nil, model.NewError(model.CodeMessageTooLarge, "登录启动命令输出超过1MiB", nil)
		}
		if errors.Is(childCtx.Err(), context.DeadlineExceeded) {
			return nil, model.NewError(model.CodeTimeout, "登录启动命令执行超时", context.DeadlineExceeded)
		}
		return out.buf.Bytes(), err
	}
}

type Target string

const (
	Service Target = "service"
	Desktop Target = "desktop"
)

// ServiceProfile只记录完整配置文档的下次启动位置，不复制其中的工具、规则和日程。
// 旧多路径档案不自动迁移，防止不完整来源在普通保存或开关操作中被静默覆盖。
type ServiceProfile struct {
	Version    int    `json:"version"`
	ConfigPath string `json:"config_path"`
}

type ItemStatus struct {
	Target  Target `json:"target"`
	Present *bool  `json:"present"`
	Enabled *bool  `json:"enabled"`
	Loaded  *bool  `json:"loaded"`
	Ready   *bool  `json:"ready"`
	AppPath string `json:"app_path"`
	Message string `json:"message"`
}

type Status struct {
	Service        ItemStatus      `json:"service"`
	Desktop        ItemStatus      `json:"desktop"`
	Profile        *ServiceProfile `json:"profile"`
	ProfileMessage string          `json:"profile_message"`
}

type Result struct {
	Saved  *bool  `json:"saved"`
	Status Status `json:"status"`
}

type Environment struct {
	ConfigDir string
	HomeDir   string
	UID       int
}

type CommandRunner func(context.Context, string, ...string) ([]byte, error)

type Options struct {
	Environment func() (Environment, error)
	Run         CommandRunner
}

type Manager struct {
	env Environment
	run CommandRunner
}

// New只固定本次操作的用户边界，不探测后台，不创建目录。测试必须替换环境和命令
// 执行器，不能通过修改真实用户环境来间接访问登录项。
func New(opts Options) (*Manager, error) {
	if err := platformAvailable(); err != nil {
		return nil, err
	}
	if opts.Environment == nil {
		opts.Environment = func() (Environment, error) {
			configDir, configErr := os.UserConfigDir()
			homeDir, homeErr := os.UserHomeDir()
			return Environment{ConfigDir: configDir, HomeDir: homeDir, UID: os.Getuid()}, errors.Join(configErr, homeErr)
		}
	}
	env, err := opts.Environment()
	if err != nil {
		return nil, model.NewError(model.CodePermissionDenied, "无法确定登录启动的当前用户目录", err)
	}
	if err := validateEnvironment(env, runtime.GOOS, platformIdentity); err != nil {
		return nil, err
	}
	if opts.Run == nil {
		opts.Run = defaultCommandRunner(defaultCommandTimeout, maxStartupBytes)
	}
	return &Manager{env: env, run: opts.Run}, nil
}

func validateEnvironment(env Environment, goos string, identity func() error) error {
	if !absolutePath(env.ConfigDir) || !absolutePath(env.HomeDir) || strings.ContainsAny(env.ConfigDir, "\x00\r\n") || strings.ContainsAny(env.HomeDir, "\x00\r\n") || (goos != "windows" && env.UID < 0) {
		return model.NewError(model.CodePermissionDenied, "登录启动必须使用当前用户的绝对目录及有效平台身份", nil)
	}
	// Windows的Getuid固定返回-1；安全边界来自真实进程令牌的SID，不能通过填0
	// 冒充Unix用户。即使外部提供目录，仍必须执行平台身份核验并保留令牌错误。
	return identity()
}

func (m *Manager) profilePath() string {
	return filepath.Join(m.env.ConfigDir, "DisplayKVM", "startup.json")
}

func (m *Manager) Profile(ctx context.Context) (ServiceProfile, error) {
	if err := ctx.Err(); err != nil {
		return ServiceProfile{}, err
	}
	return loadProfile(m.profilePath(), m.env.UID)
}

func (m *Manager) SaveProfile(ctx context.Context, profile ServiceProfile) (Result, error) {
	res, err := m.saveProfile(ctx, profile)
	saved, unknown := res.Saved != nil && *res.Saved, res.Saved == nil
	if err != nil {
		slog.Warn("保存开机自启服务档案失败", "config_path", profile.ConfigPath, "saved", saved, "unknown", unknown, "error", err)
	} else {
		slog.Info("开机自启服务档案已更新", "config_path", profile.ConfigPath, "saved", saved, "unknown", unknown)
	}
	return res, err
}

func (m *Manager) Status(ctx context.Context) (Status, error) { return m.status(ctx) }

func (m *Manager) Enable(ctx context.Context, target Target, appPath string) (Result, error) {
	res, err := m.change(ctx, target, appPath, true)
	saved, unknown := res.Saved != nil && *res.Saved, res.Saved == nil
	if err != nil {
		slog.Warn("启用开机自启失败", "target", target, "saved", saved, "unknown", unknown, "error", err)
	} else {
		slog.Info("已启用开机自启", "target", target, "saved", saved, "unknown", unknown)
	}
	return res, err
}

func (m *Manager) Disable(ctx context.Context, target Target) (Result, error) {
	res, err := m.change(ctx, target, "", false)
	saved, unknown := res.Saved != nil && *res.Saved, res.Saved == nil
	if err != nil {
		slog.Warn("停用开机自启失败", "target", target, "saved", saved, "unknown", unknown, "error", err)
	} else {
		slog.Info("已停用开机自启", "target", target, "saved", saved, "unknown", unknown)
	}
	return res, err
}

func emptyStatus() Status {
	return Status{Service: ItemStatus{Target: Service}, Desktop: ItemStatus{Target: Desktop}}
}

func boolean(value bool) *bool { return &value }

func absolutePath(path string) bool {
	return path != "" && filepath.IsAbs(path) && filepath.Clean(path) == path
}

func label(target Target) string { return "io.github.orzlee.displaykvm." + string(target) }

func validTarget(target Target) error {
	if target != Service && target != Desktop {
		return model.NewError(model.CodeInvalidRequest, "登录启动目标必须为service或desktop", nil)
	}
	return nil
}

// nonCancellation 参照 internal/daemon/sources.go 递归剥离错误树中的纯取消/超时叶子，
// 保留其余真实错误，避免主操作失败后因后续状态查询被取消而劫持错误码。
func nonCancellation(err error) error {
	if err == nil || err == context.Canceled || err == context.DeadlineExceeded {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var remaining error
		for _, child := range joined.Unwrap() {
			remaining = errors.Join(remaining, nonCancellation(child))
		}
		return remaining
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok && wrapped.Unwrap() != nil {
		remaining := nonCancellation(wrapped.Unwrap())
		if remaining == nil {
			return nil
		}
		if model.CodeOf(err) == model.CodeCanceled || model.CodeOf(err) == model.CodeTimeout {
			return remaining
		}
	}
	var classified *model.Error
	if errors.As(err, &classified) && classified != nil && classified.Unwrap() == nil && (classified.Code == model.CodeCanceled || classified.Code == model.CodeTimeout) {
		return nil
	}
	return err
}

// joinOperationError 仅在主操作已返回非取消/非超时错误时剥离 statusErr 中的纯取消/超时叶子；
// 当 operationErr 为空或自身为取消/超时时，完整保留 statusErr。
func joinOperationError(operationErr, statusErr error) error {
	if operationErr != nil && model.CodeOf(operationErr) != model.CodeCanceled && model.CodeOf(operationErr) != model.CodeTimeout {
		statusErr = nonCancellation(statusErr)
	}
	return errors.Join(operationErr, statusErr)
}

// 写入证据和系统状态分开：原子替换成功后，即使launchctl查询失败也不能谎报
// 未保存，否则界面可能重发已完成的副作用。写入后无法读回时saved才保留未知。
func (m *Manager) result(ctx context.Context, saved *bool, operationErr error) (Result, error) {
	status, statusErr := m.Status(ctx)
	return Result{Saved: saved, Status: status}, joinOperationError(operationErr, statusErr)
}
