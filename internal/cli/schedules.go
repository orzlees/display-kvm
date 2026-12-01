package cli

import (
	"bytes"
	"context"
	"io"
	"os"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func (r *runner) schedules(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "schedules", failure(usageError("command", "日程命令必须指定list、prepare、apply或query；使用help查看用法"))
	}
	command := "schedules " + args[0]
	switch args[0] {
	case "list":
		return command, r.listSchedules(ctx, args[1:])
	case "prepare":
		return command, r.prepareSchedules(ctx, args[1:])
	case "apply":
		return command, r.applyCommit(ctx, "schedules", model.ManagementPrepareSchedules, "", args[1:])
	case "query":
		return command, r.queryCommit(ctx, "schedules", args[1:])
	default:
		return command, failure(usageError("command", "未知日程命令；只允许list、prepare、apply或query"))
	}
}

func (r *runner) listSchedules(ctx context.Context, args []string) outcome {
	fs := r.flags("schedules list")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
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
		Action:             model.ManagementSchedulesState,
		ExpectedGeneration: gen,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "日程响应运行代与请求不符", nil))
	}
	var payload model.ManagementSchedulesData
	if err := model.DecodeJSON(response.Data, &payload); err != nil {
		return failure(model.NewError(model.CodeTransport, "日程状态载荷无效", err))
	}
	schedules, err := scheduler.LoadSchedules(bytes.NewReader(payload.Document))
	if err != nil {
		return failure(model.NewError(model.CodeTransport, "后台返回的日程文档无效", err))
	}
	var statusEnvelope struct {
		Items []scheduler.ScheduleStatus `json:"items"`
	}
	if err := model.DecodeJSON(payload.Statuses, &statusEnvelope); err != nil || statusEnvelope.Items == nil {
		return failure(model.NewError(model.CodeTransport, "后台返回的日程运行状态无效", err))
	}
	if schedules == nil {
		schedules = []scheduler.Schedule{}
	}
	return outcome{data: struct {
		Generation model.RuntimeGeneration    `json:"generation"`
		Schedules  []scheduler.Schedule       `json:"schedules"`
		Statuses   []scheduler.ScheduleStatus `json:"statuses"`
		Writable   bool                       `json:"writable"`
		Timer      model.TimerRuntimeState    `json:"timer"`
	}{
		Generation: response.Generation,
		Schedules:  schedules,
		Statuses:   statusEnvelope.Items,
		Writable:   payload.Writable,
		Timer:      payload.Timer,
	}}
}

func (r *runner) prepareSchedules(ctx context.Context, args []string) outcome {
	fs := r.flags("schedules prepare")
	file := fs.String("file", "", "待提交的日程JSON文件（version:1, schedules:[...]）")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if *file == "" {
		return failure(usageError("file", "准备提交日程必须显式指定--file"))
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	raw, err := readLimitedDocument(*file)
	if err != nil {
		return failure(err)
	}
	loaded, err := scheduler.LoadSchedules(bytes.NewReader(raw))
	if err != nil {
		result := failure(err)
		if model.CodeOf(err) != model.CodeIO {
			result.code = ExitUsage
		}
		return result
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, snap, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	// 当通过快照拿到当前配置时，在本地预先校验直连动作的目标/分组引用，提前给出清晰参数错误。
	if snap != nil {
		cfg, cfgErr := config.Load(bytes.NewReader(snap.Configuration))
		if cfgErr != nil {
			return failure(cfgErr)
		}
		if err := scheduler.ValidateSchedulesWithConfig(cfg, loaded); err != nil {
			result := failure(err)
			result.code = ExitUsage
			return result
		}
	}
	return r.submitPrepare(ctx, c, "schedules", model.ManagementPrepareSchedules, gen, raw)
}

func readLimitedDocument(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, model.NewError(model.CodeIO, "无法打开待读取的JSON文件", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, config.MaxConfigBytes+1))
	if err != nil {
		return nil, model.NewError(model.CodeIO, "读取JSON文件失败", err)
	}
	if len(data) > config.MaxConfigBytes {
		return nil, model.NewError(model.CodeMessageTooLarge, "JSON文件超过1MiB上限", nil)
	}
	return data, nil
}
