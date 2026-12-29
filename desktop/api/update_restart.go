package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/update"
)

type updateBusyErrorResponse struct {
	Error      string          `json:"error"`
	Code       model.ErrorCode `json:"code"`
	Retryable  bool            `json:"retryable"`
	BusyReason string          `json:"busy_reason"`
}

type updateApplyRestartResponse struct {
	Accepted      bool   `json:"accepted"`
	TargetVersion string `json:"target_version"`
	QuitDelayMS   int64  `json:"quit_delay_ms"`
}

type updateOpenReleaseRequest struct {
	URL string `json:"url"`
}

type updateOpenReleaseResponse struct {
	Opened bool   `json:"opened"`
	URL    string `json:"url"`
}

func (m *updateModule) isDesktopServiceBusy() bool {
	if m.server == nil || m.server.service == nil {
		return false
	}
	snap := m.server.service.Snapshot()
	return snap.Busy || snap.Connecting
}

func (m *updateModule) canApplyRestart() bool {
	return m.server != nil && m.server.updateBridge() != nil && m.hasValidStagedReady()
}

func (m *updateModule) hasValidStagedReady() bool {
	_, _, _, err := m.verifyStagedReadyForRestart()
	return err == nil
}

func (m *updateModule) verifyStagedReadyForRestart() (*update.StagedReadyMeta, string, string, error) {
	stateDir, err := m.resolveStateDir()
	if err != nil {
		return nil, "", "", err
	}
	meta, digest, err := update.ReadAndVerifyStagedReady(stateDir, m.installDir, "")
	if err != nil || meta == nil {
		return nil, "", "", errors.New("当前没有有效且已校验的待重启暂存更新")
	}
	if m.installDir != "" && !update.SameInstallDir(m.goos, meta.InstallDir, m.installDir) {
		return nil, "", "", errors.New("暂存更新与当前桌面安装目录不匹配")
	}
	if cmp, cErr := update.CompareVersion(meta.Version, m.currentVersion); cErr != nil || cmp <= 0 {
		return nil, "", "", errors.New("暂存更新版本不高于当前运行版本")
	}
	if err := update.VerifyStagedRelay(*meta, digest); err != nil {
		return nil, "", "", err
	}
	return meta, digest, stateDir, nil
}

func (s *Server) writeUpdateBusyConflict(w http.ResponseWriter, reason, message string) {
	s.writeJSON(w, http.StatusConflict, updateBusyErrorResponse{
		Error:      message,
		Code:       model.CodeBackendUnavailable,
		Retryable:  true,
		BusyReason: reason,
	})
}

type preparedApplyRestart struct {
	meta          *update.StagedReadyMeta
	digest        string
	stateDir      string
	daemonStopped bool
}

func (s *Server) prepareApplyRestart(w http.ResponseWriter, r *http.Request) (preparedApplyRestart, bool) {
	m := s.updateMod
	if m.isDesktopServiceBusy() {
		s.writeUpdateBusyConflict(w, "desktop_busy", "桌面端正在执行切屏或配置提交，暂不可重启应用更新，请稍后重试")
		return preparedApplyRestart{}, false
	}
	daemonOnline := s.daemonConnected()
	if s.service != nil {
		status, err := s.service.UpdateGet(r.Context(), m.installDir)
		switch {
		case err == nil:
			daemonOnline = true
			if status.BusyForRestart {
				s.writeUpdateBusyConflict(w, status.BusyReason, "后台服务正忙，暂不可中断重启应用更新，请稍后重试")
				return preparedApplyRestart{}, false
			}
		case model.CodeOf(err) == model.CodeUnsupportedOperation:
			// 旧版后台在线但未实现 update_get，仍须标记在线并在接力前停服，避免锁住旧二进制。
			daemonOnline = true
		case model.CodeOf(err) == model.CodeDaemonUnavailable || model.CodeOf(err) == model.CodeUnreachable:
			daemonOnline = false
		default:
			// 超时、协议异常或取消等非不可达错误必须 Fail-Closed 立即报错，禁止静默吞错。
			s.writeError(w, 0, err)
			return preparedApplyRestart{}, false
		}
	}
	meta, digest, stateDir, err := m.verifyStagedReadyForRestart()
	if err != nil {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: err.Error(), cause: err})
		return preparedApplyRestart{}, false
	}
	daemonStopped := false
	if daemonOnline {
		stopCtx, cancelStop := context.WithTimeout(r.Context(), 10*time.Second)
		var stopErr error
		if s.host != nil {
			_, stopErr = s.host.StopDaemon(stopCtx)
		} else if s.service != nil {
			_, stopErr = s.service.StopDaemon(stopCtx)
		}
		cancelStop()
		if stopErr != nil {
			s.writeError(w, 0, stopErr)
			return preparedApplyRestart{}, false
		}
		daemonStopped = true
	}
	return preparedApplyRestart{meta: meta, digest: digest, stateDir: stateDir, daemonStopped: daemonStopped}, true
}

func (s *Server) handleUpdateApplyRestart(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	bridge := s.updateBridge()
	if bridge == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前运行环境不支持桌面协调重启应用更新",
		})
		return
	}
	m := s.updateMod
	m.mu.Lock()
	if m.applyingRestart {
		m.mu.Unlock()
		s.writeUpdateBusyConflict(w, "apply_restart_in_progress", "更新重启流程已在执行中，请稍候")
		return
	}
	m.applyingRestart = true
	m.mu.Unlock()
	committed := false
	defer func() {
		if !committed {
			m.mu.Lock()
			m.applyingRestart = false
			m.mu.Unlock()
		}
	}()
	prep, ok := s.prepareApplyRestart(w, r)
	if !ok {
		return
	}
	if err := update.StartVerifiedRelay(*prep.meta, prep.digest, update.StartRelayOptions{
		Role:      update.RoleDesktop,
		StateDir:  prep.stateDir,
		GOOS:      m.goos,
		StartFunc: m.opts.StartRelayFunc,
	}); err != nil {
		if prep.daemonStopped && s.host != nil {
			restartCtx, cancelRestart := context.WithTimeout(context.Background(), 5*time.Second)
			if startErr := s.host.StartDaemon(restartCtx); startErr != nil {
				slog.Warn("更新接力助手启动失败后补偿重启后台失败", "error", startErr)
			}
			cancelRestart()
		}
		s.writeError(w, http.StatusInternalServerError, &apiError{
			status: http.StatusInternalServerError, code: model.CodeInternal,
			message: "校验或启动更新接力助手失败", cause: err,
		})
		return
	}
	committed = true
	slog.Info("已脱离启动桌面更新接力助手并准备退出当前进程", "target_version", prep.meta.Version, "quit_delay_ms", m.quitDelay.Milliseconds())
	s.writeJSON(w, http.StatusAccepted, updateApplyRestartResponse{
		Accepted:      true,
		TargetVersion: prep.meta.Version,
		QuitDelayMS:   m.quitDelay.Milliseconds(),
	})
	bridge.RequestQuitForUpdate(m.quitDelay)
}

func (s *Server) handleUpdateOpenRelease(w http.ResponseWriter, r *http.Request) {
	var req updateOpenReleaseRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if err := update.ValidateReleaseURL(req.URL); err != nil {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "url", message: err.Error(),
		})
		return
	}
	bridge := s.updateBridge()
	if bridge == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status: http.StatusNotImplemented, code: model.CodeUnsupportedOperation, message: "当前运行环境不支持打开外部发布页链接",
		})
		return
	}
	if err := bridge.OpenReleaseURL(req.URL); err != nil {
		s.writeError(w, http.StatusInternalServerError, &apiError{
			status: http.StatusInternalServerError, code: model.CodeInternal, message: "打开外部发布页失败", cause: err,
		})
		return
	}
	s.writeJSON(w, http.StatusOK, updateOpenReleaseResponse{Opened: true, URL: req.URL})
}
