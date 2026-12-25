package loginstart

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestLoginStartProfileStrictStructure(t *testing.T) {
	valid := fmt.Sprintf(`{"version":2,"config_path":%q}`, filepath.Join(t.TempDir(), "settings.json"))
	if _, err := decodeProfile([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		`{"version":1,"config_path":"/config.json","rules_path":"","schedules_path":"","tool_path":"/tool"}`,
		`{"version":1,"config_path":"/settings.json"}`,
		`{"version":2,"config_path":"relative"}`,
		`{"version":2,"config_path":""}`,
		`{"version":2,"config_path":"/settings.json","extra":true}`,
		`{"version":2,"config_path":"/settings.json"} {}`,
		`{"version":2,"config_path":"/a/../settings.json"}`,
		`null`,
		`{"version":2,"config_path":"/settings.json","rules_path":null}`,
		`{"version":2,"config_path":"/settings.json","rules_path":""}`,
		`{"version":2,"config_path":"/settings.json","schedules_path":""}`,
		`{"version":2,"config_path":"/settings.json","tool_path":""}`,
		`{"version":2,"version":2,"config_path":"/settings.json"}`,
		`{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`,
	} {
		if _, err := decodeProfile([]byte(text)); err == nil {
			t.Errorf("必须拒绝不明确的启动档案: %s", text)
		}
	}
}

func TestLoginStartUnsupportedHasClassifiableError(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Skip("仅验证其它平台的不支持边界")
	}
	_, err := New(Options{})
	if model.CodeOf(err) != model.CodeUnsupportedOperation || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("平台错误不可判断: %v", err)
	}
}

func TestValidateEnvironmentAndProfileRejectControlChars(t *testing.T) {
	base := t.TempDir()
	ok := func() error { return nil }
	for _, ch := range []string{"\x00", "\r", "\n"} {
		badEnv := Environment{ConfigDir: filepath.Join(base, "cfg"+ch), HomeDir: base, UID: 1000}
		if err := validateEnvironment(badEnv, "linux", ok); model.CodeOf(err) != model.CodePermissionDenied {
			t.Errorf("ConfigDir 包含控制字符 %q 未被拒绝: %v", ch, err)
		}
		badEnv = Environment{ConfigDir: base, HomeDir: filepath.Join(base, "home"+ch), UID: 1000}
		if err := validateEnvironment(badEnv, "linux", ok); model.CodeOf(err) != model.CodePermissionDenied {
			t.Errorf("HomeDir 包含控制字符 %q 未被拒绝: %v", ch, err)
		}
		badProfile := ServiceProfile{Version: 2, ConfigPath: filepath.Join(base, "s"+ch+".json")}
		if err := validateProfile(badProfile); model.CodeOf(err) != model.CodeInvalidConfig {
			t.Errorf("ConfigPath 包含控制字符 %q 未被拒绝: %v", ch, err)
		}
	}
}

func TestDefaultCommandRunnerTimeoutAndOutputCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX shell 模拟超时与超限输出")
	}
	t.Run("timeout", func(t *testing.T) {
		runner := defaultCommandRunner(80*time.Millisecond, 1024)
		_, err := runner(context.Background(), "/bin/sh", "-c", "sleep 5")
		if model.CodeOf(err) != model.CodeTimeout || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("超时分类或原因链不正确: %v (code=%s)", err, model.CodeOf(err))
		}
	})
	t.Run("output exceeds limit", func(t *testing.T) {
		runner := defaultCommandRunner(2*time.Second, 32)
		_, err := runner(context.Background(), "/bin/sh", "-c", "printf '%064d' 0")
		if model.CodeOf(err) != model.CodeMessageTooLarge {
			t.Fatalf("超限输出未返回 CodeMessageTooLarge: %v (code=%s)", err, model.CodeOf(err))
		}
	})
	t.Run("exact limit allowed", func(t *testing.T) {
		runner := defaultCommandRunner(2*time.Second, 32)
		out, err := runner(context.Background(), "/bin/sh", "-c", "printf '%032d' 0")
		if err != nil || len(out) != 32 {
			t.Fatalf("恰好达到上限的输出不应失败: len=%d err=%v", len(out), err)
		}
	})
	t.Run("parent cancel preserved", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runner := defaultCommandRunner(2*time.Second, 1024)
		_, err := runner(ctx, "/bin/sh", "-c", "echo hi")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("父上下文取消未保留: %v", err)
		}
	})
}

func TestJoinOperationErrorPreservesPrimaryErrorOverStatusCancellation(t *testing.T) {
	primary := model.NewError(model.CodePermissionDenied, "primary denied", nil)
	statusReal := model.NewError(model.CodeIO, "status real io", nil)
	statusJoined := errors.Join(context.Canceled, statusReal)

	got := joinOperationError(primary, statusJoined)
	if model.CodeOf(got) != model.CodePermissionDenied {
		t.Fatalf("statusErr 纯取消叶子不应劫持主错误码: %s (%v)", model.CodeOf(got), got)
	}
	if !errors.Is(got, primary) || !errors.Is(got, statusReal) || errors.Is(got, context.Canceled) {
		t.Fatalf("应保留主错误和真实状态错误并剥离纯取消叶子: %v", got)
	}
	// operationErr 为 nil 时必须完整透出 statusErr 中的取消错误。
	if got := joinOperationError(nil, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("operationErr==nil 时不得吞掉 statusErr 取消: %v", got)
	}
	// operationErr 本身是超时/取消时也保留。
	if got := joinOperationError(context.DeadlineExceeded, statusReal); !errors.Is(got, context.DeadlineExceeded) || !errors.Is(got, statusReal) {
		t.Fatalf("主错误为超时时应保留两者: %v", got)
	}
	// 纯 CodeCanceled 叶子（无 cause）也应被剥离。
	if got := joinOperationError(primary, model.NewError(model.CodeCanceled, "pure cancel", nil)); model.CodeOf(got) != model.CodePermissionDenied {
		t.Fatalf("纯 CodeCanceled 模型错误不应劫持主错误码: %s (%v)", model.CodeOf(got), got)
	}
	// 包裹取消的 model.Error 也应被剥离。
	if got := joinOperationError(primary, model.NewError(model.CodeIO, "query canceled", context.Canceled)); model.CodeOf(got) != model.CodePermissionDenied {
		t.Fatalf("包裹 context.Canceled 的状态错误不应劫持主错误码: %s (%v)", model.CodeOf(got), got)
	}
	// 确认纯字符串检查不破坏错误消息格式。
	if !strings.Contains(got.Error(), "primary denied") {
		t.Fatalf("主错误文本丢失: %v", got)
	}
}
