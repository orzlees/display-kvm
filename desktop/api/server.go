// Package api 提供桌面端统一的 /api/v1/* JSON REST API、SSE 事件推送及 SPA 静态资源回退，
// 不导入 Wails 原生宿主包，通过小接口与宿主解耦以便纯 Go 契约测试独立注入。
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/uiassets"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

// TokenHeader 是每次写操作必须携带的会话级防跨站令牌请求头，由 GET /api/v1/bootstrap 签发。
const TokenHeader = "X-DisplayKVM-Token"

const (
	defaultJSONMaxBytes         = 64 << 10
	documentJSONMaxBytes        = model.MaxMessageBytes
	defaultSSEHeartbeatInterval = 25 * time.Second
)

// HostBridge 抽象原生窗口宿主能力，避免 desktop/api 反向依赖 desktop/app/host。
type HostBridge interface {
	SetTheme(theme string) error
	EmitEvent(name string, payload any)
	StartDaemon(ctx context.Context) error
	StopDaemon(ctx context.Context) (alreadyStopped bool, err error)
}

// HotkeyStatusState 描述单条全局快捷键在当前操作系统上的实时注册状态。
type HotkeyStatusState string

const (
	HotkeyStatusActive      HotkeyStatusState = "active"
	HotkeyStatusConflict    HotkeyStatusState = "conflict"
	HotkeyStatusUnsupported HotkeyStatusState = "unsupported"
	HotkeyStatusDisabled    HotkeyStatusState = "disabled"
)

// HotkeyStatus 汇总单条快捷键配置及其系统级注册回执。
type HotkeyStatus struct {
	ID          string            `json:"id"`
	Accelerator string            `json:"accelerator"`
	Enabled     bool              `json:"enabled"`
	State       HotkeyStatusState `json:"state"`
	Reason      string            `json:"reason,omitempty"`
}

// HotkeyBridge 抽象全局快捷键管理器；无原生宿主时允许为 nil 并自动降级。
type HotkeyBridge interface {
	Statuses() []HotkeyStatus
	Sync(bindings []settings.HotkeyBinding) []HotkeyStatus
	Pause() error
	Resume() error
	Paused() bool
}

// DialogBridge 抽象跨平台原生文件选择/保存对话框；*host.StartupBridge 直接满足该契约。
type DialogBridge interface {
	PickFile(ctx context.Context, kind string) (path string, canceled bool, err error)
	SaveFile(ctx context.Context, suggestedPath string) (path string, canceled bool, err error)
}

// DirectoryDialogBridge 为可选原生目录选择能力；*host.StartupBridge 直接满足该契约。
type DirectoryDialogBridge interface {
	PickDirectory(ctx context.Context, initialDir string) (path string, canceled bool, err error)
}

// DirectoryOpener 为可选系统文件管理器打开目录能力；*host.StartupBridge 直接满足该契约。
type DirectoryOpener interface {
	OpenDirectory(ctx context.Context, dir string) error
}

// Options 配置统一桌面 API 服务器的所有可注入依赖。
type Options struct {
	Service         *app.Service
	Settings        startup.Backend
	Dialogs         DialogBridge
	Host            HostBridge
	Hotkeys         HotkeyBridge
	Logging         *logging.Manager
	HistoryStore    *settings.HistoryStore
	Assets          fs.FS
	BeforeCommitApp CommitHookFunc
	Update          *UpdateOptions
}

// ErrorResponse 是所有 /api/v1/* 错误响应的唯一 JSON 外壳，保持错误码、字段和诊断证据一致。
type ErrorResponse struct {
	Error      string                   `json:"error"`
	Code       model.ErrorCode          `json:"code"`
	Field      string                   `json:"field,omitempty"`
	Retryable  bool                     `json:"retryable,omitempty"`
	Diagnostic *presentation.Diagnostic `json:"diagnostic,omitempty"`
}

type apiError struct {
	status    int
	code      model.ErrorCode
	field     string
	key       string
	values    map[string]string
	message   string
	retryable bool
	cause     error
}

func (e *apiError) Error() string {
	if e.message != "" {
		return e.message
	}
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.key
}

func (e *apiError) Unwrap() error { return e.cause }

// Server 承载 /api/v1/* REST 路由、SSE 推送及前端 SPA 静态资源回退。
type Server struct {
	service         *app.Service
	language        *i18n.Manager
	host            HostBridge
	hotkeys         HotkeyBridge
	logging         *logging.Manager
	historyStore    *settings.HistoryStore
	historyExplicit bool
	historyMu       sync.Mutex
	historyInFlight bool
	assets          fs.FS
	token           string
	mux             *http.ServeMux

	commits     *commitPipeline
	displays    *displaysModule
	targets     *targetsModule
	rules       *rulesModule
	schedules   *schedulesModule
	diagnostics *diagnosticsModule
	settingsMod *settingsModule
	updateMod   *updateModule

	ctx    context.Context
	cancel context.CancelFunc

	sseMu                sync.Mutex
	clients              map[*sseClient]struct{}
	closed               bool
	sseHeartbeatInterval time.Duration
}

// NewServer 构造统一桌面 API 服务器并启动状态/语言变更广播。
func NewServer(opts Options) (*Server, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate api session token: %w", err)
	}
	assets := opts.Assets
	if assets == nil {
		var err error
		assets, err = uiassets.FS()
		if err != nil {
			return nil, fmt.Errorf("load ui assets: %w", err)
		}
	}
	var lang *i18n.Manager
	if opts.Service != nil {
		lang = opts.Service.Language()
	}
	if lang == nil {
		var err error
		lang, err = i18n.New("system", nil)
		if err != nil {
			return nil, fmt.Errorf("init fallback language manager: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	commits := newCommitPipeline(opts.Service)
	commits.beforeApply = opts.BeforeCommitApp

	historyStore := opts.HistoryStore
	historyExplicit := historyStore != nil
	if historyStore == nil {
		if store, storeErr := settings.NewHistoryStore(settings.HistoryStoreOptions{}); storeErr == nil {
			historyStore = store
		} else {
			slog.Warn("初始化默认配置改动历史仓库失败，离线历史快照将不可用", "error", storeErr)
		}
	}

	s := &Server{
		service:              opts.Service,
		language:             lang,
		host:                 opts.Host,
		hotkeys:              opts.Hotkeys,
		logging:              opts.Logging,
		historyStore:         historyStore,
		historyExplicit:      historyExplicit,
		assets:               assets,
		token:                hex.EncodeToString(raw[:]),
		mux:                  http.NewServeMux(),
		commits:              commits,
		displays:             newDisplaysModule(opts.Service, commits),
		targets:              newTargetsModule(opts.Service, commits),
		rules:                newRulesModule(opts.Service, commits),
		schedules:            newSchedulesModule(opts.Service, commits),
		diagnostics:          newDiagnosticsModule(opts.Service),
		ctx:                  ctx,
		cancel:               cancel,
		clients:              make(map[*sseClient]struct{}),
		sseHeartbeatInterval: defaultSSEHeartbeatInterval,
	}
	s.settingsMod = newSettingsModule(s, opts.Settings, opts.Dialogs)
	s.updateMod = newUpdateModule(s, opts.Update)
	s.registerRoutes()
	if s.service != nil {
		go s.watchChanges()
	}
	return s, nil
}

// Token 返回本服务器实例签发的 X-DisplayKVM-Token，供契约测试和启动引导使用。
func (s *Server) Token() string { return s.token }

// Close 停止后台变更监听并关闭所有活跃 SSE 连接。
func (s *Server) Close() {
	s.cancel()
	if s.updateMod != nil {
		s.updateMod.Close()
	}
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for c := range s.clients {
		delete(s.clients, c)
		close(c.ch)
	}
}

func (s *Server) registerRoutes() {
	// Bootstrap 与 SSE 事件流
	s.mux.HandleFunc("GET /api/v1/bootstrap", s.handleBootstrap)
	s.mux.HandleFunc("GET /api/v1/events", s.handleEvents)

	// 工作台 / 概览
	s.registerWorkbenchRoutes()
	// 显示器、校准、试切与通用 VCP
	s.registerDisplayRoutes()
	// 屏组、目标主机与 5 秒安全预览
	s.registerTargetRoutes()
	// 自动化事件/状态规则
	s.registerRuleRoutes()
	// 定时日程
	s.registerScheduleRoutes()
	// 全局快捷键
	s.registerHotkeyRoutes()
	// 诊断中心与脱敏导出
	s.registerDiagnosticRoutes()
	// 设置、外观主题、自启、档案管理与独立运行时路径
	s.registerSettingsRoutes()
	// 日志策略管理、原生目录选择/打开与受控归档清理（不提供应用内实时日志查看器）
	s.registerLoggingRoutes()
	// 配置改动历史列表、保存步数配置、一键撤销与按快照 ID 原子回退
	s.registerHistoryRoutes()
	// 自动更新状态、策略配置、手动检查/暂存与协调重启
	s.registerUpdateRoutes()
}

// ServeHTTP 统一执行同源校验、写操作 CSRF 令牌门禁、/api/v1/* 分发与 SPA 回退。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Cache-Control", "no-store")
		// 所有 /api/* 请求（含 GET /bootstrap 与 GET /events）统一先经过同源校验，防止跨源页面读取引导令牌或占用 SSE 流。
		if !sameOrigin(r) {
			slog.Warn("拒绝跨源桌面 API 请求",
				"method", r.Method,
				"path", r.URL.Path,
				"host", r.Host,
			)
			s.writeError(w, http.StatusForbidden, &apiError{
				status:  http.StatusForbidden,
				code:    model.CodePermissionDenied,
				key:     "settings.error.origin",
				message: "请求来源不受信任，已拒绝访问",
			})
			return
		}
		if isMutatingMethod(r.Method) {
			// 所有写操作在同源门禁之外还必须校验会话令牌，避免本机其他网页触发硬件切换、配置落盘、热键变更或原生文件框。
			if !s.validToken(r.Header.Get(TokenHeader)) {
				// 严禁在日志中记录请求携带或服务端签发的明文会话令牌。
				slog.Warn("拒绝缺少或无效会话令牌的桌面 API 写请求",
					"method", r.Method,
					"path", r.URL.Path,
					"token_present", r.Header.Get(TokenHeader) != "",
				)
				s.writeError(w, http.StatusForbidden, &apiError{
					status:  http.StatusForbidden,
					code:    model.CodeAuthenticationFailed,
					message: "缺少或无效的 X-DisplayKVM-Token 会话令牌",
				})
				return
			}
		}
		// 仅用 mux.Handler 检测路由是否存在；必须调用 s.mux.ServeHTTP 才会注入 Go 1.22+ 路径参数 r.PathValue。
		if _, pattern := s.mux.Handler(r); pattern == "" {
			s.writeError(w, http.StatusNotFound, &apiError{
				status:  http.StatusNotFound,
				code:    model.CodeNotFound,
				message: "API 路由不存在",
			})
			return
		}
		s.mux.ServeHTTP(w, r)
		return
	}
	// /wails/* 由 Wails 框架原生拦截托管；若透传到本处理器则直接返回 404，绝不回退到 index.html。
	if strings.HasPrefix(r.URL.Path, "/wails/") || r.URL.Path == "/wails" {
		http.NotFound(w, r)
		return
	}
	s.serveSPA(w, r)
}

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleaned != "" && cleaned != "." {
		if info, err := fs.Stat(s.assets, cleaned); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleaned, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if cleaned == "index.html" {
				w.Header().Set("Cache-Control", "no-store")
			}
			s.serveAssetFile(w, r, cleaned)
			return
		}
	}
	// 非静态资源的 GET 路径统一回退至 index.html 以支持 React Router 客户端路由。
	w.Header().Set("Cache-Control", "no-store")
	s.serveAssetFile(w, r, "index.html")
}

func (s *Server) serveAssetFile(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else if name == "index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(data); err != nil {
		slog.Debug("写入桌面静态资源响应失败", "asset", name, "error", err)
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (s *Server) validToken(provided string) bool {
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) == 1
}

// sameOrigin 严格沿用桌面原生同源语义：
//  1. 拒绝 Sec-Fetch-Site: cross-site；
//  2. macOS Wails v3 资源在进入 Handler 前清空 URL.Scheme/URL.Host 并保留 Host=localhost（或 Windows wails.localhost），
//     仅对该规范化形态且无端口的原生主机允许 wails:// 来源；
//  3. HTTP/HTTPS（含 http://wails.localhost、http://localhost:port、http://127.0.0.1:port）要求 Origin/Referer 与 Request.Host 精确同源；
//  4. 非浏览器直连契约测试允许空 Origin 与空 Referer（仍由 X-DisplayKVM-Token 保护）。
func sameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	scheme := r.URL.Scheme
	native := scheme == "" && r.URL.Host == "" && r.TLS == nil &&
		(strings.EqualFold(r.Host, "localhost") || strings.EqualFold(r.Host, "wails.localhost"))
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	if !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return false
	}
	chosen := false
	for _, header := range []string{"Origin", "Referer"} {
		if raw := r.Header.Get(header); raw != "" {
			origin, err := url.Parse(raw)
			if err != nil || origin.Host == "" || origin.User != nil || !strings.EqualFold(origin.Host, r.Host) {
				return false
			}
			if !chosen && native && strings.EqualFold(origin.Scheme, "wails") &&
				(strings.EqualFold(origin.Host, "localhost") || strings.EqualFold(origin.Host, "wails.localhost")) {
				scheme = "wails"
			}
			chosen = true
			// Origin 与 Referer 同时存在时必须协议一致，防止混用 HTTP 与 wails 原生来源。
			if !strings.EqualFold(origin.Scheme, scheme) {
				return false
			}
		}
	}
	return true
}

func (s *Server) catalog() i18n.Catalog {
	return s.language.Snapshot()
}

func (s *Server) dialogBridge() DialogBridge {
	if s.settingsMod == nil {
		return nil
	}
	return s.settingsMod.dialogs
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Warn("写入桌面 API JSON 响应失败", "status", status, "error", err)
	}
}

func (s *Server) applyAPIErrorFields(ae *apiError, status *int, resp *ErrorResponse) {
	if ae.status != 0 {
		*status = ae.status
	}
	if ae.code != "" {
		resp.Code = ae.code
	}
	resp.Field = ae.field
	resp.Retryable = ae.retryable
	if ae.key != "" {
		text := s.catalog().Text(ae.key, ae.values)
		if text != ae.key {
			resp.Error = text
		}
	}
	if resp.Error == "" {
		resp.Error = ae.message
	}
	if ae.cause != nil {
		resp.Diagnostic = presentation.DiagnosticFromError(ae.cause)
		var me *model.Error
		if errors.As(ae.cause, &me) && me != nil {
			if resp.Field == "" {
				resp.Field = me.Field
			}
			resp.Retryable = resp.Retryable || me.Retryable
		}
	}
}

func (s *Server) applyModelErrorFields(me *model.Error, resp *ErrorResponse) {
	if resp.Code == "" || resp.Code == model.CodeInternal {
		resp.Code = me.Code
	}
	if resp.Field == "" {
		resp.Field = me.Field
	}
	resp.Retryable = resp.Retryable || me.Retryable
	if resp.Error == "" {
		msg := presentation.MessageForError(me)
		translated := s.catalog().Text(msg.Key, msg.Values)
		if translated != msg.Key {
			resp.Error = translated
		} else {
			resp.Error = me.Message
		}
	}
}

func (s *Server) writeError(w http.ResponseWriter, fallbackStatus int, err error) {
	if err == nil {
		return
	}
	status := fallbackStatus
	resp := ErrorResponse{
		Code:       model.CodeOf(err),
		Diagnostic: presentation.DiagnosticFromError(err),
	}
	var ae *apiError
	if errors.As(err, &ae) && ae != nil {
		s.applyAPIErrorFields(ae, &status, &resp)
	}
	var me *model.Error
	if errors.As(err, &me) && me != nil {
		s.applyModelErrorFields(me, &resp)
	}
	if resp.Error == "" {
		resp.Error = err.Error()
	}
	if resp.Code == "" {
		resp.Code = model.CodeInternal
	}
	if errors.Is(err, app.ErrBusy) {
		resp.Code = model.CodeBackendUnavailable
		resp.Retryable = true
		status = http.StatusConflict
	} else if status == 0 || (status >= http.StatusInternalServerError && ae == nil && me != nil && me.Code != model.CodeInternal && me.Code != model.CodeIO && me.Code != model.CodeCanceled) {
		// 仅在未指定兜底状态，或调用方传入兜底 5xx 但底层为非 CodeInternal/CodeIO/CodeCanceled 的结构化模型错误时，
		// 由 statusForError 还原精确状态码（防止压扁客户端 4xx 或把 CodeIO 503 反向劣化为 500）。
		status = statusForError(err)
	}
	if status >= http.StatusInternalServerError {
		slog.Error("桌面 API 请求失败", "status", status, "code", resp.Code, "field", resp.Field, "error", err)
	} else {
		slog.Debug("桌面 API 返回错误响应", "status", status, "code", resp.Code, "field", resp.Field, "message", resp.Error)
	}
	s.writeJSON(w, status, resp)
}

func statusForError(err error) int {
	var ae *apiError
	if errors.As(err, &ae) && ae != nil && ae.status != 0 {
		return ae.status
	}
	if errors.Is(err, app.ErrBusy) {
		return http.StatusConflict
	}
	var me *model.Error
	if errors.As(err, &me) && me != nil && me.Code == model.CodeBackendUnavailable && me.Retryable {
		return http.StatusConflict
	}
	switch model.CodeOf(err) {
	case model.CodeInvalidRequest, model.CodeInvalidConfig, model.CodeUnsupportedVersion, model.CodeUnsupportedProtocol:
		return http.StatusBadRequest
	case model.CodeAuthenticationFailed, model.CodePermissionDenied:
		return http.StatusForbidden
	case model.CodeNotFound:
		return http.StatusNotFound
	case model.CodeIdentityAmbiguous:
		return http.StatusConflict
	case model.CodeMessageTooLarge:
		return http.StatusRequestEntityTooLarge
	case model.CodeUnsupportedOperation:
		return http.StatusNotImplemented
	case model.CodeTimeout:
		return http.StatusGatewayTimeout
	case model.CodeDaemonUnavailable, model.CodeBackendUnavailable, model.CodeUnreachable, model.CodeTransport:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// decodeJSON 严格解码请求体：先限制最大字节数，开启 DisallowUnknownFields，并拒绝尾随垃圾数据。
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if maxBytes <= 0 {
		maxBytes = defaultJSONMaxBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeError(w, http.StatusRequestEntityTooLarge, &apiError{
				status:  http.StatusRequestEntityTooLarge,
				code:    model.CodeMessageTooLarge,
				message: "请求体超过大小限制",
				cause:   err,
			})
			return false
		}
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			message: "JSON 请求格式无效或包含未声明字段",
			cause:   err,
		})
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			message: "请求体包含多余 JSON 数据",
		})
		return false
	}
	return true
}

// decodeOptionalJSON 允许空请求体（如无参 POST 操作），但若提供了正文则仍严格拒绝未知字段。
func (s *Server) decodeOptionalJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if r.Body == nil {
		return true
	}
	if maxBytes <= 0 {
		maxBytes = defaultJSONMaxBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeError(w, http.StatusRequestEntityTooLarge, &apiError{
				status:  http.StatusRequestEntityTooLarge,
				code:    model.CodeMessageTooLarge,
				message: "请求体超过大小限制",
				cause:   err,
			})
			return false
		}
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			message: "JSON 请求格式无效或包含未声明字段",
			cause:   err,
		})
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			message: "请求体包含多余 JSON 数据",
		})
		return false
	}
	return true
}

type bootstrapResponse struct {
	Token     string            `json:"token"`
	Platform  string            `json:"platform"`
	Theme     string            `json:"theme"`
	Language  languageInfo      `json:"language"`
	I18n      i18n.Catalog      `json:"i18n"`
	Daemon    daemonStatus      `json:"daemon"`
	Workbench workbenchResponse `json:"workbench"`
	Hotkeys   []HotkeyStatus    `json:"hotkeys"`
}

type languageInfo struct {
	Preference string   `json:"preference"`
	Locale     string   `json:"locale"`
	Revision   uint64   `json:"revision"`
	Supported  []string `json:"supported"`
}

type daemonStatus struct {
	Connected  bool                     `json:"connected"`
	Connecting bool                     `json:"connecting"`
	Busy       bool                     `json:"busy"`
	Message    string                   `json:"message"`
	Diagnostic *presentation.Diagnostic `json:"diagnostic,omitempty"`
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	cat := s.catalog()
	wb := s.workbenchSnapshot()
	theme := wb.View.Appearance
	if theme == "" {
		theme = "system"
	}
	// 若设置文档已配置非默认显式主题且服务仍为默认 system，以持久化主题为准同步外观，避免默认 system 重复触发广播与快照重算。
	if docTheme := s.settingsMod.currentTheme(r.Context()); docTheme != "" && theme == "system" && docTheme != theme {
		theme = docTheme
		if s.service != nil {
			if err := s.service.SetAppearance(theme); err != nil {
				slog.Warn("引导同步持久化主题至共享服务失败", "theme", theme, "error", err)
			} else {
				wb = s.workbenchSnapshot()
			}
		}
	}
	hotkeys := s.currentHotkeyStatuses()
	s.writeJSON(w, http.StatusOK, bootstrapResponse{
		Token:    s.token,
		Platform: runtime.GOOS,
		Theme:    theme,
		Language: languageInfo{
			Preference: cat.Preference,
			Locale:     cat.Locale,
			Revision:   cat.Revision,
			Supported:  []string{"system", "zh-CN", "en"},
		},
		I18n: cat,
		Daemon: daemonStatus{
			Connected:  wb.View.Connected,
			Connecting: wb.View.Connecting,
			Busy:       wb.View.Busy,
			Message:    wb.View.ConnectionMessage,
			Diagnostic: wb.View.ConnectionDiagnostic,
		},
		Workbench: wb,
		Hotkeys:   hotkeys,
	})
}
