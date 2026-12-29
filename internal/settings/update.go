package settings

import (
	"encoding/json"
	"fmt"
)

// UpdateSettings 描述完整配置文档中的持久化自动更新偏好分区。
// 该分区为可选指针字段；未显式定制时在磁盘省略顶层 "update" 键以保持旧版本向后降级兼容。
type UpdateSettings struct {
	AutoCheck         bool `json:"auto_check"`
	AutoInstall       bool `json:"auto_install"`
	IncludePrerelease bool `json:"include_prerelease"`
	CheckIntervalDays int  `json:"check_interval_days"`
}

// AllowedUpdateCheckIntervalDays 冻结自动更新检查周期的合法白名单（天）。
var AllowedUpdateCheckIntervalDays = [3]int{1, 7, 15}

// DefaultUpdateSettings 返回默认更新策略：每日自动检查并允许自动安装，默认不订阅预发布版。
func DefaultUpdateSettings() UpdateSettings {
	return UpdateSettings{
		AutoCheck:         true,
		AutoInstall:       true,
		IncludePrerelease: false,
		CheckIntervalDays: 1,
	}
}

// ValidateUpdateSettings 严格校验更新配置，周期仅允许白名单 1、7 或 15 天。
func ValidateUpdateSettings(s UpdateSettings) error {
	switch s.CheckIntervalDays {
	case 1, 7, 15:
		return nil
	default:
		return documentError(
			"update.check_interval_days",
			fmt.Sprintf("更新检查间隔天数仅支持1、7或15，收到%d", s.CheckIntervalDays),
			nil,
		)
	}
}

// Validate 校验当前更新配置实例。
func (u UpdateSettings) Validate() error {
	return ValidateUpdateSettings(u)
}

// EffectiveAutoInstall 判断在当前构建与签验条件下是否允许周期自动暂存/安装更新。
// 必须同时满足用户启用自动检查与自动安装、已配置信任公钥、清单签名验真且非开发态构建。
func (u UpdateSettings) EffectiveAutoInstall(hasTrustedKeys, sigVerified, isDev bool) bool {
	return u.AutoCheck && u.AutoInstall && hasTrustedKeys && sigVerified && !isDev
}

// EffectiveUpdateSettings 返回生效的更新策略；未显式定制（nil）时返回默认值且不回写文档。
func (d Document) EffectiveUpdateSettings() UpdateSettings {
	if d.Update == nil {
		return DefaultUpdateSettings()
	}
	return *d.Update
}

// SetUpdateSettings 分配独立副本设置更新策略，避免浅拷贝 Document 共享指针被意外联动修改。
func (d *Document) SetUpdateSettings(u UpdateSettings) {
	cp := u
	d.Update = &cp
}

// validateUpdateSection 在 Load 阶段严格校验显式出现的顶层 "update" 分区：
// 必须为非 null 对象、全部 4 个子字段齐备且非 null、无未知键且周期在白名单内。
func validateUpdateSection(raw json.RawMessage, u *UpdateSettings) error {
	if _, err := documentFields(
		raw,
		[]string{"auto_check", "auto_install", "include_prerelease", "check_interval_days"},
		nil,
	); err != nil {
		return documentError("update", "更新设置字段无效", err)
	}
	if u == nil {
		return documentError("update", "更新设置必须是非null对象", nil)
	}
	return ValidateUpdateSettings(*u)
}
