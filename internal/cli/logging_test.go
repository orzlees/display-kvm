package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestCLIDefaultDoesNotCreateLogFiles(t *testing.T) {
	// 将临时目录隔离到单测沙箱，确保默认执行绝不创建 displaykvm.log。
	isolatedTmp := t.TempDir()
	t.Setenv("TMPDIR", isolatedTmp)
	t.Setenv("TEMP", isolatedTmp)
	t.Setenv("TMP", isolatedTmp)

	fake := &fakeClient{
		cfg:     fixtureConfig(),
		devices: []model.Device{{BackendID: "dev-1", Name: "Studio Display"}},
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--json", "list"}, Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		Connect: func(string) (Client, error) { return fake, nil },
	})
	if code != ExitOK {
		t.Fatalf("默认 list --json 失败: code=%d stderr=%s", code, stderr.String())
	}
	defaultLogPath := filepath.Join(isolatedTmp, "displaykvm", "logs", "displaykvm.log")
	if _, err := os.Stat(defaultLogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CLI 默认模式不应创建日志文件: %s (err=%v)", defaultLogPath, err)
	}
}

func TestCLIExplicitLoggingFlagsPreAndPostCommandPreserveJSONAndExitCode(t *testing.T) {
	fake := &fakeClient{
		cfg:     fixtureConfig(),
		devices: []model.Device{{BackendID: "dev-1", Name: "Studio Display"}},
	}

	for _, tc := range []struct {
		name string
		args func(dir string) []string
	}{
		{
			name: "prefix_flags",
			args: func(dir string) []string {
				return []string{"--json", "--log-level", "info", "--log-dir", dir, "list"}
			},
		},
		{
			name: "postfix_flags",
			args: func(dir string) []string {
				return []string{"list", "--json", "--log-level", "debug", "--log-dir", dir}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logDir := filepath.Join(t.TempDir(), "cli-logs")
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tc.args(logDir), Options{
				Stdout:  &stdout,
				Stderr:  &stderr,
				Connect: func(string) (Client, error) { return fake, nil },
			})
			if code != ExitOK {
				t.Fatalf("带日志参数执行失败: code=%d stderr=%s", code, stderr.String())
			}
			var env Envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				t.Fatalf("启用临时日志后 --json 输出被污染: err=%v raw=%q", err, stdout.String())
			}
			if !env.OK || env.Command != "list" || env.Error != nil {
				t.Fatalf("JSON 外壳异常: %+v", env)
			}
			data, err := os.ReadFile(filepath.Join(logDir, "displaykvm.log"))
			if err != nil {
				t.Fatalf("显式日志参数未生成 displaykvm.log: %v", err)
			}
			if !strings.Contains(string(data), "cli command completed") || !strings.Contains(string(data), "command=list") {
				t.Fatalf("临时日志内容不符合预期: %s", string(data))
			}
		})
	}
}

func TestCLILogDirOnlyLogsErrorAndRejectsInvalidLogFlags(t *testing.T) {
	// 仅传 --log-dir（默认 warn 等级）在命令失败时写入错误日志并保留原退出码。
	logDir := filepath.Join(t.TempDir(), "cli-err-logs")
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"list", "--json", "--log-dir", logDir}, Options{
		Stdout: &stdout,
		Stderr: &stderr,
		Connect: func(string) (Client, error) {
			return nil, model.NewError(model.CodeDaemonUnavailable, "后台未运行", nil)
		},
	})
	if code != ExitUnavailable {
		t.Fatalf("原退出码被改变: got=%d want=%d", code, ExitUnavailable)
	}
	var env Envelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || env.OK || env.Error == nil {
		t.Fatalf("失败场景 JSON 外壳异常: err=%v raw=%q", err, stdout.String())
	}
	data, err := os.ReadFile(filepath.Join(logDir, "displaykvm.log"))
	if err != nil {
		t.Fatalf("仅传 --log-dir 未生成日志文件: %v", err)
	}
	if !strings.Contains(string(data), "cli command failed") || !strings.Contains(string(data), string(model.CodeDaemonUnavailable)) {
		t.Fatalf("错误日志未写入预期记录: %s", string(data))
	}

	// 非法参数返回 ExitUsage 并输出带 code/field 的结构化错误。
	for _, tc := range []struct {
		name      string
		args      []string
		wantField string
	}{
		{"bad_level_prefix", []string{"--json", "--log-level", "verbose", "help"}, "log-level"},
		{"bad_level_postfix", []string{"help", "--json", "--log-level", "trace"}, "log-level"},
		{"empty_dir_prefix", []string{"--json", "--log-dir", "   ", "help"}, "log-dir"},
		{"empty_dir_postfix", []string{"help", "--json", "--log-dir", "   "}, "log-dir"},
		{"relative_dir_prefix", []string{"--json", "--log-dir", "./logs", "help"}, "log-dir"},
		{"relative_dir_postfix", []string{"help", "--json", "--log-dir", "./logs"}, "log-dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			gotCode := Run(context.Background(), tc.args, Options{Stdout: &out, Stderr: &errBuf})
			if gotCode != ExitUsage {
				t.Fatalf("非法日志参数应返回 ExitUsage(%d): got=%d out=%s", ExitUsage, gotCode, out.String())
			}
			var errEnv Envelope
			if err := json.Unmarshal(out.Bytes(), &errEnv); err != nil || errEnv.OK || errEnv.Error == nil {
				t.Fatalf("非法参数 --json 输出异常: err=%v raw=%q", err, out.String())
			}
			if errEnv.Error.Code != model.CodeInvalidConfig || errEnv.Error.Field != tc.wantField {
				t.Fatalf("非法日志参数错误分类失真: got=%+v wantField=%s", errEnv.Error, tc.wantField)
			}
		})
	}
}

func TestCLILogDirPreInitPreventsOfflineSideEffectsAndClassifiesErrors(t *testing.T) {
	isolatedTmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", isolatedTmp)
	t.Setenv("TEMP", isolatedTmp)
	t.Setenv("TMP", isolatedTmp)

	realDir := filepath.Join(isolatedTmp, "real-log-target")
	if err := os.MkdirAll(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	createUnsafeLink := func(t *testing.T, leaf string) string {
		t.Helper()
		linkPath := filepath.Join(isolatedTmp, leaf)
		_ = os.Remove(linkPath)
		if err := os.Symlink(realDir, linkPath); err != nil {
			// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
			if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
				(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
				t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
			}
			t.Fatalf("创建符号链接失败: %v", err)
		}
		return linkPath
	}

	t.Run("config_new_postfix_unsafe_log_dir", func(t *testing.T) {
		unsafeLink := createUnsafeLink(t, "symlink-log-dir-config-new")
		target := filepath.Join(isolatedTmp, "should-not-exist-1.json")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"--json", "config", "new", "--file", target, "--log-dir", unsafeLink}, Options{Stdout: &out, Stderr: &errBuf})
		var env Envelope
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("JSON 解析失败: %v raw=%q", err, out.String())
		}
		if code != ExitFailure || env.OK || env.Command != "config new" || env.Error == nil || env.Error.Code != model.CodePermissionDenied {
			t.Fatalf("后置不安全 --log-dir 错误码或 command 异常: code=%d env=%+v", code, env)
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("后置不安全 --log-dir 未在写盘前拦截: statErr=%v", statErr)
		}
	})

	t.Run("startup_configure_postfix_unsafe_log_dir", func(t *testing.T) {
		unsafeLink := createUnsafeLink(t, "symlink-log-dir-startup-configure")
		cfgFile := filepath.Join(isolatedTmp, "existing.json")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"--json", "startup", "configure", "--config", cfgFile, "--log-dir", unsafeLink}, Options{
			Stdout: &out,
			Stderr: &errBuf,
			NewLoginStart: func() (*loginstart.Manager, error) {
				t.Fatal("后置不安全 --log-dir 不应触达 NewLoginStart")
				return nil, nil
			},
		})
		var env Envelope
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("JSON 解析失败: %v raw=%q", err, out.String())
		}
		if code != ExitFailure || env.OK || env.Command != "startup configure" || env.Error == nil || env.Error.Code != model.CodePermissionDenied {
			t.Fatalf("startup configure 后置不安全 --log-dir 异常: code=%d env=%+v", code, env)
		}
	})

	t.Run("prefix_valid_level_and_postfix_unsafe_log_dir_reconfigure", func(t *testing.T) {
		unsafeLink := createUnsafeLink(t, "symlink-log-dir-reconfigure")
		target := filepath.Join(isolatedTmp, "should-not-exist-2.json")
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), []string{"--json", "--log-level", "info", "config", "new", "--file", target, "--log-dir", unsafeLink}, Options{Stdout: &out, Stderr: &errBuf})
		var env Envelope
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("JSON 解析失败: %v raw=%q", err, out.String())
		}
		if code != ExitFailure || env.OK || env.Command != "config new" || env.Error == nil || env.Error.Code != model.CodePermissionDenied {
			t.Fatalf("Reconfigure 不安全 --log-dir 异常: code=%d env=%+v", code, env)
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Reconfigure 不安全 --log-dir 未在写盘前拦截: statErr=%v", statErr)
		}
	})

	t.Run("config_new_invalid_log_flags_no_file_created", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			args      func(string) []string
			wantField string
		}{
			{"prefix_bad_level", func(p string) []string {
				return []string{"--json", "--log-level", "verbose", "config", "new", "--file", p}
			}, "log-level"},
			{"postfix_bad_level", func(p string) []string {
				return []string{"--json", "config", "new", "--file", p, "--log-level", "verbose"}
			}, "log-level"},
			{"prefix_blank_dir", func(p string) []string { return []string{"--json", "--log-dir", "   ", "config", "new", "--file", p} }, "log-dir"},
			{"postfix_blank_dir", func(p string) []string { return []string{"--json", "config", "new", "--file", p, "--log-dir", "   "} }, "log-dir"},
			{"prefix_relative_dir", func(p string) []string {
				return []string{"--json", "--log-dir", "./rel-logs", "config", "new", "--file", p}
			}, "log-dir"},
			{"postfix_relative_dir", func(p string) []string {
				return []string{"--json", "config", "new", "--file", p, "--log-dir", "./rel-logs"}
			}, "log-dir"},
			{"postfix_level_and_relative_dir", func(p string) []string {
				return []string{"--json", "config", "new", "--file", p, "--log-level", "info", "--log-dir", "./rel-logs"}
			}, "log-dir"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				subTmp := t.TempDir()
				t.Setenv("TMPDIR", subTmp)
				t.Setenv("TEMP", subTmp)
				t.Setenv("TMP", subTmp)
				target := filepath.Join(subTmp, tc.name+".json")
				var out, errBuf bytes.Buffer
				code := Run(context.Background(), tc.args(target), Options{Stdout: &out, Stderr: &errBuf})
				var env Envelope
				if err := json.Unmarshal(out.Bytes(), &env); err != nil {
					t.Fatalf("JSON 解析失败: %v raw=%q", err, out.String())
				}
				if code != ExitUsage || env.OK || env.Error == nil || env.Error.Code != model.CodeInvalidConfig || env.Error.Field != tc.wantField {
					t.Fatalf("非法日志参数结果不符: code=%d env=%+v wantField=%s", code, env, tc.wantField)
				}
				if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("非法日志参数仍创建了配置文件: statErr=%v", statErr)
				}
				defaultLogPath := filepath.Join(subTmp, "displaykvm", "logs", "displaykvm.log")
				if _, statErr := os.Stat(defaultLogPath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("非法日志参数不应创建默认临时日志文件: %s statErr=%v", defaultLogPath, statErr)
				}
				if _, statErr := os.Stat("./rel-logs"); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("相对路径 --log-dir 不应创建目录: statErr=%v", statErr)
				}
			})
		}
	})

	t.Run("classifyCLILogError_sentinels", func(t *testing.T) {
		for _, tc := range []struct {
			err  error
			want model.ErrorCode
		}{
			{logging.ErrUnsafePath, model.CodePermissionDenied},
			{os.ErrPermission, model.CodePermissionDenied},
			{logging.ErrInvalidConfig, model.CodeInvalidConfig},
			{errors.New("disk full"), model.CodeIO},
		} {
			if got := model.CodeOf(classifyCLILogError("msg", tc.err)); got != tc.want {
				t.Fatalf("错误映射不符: err=%v got=%s want=%s", tc.err, got, tc.want)
			}
		}
	})
}
