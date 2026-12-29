package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

const (
	defaultCLIUpdateRPCTimeout  = 5 * time.Second
	defaultCLIUpdateProbeTimout = 1500 * time.Millisecond
	defaultCLIUpdatePollDelay   = 500 * time.Millisecond
)

func isDaemonFallbackErr(err error) bool {
	if err == nil {
		return false
	}
	switch model.CodeOf(err) {
	case model.CodeDaemonUnavailable, model.CodeUnreachable, model.CodeTransport, model.CodeUnsupportedOperation:
		return true
	default:
		return false
	}
}

func (r *runner) tryDaemonUpdateGet(ctx context.Context, timeout time.Duration) (*model.ManagementUpdateStatusData, bool, error) {
	if timeout <= 0 {
		timeout = defaultCLIUpdateRPCTimeout
	}
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := r.connect(bounded)
	if err != nil {
		if isDaemonFallbackErr(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	resp, err := conn.Management(bounded, model.ManagementRequest{Action: model.ManagementUpdateGet})
	if err != nil {
		if isDaemonFallbackErr(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	if err := resp.Validate(); err != nil {
		return nil, true, err
	}
	var st model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &st); err != nil {
		return nil, true, model.NewError(model.CodeInvalidRequest, "后台更新状态响应格式无效", err)
	}
	if err := st.Validate(); err != nil {
		return nil, true, err
	}
	return &st, true, nil
}

func (r *runner) tryDaemonUpdateConfigSave(ctx context.Context, patch model.ManagementUpdateSettingsPatch, fallbackPath string) (settings.UpdateSettings, bool, bool, error) {
	bounded, cancel := context.WithTimeout(ctx, defaultCLIUpdateRPCTimeout)
	defer cancel()
	conn, err := r.connect(bounded)
	if err != nil {
		if isDaemonFallbackErr(err) {
			return settings.UpdateSettings{}, false, false, nil
		}
		return settings.UpdateSettings{}, false, false, err
	}
	raw, err := json.Marshal(model.ManagementSettingsUpdateRequest{
		Update: &patch,
		Source: "cli",
	})
	if err != nil {
		return settings.UpdateSettings{}, false, true, err
	}
	resp, err := conn.Management(bounded, model.ManagementRequest{
		Action: model.ManagementSettingsSet,
		Data:   raw,
	})
	if err != nil {
		if isDaemonFallbackErr(err) {
			return settings.UpdateSettings{}, false, false, nil
		}
		return settings.UpdateSettings{}, false, true, err
	}
	if err := resp.Validate(); err != nil {
		return settings.UpdateSettings{}, false, true, err
	}
	var saveRes model.ManagementSettingsUpdateResult
	if err := model.DecodeJSON(resp.Data, &saveRes); err == nil && saveRes.SettingsPath != "" {
		fallbackPath = saveRes.SettingsPath
	}
	if st, ok, _ := r.tryDaemonUpdateGet(ctx, defaultCLIUpdateProbeTimout); ok && st != nil {
		return cliConfigFromModel(st.Config), true, true, nil
	}
	base, _, _, loadErr := r.loadUpdateSettings(fallbackPath)
	if loadErr != nil {
		base = settings.DefaultUpdateSettings()
	}
	applyCLIUpdatePatch(&base, patch)
	return base, false, true, nil
}

func applyCLIUpdatePatch(dst *settings.UpdateSettings, patch model.ManagementUpdateSettingsPatch) {
	if patch.AutoCheck != nil {
		dst.AutoCheck = *patch.AutoCheck
	}
	if patch.AutoInstall != nil {
		dst.AutoInstall = *patch.AutoInstall
	}
	if patch.IncludePrerelease != nil {
		dst.IncludePrerelease = *patch.IncludePrerelease
	}
	if patch.CheckIntervalDays != nil {
		dst.CheckIntervalDays = *patch.CheckIntervalDays
	}
}

func (r *runner) tryDaemonUpdateTriggerAndPoll(ctx context.Context, mode string, force bool) (*model.ManagementUpdateStatusData, bool, error) {
	trigCtx, cancel := context.WithTimeout(ctx, defaultCLIUpdateRPCTimeout)
	conn, err := r.connect(trigCtx)
	if err != nil {
		cancel()
		if isDaemonFallbackErr(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	raw, err := json.Marshal(model.ManagementUpdateTriggerRequest{Mode: mode, Force: force})
	if err != nil {
		cancel()
		return nil, true, err
	}
	resp, err := conn.Management(trigCtx, model.ManagementRequest{
		Action: model.ManagementUpdateTrigger,
		Data:   raw,
	})
	cancel()
	if err != nil {
		if isDaemonFallbackErr(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	if err := resp.Validate(); err != nil {
		return nil, true, err
	}
	var current model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &current); err != nil {
		return nil, true, model.NewError(model.CodeInvalidRequest, "后台更新触发响应格式无效", err)
	}
	if err := current.Validate(); err != nil {
		return nil, true, err
	}
	return r.pollDaemonUpdateUntilTerminal(ctx, current)
}

func (r *runner) pollDaemonUpdateUntilTerminal(ctx context.Context, current model.ManagementUpdateStatusData) (*model.ManagementUpdateStatusData, bool, error) {
	pollDelay := r.opts.UpdatePollInterval
	if pollDelay <= 0 {
		pollDelay = defaultCLIUpdatePollDelay
	}
	targetSeq := current.TriggerSeq
	stillPending := func(st model.ManagementUpdateStatusData) bool {
		if targetSeq > 0 {
			return st.CompletedTriggerSeq < targetSeq
		}
		return update.IsActiveStatus(update.UpdateStatus(st.State.Status))
	}
	for stillPending(current) {
		timer := time.NewTimer(pollDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return &current, true, ctx.Err()
		case <-timer.C:
		}
		next, ok, err := r.tryDaemonUpdateGet(ctx, defaultCLIUpdateRPCTimeout)
		if err != nil {
			return &current, true, err
		}
		if !ok || next == nil {
			return &current, true, model.NewError(model.CodeDaemonUnavailable, "轮询更新状态期间后台连接中断", nil)
		}
		if targetSeq > 0 && next.TriggerSeq < targetSeq {
			return &current, true, model.NewError(model.CodeDaemonUnavailable, "轮询更新状态期间后台已重启，本次触发结果未知", nil)
		}
		current = *next
	}
	if current.LastTriggerErrorCode != "" || current.LastTriggerError != "" {
		return &current, true, cliTriggerError(current.LastTriggerErrorCode, current.LastTriggerError)
	}
	if current.State.Status == string(update.StatusFailed) {
		msg := current.State.LastErrorMessage
		if msg == "" {
			msg = "后台更新执行失败"
		}
		code := model.CodeTransport
		if current.State.LastErrorCode == "rate_limited" {
			code = model.CodeTimeout
		}
		err := model.NewError(code, msg, errors.New(msg))
		if code == model.CodeTimeout {
			err.Retryable = true
		}
		return &current, true, err
	}
	return &current, true, nil
}

func cliTriggerError(code, msg string) error {
	if msg == "" {
		msg = "后台更新触发执行失败"
	}
	switch code {
	case "lock_busy":
		err := model.NewError(model.CodeTimeout, msg, update.ErrLockBusy)
		err.Retryable = true
		return err
	case "rate_limited":
		err := model.NewError(model.CodeTimeout, msg, errors.New(msg))
		err.Retryable = true
		return err
	case string(model.CodeCanceled):
		return model.NewError(model.CodeCanceled, msg, context.Canceled)
	case string(model.CodeTimeout):
		err := model.NewError(model.CodeTimeout, msg, context.DeadlineExceeded)
		err.Retryable = true
		return err
	case string(model.CodeIO):
		return model.NewError(model.CodeIO, msg, errors.New(msg))
	case string(model.CodePermissionDenied):
		return model.NewError(model.CodePermissionDenied, msg, errors.New(msg))
	case string(model.CodeBackendUnavailable):
		return model.NewError(model.CodeBackendUnavailable, msg, errors.New(msg))
	case string(model.CodeUnsupportedOperation):
		return model.NewError(model.CodeUnsupportedOperation, msg, errors.New(msg))
	default:
		return model.NewError(model.CodeTransport, msg, errors.New(msg))
	}
}

func cliConfigFromModel(cfg model.ManagementUpdateConfig) settings.UpdateSettings {
	return settings.UpdateSettings{
		AutoCheck:         cfg.AutoCheck,
		AutoInstall:       cfg.AutoInstall,
		IncludePrerelease: cfg.IncludePrerelease,
		CheckIntervalDays: cfg.CheckIntervalDays,
	}
}

func cliStateFromModel(st model.ManagementUpdateState) update.State {
	var out update.State
	if raw, err := json.Marshal(st); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	if out.SchemaVersion == 0 {
		out.SchemaVersion = update.StateSchemaVersion
	}
	if out.Status == "" {
		out.Status = update.StatusIdle
	}
	return out
}

func (r *runner) saveUpdateSettings(ctx context.Context, path string, mutate func(*settings.UpdateSettings)) (res settings.SaveResult, updated settings.UpdateSettings, err error) {
	notSaved := false
	res.Saved = &notSaved
	store, err := r.settingsStore()
	if err != nil {
		return res, updated, err
	}
	writer, err := store.OpenWriter(ctx, path)
	if err != nil {
		return res, updated, err
	}
	defer func() { err = errors.Join(err, writer.Close()) }()
	snapshot, err := writer.Read()
	if err != nil {
		return res, updated, err
	}
	updated = snapshot.Document.EffectiveUpdateSettings()
	mutate(&updated)
	if err := settings.ValidateUpdateSettings(updated); err != nil {
		return res, updated, err
	}
	doc := snapshot.Document
	doc.SetUpdateSettings(updated)
	res, err = writer.Save(ctx, doc, snapshot.Revision)
	return res, updated, err
}

func (r *runner) loadUpdateSettings(path string) (settings.UpdateSettings, bool, bool, error) {
	if path == "" {
		return settings.DefaultUpdateSettings(), false, false, nil
	}
	store, err := r.settingsStore()
	if err != nil {
		return settings.UpdateSettings{}, false, false, err
	}
	snap, err := store.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return settings.DefaultUpdateSettings(), false, false, nil
		}
		return settings.UpdateSettings{}, false, false, err
	}
	return snap.Document.EffectiveUpdateSettings(), true, snap.Document.Update != nil, nil
}

func (r *runner) loginStartManager() (*loginstart.Manager, error) {
	if r.opts.NewLoginStart != nil {
		return r.opts.NewLoginStart()
	}
	return loginstart.New(loginstart.Options{})
}

func (r *runner) resolveSettingsPath(ctx context.Context, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if r.opts.SettingsPath != nil {
		return r.opts.SettingsPath()
	}
	if mgr, err := r.loginStartManager(); err == nil && mgr != nil {
		profileCtx := ctx
		if profileCtx == nil {
			profileCtx = context.Background()
		}
		if prof, pErr := mgr.Profile(profileCtx); pErr == nil && strings.TrimSpace(prof.ConfigPath) != "" && filepath.IsAbs(prof.ConfigPath) {
			return prof.ConfigPath
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "displaykvm", "settings.json")
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		return filepath.Join(homeDir, ".config", "displaykvm", "settings.json")
	}
	return ""
}

func (r *runner) updateStateDir() (string, error) {
	if r.opts.UpdateStateDir != nil {
		return r.opts.UpdateStateDir()
	}
	return update.DefaultStateDir()
}

func (r *runner) newUpdateClient() (update.ReleaseFetcher, error) {
	if r.opts.NewUpdateClient != nil {
		return r.opts.NewUpdateClient()
	}
	return update.NewGitHubClient(update.GitHubClientOptions{})
}

func (r *runner) autostartDesktopExe(ctx context.Context) string {
	mgr, err := r.loginStartManager()
	if err != nil || mgr == nil {
		return ""
	}
	st, err := mgr.Status(ctx)
	if err != nil {
		return ""
	}
	return st.Desktop.AppPath
}

func (r *runner) detectUpdateTopology(ctx context.Context, lastDesktopDir string) update.TopologyResult {
	return update.DetectTopology(update.DetectOptions{
		AutostartDesktopExe: r.autostartDesktopExe(ctx), LastDesktopInstallDir: lastDesktopDir,
	})
}

func classifyUpdateError(err error) error {
	var classified *model.Error
	if errors.As(err, &classified) && classified != nil {
		return err
	}
	if errors.Is(err, update.ErrLockBusy) {
		busy := model.NewError(model.CodeTimeout, err.Error(), err)
		busy.Retryable = true
		return busy
	}
	return model.NewError(model.CodeTransport, err.Error(), err)
}
