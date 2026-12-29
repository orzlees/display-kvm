package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

func (s *Server) handleLoggingPickDir(w http.ResponseWriter, r *http.Request) {
	var req loggingPickDirRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	picker := s.directoryPicker()
	if picker == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用原生目录选择器",
		})
		return
	}
	initialDir := strings.TrimSpace(req.Dir)
	if initialDir == "" {
		initialDir = s.currentEffectiveLogDir(r.Context())
	}
	chosen, canceled, err := picker.PickDirectory(r.Context(), initialDir)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, loggingPickDirResponse{
		Path:     chosen,
		Canceled: canceled,
	})
}

// validateLogOpenDirPath 拒绝空路径、控制字符、非绝对路径与 UNC 网络路径（含混合斜杠），
// 先 Clean 再统一校验前缀，避免在 Windows 下触发 SMB 外联探测。
func validateLogOpenDirPath(targetDir string) (string, error) {
	cleaned := filepath.Clean(targetDir)
	if targetDir == "" ||
		strings.ContainsAny(targetDir, "\x00\r\n\t") ||
		strings.HasPrefix(targetDir, `\\`) ||
		strings.HasPrefix(targetDir, "//") ||
		strings.HasPrefix(targetDir, `\/`) ||
		strings.HasPrefix(targetDir, `/\`) ||
		strings.HasPrefix(cleaned, `\\`) ||
		strings.HasPrefix(cleaned, "//") ||
		strings.HasPrefix(filepath.VolumeName(cleaned), `\\`) ||
		!filepath.IsAbs(cleaned) {
		return "", &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "日志目录必须为有效的本地绝对路径",
		}
	}
	return cleaned, nil
}

func ensureLogOpenDirReady(targetDir string, createIfMissing bool) error {
	info, statErr := os.Lstat(targetDir)
	if errors.Is(statErr, os.ErrNotExist) && createIfMissing {
		// 首次打开尚未产生日志的默认/生效目录时先安全创建目录，提升一键打开体验。
		if mkErr := os.MkdirAll(targetDir, 0o700); mkErr != nil {
			return &apiError{
				status:  http.StatusInternalServerError,
				code:    model.CodeIO,
				message: "创建日志目录失败",
				cause:   mkErr,
			}
		}
		info, statErr = os.Lstat(targetDir)
	}
	if statErr != nil {
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeNotFound,
			field:   "dir",
			message: "日志目录不存在或无法访问",
			cause:   statErr,
		}
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "日志目录不能是符号链接或普通文件",
		}
	}
	return nil
}

func (s *Server) handleLoggingOpenDir(w http.ResponseWriter, r *http.Request) {
	var req loggingOpenDirRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	opener := s.directoryOpener()
	if opener == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用打开系统文件管理器能力",
		})
		return
	}
	targetDir := strings.TrimSpace(req.Dir)
	usingEffectiveDir := false
	if targetDir == "" {
		targetDir = s.currentEffectiveLogDir(r.Context())
		usingEffectiveDir = true
	}
	cleaned, err := validateLogOpenDirPath(targetDir)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if !usingEffectiveDir && !s.isAllowedLogOpenDir(r.Context(), cleaned) {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "只允许打开当前生效、已配置或默认的日志目录",
		})
		return
	}
	if err := ensureLogOpenDirReady(cleaned, usingEffectiveDir); err != nil {
		s.writeError(w, 0, err)
		return
	}
	if err := opener.OpenDirectory(r.Context(), cleaned); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeIO,
			message: "打开日志目录失败",
			cause:   err,
		})
		return
	}
	s.writeJSON(w, http.StatusOK, loggingOpenDirResponse{
		Opened: true,
		Dir:    cleaned,
	})
}

func (s *Server) cleanLogsOnline(w http.ResponseWriter, r *http.Request, retentionDays *int) bool {
	daemonRes, err := s.service.CleanLogs(r.Context(), retentionDays)
	if err != nil {
		// 仅当在线后台是旧版本不支持 logging_clean 时才回退本地清理；其他错误直接透传。
		if model.CodeOf(err) == model.CodeUnsupportedOperation {
			return false
		}
		s.writeError(w, 0, err)
		return true
	}
	removed := daemonRes.RemovedFiles
	freed := daemonRes.FreedBytes
	// 正常双端同目录，若罕见情况下桌面端仍停留在旧目录，按同一白名单补清桌面目录归档。
	if s.logging != nil {
		desktopEff := s.logging.EffectiveConfig()
		if filepath.Clean(desktopEff.Dir) != filepath.Clean(daemonRes.Dir) {
			retention := desktopEff.RetentionDays
			if retentionDays != nil {
				retention = *retentionDays
			}
			if extra, extraErr := logging.CleanDir(desktopEff.Dir, desktopManagedLogFileBases, retention); extraErr == nil {
				removed += extra.RemovedFiles
				freed += extra.FreedBytes
			} else {
				slog.Warn("在线清理日志后补清异目录桌面端归档失败", "dir", desktopEff.Dir, "error", extraErr)
			}
		}
	}
	s.writeJSON(w, http.StatusOK, loggingCleanResponse{
		Dir:          daemonRes.Dir,
		RemovedFiles: removed,
		FreedBytes:   freed,
		Source:       "daemon",
	})
	return true
}

func (s *Server) handleLoggingClean(w http.ResponseWriter, r *http.Request) {
	var req loggingCleanRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.RetentionDays != nil && *req.RetentionDays < logging.MinRetentionDays {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidConfig,
			field:   "retention_days",
			message: "清理保留天数不能为负数",
		})
		return
	}
	if s.daemonConnected() && s.cleanLogsOnline(w, r, req.RetentionDays) {
		return
	}

	cfg, _, _, _, _ := s.localLoggingSnapshot(r.Context())
	eff := cfg.ToLoggingConfig("desktop")
	dir := eff.EffectiveDir()
	retentionDays := eff.RetentionDays
	if s.logging != nil {
		live := s.logging.EffectiveConfig()
		dir = live.Dir
		retentionDays = live.RetentionDays
	}
	if req.RetentionDays != nil {
		retentionDays = *req.RetentionDays
	}
	cleanRes, err := logging.CleanDir(dir, desktopManagedLogFileBases, retentionDays)
	if err != nil {
		s.writeError(w, 0, classifyDesktopLoggingError("清理历史日志归档失败", "dir", err, http.StatusInternalServerError))
		return
	}
	s.writeJSON(w, http.StatusOK, loggingCleanResponse{
		Dir:          dir,
		RemovedFiles: cleanRes.RemovedFiles,
		FreedBytes:   cleanRes.FreedBytes,
		Source:       "local",
	})
}

func (s *Server) isAllowedLogOpenDir(ctx context.Context, targetDir string) bool {
	candidates := []string{logging.DefaultDir()}
	if s.logging != nil {
		if eff := s.logging.EffectiveConfig().Dir; eff != "" {
			candidates = append(candidates, eff)
		}
	}
	if s.daemonConnected() {
		if st, err := s.service.LoggingState(ctx); err == nil {
			if st.EffectiveDir != "" {
				candidates = append(candidates, st.EffectiveDir)
			}
			if st.Config.Dir != "" {
				candidates = append(candidates, st.Config.Dir)
			}
		}
	}
	cfg, _, _, _, _ := s.localLoggingSnapshot(ctx)
	if cfg.Dir != "" {
		candidates = append(candidates, cfg.Dir)
	}
	if effDir := cfg.ToLoggingConfig("desktop").EffectiveDir(); effDir != "" {
		candidates = append(candidates, effDir)
	}
	for _, allowed := range candidates {
		if sameSettingsFilePath(targetDir, allowed) {
			return true
		}
	}
	return false
}

func (s *Server) currentEffectiveLogDir(ctx context.Context) string {
	if s.daemonConnected() {
		if st, err := s.service.LoggingState(ctx); err == nil && st.EffectiveDir != "" {
			return st.EffectiveDir
		}
	}
	if s.logging != nil {
		return s.logging.EffectiveConfig().Dir
	}
	cfg, _, _, _, _ := s.localLoggingSnapshot(ctx)
	return cfg.ToLoggingConfig("desktop").EffectiveDir()
}
