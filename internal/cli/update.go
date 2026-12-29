package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type versionData struct {
	Version              string          `json:"version"`
	Commit               string          `json:"commit"`
	BuildDate            string          `json:"build_date"`
	GOOS                 string          `json:"goos"`
	GOARCH               string          `json:"goarch"`
	UpdaterSchemaVersion int             `json:"updater_schema_version"`
	Topology             update.Topology `json:"topology"`
	TrustedKeyIDs        []string        `json:"trusted_key_ids"`
}

type updateStatusData struct {
	CurrentVersion string                  `json:"current_version"`
	SettingsFile   string                  `json:"settings_file"`
	SettingsLoaded bool                    `json:"settings_loaded"`
	Customized     bool                    `json:"customized"`
	Config         settings.UpdateSettings `json:"config"`
	Topology       update.TopologyResult   `json:"topology"`
	State          update.State            `json:"state"`
}

type updateConfigReadData struct {
	SettingsFile   string                  `json:"settings_file"`
	SettingsLoaded bool                    `json:"settings_loaded"`
	Customized     bool                    `json:"customized"`
	Config         settings.UpdateSettings `json:"config"`
}

type updateConfigSaveData struct {
	Saved    *bool                   `json:"saved"`
	Snapshot *settings.Snapshot      `json:"snapshot"`
	Config   settings.UpdateSettings `json:"config"`
	Note     string                  `json:"note"`
}

func (r *runner) version(args []string) outcome {
	if err := parse(r.flags("version"), args); err != nil {
		return r.parseFailure(err)
	}
	info := buildinfo.Current()
	keyIDs := info.TrustedKeyIDs
	if keyIDs == nil {
		keyIDs = []string{}
	}
	return outcome{data: versionData{
		Version: info.Version, Commit: info.Commit, BuildDate: info.BuildDate,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		UpdaterSchemaVersion: info.UpdaterSchemaVersion,
		Topology:             r.detectUpdateTopology(context.Background(), "").Topology,
		TrustedKeyIDs:        keyIDs,
	}}
}

func (r *runner) updateCmd(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "update", failure(usageError("command", "必须指定 update status、config 或 check"))
	}
	command := "update " + args[0]
	switch args[0] {
	case "status":
		return command, r.updateStatus(ctx, args[1:])
	case "config":
		return command, r.updateConfig(ctx, args[1:])
	case "check":
		return command, r.updateCheck(ctx, args[1:])
	default:
		return command, failure(usageError("command", "未知更新子命令；仅支持 status、config 或 check"))
	}
}

func (r *runner) updateStatus(ctx context.Context, args []string) outcome {
	fs := r.flags("update status")
	filePath := fs.String("file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	path := r.resolveSettingsPath(*filePath)
	cfg, loaded, customized, err := r.loadUpdateSettings(path)
	if err != nil {
		return failure(err)
	}
	stateDir, err := r.updateStateDir()
	if err != nil {
		return failure(err)
	}
	st := update.NewIdleState()
	if snap, readErr := update.ReadStateSnapshot(update.StateFilePath(stateDir)); readErr == nil {
		st = snap
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return failure(model.NewError(model.CodeIO, "读取更新状态快照失败", readErr))
	}
	return outcome{data: updateStatusData{
		CurrentVersion: buildinfo.Version, SettingsFile: path,
		SettingsLoaded: loaded, Customized: customized, Config: cfg,
		Topology: r.detectUpdateTopology(ctx, st.LastDesktopInstallDir), State: st,
	}}
}

// strictBoolFlag 不实现 IsBoolFlag，从而同时支持 `--flag false` 与 `--flag=false` 两种传参，
// 并严格仅接受 true 或 false。
type strictBoolFlag struct {
	target *bool
	field  string
}

func (f strictBoolFlag) String() string {
	if f.target == nil {
		return "false"
	}
	return strconv.FormatBool(*f.target)
}

func (f strictBoolFlag) Set(value string) error {
	switch strings.TrimSpace(value) {
	case "true":
		*f.target = true
		return nil
	case "false":
		*f.target = false
		return nil
	default:
		return usageError(f.field, "布尔参数仅接受 true 或 false")
	}
}

func (r *runner) updateConfig(ctx context.Context, args []string) outcome {
	fs := r.flags("update config")
	var filePath string
	var autoCheck, autoInstall, includePrerelease bool
	var intervalDays int
	fs.StringVar(&filePath, "file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	fs.Var(strictBoolFlag{target: &autoCheck, field: "auto-check"}, "auto-check", "启用或关闭自动检查更新（true|false）")
	fs.Var(strictBoolFlag{target: &autoInstall, field: "auto-install"}, "auto-install", "启用或关闭自动安装更新（true|false）")
	fs.Var(strictBoolFlag{target: &includePrerelease, field: "include-prerelease"}, "include-prerelease", "启用或关闭预发布版本订阅（true|false）")
	fs.IntVar(&intervalDays, "interval-days", 0, "自动检查间隔天数（仅允许 1、7 或 15）")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	visited := map[string]bool{}
	fs.Visit(func(entry *flag.Flag) { visited[entry.Name] = true })
	path := r.resolveSettingsPath(filePath)
	if path == "" {
		return failure(usageError("file", "无法解析默认配置文件路径，请通过 --file 显式指定"))
	}
	if !visited["auto-check"] && !visited["auto-install"] && !visited["include-prerelease"] && !visited["interval-days"] {
		cfg, loaded, customized, err := r.loadUpdateSettings(path)
		if err != nil {
			return failure(err)
		}
		return outcome{data: updateConfigReadData{SettingsFile: path, SettingsLoaded: loaded, Customized: customized, Config: cfg}}
	}
	res, cfg, err := r.saveUpdateSettings(ctx, path, func(cur *settings.UpdateSettings) {
		if visited["auto-check"] {
			cur.AutoCheck = autoCheck
		}
		if visited["auto-install"] {
			cur.AutoInstall = autoInstall
		}
		if visited["include-prerelease"] {
			cur.IncludePrerelease = includePrerelease
		}
		if visited["interval-days"] {
			cur.CheckIntervalDays = intervalDays
		}
	})
	if err == nil && (res.Saved == nil || !*res.Saved) {
		err = model.NewError(model.CodeIO, "没有可确认的更新配置保存结果", nil)
	}
	out := failure(err)
	out.data = updateConfigSaveData{Saved: res.Saved, Snapshot: res.Snapshot, Config: cfg, Note: "仅更新配置文件中的 update 分区；未启停后台或立即触发下载"}
	return out
}

func (r *runner) updateCheck(ctx context.Context, args []string) outcome {
	fs := r.flags("update check")
	filePath := fs.String("file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	force := fs.Bool("force", false, "忽略非限流期检查退避并立即检查")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	cfg, _, _, err := r.loadUpdateSettings(r.resolveSettingsPath(*filePath))
	if err != nil {
		return failure(err)
	}
	stateDir, err := r.updateStateDir()
	if err != nil {
		return failure(err)
	}
	client, err := r.newUpdateClient()
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "初始化更新客户端失败", err))
	}
	mgr, err := update.NewManager(update.ManagerOptions{
		Client: client, StateDir: stateDir, Role: update.RoleCLI,
		InitialSettings: cfg, NowFunc: r.opts.Now, AutostartDesktopPathFunc: r.autostartDesktopExe,
	})
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "初始化更新管理器失败", err))
	}
	st, err := mgr.Trigger(ctx, update.TriggerRequest{Mode: update.TriggerModeCheckOnly, Force: *force})
	if err != nil {
		out := failure(classifyUpdateError(err))
		out.data = st
		return out
	}
	return outcome{data: st}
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

func (r *runner) resolveSettingsPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if r.opts.SettingsPath != nil {
		return r.opts.SettingsPath()
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		return filepath.Join(homeDir, ".config", "displaykvm", "settings.json")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "displaykvm", "settings.json")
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
	if r.opts.NewLoginStart == nil {
		return ""
	}
	mgr, err := r.opts.NewLoginStart()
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
