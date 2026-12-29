package app

import (
	"context"
	"encoding/json"
	"time"

	appclient "github.com/orzlee/displayKvm/desktop/app/client"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/model"
)

const statelessUpdateIPCTimeout = 3 * time.Second

// UpdateGet 通过无状态短连接直连 displaykvmd 查询更新状态与重启忙态。
// 严禁接触 s.busy 或 s.messageError，避免与工作台切屏或配置提交互斥。
func (s *Service) UpdateGet(ctx context.Context, desktopInstallDir string) (model.ManagementUpdateStatusData, error) {
	req := model.ManagementUpdateGetRequest{DesktopInstallDir: desktopInstallDir}
	if err := req.Validate(); err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	var payload json.RawMessage
	if desktopInstallDir != "" {
		encoded, err := json.Marshal(req)
		if err != nil {
			return model.ManagementUpdateStatusData{}, err
		}
		payload = encoded
	}
	return s.callStatelessUpdateRPC(ctx, model.ManagementRequest{
		Action: model.ManagementUpdateGet,
		Data:   payload,
	})
}

// UpdateTrigger 通过无状态短连接向 displaykvmd 发送异步非阻塞更新检查/暂存触发请求。
// 严禁接触 s.busy 或 s.messageError，避免阻塞桌面切屏或改写用户操作提示。
func (s *Service) UpdateTrigger(ctx context.Context, req model.ManagementUpdateTriggerRequest) (model.ManagementUpdateStatusData, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	return s.callStatelessUpdateRPC(ctx, model.ManagementRequest{
		Action: model.ManagementUpdateTrigger,
		Data:   encoded,
	})
}

func (s *Service) callStatelessUpdateRPC(ctx context.Context, request model.ManagementRequest) (model.ManagementUpdateStatusData, error) {
	if err := request.Validate(); err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	s.mu.Lock()
	closed := s.closed
	connectFn := s.connect
	svcCtx := s.ctx
	s.mu.Unlock()
	if closed {
		return model.ManagementUpdateStatusData{}, s.languageError("app.closed", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bounded, cancel := context.WithTimeout(ctx, statelessUpdateIPCTimeout)
	defer cancel()
	if svcCtx != nil {
		stop := context.AfterFunc(svcCtx, cancel)
		defer stop()
	}
	if err := bounded.Err(); err != nil {
		return model.ManagementUpdateStatusData{}, model.NewError(model.CodeCanceled, "更新状态请求已取消", err)
	}
	if connectFn == nil {
		connectFn = func() (Client, error) { return coreclient.Connect("") }
	}
	cli, err := connectFn()
	if err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	if cli == nil {
		return model.ManagementUpdateStatusData{}, model.NewError(model.CodeDaemonUnavailable, "无法连接后台更新接口", nil)
	}
	mc, ok := cli.(appclient.ManagementClient)
	if !ok {
		return model.ManagementUpdateStatusData{}, model.NewError(model.CodeUnsupportedOperation, "当前后台版本不支持更新管理协议", nil)
	}
	resp, err := mc.Management(bounded, request)
	if err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	if err := resp.Validate(); err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	var status model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &status); err != nil {
		return model.ManagementUpdateStatusData{}, model.NewError(model.CodeInvalidRequest, "后台更新状态响应格式无效", err)
	}
	if err := status.Validate(); err != nil {
		return model.ManagementUpdateStatusData{}, err
	}
	if status.TrustedKeyIDs == nil {
		status.TrustedKeyIDs = []string{}
	}
	return status, nil
}

// IsDaemonBusyForColdStart 供桌面端冷启动早入口轻量探测在线 displaykvmd 是否处于不可打断忙态。
func IsDaemonBusyForColdStart() bool {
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
	var status model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &status); err != nil {
		return false
	}
	return status.BusyForRestart
}
