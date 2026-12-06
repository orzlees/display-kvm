package settings

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestLoggingSettingsBackwardCompatibilityAndRoundTrip(t *testing.T) {
	// 旧版不含 logging 节的完整配置文档必须无缝加载并自动补齐默认日志策略。
	const legacy = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},"desktop":{"language":"zh-CN"}}`
	loaded, err := Load(strings.NewReader(legacy))
	if err != nil {
		t.Fatalf("旧版无 logging 文档加载失败: %v", err)
	}
	wantDefault := DefaultLoggingSettings()
	if loaded.Logging != wantDefault {
		t.Fatalf("旧版文档未回退默认日志策略: got=%+v want=%+v", loaded.Logging, wantDefault)
	}
	if loaded.Logging.Dir != "" || loaded.Logging.Level != "warn" || loaded.Logging.MaxSizeMB != 10 || !loaded.Logging.AutoClean || loaded.Logging.RetentionDays != 7 {
		t.Fatalf("默认日志策略字段不符合约定: %+v", loaded.Logging)
	}

	// 合法边界组合往返读写保真。
	customDir := filepath.Join(t.TempDir(), "custom-logs")
	for name, cfg := range map[string]LoggingSettings{
		"default_temp_dir": wantDefault,
		"min_bounds": {
			Dir:           customDir,
			Level:         logging.LevelDebug,
			MaxSizeMB:     logging.MinMaxSizeMB,
			AutoClean:     false,
			RetentionDays: 0,
		},
		"max_bounds": {
			Dir:           customDir,
			Level:         logging.LevelError,
			MaxSizeMB:     logging.MaxMaxSizeMB,
			AutoClean:     true,
			RetentionDays: 365,
		},
		"info_level": {
			Dir:           "",
			Level:         logging.LevelInfo,
			MaxSizeMB:     64,
			AutoClean:     true,
			RetentionDays: 14,
		},
	} {
		t.Run(name, func(t *testing.T) {
			doc := NewDocument()
			doc.Logging = cfg
			var buf bytes.Buffer
			if err := Encode(&buf, doc); err != nil {
				t.Fatalf("编码失败: %v", err)
			}
			got, err := Load(&buf)
			if err != nil || !reflect.DeepEqual(got, doc) {
				t.Fatalf("往返不一致: got=%+v want=%+v err=%v", got, doc, err)
			}
		})
	}

	// 内存直接构造未填写 Logging 的零值草稿应在 Validate 放行并在 Encode 边界补齐默认，且不污染调用者草稿。
	draft := NewDocument()
	draft.Logging = LoggingSettings{}
	if err := draft.Validate(); err != nil {
		t.Fatalf("纯内存零值 logging 草稿应兼容放行: %v", err)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, draft); err != nil {
		t.Fatalf("编码零值 logging 草稿失败: %v", err)
	}
	if draft.Logging != (LoggingSettings{}) {
		t.Fatalf("Encode 不应改写调用者持有的内存草稿: %+v", draft.Logging)
	}
	decoded, err := Load(&encoded)
	if err != nil || decoded.Logging != wantDefault {
		t.Fatalf("Encode 补齐默认策略失败: got=%+v err=%v", decoded.Logging, err)
	}
}

func TestLoggingSettingsRejectsInvalidJSONAndValues(t *testing.T) {
	const prefix = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},"logging":`
	for name, rawLogging := range map[string]string{
		"null_section":       `null`,
		"empty_object":       `{}`,
		"missing_dir":        `{"level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"missing_level":      `{"dir":"","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"missing_max_size":   `{"dir":"","level":"warn","auto_clean":true,"retention_days":7}`,
		"missing_auto_clean": `{"dir":"","level":"warn","max_size_mb":10,"retention_days":7}`,
		"missing_retention":  `{"dir":"","level":"warn","max_size_mb":10,"auto_clean":true}`,
		"null_dir":           `{"dir":null,"level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"null_level":         `{"dir":"","level":null,"max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"unknown_field":      `{"dir":"","level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7,"extra":1}`,
		"case_alias":         `{"dir":"","Level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"uppercase_level":    `{"dir":"","level":"WARN","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"bad_level":          `{"dir":"","level":"trace","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"relative_dir":       `{"dir":"logs/app","level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"whitespace_dir":     `{"dir":"   ","level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":7}`,
		"size_zero":          `{"dir":"","level":"warn","max_size_mb":0,"auto_clean":true,"retention_days":7}`,
		"size_too_large":     `{"dir":"","level":"warn","max_size_mb":501,"auto_clean":true,"retention_days":7}`,
		"negative_retention": `{"dir":"","level":"warn","max_size_mb":10,"auto_clean":true,"retention_days":-1}`,
	} {
		t.Run("load_"+name, func(t *testing.T) {
			_, err := Load(strings.NewReader(prefix + rawLogging + `}`))
			var verr *model.Error
			if !errors.As(err, &verr) || verr.Code != model.CodeInvalidConfig {
				t.Fatalf("非法 logging JSON 未被拒绝: err=%v", err)
			}
		})
	}

	for name, mutate := range map[string]func(*LoggingSettings){
		"nul_dir":            func(l *LoggingSettings) { l.Dir = filepath.Join(t.TempDir(), "bad\x00dir") },
		"newline_dir":        func(l *LoggingSettings) { l.Dir = filepath.Join(t.TempDir(), "bad\ndir") },
		"relative_dir":       func(l *LoggingSettings) { l.Dir = "relative/path" },
		"invalid_level":      func(l *LoggingSettings) { l.Level = "fatal" },
		"uppercase_level":    func(l *LoggingSettings) { l.Level = "INFO" },
		"max_size_zero":      func(l *LoggingSettings) { l.MaxSizeMB = 0 },
		"max_size_exceeded":  func(l *LoggingSettings) { l.MaxSizeMB = 501 },
		"negative_retention": func(l *LoggingSettings) { l.RetentionDays = -1 },
	} {
		t.Run("validate_"+name, func(t *testing.T) {
			doc := NewDocument()
			mutate(&doc.Logging)
			var verr *model.Error
			if err := doc.Validate(); !errors.As(err, &verr) || verr.Code != model.CodeInvalidConfig {
				t.Fatalf("非法 logging 结构体未被 Validate 拒绝: err=%v", err)
			}
		})
	}
}

func TestLoggingSettingsStorePersistenceWithRevision(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(Options{
		Environment: func() (Environment, error) {
			return Environment{ConfigDir: dir, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(dir, "settings.json")
	writer, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	doc := NewDocument()
	res, err := writer.Save(context.Background(), doc, "")
	if err != nil || res.Snapshot == nil {
		t.Fatalf("初始保存失败: %+v %v", res, err)
	}
	rev1 := res.Snapshot.Revision

	// 使用最新 Revision 更新 logging 字段成功。
	doc.Logging.Level = logging.LevelDebug
	doc.Logging.MaxSizeMB = 32
	doc.Logging.Dir = filepath.Join(dir, "logs")
	res2, err := writer.Save(context.Background(), doc, rev1)
	if err != nil || res2.Snapshot == nil || res2.Snapshot.Revision == rev1 {
		t.Fatalf("更新 logging 保存失败: %+v %v", res2, err)
	}

	// 使用过期 Revision 保存必须触发版本冲突。
	doc.Logging.Level = logging.LevelError
	if _, err := writer.Save(context.Background(), doc, rev1); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("过期 Revision 应被拒绝: err=%v", err)
	}
}
