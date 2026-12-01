// Package scheduler将显式配置的每日墙钟日程转换为规范定时事件，
// 动作始终交给同一规则引擎及后台唯一队列，不直接控制显示器。
package scheduler

import (
	"fmt"
	"io"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type Schedule struct {
	ID       string               `json:"id"`
	Enabled  bool                 `json:"enabled"`
	Time     string               `json:"time"`
	Timezone string               `json:"timezone"`
	Action   *model.SwitchRequest `json:"action,omitempty"`
}

type ScheduleStatus struct {
	Schedule     Schedule   `json:"schedule"`
	MissedPolicy string     `json:"missed_policy"`
	NextTrigger  *time.Time `json:"next_trigger,omitempty"`
}

// LoadSchedules只读取显式传入的独立版本1文档，不搜索默认路径或恢复旧日程。
// 与规则文件沿用同一严格解码及大小上限；缺少列表不能被误当成主动关闭。
func LoadSchedules(reader io.Reader) ([]Schedule, error) {
	if reader == nil {
		return nil, scheduleError("", "日程读取器不能为空", nil)
	}
	data, err := io.ReadAll(io.LimitReader(reader, config.MaxConfigBytes+1))
	if err != nil {
		return nil, model.NewError(model.CodeIO, "读取定时日程失败", err)
	}
	if len(data) > config.MaxConfigBytes {
		return nil, model.NewError(model.CodeMessageTooLarge, "定时日程超过1MiB", nil)
	}
	var document struct {
		Version   int         `json:"version"`
		Schedules *[]Schedule `json:"schedules"`
	}
	if err := model.DecodeJSON(data, &document); err != nil {
		return nil, scheduleError("", "日程JSON字段或结构无效", err)
	}
	if document.Version != 1 {
		return nil, model.NewError(model.CodeUnsupportedVersion, "只接受定时日程版本1", nil)
	}
	if document.Schedules == nil {
		return nil, scheduleError("schedules", "日程列表必须显式提供且不能为null", nil)
	}
	if err := ValidateSchedules(*document.Schedules); err != nil {
		return nil, err
	}
	return cloneSchedules(*document.Schedules), nil
}

func ValidateSchedules(schedules []Schedule) error {
	seen := make(map[string]bool, len(schedules))
	for i, schedule := range schedules {
		field := fmt.Sprintf("schedules[%d]", i)
		if !model.ValidID(schedule.ID) || seen[schedule.ID] {
			return scheduleError(field+".id", "日程ID无效或重复", nil)
		}
		seen[schedule.ID] = true
		if len(schedule.Time) != 5 || schedule.Time[2] != ':' ||
			schedule.Time[0] < '0' || schedule.Time[0] > '9' || schedule.Time[1] < '0' || schedule.Time[1] > '9' ||
			schedule.Time[3] < '0' || schedule.Time[3] > '9' || schedule.Time[4] < '0' || schedule.Time[4] > '9' ||
			schedule.Time[:2] > "23" || schedule.Time[3:] > "59" {
			return scheduleError(field+".time", "日程时间必须为24小时制HH:MM", nil)
		}
		// 空名称会被标准库解释为UTC，Local会跟随宿主变化；二者都不符合显式时区契约。
		if schedule.Timezone == "" || schedule.Timezone == "Local" {
			return scheduleError(field+".timezone", "日程必须显式指定IANA时区或UTC", nil)
		}
		if _, err := time.LoadLocation(schedule.Timezone); err != nil {
			return scheduleError(field+".timezone", "日程时区不可加载", err)
		}
		if schedule.Action != nil {
			// 配置态日程动作与规则动作沿用同一契约：禁止预置运行时请求ID，每次真实触发由引擎生成新ID。
			if schedule.Action.ID != "" {
				return scheduleError(field+".action.id", "日程动作不能预置请求关联ID", nil)
			}
			request := *schedule.Action
			request.ID = "scheduler:validation"
			if err := request.Validate(); err != nil {
				return scheduleError(field+".action", "日程动作无效", err)
			}
		}
	}
	return nil
}

// ValidateSchedulesWithConfig在基础日程校验之外，进一步核验非空直连动作在配置快照中的目标、
// 分组及逐屏映射，避免非法引用留到定时触发时才失败；无action的旧日程保持100%兼容。
func ValidateSchedulesWithConfig(cfg config.Config, schedules []Schedule) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := ValidateSchedules(schedules); err != nil {
		return err
	}
	for i, schedule := range schedules {
		if schedule.Action == nil {
			continue
		}
		if err := validateScheduleActionScope(cfg, *schedule.Action); err != nil {
			return scheduleError(fmt.Sprintf("schedules[%d].action", i), "日程动作引用或显示器选择无效", err)
		}
	}
	return nil
}

func validateScheduleActionScope(cfg config.Config, action model.SwitchRequest) error {
	var target *model.Target
	for i := range cfg.Targets {
		if cfg.Targets[i].ID == action.TargetID {
			target = &cfg.Targets[i]
			break
		}
	}
	if target == nil {
		return scheduleError("target_id", "目标不存在", nil)
	}
	scope := append([]model.DisplayID(nil), action.DisplayIDs...)
	if action.GroupID != "" {
		found := false
		for _, group := range cfg.Groups {
			if group.ID == action.GroupID {
				scope, found = append([]model.DisplayID(nil), group.DisplayIDs...), true
				break
			}
		}
		if !found {
			return scheduleError("group_id", "分组不存在", nil)
		}
	}
	if len(scope) == 0 {
		for _, input := range target.Inputs {
			scope = append(scope, input.DisplayID)
		}
	}
	mapped := make(map[model.DisplayID]bool, len(target.Inputs))
	for _, input := range target.Inputs {
		mapped[input.DisplayID] = true
	}
	for _, id := range scope {
		if !mapped[id] {
			return scheduleError("display_ids", "目标未映射所选显示器", nil)
		}
	}
	return nil
}

func cloneSchedule(schedule Schedule) Schedule {
	if schedule.Action != nil {
		action := *schedule.Action
		action.DisplayIDs = append([]model.DisplayID(nil), action.DisplayIDs...)
		schedule.Action = &action
	}
	return schedule
}

func cloneSchedules(schedules []Schedule) []Schedule {
	if schedules == nil {
		return nil
	}
	result := make([]Schedule, len(schedules))
	for i, schedule := range schedules {
		result[i] = cloneSchedule(schedule)
	}
	return result
}

func scheduleError(field, message string, cause error) *model.Error {
	err := model.NewError(model.CodeInvalidConfig, message, cause)
	err.Field = field
	return err
}
