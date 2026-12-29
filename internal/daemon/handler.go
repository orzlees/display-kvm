package daemon

import (
	"context"
	"errors"
	"log/slog"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

// Drain只排空已受理响应，不取消业务context或关闭连接。准入与响应登记共用mu，
// 归零通道也在该锁下关闭，避免WaitGroup在等待期间漏接新登记的取消操作。
// 成功后门禁保持到Run关闭；失败则恢复旧轮次，调用方不能继续保存或另建队列。
func (d *Daemon) Drain(ctx context.Context) error {
	d.mu.Lock()
	if d.life == nil || d.life.Err() != nil || d.draining {
		d.mu.Unlock()
		return model.NewError(model.CodeBackendUnavailable, "后台未运行、已停止或正在排空", nil)
	}
	batch := &responseDrain{done: make(chan struct{})}
	d.draining, d.drain = true, batch
	if d.responses+d.automationInFlight == 0 {
		batch.closed = true
		close(batch.done)
	}
	d.mu.Unlock()
	select {
	case <-batch.done:
	case <-ctx.Done():
	}
	d.mu.Lock()
	err := errors.Join(batch.err, ctx.Err())
	d.drain = nil
	if err != nil {
		d.draining = false
		slog.Warn("守护进程排空在途响应失败", "error", ipc.PublicError(err))
	} else {
		slog.Debug("守护进程已完成在途响应排空")
	}
	d.mu.Unlock()
	return err
}

func (d *Daemon) responseComplete(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.responses--
	if d.drain != nil {
		d.drain.err = errors.Join(d.drain.err, err)
		if !d.drain.closed && d.responses+d.automationInFlight == 0 {
			d.drain.closed = true
			close(d.drain.done)
		}
	}
}

func validateRequestPayload(request model.Request) error {
	if request.Operation != model.OperationManagement && request.Management != nil {
		return model.NewError(model.CodeInvalidRequest, "其他操作不能包含管理负载", nil)
	}
	switch request.Operation {
	case model.OperationSwitch:
		if request.Switch == nil || request.Event != nil {
			return model.NewError(model.CodeInvalidRequest, "切换负载必须存在且不能包含其他操作负载", nil)
		}
		if request.ID != "" && request.Switch.ID != request.ID {
			return model.NewError(model.CodeInvalidRequest, "切换负载关联ID与请求不一致", nil)
		}
		return request.Switch.Validate()
	case model.OperationEnumerate, model.OperationEventCapabilities, model.OperationManagementCapabilities:
		if request.Switch != nil || request.Event != nil {
			return model.NewError(model.CodeInvalidRequest, "只读操作不接受其他负载", nil)
		}
	case model.OperationEmitEvent:
		if request.Event == nil || request.Switch != nil {
			return model.NewError(model.CodeInvalidRequest, "事件负载必须存在且不能包含其他操作负载", nil)
		}
	case model.OperationManagement:
		if request.Management == nil || request.Switch != nil || request.Event != nil {
			return model.NewError(model.CodeInvalidRequest, "管理操作需要独占管理负载", nil)
		}
		return request.Management.Validate()
	default:
		return model.NewError(model.CodeUnsupportedOperation, "不支持的后台操作", nil)
	}
	return nil
}

func (d *Daemon) admitRequestLocked(request model.Request) (tracked bool, rejected bool) {
	tracked = true
	if !d.draining {
		return tracked, false
	}
	// 新查询不延长排空；Stop只取消已有试切，必须仍计入屏障，否则可能在其
	// 响应尚未写出时换代。归零后不再接受Stop，保证关闭窗口不会重新长出写入者。
	switch {
	case request.Operation == model.OperationManagementCapabilities || request.Operation == model.OperationEventCapabilities:
		return false, false
	case request.Operation == model.OperationManagement && request.Management != nil &&
		(request.Management.Action == model.ManagementCommitStatus || request.Management.Action == model.ManagementUpdateGet):
		return false, false
	case request.Operation == model.OperationManagement && request.Management != nil && request.Management.Action == model.ManagementTrialStop && d.responses > 0:
		return true, false
	default:
		return false, true
	}
}

func (d *Daemon) handle(ctx context.Context, request model.Request) model.Response {
	response := model.Response{Version: model.ProtocolVersion, ID: request.ID, Operation: request.Operation}
	d.mu.Lock()
	tracked, rejected := d.admitRequestLocked(request)
	if rejected {
		d.mu.Unlock()
		slog.Warn("后台正在排空，拒绝新请求", "request_id", request.ID, "operation", request.Operation)
		response.Error = model.NewError(model.CodeBackendUnavailable, "后台正在排空已受理结果，未接受新操作", nil)
		return response
	}
	payloadErr := validateRequestPayload(request)
	if payloadErr == nil && tracked {
		d.responses++
		if !ipc.OnResponseComplete(ctx, d.responseComplete) {
			// 直接调用处理器没有网络帧；必须在同步返回时清理，不能留下永不触发的计数。
			defer d.responseComplete(nil)
		}
	}
	d.mu.Unlock()
	if payloadErr != nil {
		pubErr := ipc.PublicError(payloadErr)
		slog.Warn("守护进程拒绝非法请求负载",
			"request_id", request.ID,
			"operation", request.Operation,
			"code", pubErr.Code,
			"error", pubErr,
		)
		return model.Response{Version: model.ProtocolVersion, ID: request.ID, Operation: request.Operation, Error: pubErr}
	}
	slog.Debug("守护进程开始处理请求", "request_id", request.ID, "operation", request.Operation)
	if err := d.dispatchRequest(ctx, request, &response); err != nil {
		// 只有请求级拒绝进入外层 Error；switcher 队列已受理的逐屏失败始终保留在 SwitchResult 中。
		pubErr := ipc.PublicError(err)
		slog.Warn("守护进程处理请求返回错误",
			"request_id", request.ID,
			"operation", request.Operation,
			"code", pubErr.Code,
			"error", pubErr,
		)
		return model.Response{Version: model.ProtocolVersion, ID: request.ID, Operation: request.Operation, Error: pubErr}
	}
	return response
}

func (d *Daemon) dispatchRequest(ctx context.Context, request model.Request, response *model.Response) error {
	switch request.Operation {
	case model.OperationSwitch:
		result, err := d.queue.Switch(ctx, *request.Switch)
		if err != nil {
			return err
		}
		response.SwitchResult = &result
		logSwitchResult(request.ID, request.Switch.TargetID, result)
		return nil
	case model.OperationEnumerate:
		var err error
		response.Devices, err = d.queue.Enumerate(ctx)
		return err
	case model.OperationEventCapabilities:
		response.EventCapabilities = d.Capabilities()
		return nil
	case model.OperationManagementCapabilities:
		d.mu.Lock()
		available := d.management != nil
		d.mu.Unlock()
		if !available {
			return model.NewError(model.CodeUnsupportedOperation, "后台未接入管理能力", nil)
		}
		response.Accepted = true
		return nil
	case model.OperationManagement:
		d.mu.Lock()
		handler := d.management
		d.mu.Unlock()
		if handler == nil {
			return model.NewError(model.CodeUnsupportedOperation, "后台未接入管理能力", nil)
		}
		result, err := handler(ctx, *request.Management)
		if err != nil {
			return err
		}
		response.Management = &result
		return nil
	case model.OperationEmitEvent:
		err := d.emit(ctx, *request.Event)
		response.Accepted = err == nil
		return err
	default:
		return model.NewError(model.CodeUnsupportedOperation, "不支持的后台操作", nil)
	}
}

func logSwitchResult(requestID model.RequestID, targetID model.TargetID, result model.SwitchResult) {
	var confirmed, sent, failed, unknown int
	for _, display := range result.Displays {
		switch display.State {
		case model.StateConfirmed:
			confirmed++
		case model.StateSent:
			sent++
		case model.StateFailed:
			failed++
		default:
			unknown++
		}
	}
	attrs := []any{
		"request_id", requestID,
		"target_id", targetID,
		"displays", len(result.Displays),
		"confirmed", confirmed,
		"sent", sent,
		"failed", failed,
		"unknown", unknown,
	}
	if failed > 0 || unknown > 0 {
		slog.Warn("切屏请求执行完成但存在失败或未知屏幕", attrs...)
		return
	}
	slog.Info("切屏请求执行完成", attrs...)
}
