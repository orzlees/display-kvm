package cli

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type previewData struct {
	Generation model.RuntimeGeneration   `json:"generation"`
	Session    *model.CalibrationSession `json:"session,omitempty"`
	Status     *model.InputPreviewStatus `json:"status,omitempty"`
	Note       string                    `json:"note"`
}

func (r *runner) preview(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "preview", failure(usageError("command", "预览必须指定start或status；使用help查看用法"))
	}
	command := "preview " + args[0]
	switch args[0] {
	case "start":
		return command, r.startPreview(ctx, args[1:])
	case "status":
		return command, r.previewStatus(ctx, args[1:])
	default:
		return command, failure(usageError("command", "未知预览命令；只允许start或status"))
	}
}

func (r *runner) startPreview(ctx context.Context, args []string) outcome {
	fs := r.flags("preview start")
	target := fs.String("target", "", "已保存的目标ID")
	group := fs.String("group", "", "分组ID，与--display互斥")
	timeout := fs.Int64("timeout-ms", 0, "操作超时，0使用统一默认值")
	var displays repeated
	fs.Var(&displays, "display", "显示器ID，可重复选择不同屏")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	request := model.SwitchRequest{
		ID:            "cli-validation",
		TargetID:      model.TargetID(*target),
		GroupID:       model.GroupID(*group),
		TimeoutMillis: *timeout,
	}
	for _, display := range displays {
		request.DisplayIDs = append(request.DisplayIDs, model.DisplayID(display))
	}
	if err := request.Validate(); err != nil {
		return failure(err)
	}
	id, err := r.opts.NewID()
	if err != nil {
		return failure(err)
	}
	request.ID = model.RequestID(id)
	if err := request.Validate(); err != nil {
		return failure(err)
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	snapshot, err := managementSnapshot(ctx, c)
	if err != nil {
		return failure(err)
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Snapshot.Configuration))
	if err != nil {
		return failure(err)
	}
	// 仅允许对已保存目标映射发起预览，发送前按后台快照配置完成选择器预检。
	if _, err := projectSelection(cfg, request); err != nil {
		return failure(err)
	}
	payload, err := json.Marshal(model.ManagementPreviewStartData{Request: request})
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "无法编码预览请求", err))
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementPreviewStart,
		ExpectedGeneration: snapshot.Generation,
		Data:               payload,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != snapshot.Generation || response.Session == nil || response.Session.Kind != "input_preview" {
		return failure(model.NewError(model.CodeTransport, "后台未返回当前运行代的有效预览会话", nil))
	}
	var status model.InputPreviewStatus
	if err := model.DecodeJSON(response.Data, &status); err != nil {
		return failure(model.NewError(model.CodeTransport, "预览状态载荷无效", err))
	}
	return outcome{data: previewData{
		Generation: response.Generation,
		Session:    response.Session,
		Status:     &status,
		Note:       "已由后台发起限时预览并持有自动恢复责任；断开客户端不会取消恢复，请使用preview status查询进度",
	}}
}

func (r *runner) previewStatus(ctx context.Context, args []string) outcome {
	fs := r.flags("preview status")
	generation := fs.String("generation", "", "预览所属运行代，省略时自动读取当前运行代")
	sessionID := fs.String("session", "", "预览会话ID，省略时查询当前运行代最近一次预览")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	if *sessionID != "" && !model.ValidID(*sessionID) {
		return failure(usageError("session", "预览会话ID无效"))
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, _, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementPreviewStatus,
		ExpectedGeneration: gen,
		SessionID:          *sessionID,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "预览状态响应运行代与请求不符", nil))
	}
	if response.Session == nil && len(response.Data) == 0 {
		return outcome{data: previewData{
			Generation: response.Generation,
			Note:       "当前运行代暂无输入预览会话",
		}}
	}
	if response.Session == nil || response.Session.Kind != "input_preview" {
		return failure(model.NewError(model.CodeTransport, "后台返回的预览会话信息不完整", nil))
	}
	var status model.InputPreviewStatus
	if err := model.DecodeJSON(response.Data, &status); err != nil {
		return failure(model.NewError(model.CodeTransport, "预览状态载荷无效", err))
	}
	return outcome{data: previewData{
		Generation: response.Generation,
		Session:    response.Session,
		Status:     &status,
		Note:       "预览状态仅反映后台观测到的切屏与恢复证据，不证明目标主机画面已出现",
	}}
}
