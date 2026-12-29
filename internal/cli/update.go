package cli

import (
	"context"
	"errors"
	"flag"
	"os"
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
	DaemonVersion        string          `json:"daemon_version,omitempty"`
	DaemonCommit         string          `json:"daemon_commit,omitempty"`
	GOOS                 string          `json:"goos"`
	GOARCH               string          `json:"goarch"`
	UpdaterSchemaVersion int             `json:"updater_schema_version"`
	Topology             update.Topology `json:"topology"`
	TrustedKeyIDs        []string        `json:"trusted_key_ids"`
}

type updateStatusData struct {
	Source          string                  `json:"source,omitempty"`
	DaemonConnected bool                    `json:"daemon_connected"`
	DaemonVersion   string                  `json:"daemon_version,omitempty"`
	BusyForRestart  bool                    `json:"busy_for_restart"`
	BusyReason      string                  `json:"busy_reason,omitempty"`
	CurrentVersion  string                  `json:"current_version"`
	SettingsFile    string                  `json:"settings_file"`
	SettingsLoaded  bool                    `json:"settings_loaded"`
	Customized      bool                    `json:"customized"`
	Config          settings.UpdateSettings `json:"config"`
	Topology        update.TopologyResult   `json:"topology"`
	State           update.State            `json:"state"`
}

type updateConfigReadData struct {
	Source         string                  `json:"source,omitempty"`
	SettingsFile   string                  `json:"settings_file"`
	SettingsLoaded bool                    `json:"settings_loaded"`
	Customized     bool                    `json:"customized"`
	Config         settings.UpdateSettings `json:"config"`
}

type updateConfigSaveData struct {
	Source   string                  `json:"source,omitempty"`
	Saved    *bool                   `json:"saved"`
	Snapshot *settings.Snapshot      `json:"snapshot"`
	Config   settings.UpdateSettings `json:"config"`
	Note     string                  `json:"note"`
}

type updateInstallData struct {
	Source          string       `json:"source"`
	ReadyForRestart bool         `json:"ready_for_restart"`
	State           update.State `json:"state"`
	Note            string       `json:"note"`
}

func (r *runner) version(ctx context.Context, args []string) outcome {
	if err := parse(r.flags("version"), args); err != nil {
		return r.parseFailure(err)
	}
	info := buildinfo.Current()
	keyIDs := info.TrustedKeyIDs
	if keyIDs == nil {
		keyIDs = []string{}
	}
	out := versionData{
		Version: info.Version, Commit: info.Commit, BuildDate: info.BuildDate,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		UpdaterSchemaVersion: info.UpdaterSchemaVersion,
		Topology:             r.detectUpdateTopology(ctx, "").Topology,
		TrustedKeyIDs:        keyIDs,
	}
	if st, ok, err := r.tryDaemonUpdateGet(ctx, defaultCLIUpdateProbeTimout); err == nil && ok && st != nil {
		out.DaemonVersion = st.DaemonVersion
		out.DaemonCommit = st.DaemonCommit
	}
	return outcome{data: out}
}

func (r *runner) updateCmd(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "update", failure(usageError("command", "必须指定 update status、config、check 或 install"))
	}
	command := "update " + args[0]
	switch args[0] {
	case "status":
		return command, r.updateStatus(ctx, args[1:])
	case "config":
		return command, r.updateConfig(ctx, args[1:])
	case "check":
		return command, r.updateCheck(ctx, args[1:])
	case "install":
		return command, r.updateInstall(ctx, args[1:])
	default:
		return command, failure(usageError("command", "未知更新子命令；仅支持 status、config、check 或 install"))
	}
}

func (r *runner) updateStatus(ctx context.Context, args []string) outcome {
	fs := r.flags("update status")
	filePath := fs.String("file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *filePath == "" {
		if online, ok, err := r.tryDaemonUpdateGet(ctx, defaultCLIUpdateRPCTimeout); err == nil && ok && online != nil {
			st := cliStateFromModel(online.State)
			topo := r.detectUpdateTopology(ctx, st.LastDesktopInstallDir)
			if online.Topology != "" {
				topo.Topology = update.Topology(online.Topology)
			}
			settingsFile := online.SettingsPath
			if settingsFile == "" {
				settingsFile = r.resolveSettingsPath(ctx, *filePath)
			}
			return outcome{data: updateStatusData{
				Source: "daemon", DaemonConnected: true, DaemonVersion: online.DaemonVersion,
				BusyForRestart: online.BusyForRestart, BusyReason: online.BusyReason,
				CurrentVersion: buildinfo.Version, SettingsFile: settingsFile, SettingsLoaded: true,
				Config: cliConfigFromModel(online.Config), Topology: topo, State: st,
			}}
		}
	}
	path := r.resolveSettingsPath(ctx, *filePath)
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
		Source: "offline", DaemonConnected: false, CurrentVersion: buildinfo.Version,
		SettingsFile: path, SettingsLoaded: loaded, Customized: customized, Config: cfg,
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
	if !visited["auto-check"] && !visited["auto-install"] && !visited["include-prerelease"] && !visited["interval-days"] {
		if filePath == "" {
			if online, ok, err := r.tryDaemonUpdateGet(ctx, defaultCLIUpdateRPCTimeout); err == nil && ok && online != nil {
				settingsFile := online.SettingsPath
				if settingsFile == "" {
					settingsFile = r.resolveSettingsPath(ctx, filePath)
				}
				return outcome{data: updateConfigReadData{
					Source: "daemon", SettingsFile: settingsFile, SettingsLoaded: true, Config: cliConfigFromModel(online.Config),
				}}
			}
		}
		path := r.resolveSettingsPath(ctx, filePath)
		cfg, loaded, customized, err := r.loadUpdateSettings(path)
		if err != nil {
			return failure(err)
		}
		return outcome{data: updateConfigReadData{Source: "offline", SettingsFile: path, SettingsLoaded: loaded, Customized: customized, Config: cfg}}
	}
	patch := buildUpdatePatch(visited, autoCheck, autoInstall, includePrerelease, intervalDays)
	if err := patch.Validate(); err != nil {
		return failure(err)
	}
	path := r.resolveSettingsPath(ctx, filePath)
	if filePath == "" {
		if updatedCfg, readBackOK, handled, err := r.tryDaemonUpdateConfigSave(ctx, patch, path); handled {
			if err != nil {
				return failure(err)
			}
			savedTrue := true
			note := "已通过在线后台协同保存更新配置并热重载调度器"
			if !readBackOK {
				note += "（回读后台最新配置失败，展示为本地基线合并本次补丁后的结果）"
			}
			return outcome{data: updateConfigSaveData{
				Source: "daemon", Saved: &savedTrue, Config: updatedCfg, Note: note,
			}}
		}
	}
	if path == "" {
		return failure(usageError("file", "无法解析默认配置文件路径，请通过 --file 显式指定"))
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
	out.data = updateConfigSaveData{Source: "offline", Saved: res.Saved, Snapshot: res.Snapshot, Config: cfg, Note: "仅更新配置文件中的 update 分区；未启停后台或立即触发下载"}
	return out
}

func (r *runner) updateCheck(ctx context.Context, args []string) outcome {
	fs := r.flags("update check")
	filePath := fs.String("file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	force := fs.Bool("force", false, "忽略非限流期检查退避并立即检查")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *filePath == "" {
		if online, handled, err := r.tryDaemonUpdateTriggerAndPoll(ctx, model.UpdateTriggerModeCheckOnly, *force); handled {
			if online != nil {
				st := cliStateFromModel(online.State)
				if err != nil {
					out := failure(classifyUpdateError(err))
					out.data = st
					return out
				}
				return outcome{data: st}
			}
			return failure(classifyUpdateError(err))
		}
	}
	mgr, err := r.newLocalUpdateManager(ctx, *filePath, false)
	if err != nil {
		return failure(err)
	}
	st, err := mgr.Trigger(ctx, update.TriggerRequest{Mode: update.TriggerModeCheckOnly, Force: *force})
	if err != nil {
		out := failure(classifyUpdateError(err))
		out.data = st
		return out
	}
	return outcome{data: st}
}

func (r *runner) updateInstall(ctx context.Context, args []string) outcome {
	fs := r.flags("update install")
	filePath := fs.String("file", "", "完整配置文件路径（默认 ~/.config/displaykvm/settings.json）")
	force := fs.Bool("force", false, "忽略非限流期检查退避并立即下载暂存")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *filePath == "" {
		if online, handled, err := r.tryDaemonUpdateTriggerAndPoll(ctx, model.UpdateTriggerModeStageInstall, *force); handled {
			if online != nil {
				st := cliStateFromModel(online.State)
				return buildUpdateInstallOutcome("daemon", st, err)
			}
			return failure(classifyUpdateError(err))
		}
	}
	mgr, err := r.newLocalUpdateManager(ctx, *filePath, true)
	if err != nil {
		return failure(err)
	}
	st, err := mgr.Trigger(ctx, update.TriggerRequest{Mode: update.TriggerModeStageInstall, Force: *force})
	return buildUpdateInstallOutcome("offline", st, err)
}

func buildUpdateInstallOutcome(source string, st update.State, err error) outcome {
	data := updateInstallData{
		Source:          source,
		ReadyForRestart: st.Status == update.StatusStagedPendingRestart,
		State:           st,
	}
	switch st.Status {
	case update.StatusStagedPendingRestart:
		data.Note = "更新已下载校验并暂存就绪，请手动重启 DisplayKVM 桌面端与后台服务后生效（本命令不会自动重启）"
	case update.StatusUpToDate:
		data.Note = "当前已是最新版本，无需下载暂存"
	case update.StatusAvailableManualOnly:
		data.Note = "发现新版本，但当前环境或发布形态仅支持手动下载安装"
		if err == nil {
			err = model.NewError(model.CodeUnsupportedOperation, data.Note, nil)
		}
	default:
		data.Note = "未能完成更新暂存，请查看错误原因"
		if err == nil {
			reason := string(st.Status)
			if st.Reason != "" {
				reason += "/" + st.Reason
			}
			err = model.NewError(model.CodeBackendUnavailable, data.Note+"（当前状态: "+reason+"）", nil)
		}
	}
	if err != nil {
		out := failure(classifyUpdateError(err))
		out.data = data
		return out
	}
	return outcome{data: data}
}

func (r *runner) newLocalUpdateManager(ctx context.Context, explicitFile string, withStage bool) (*update.Manager, error) {
	cfg, _, _, err := r.loadUpdateSettings(r.resolveSettingsPath(ctx, explicitFile))
	if err != nil {
		return nil, err
	}
	stateDir, err := r.updateStateDir()
	if err != nil {
		return nil, err
	}
	client, err := r.newUpdateClient()
	if err != nil {
		return nil, model.NewError(model.CodeInternal, "初始化更新客户端失败", err)
	}
	opts := update.ManagerOptions{
		Client: client, StateDir: stateDir, Role: update.RoleCLI,
		InitialSettings: cfg, NowFunc: r.opts.Now, AutostartDesktopPathFunc: r.autostartDesktopExe,
	}
	if withStage {
		if r.opts.NewUpdateStage != nil {
			opts.StageFunc = r.opts.NewUpdateStage(client)
		} else if dl, ok := client.(update.ArchiveDownloader); ok {
			opts.StageFunc = update.NewStageFunc(update.StageOptions{Downloader: dl})
		}
	}
	mgr, err := update.NewManager(opts)
	if err != nil {
		return nil, model.NewError(model.CodeInternal, "初始化更新管理器失败", err)
	}
	return mgr, nil
}

func buildUpdatePatch(visited map[string]bool, autoCheck, autoInstall, includePrerelease bool, intervalDays int) model.ManagementUpdateSettingsPatch {
	var patch model.ManagementUpdateSettingsPatch
	if visited["auto-check"] {
		patch.AutoCheck = &autoCheck
	}
	if visited["auto-install"] {
		patch.AutoInstall = &autoInstall
	}
	if visited["include-prerelease"] {
		patch.IncludePrerelease = &includePrerelease
	}
	if visited["interval-days"] {
		patch.CheckIntervalDays = &intervalDays
	}
	return patch
}
