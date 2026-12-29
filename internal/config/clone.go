package config

import (
	"github.com/orzlee/displayKvm/internal/model"
)

// Clone 深拷贝配置中的全部切片与嵌套指针（含 Display.Binding、Target.Inputs、
// Group.DisplayIDs 及 CalibrationMetadata 的 Observation/ObservationIssue/ConfirmedAt），
// 保留 nil 与空切片语义，避免调用方持有内部引用导致数据竞争或误改活动配置。
func (c Config) Clone() Config {
	cloned := c
	if c.Displays != nil {
		cloned.Displays = make([]model.Display, len(c.Displays))
		copy(cloned.Displays, c.Displays)
		for i := range cloned.Displays {
			if c.Displays[i].Binding != nil {
				binding := *c.Displays[i].Binding
				cloned.Displays[i].Binding = &binding
			}
		}
	}
	if c.InputSchemes != nil {
		cloned.InputSchemes = make([]model.InputScheme, len(c.InputSchemes))
		copy(cloned.InputSchemes, c.InputSchemes)
	}
	if c.Targets != nil {
		cloned.Targets = make([]model.Target, len(c.Targets))
		copy(cloned.Targets, c.Targets)
		for i := range cloned.Targets {
			if c.Targets[i].Inputs != nil {
				cloned.Targets[i].Inputs = make([]model.TargetInput, len(c.Targets[i].Inputs))
				copy(cloned.Targets[i].Inputs, c.Targets[i].Inputs)
			}
		}
	}
	if c.Groups != nil {
		cloned.Groups = make([]model.Group, len(c.Groups))
		copy(cloned.Groups, c.Groups)
		for i := range cloned.Groups {
			if c.Groups[i].DisplayIDs != nil {
				cloned.Groups[i].DisplayIDs = make([]model.DisplayID, len(c.Groups[i].DisplayIDs))
				copy(cloned.Groups[i].DisplayIDs, c.Groups[i].DisplayIDs)
			}
		}
	}
	if c.Calibrations != nil {
		cloned.Calibrations = make([]CalibrationMetadata, len(c.Calibrations))
		copy(cloned.Calibrations, c.Calibrations)
		for i := range cloned.Calibrations {
			cloneCalibrationPointers(&cloned.Calibrations[i], c.Calibrations[i])
		}
	}
	return cloned
}

func cloneCalibrationPointers(dst *CalibrationMetadata, src CalibrationMetadata) {
	if src.Observation != nil {
		obs := *src.Observation
		if obs.Value != nil {
			val := *obs.Value
			obs.Value = &val
		}
		dst.Observation = &obs
	}
	if src.ObservationIssue != nil {
		dst.ObservationIssue = src.ObservationIssue.CloneWithCause(src.ObservationIssue.Unwrap(), src.ObservationIssue.Retryable)
	}
	if src.ConfirmedAt != nil {
		confirmedAt := *src.ConfirmedAt
		dst.ConfirmedAt = &confirmedAt
	}
}
