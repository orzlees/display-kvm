package main

import (
	"context"
	"time"

	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

func initDaemonUpdateManager(cfg settings.UpdateSettings) (*update.Manager, error) {
	ghClient, err := update.NewGitHubClient(update.GitHubClientOptions{})
	if err != nil {
		return nil, err
	}
	autostartDesktopFn := func(ctx context.Context) string {
		lsMgr, err := loginstart.New(loginstart.Options{})
		if err != nil || lsMgr == nil {
			return ""
		}
		st, err := lsMgr.Status(ctx)
		if err != nil {
			return ""
		}
		return st.Desktop.AppPath
	}
	return update.NewManager(update.ManagerOptions{
		Client:                   ghClient,
		Role:                     update.RoleDaemon,
		InitialSettings:          cfg,
		StageFunc:                update.NewStageFunc(update.StageOptions{Downloader: ghClient}),
		AutostartDesktopPathFunc: autostartDesktopFn,
	})
}

func isDaemonBusyForColdStart() bool {
	cli, err := coreclient.Connect("")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	resp, err := cli.Management(ctx, model.ManagementRequest{Action: model.ManagementUpdateGet})
	if err != nil || resp.Validate() != nil {
		return false
	}
	var st model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &st); err != nil {
		return false
	}
	return st.BusyForRestart
}
