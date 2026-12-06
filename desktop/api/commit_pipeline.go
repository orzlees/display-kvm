package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/model"
)

// CommitHookMeta 描述即将应用提交的上下文信息，供保存前自动快照等扩展钩子使用。
type CommitHookMeta struct {
	Scope      string
	Action     model.ManagementAction
	Generation model.RuntimeGeneration
	CommitID   model.RequestID
}

// CommitHookFunc 是提交应用前的统一扩展钩子（在 Prepare 已被后台受理且即将发送 ApplyCommit 前触发）。
type CommitHookFunc func(ctx context.Context, meta CommitHookMeta) error

// commitPipeline 统一承载 displays / targets / rules / schedules 四类管理提交的
// Prepare -> Apply -> Settle(HotReload) -> CommitStatus 查询流水线，消除重复代码并为保存前钩子提供唯一入口。
type commitPipeline struct {
	service     *app.Service
	beforeApply CommitHookFunc
}

func newCommitPipeline(service *app.Service) *commitPipeline {
	return &commitPipeline{service: service}
}

type commitPrepareOptions struct {
	Scope             string
	Action            model.ManagementAction
	Generation        model.RuntimeGeneration
	CommitID          model.RequestID
	SessionID         string
	Confirmed         bool
	Data              json.RawMessage
	RequireAccepted   bool
	CheckResponseGen  bool
	ErrorStatus       int
	UnknownErrorMsg   string
	InvalidReceiptMsg string
	BeforeSend        func(commitID model.RequestID)
	Verify            func(resp model.ManagementResponse, commitID model.RequestID) error
}

type commitApplyOptions struct {
	Scope             string
	ExpectedKind      model.ManagementAction
	Generation        model.RuntimeGeneration
	CommitID          model.RequestID
	VerifyPrior       bool
	PriorConflictMsg  string
	ErrorStatus       int
	UnknownErrorMsg   string
	InvalidReceiptMsg string
	BeforeSend        func()
	Verify            func(resp model.ManagementResponse, commitID model.RequestID) error
}

type oneClickCommitOptions struct {
	Scope              string
	PrepareAction      model.ManagementAction
	Generation         model.RuntimeGeneration
	Data               json.RawMessage
	PrepareConfirmed   bool
	ApplyErrorStatus   int
	PrepareInvalidMsg  string
	ApplyInvalidMsg    string
	FailedFallbackMsg  string
	BeforePrepare      func(commitID model.RequestID)
	BeforeApply        func(commitID model.RequestID)
	VerifyPrepare      func(resp model.ManagementResponse, commitID model.RequestID) error
	VerifyApply        func(resp model.ManagementResponse, commitID model.RequestID) error
}

func (p *commitPipeline) prepare(ctx context.Context, opts commitPrepareOptions) (model.ManagementResponse, error) {
	if p.service == nil {
		return model.ManagementResponse{}, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		}
	}
	commitID := opts.CommitID
	if commitID == "" {
		var err error
		commitID, err = coreclient.NewCommitID(opts.Generation)
		if err != nil {
			return model.ManagementResponse{}, err
		}
	}
	req := model.ManagementRequest{
		Action:             opts.Action,
		ExpectedGeneration: opts.Generation,
		CommitID:           commitID,
		SessionID:          opts.SessionID,
		Confirmed:          opts.Confirmed,
		Data:               opts.Data,
	}
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	if opts.BeforeSend != nil {
		opts.BeforeSend(commitID)
	}
	resp, err := p.service.Management(ctx, req)
	if err != nil {
		slog.Warn("管理提交预备请求失败",
			"scope", opts.Scope,
			"action", opts.Action,
			"commit_id", commitID,
			"generation", opts.Generation,
			"error", err,
		)
		if opts.UnknownErrorMsg != "" {
			status := opts.ErrorStatus
			if status == 0 {
				status = http.StatusServiceUnavailable
			}
			return model.ManagementResponse{}, &apiError{
				status:  status,
				code:    model.CodeOf(err),
				message: opts.UnknownErrorMsg,
				cause:   err,
			}
		}
		return model.ManagementResponse{}, err
	}
	if opts.CheckResponseGen && opts.Generation != "" && resp.Generation != opts.Generation {
		return model.ManagementResponse{}, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "generation",
			message: "后台运行代已变化，请刷新后重试",
		}
	}
	if opts.Verify != nil {
		if err := opts.Verify(resp, commitID); err != nil {
			return model.ManagementResponse{}, err
		}
	} else {
		if resp.Commit == nil || resp.Commit.ID != commitID ||
			(opts.Action != "" && resp.Commit.Kind != "" && resp.Commit.Kind != opts.Action) ||
			(opts.RequireAccepted && resp.Commit.Phase != model.CommitAccepted) ||
			(opts.Generation != "" && resp.Commit.PreparedGeneration != "" && resp.Commit.PreparedGeneration != opts.Generation) {
			msg := opts.InvalidReceiptMsg
			if msg == "" {
				msg = "后台未返回有效的预备提交回执"
			}
			slog.Warn("后台预备提交回执校验失败",
				"scope", opts.Scope,
				"action", opts.Action,
				"commit_id", commitID,
				"generation", opts.Generation,
			)
			return model.ManagementResponse{}, &apiError{
				status:  http.StatusBadGateway,
				code:    model.CodeInvalidRequest,
				message: msg,
			}
		}
	}
	slog.Debug("管理提交预备已受理",
		"scope", opts.Scope,
		"action", opts.Action,
		"commit_id", commitID,
		"generation", opts.Generation,
	)
	return resp, nil
}

func (p *commitPipeline) apply(ctx context.Context, opts commitApplyOptions) (model.ManagementResponse, bool, error) {
	if p.service == nil {
		return model.ManagementResponse{}, false, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		}
	}
	applyReq := model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: opts.Generation,
		CommitID:           opts.CommitID,
		Confirmed:          true,
	}
	if err := applyReq.Validate(); err != nil {
		return model.ManagementResponse{}, false, err
	}
	if opts.VerifyPrior {
		prior, err := p.service.Management(ctx, model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: opts.CommitID,
		})
		if err != nil {
			slog.Warn("应用提交前核验原提交状态失败",
				"scope", opts.Scope,
				"commit_id", opts.CommitID,
				"error", err,
			)
			if opts.ErrorStatus != 0 {
				return model.ManagementResponse{}, false, &apiError{
					status:  opts.ErrorStatus,
					code:    model.CodeOf(err),
					message: err.Error(),
					cause:   err,
				}
			}
			return model.ManagementResponse{}, false, err
		}
		if opts.Verify != nil {
			if err := opts.Verify(prior, opts.CommitID); err != nil {
				return model.ManagementResponse{}, false, err
			}
		} else if prior.Commit == nil || prior.Commit.ID != opts.CommitID ||
			(opts.ExpectedKind != "" && prior.Commit.Kind != opts.ExpectedKind) {
			msg := opts.InvalidReceiptMsg
			if msg == "" {
				msg = "后台未返回匹配的提交回执"
			}
			return model.ManagementResponse{}, false, &apiError{
				status:  http.StatusBadGateway,
				code:    model.CodeInvalidRequest,
				message: msg,
			}
		}
		if prior.Generation != opts.Generation ||
			(prior.Commit.PreparedGeneration != "" && prior.Commit.PreparedGeneration != opts.Generation) ||
			prior.Commit.Phase != model.CommitAccepted {
			msg := opts.PriorConflictMsg
			if msg == "" {
				msg = "预备提交状态或运行代已变化，不能重复应用"
			}
			return model.ManagementResponse{}, false, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeInvalidRequest,
				message: msg,
			}
		}
	}
	if p.beforeApply != nil {
		if err := p.beforeApply(ctx, CommitHookMeta{
			Scope:      opts.Scope,
			Action:     opts.ExpectedKind,
			Generation: opts.Generation,
			CommitID:   opts.CommitID,
		}); err != nil {
			slog.Warn("提交应用前钩子执行失败，已中止应用",
				"scope", opts.Scope,
				"commit_id", opts.CommitID,
				"error", err,
			)
			return model.ManagementResponse{}, false, err
		}
	}
	if opts.BeforeSend != nil {
		opts.BeforeSend()
	}

	resp, err := p.service.Management(ctx, applyReq)
	if err != nil {
		slog.Warn("管理提交应用请求失败",
			"scope", opts.Scope,
			"commit_id", opts.CommitID,
			"generation", opts.Generation,
			"error", err,
		)
		if opts.UnknownErrorMsg != "" {
			status := opts.ErrorStatus
			if status == 0 {
				status = http.StatusServiceUnavailable
			}
			return model.ManagementResponse{}, false, &apiError{
				status:  status,
				code:    model.CodeOf(err),
				message: opts.UnknownErrorMsg,
				cause:   err,
			}
		}
		if opts.ErrorStatus != 0 {
			return model.ManagementResponse{}, false, &apiError{
				status:  opts.ErrorStatus,
				code:    model.CodeOf(err),
				message: err.Error(),
				cause:   err,
			}
		}
		return model.ManagementResponse{}, false, err
	}
	if opts.Verify != nil {
		if err := opts.Verify(resp, opts.CommitID); err != nil {
			return model.ManagementResponse{}, false, err
		}
	} else if resp.Commit == nil || resp.Commit.ID != opts.CommitID ||
		(opts.ExpectedKind != "" && resp.Commit.Kind != opts.ExpectedKind) {
		msg := opts.InvalidReceiptMsg
		if msg == "" {
			msg = "后台未返回匹配的提交回执"
		}
		return model.ManagementResponse{}, false, &apiError{
			status:  http.StatusBadGateway,
			code:    model.CodeInvalidRequest,
			message: msg,
		}
	}

	settled, synced := settleHotReloadCommit(ctx, p.service, opts.CommitID, resp)
	if opts.Verify != nil {
		if err := opts.Verify(settled, opts.CommitID); err == nil {
			resp = settled
		}
	} else if settled.Commit != nil && settled.Commit.ID == opts.CommitID &&
		(opts.ExpectedKind == "" || settled.Commit.Kind == opts.ExpectedKind) {
		resp = settled
	}
	if synced {
		if gen := p.service.ManagementGeneration(); gen != "" {
			resp.Generation = gen
		}
	}
	if resp.Commit != nil && resp.Commit.Phase == model.CommitFailed {
		slog.Warn("管理提交应用结果为失败",
			"scope", opts.Scope,
			"commit_id", opts.CommitID,
			"generation", opts.Generation,
			"error", resp.Commit.Error,
		)
	} else {
		slog.Info("管理提交已应用",
			"scope", opts.Scope,
			"commit_id", opts.CommitID,
			"generation", resp.Generation,
			"synced", synced,
		)
	}
	return resp, synced, nil
}

func (p *commitPipeline) executeOneClick(ctx context.Context, opts oneClickCommitOptions) (model.ManagementResponse, bool, error) {
	prepResp, err := p.prepare(ctx, commitPrepareOptions{
		Scope:             opts.Scope,
		Action:            opts.PrepareAction,
		Generation:        opts.Generation,
		Confirmed:         opts.PrepareConfirmed,
		Data:              opts.Data,
		RequireAccepted:   true,
		InvalidReceiptMsg: opts.PrepareInvalidMsg,
		BeforeSend:        opts.BeforePrepare,
		Verify:            opts.VerifyPrepare,
	})
	if err != nil {
		return model.ManagementResponse{}, false, err
	}
	if prepResp.Commit == nil || prepResp.Commit.Phase != model.CommitAccepted {
		msg := opts.PrepareInvalidMsg
		if msg == "" {
			msg = "后台未返回有效的预备提交回执"
		}
		return model.ManagementResponse{}, false, &apiError{
			status:  http.StatusBadGateway,
			code:    model.CodeInvalidRequest,
			message: msg,
		}
	}
	commitID := prepResp.Commit.ID
	applyResp, synced, err := p.apply(ctx, commitApplyOptions{
		Scope:             opts.Scope,
		ExpectedKind:      opts.PrepareAction,
		Generation:        opts.Generation,
		CommitID:          commitID,
		ErrorStatus:       opts.ApplyErrorStatus,
		InvalidReceiptMsg: opts.ApplyInvalidMsg,
		BeforeSend: func() {
			if opts.BeforeApply != nil {
				opts.BeforeApply(commitID)
			}
		},
		Verify: opts.VerifyApply,
	})
	if err != nil {
		return model.ManagementResponse{}, false, err
	}
	if applyResp.Commit != nil && applyResp.Commit.Phase == model.CommitFailed {
		if applyResp.Commit.Error != nil {
			return applyResp, synced, applyResp.Commit.Error
		}
		msg := opts.FailedFallbackMsg
		if msg == "" {
			msg = "配置保存未生效"
		}
		return applyResp, synced, &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: msg,
		}
	}
	return applyResp, synced, nil
}

func (p *commitPipeline) query(
	ctx context.Context,
	scope string,
	commitID model.RequestID,
	expectedKind model.ManagementAction,
	mismatchMsg string,
	verify func(resp model.ManagementResponse, commitID model.RequestID) error,
) (model.ManagementResponse, error) {
	if p.service == nil {
		return model.ManagementResponse{}, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		}
	}
	if !p.service.Snapshot().Connected {
		if err := p.service.Reconnect(ctx); err != nil {
			slog.Warn("查询提交状态前重连后台失败",
				"scope", scope,
				"commit_id", commitID,
				"error", err,
			)
			return model.ManagementResponse{}, &apiError{
				status:  http.StatusServiceUnavailable,
				code:    model.CodeOf(err),
				message: err.Error(),
				cause:   err,
			}
		}
	}
	req := model.ManagementRequest{
		Action:   model.ManagementCommitStatus,
		CommitID: commitID,
	}
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	resp, err := p.service.Management(ctx, req)
	if err != nil {
		slog.Warn("查询管理提交状态失败",
			"scope", scope,
			"commit_id", commitID,
			"error", err,
		)
		return model.ManagementResponse{}, err
	}
	if verify != nil {
		if err := verify(resp, commitID); err != nil {
			return model.ManagementResponse{}, err
		}
		return resp, nil
	}
	if resp.Commit == nil || resp.Commit.ID != commitID ||
		(expectedKind != "" && resp.Commit.Kind != expectedKind) {
		msg := mismatchMsg
		if msg == "" {
			msg = "后台未返回匹配的提交状态"
		}
		return model.ManagementResponse{}, &apiError{
			status:  http.StatusBadGateway,
			code:    model.CodeInvalidRequest,
			message: msg,
		}
	}
	return resp, nil
}

// settleHotReloadCommit 在常驻后台模式下于 ApplyCommit 成功受理后，沿用同一活连接
// 有界只读轮询 ManagementCommitStatus（常驻后台的 reloadDone 屏障通常使首次查询即返回终态），
// 并在确认 CommitApplied 后执行只读 HotReloadSync，确保 HTTP Apply 响应即刻返回 applied 与新运行代，
// 且全程不闪烁断连、绝不重放任何写提交。若查询遇错或超时则安全保留当前已知回执，交由前端有界兜底。
func settleHotReloadCommit(
	ctx context.Context,
	service *app.Service,
	commitID model.RequestID,
	initial model.ManagementResponse,
) (model.ManagementResponse, bool) {
	current := initial
	if service == nil || !service.Snapshot().Connected {
		return current, false
	}
	pollDelays := [...]time.Duration{
		0,
		20 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		150 * time.Millisecond,
		250 * time.Millisecond,
	}
	for _, delay := range pollDelays {
		if current.Commit != nil && (current.Commit.Phase == model.CommitApplied || current.Commit.Phase == model.CommitFailed) {
			break
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return current, false
			case <-timer.C:
			}
		}
		resp, err := service.Management(ctx, model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: commitID,
		})
		if err != nil {
			slog.Debug("热重载提交终态轮询中断，保留当前已知回执", "commit_id", commitID, "error", err)
			return current, false
		}
		if resp.Commit != nil && resp.Commit.ID == commitID {
			current = resp
		}
	}
	synced := false
	if current.Commit != nil && current.Commit.Phase == model.CommitApplied {
		if err := service.HotReloadSync(ctx); err == nil {
			synced = true
		} else {
			slog.Warn("热重载提交生效后刷新桌面快照失败", "commit_id", commitID, "error", err)
		}
	}
	return current, synced
}
