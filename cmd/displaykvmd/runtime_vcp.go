package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func (m *runtimeManager) handleVCPGet(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if err := m.ensureNoActivePreview(round); err != nil {
		return response, err
	}
	var data model.VCPReadRequest
	if err := managementData(request.Data, &data); err != nil {
		return response, err
	}
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "VCP读取仅接受显示器与特性码参数")
	}
	if err := data.Validate(); err != nil {
		return response, err
	}
	result, err := round.queue.ReadVCP(ctx, data)
	if err != nil {
		slog.Warn("管理接口读取VCP失败",
			"display_id", data.DisplayID,
			"vcp_code", fmt.Sprintf("0x%02X", data.Code),
			"error", ipc.PublicError(err),
		)
		return response, err
	}
	if err := result.Validate(); err != nil {
		return response, model.NewError(model.CodeInternal, "VCP读取结果无效", err)
	}
	var value any
	if result.Value != nil {
		value = *result.Value
	}
	var maxValue any
	if result.Observation != nil && result.Observation.MaxValue != nil {
		maxValue = *result.Observation.MaxValue
	}
	slog.Debug("管理接口读取VCP完成",
		"display_id", data.DisplayID,
		"vcp_code", fmt.Sprintf("0x%02X", data.Code),
		"value", value,
		"max_value", maxValue,
		"has_error", result.Error != nil,
	)
	response.Data, err = json.Marshal(result)
	return response, err
}

func (m *runtimeManager) handleVCPSet(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if err := m.ensureNoActivePreview(round); err != nil {
		return response, err
	}
	var data model.VCPWriteRequest
	if err := managementData(request.Data, &data); err != nil {
		return response, err
	}
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "VCP写入仅接受显示器、特性码与目标值参数")
	}
	if err := requireJSONField(request.Data, "value"); err != nil {
		return response, err
	}
	if err := data.Validate(); err != nil {
		return response, err
	}
	result, err := round.queue.SetVCP(ctx, data)
	if err != nil {
		slog.Warn("管理接口写入VCP失败",
			"display_id", data.DisplayID,
			"vcp_code", fmt.Sprintf("0x%02X", data.Code),
			"value", data.Value,
			"error", ipc.PublicError(err),
		)
		return response, err
	}
	if err := result.Validate(); err != nil {
		return response, model.NewError(model.CodeInternal, "VCP写入结果无效", err)
	}
	slog.Debug("管理接口写入VCP完成",
		"display_id", data.DisplayID,
		"vcp_code", fmt.Sprintf("0x%02X", data.Code),
		"value", data.Value,
	)
	response.Data, err = json.Marshal(result)
	return response, err
}

func (m *runtimeManager) handleInputTest(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if err := m.ensureNoActivePreview(round); err != nil {
		return response, err
	}
	var data model.ManagementInputTestRequest
	if err := managementData(request.Data, &data); err != nil {
		return response, err
	}
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "单屏输入测试仅接受显示器与输入方案参数")
	}
	if err := data.Validate(); err != nil {
		return response, err
	}
	result, err := round.queue.TestInput(ctx, data.DisplayID, data.Scheme)
	if err != nil {
		slog.Warn("管理接口单屏输入测试失败",
			"display_id", data.DisplayID,
			"protocol", data.Scheme.Protocol,
			"value", data.Scheme.Value,
			"error", ipc.PublicError(err),
		)
		return response, err
	}
	if err := result.Validate(); err != nil {
		return response, model.NewError(model.CodeInternal, "单屏输入测试结果无效", err)
	}
	slog.Info("管理接口单屏输入测试完成",
		"display_id", data.DisplayID,
		"protocol", data.Scheme.Protocol,
		"value", data.Scheme.Value,
		"state", result.State,
	)
	response.Data, err = json.Marshal(result)
	return response, err
}
