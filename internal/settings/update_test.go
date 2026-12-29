package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestUpdateSettingsDefaultsAndDowngradeOmission(t *testing.T) {
	const legacyJSON = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`

	doc, err := Load(strings.NewReader(legacyJSON))
	if err != nil {
		t.Fatalf("加载旧文档失败: %v", err)
	}
	if doc.Update != nil {
		t.Fatalf("旧文档缺少 update 分区时 doc.Update 必须保持 nil，实际=%+v", doc.Update)
	}
	if got, want := doc.EffectiveUpdateSettings(), DefaultUpdateSettings(); got != want {
		t.Fatalf("EffectiveUpdateSettings = %+v, want %+v", got, want)
	}

	var encoded bytes.Buffer
	if err := Encode(&encoded, doc); err != nil {
		t.Fatalf("Encode 失败: %v", err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(encoded.Bytes(), &root); err != nil {
		t.Fatalf("解析编码结果失败: %v", err)
	}
	if _, exists := root["update"]; exists {
		t.Fatalf("doc.Update == nil 时 Encode 必须省略顶层 update 键以保持向后降级友好: %s", encoded.String())
	}
}

func TestUpdateSettingsPreservesExplicitFalseOnRoundTrip(t *testing.T) {
	doc := NewDocument()
	explicitFalse := UpdateSettings{
		AutoCheck:         false,
		AutoInstall:       false,
		IncludePrerelease: false,
		CheckIntervalDays: 15,
	}
	doc.SetUpdateSettings(explicitFalse)

	// 验证 SetUpdateSettings 不会与原变量共享指针或受浅拷贝联动影响。
	cloned := doc
	cloned.SetUpdateSettings(UpdateSettings{AutoCheck: true, AutoInstall: true, IncludePrerelease: true, CheckIntervalDays: 7})
	if *doc.Update != explicitFalse {
		t.Fatalf("SetUpdateSettings 修改影响了原文档: got=%+v want=%+v", *doc.Update, explicitFalse)
	}

	var encoded bytes.Buffer
	if err := Encode(&encoded, doc); err != nil {
		t.Fatalf("Encode 失败: %v", err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(encoded.Bytes(), &root); err != nil {
		t.Fatal(err)
	}
	rawUpdate, ok := root["update"]
	if !ok {
		t.Fatal("显式设置 update 分区后 Encode 必须保留顶层 update 键")
	}
	var fields map[string]any
	if err := json.Unmarshal(rawUpdate, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"auto_check", "auto_install", "include_prerelease", "check_interval_days"} {
		if _, exists := fields[key]; !exists {
			t.Fatalf("update 分区缺少字段 %q: %s", key, string(rawUpdate))
		}
	}

	loaded, err := Load(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if loaded.Update == nil || *loaded.Update != explicitFalse {
		t.Fatalf("往返后显式 false 被篡改: got=%+v want=%+v", loaded.Update, explicitFalse)
	}
}

func TestUpdateSettingsStrictValidationAndRejection(t *testing.T) {
	basePrefix := `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},"update":`

	for _, validDays := range []int{1, 7, 15} {
		if err := ValidateUpdateSettings(UpdateSettings{CheckIntervalDays: validDays}); err != nil {
			t.Fatalf("合法检查周期 %d 天应通过: %v", validDays, err)
		}
	}

	for _, badDays := range []int{-7, -1, 0, 2, 3, 14, 30, 365} {
		err := ValidateUpdateSettings(UpdateSettings{CheckIntervalDays: badDays})
		if err == nil {
			t.Fatalf("非法检查周期 %d 应当拒绝", badDays)
		}
		var modelErr *model.Error
		if !errors.As(err, &modelErr) || modelErr.Code != model.CodeInvalidConfig || modelErr.Field != "update.check_interval_days" {
			t.Fatalf("非法周期 %d 错误分类或字段不符: %v", badDays, err)
		}
	}

	invalidCases := []struct {
		name       string
		updateJSON string
		wantField  string
	}{
		{"null对象", `null`, "update"},
		{"空对象", `{}`, "update"},
		{"非对象数组", `[]`, "update"},
		{"缺auto_check", `{"auto_install":true,"include_prerelease":false,"check_interval_days":1}`, "update"},
		{"缺auto_install", `{"auto_check":true,"include_prerelease":false,"check_interval_days":1}`, "update"},
		{"缺include_prerelease", `{"auto_check":true,"auto_install":true,"check_interval_days":1}`, "update"},
		{"缺check_interval_days", `{"auto_check":true,"auto_install":true,"include_prerelease":false}`, "update"},
		{"子字段为null", `{"auto_check":null,"auto_install":true,"include_prerelease":false,"check_interval_days":1}`, "update"},
		{"未知子字段", `{"auto_check":true,"auto_install":true,"include_prerelease":false,"check_interval_days":1,"extra":true}`, "update"},
		{"周期为0", `{"auto_check":true,"auto_install":true,"include_prerelease":false,"check_interval_days":0}`, "update.check_interval_days"},
		{"周期为2", `{"auto_check":true,"auto_install":true,"include_prerelease":false,"check_interval_days":2}`, "update.check_interval_days"},
		{"周期为30", `{"auto_check":true,"auto_install":true,"include_prerelease":false,"check_interval_days":30}`, "update.check_interval_days"},
		{"大小写别名", `{"Auto_Check":true,"auto_install":true,"include_prerelease":false,"check_interval_days":1}`, "update"},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			raw := basePrefix + tc.updateJSON + `}`
			_, err := Load(strings.NewReader(raw))
			if err == nil {
				t.Fatalf("非法 update 分区 %s 未被拒绝", tc.name)
			}
			var modelErr *model.Error
			if !errors.As(err, &modelErr) || modelErr.Code != model.CodeInvalidConfig {
				t.Fatalf("%s 期望 CodeInvalidConfig，实际 %v", tc.name, err)
			}
			if tc.wantField != "" && modelErr.Field != tc.wantField && tc.name != "大小写别名" && tc.name != "未知子字段" && tc.name != "非对象数组" && tc.name != "null对象" {
				t.Fatalf("%s 字段定位不符: got=%q want=%q", tc.name, modelErr.Field, tc.wantField)
			}
		})
	}
}

func TestUpdateSettingsEffectiveAutoInstallTruthTable(t *testing.T) {
	bools := []bool{false, true}
	for _, autoCheck := range bools {
		for _, autoInstall := range bools {
			for _, hasKeys := range bools {
				for _, sigVerified := range bools {
					for _, isDev := range bools {
						u := UpdateSettings{
							AutoCheck:         autoCheck,
							AutoInstall:       autoInstall,
							IncludePrerelease: false,
							CheckIntervalDays: 1,
						}
						got := u.EffectiveAutoInstall(hasKeys, sigVerified, isDev)
						want := autoCheck && autoInstall && hasKeys && sigVerified && !isDev
						if got != want {
							t.Fatalf(
								"EffectiveAutoInstall(autoCheck=%t, autoInstall=%t, hasKeys=%t, sigVerified=%t, isDev=%t) = %t, want %t",
								autoCheck, autoInstall, hasKeys, sigVerified, isDev, got, want,
							)
						}
					}
				}
			}
		}
	}
}
