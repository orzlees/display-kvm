package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func setupStagedDirForCommit(t *testing.T, parentDir, stateDir, installDir, appBundleDir string, topo Topology, nativeChanged bool, payloadFiles map[string]string) (StagedReadyMeta, string) {
	t.Helper()
	stageDir := filepath.Join(parentDir, StageDirPrefix+"v2.0.0-11223344")
	payloadDir := filepath.Join(stageDir, stagePayloadDir)
	if err := os.MkdirAll(payloadDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var sumLines []string
	var entries []StagedFileEntry
	for rel, content := range payloadFiles {
		full := filepath.Join(payloadDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256([]byte(content))
		hexH := hex.EncodeToString(h[:])
		sumLines = append(sumLines, fmt.Sprintf("%s  %s\n", hexH, rel))
		if !strings.HasPrefix(rel, "lib/") && !strings.HasPrefix(rel, "licenses/") && !strings.HasPrefix(rel, "DisplayKvm.app/") {
			entries = append(entries, StagedFileEntry{RelPath: stagePayloadDir + "/" + rel, TargetPath: rel, SHA256: hexH})
		}
	}
	sumsName := "SHA256SUMS"
	if topo == TopologyLinuxMerged {
		sumsName = "SHA256SUMS.core"
	}
	sumsFull := filepath.Join(payloadDir, sumsName)
	if err := os.WriteFile(sumsFull, []byte(strings.Join(sumLines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	sumsSHA, _, _ := hashFileSHA256(sumsFull)

	meta := StagedReadyMeta{
		SchemaVersion:      StateSchemaVersion,
		Version:            "v2.0.0",
		Topology:           topo,
		InstallDir:         installDir,
		AppBundleDir:       appBundleDir,
		StagedDir:          stageDir,
		AssetNames:         []string{"pkg"},
		NativeToolsChanged: nativeChanged,
		ChecksumFiles:      map[string]string{stagePayloadDir + "/" + sumsName: sumsSHA},
		Files:              entries,
		CreatedAt:          time.Now().UTC().Format(time.RFC3339),
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	raw = append(raw, '\n')
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(stageDir, StagedReadyFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if stateDir != "" {
		if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, raw); err != nil {
			t.Fatal(err)
		}
	}
	return meta, digest
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		return resolved
	}
	return dir
}

func TestCommitStagedUpdate_MacOSSwapHiddenBackupAndRollback(t *testing.T) {
	t.Run("real_or_swap_creates_hidden_non_app_backup", func(t *testing.T) {
		root := realTempDir(t)
		stateDir := filepath.Join(root, "state")
		liveApp := filepath.Join(root, "DisplayKvm.app")
		liveBin := filepath.Join(liveApp, "Contents", "MacOS", "displaykvm")
		if err := os.MkdirAll(filepath.Dir(liveBin), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(liveBin, []byte("v1-app"), 0o755); err != nil {
			t.Fatal(err)
		}
		meta, digest := setupStagedDirForCommit(t, root, stateDir, filepath.Dir(liveBin), liveApp, TopologyMacOSApp, false, map[string]string{
			"DisplayKvm.app/Contents/MacOS/displaykvm": "v2-app",
		})
		opts := CommitOptions{StateDir: stateDir, RunID: "abcd1234", ExpectedMetaSHA256: digest, GOOS: "darwin"}
		if runtime.GOOS == "darwin" {
			// P2-5：断言真实命中 SYS_renameatx_np（RENAME_SWAP），绝不静默降级为对 liveApp 的两步改名。
			opts.RenameFn = func(oldp, newp string) error {
				if filepath.Clean(oldp) == filepath.Clean(liveApp) {
					t.Fatalf("Darwin 上应命中 SYS_renameatx_np 而非降级两步改名 liveApp: %s -> %s", oldp, newp)
				}
				return os.Rename(oldp, newp)
			}
		} else {
			opts.DarwinSwapFn = func(a, b string) error { return syscall.ENOTSUP }
		}
		if err := CommitStagedUpdate(meta, opts); err != nil {
			t.Fatalf("macOS 提交失败: %v", err)
		}
		if got, _ := os.ReadFile(liveBin); string(got) != "v2-app" {
			t.Fatalf("活体 .app 未更新: got=%q", got)
		}
		backup := filepath.Join(root, ".displaykvm-backup-abcd1234.bak")
		if got, _ := os.ReadFile(filepath.Join(backup, "Contents", "MacOS", "displaykvm")); string(got) != "v1-app" {
			t.Fatalf("隐藏非 .app 备份未保留旧版: got=%q", got)
		}
		if _, err := os.Stat(meta.StagedDir); !os.IsNotExist(err) {
			t.Fatalf("提交成功后应清理 stageDir")
		}
		if _, err := os.Stat(StagedReadyPath(stateDir)); !os.IsNotExist(err) {
			t.Fatalf("提交成功后应清理 stateDir/staged-ready.json")
		}
	})

	t.Run("swap_post_rename_failure_reverses_swap", func(t *testing.T) {
		root := t.TempDir()
		liveApp := filepath.Join(root, "DisplayKvm.app")
		liveBin := filepath.Join(liveApp, "Contents", "MacOS", "displaykvm")
		_ = os.MkdirAll(filepath.Dir(liveBin), 0o755)
		_ = os.WriteFile(liveBin, []byte("v1-orig"), 0o755)

		meta, digest := setupStagedDirForCommit(t, root, "", filepath.Dir(liveBin), liveApp, TopologyMacOSApp, false, map[string]string{
			"DisplayKvm.app/Contents/MacOS/displaykvm": "v2-new",
		})
		swapped := 0
		swapSim := func(a, b string) error {
			swapped++
			tmp := filepath.Join(root, ".sim-swap")
			if err := os.Rename(a, tmp); err != nil {
				return err
			}
			if err := os.Rename(b, a); err != nil {
				return err
			}
			return os.Rename(tmp, b)
		}
		err := CommitStagedUpdate(meta, CommitOptions{
			RunID: "fail0001", ExpectedMetaSHA256: digest, GOOS: "darwin",
			DarwinSwapFn: swapSim,
			RenameFn: func(oldp, newp string) error {
				if strings.HasSuffix(newp, ".bak") {
					return errors.New("injected backup rename error")
				}
				return os.Rename(oldp, newp)
			},
		})
		if err == nil {
			t.Fatal("预期后置改名失败报错")
		}
		if swapped != 2 {
			t.Fatalf("预期正向+反向共 2 次 swap，实际=%d", swapped)
		}
		if got, _ := os.ReadFile(liveBin); string(got) != "v1-orig" {
			t.Fatalf("反向换回失败，liveBin=%q", got)
		}
	})

	t.Run("renamed_live_app_bundle_preserved_on_commit", func(t *testing.T) {
		root := realTempDir(t)
		stateDir := filepath.Join(root, "state")
		liveApp := filepath.Join(root, "我的 Display KVM.app")
		liveBin := filepath.Join(liveApp, "Contents", "MacOS", "displaykvm")
		_ = os.MkdirAll(filepath.Dir(liveBin), 0o755)
		_ = os.WriteFile(liveBin, []byte("v1-renamed"), 0o755)
		// 归档内部仍是官方 DisplayKvm.app，提交后应保留用户自定义的“我的 Display KVM.app”名称。
		meta, digest := setupStagedDirForCommit(t, root, stateDir, filepath.Dir(liveBin), liveApp, TopologyMacOSApp, false, map[string]string{
			"DisplayKvm.app/Contents/MacOS/displaykvm": "v2-renamed",
		})
		opts := CommitOptions{StateDir: stateDir, RunID: "renm0001", ExpectedMetaSHA256: digest, GOOS: "darwin"}
		if runtime.GOOS != "darwin" {
			opts.DarwinSwapFn = func(a, b string) error { return syscall.ENOTSUP }
		}
		if err := CommitStagedUpdate(meta, opts); err != nil {
			t.Fatalf("重命名 .app 提交失败: %v", err)
		}
		if got, _ := os.ReadFile(liveBin); string(got) != "v2-renamed" {
			t.Fatalf("用户自定义名称 .app 未就地更新: got=%q", got)
		}
	})
}

func TestCommitStagedUpdate_LinuxKthStepRollbackAndENOSYSFallback(t *testing.T) {
	// 场景 A：原生工具变化 + renameat2 返 ENOSYS 自动回退两步改名 + 第 k 步注入失败全量逆序回滚
	for failAt := 1; failAt <= 6; failAt++ {
		t.Run(fmt.Sprintf("enosys_fallback_fail_at_%d", failAt), func(t *testing.T) {
			root := t.TempDir()
			liveDir := filepath.Join(root, "live")
			_ = os.MkdirAll(filepath.Join(liveDir, "lib"), 0o755)
			_ = os.WriteFile(filepath.Join(liveDir, "lib", "a.so"), []byte("lib-v1"), 0o644)
			_ = os.WriteFile(filepath.Join(liveDir, "ddcutil"), []byte("tool-v1"), 0o755)
			_ = os.WriteFile(filepath.Join(liveDir, "displaykvm"), []byte("gui-v1"), 0o755)
			_ = os.WriteFile(filepath.Join(liveDir, "displaykvmd"), []byte("daemon-v1"), 0o755)
			_ = os.WriteFile(filepath.Join(liveDir, "manifest.core.json"), []byte("meta-v1"), 0o644)

			meta, digest := setupStagedDirForCommit(t, liveDir, "", liveDir, "", TopologyLinuxMerged, true, map[string]string{
				"lib/a.so":           "lib-v2",
				"ddcutil":            "tool-v2",
				"displaykvm":         "gui-v2",
				"displaykvmd":        "daemon-v2",
				"manifest.core.json": "meta-v2",
			})
			step := 0
			err := CommitStagedUpdate(meta, CommitOptions{
				RunID: "lnx00001", ExpectedMetaSHA256: digest, GOOS: "linux",
				LinuxExchangeFn: func(string, string) error { return syscall.ENOSYS },
				RenameFn: func(oldp, newp string) error {
					step++
					if step == failAt {
						return fmt.Errorf("injected fail at step %d", failAt)
					}
					return os.Rename(oldp, newp)
				},
			})
			if err == nil {
				t.Fatalf("failAt=%d 预期提交失败", failAt)
			}
			// 验证所有活体文件（含 lib/a.so）已 100% 逆序还原为 v1
			for rel, want := range map[string]string{
				"lib/a.so":           "lib-v1",
				"ddcutil":            "tool-v1",
				"displaykvm":         "gui-v1",
				"displaykvmd":        "daemon-v1",
				"manifest.core.json": "meta-v1",
			} {
				if got, _ := os.ReadFile(filepath.Join(liveDir, filepath.FromSlash(rel))); string(got) != want {
					t.Fatalf("failAt=%d 回滚后 %s 内容错误: got=%q want=%q", failAt, rel, got, want)
				}
			}
		})
	}

	// 场景 B：NativeToolsChanged == false 时跳过 lib/ 与原生工具
	t.Run("skip_lib_and_tools_when_unchanged", func(t *testing.T) {
		root := t.TempDir()
		liveDir := filepath.Join(root, "live")
		_ = os.MkdirAll(filepath.Join(liveDir, "lib"), 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "lib", "a.so"), []byte("lib-v1-keep"), 0o644)
		_ = os.WriteFile(filepath.Join(liveDir, "ddcutil"), []byte("tool-v1-keep"), 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "displaykvm"), []byte("gui-v1"), 0o755)

		meta, digest := setupStagedDirForCommit(t, liveDir, "", liveDir, "", TopologyLinuxMerged, false, map[string]string{
			"lib/a.so":   "lib-v2-should-skip",
			"ddcutil":    "tool-v2-should-skip",
			"displaykvm": "gui-v2",
		})
		if err := CommitStagedUpdate(meta, CommitOptions{
			RunID: "lnx00002", ExpectedMetaSHA256: digest, GOOS: "linux",
			LinuxExchangeFn: func(string, string) error { t.Fatal("NativeToolsChanged=false 不得调用 exchange"); return nil },
		}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(filepath.Join(liveDir, "lib", "a.so")); string(got) != "lib-v1-keep" {
			t.Fatalf("lib/ 不应被替换: got=%q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(liveDir, "ddcutil")); string(got) != "tool-v1-keep" {
			t.Fatalf("ddcutil 不应被替换: got=%q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(liveDir, "displaykvm")); string(got) != "gui-v2" {
			t.Fatalf("displaykvm 应已更新: got=%q", got)
		}
	})
}

func TestCommitStagedUpdate_WindowsSymmetricBackupRetryAndRollback(t *testing.T) {
	t.Run("retry_3_backoffs_100_250_500ms_then_succeed", func(t *testing.T) {
		root := t.TempDir()
		liveDir := filepath.Join(root, "winlive")
		_ = os.MkdirAll(liveDir, 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "displaykvm.exe"), []byte("gui-v1"), 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "displaykvmd.exe"), []byte("daemon-v1"), 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "manifest.json"), []byte("meta-v1"), 0o644)
		_ = os.MkdirAll(filepath.Join(liveDir, "licenses", "displaykvm"), 0o755)
		_ = os.WriteFile(filepath.Join(liveDir, "licenses", "displaykvm", "LICENSE"), []byte("lic-v1"), 0o644)

		meta, digest := setupStagedDirForCommit(t, liveDir, "", liveDir, "", TopologyWindowsDesktop, false, map[string]string{
			"displaykvm.exe":              "gui-v2",
			"displaykvmd.exe":             "daemon-v2",
			"manifest.json":               "meta-v2",
			"licenses/displaykvm/LICENSE": "lic-v2",
		})
		var sleeps []time.Duration
		flakyCount := 0
		err := CommitStagedUpdate(meta, CommitOptions{
			RunID: "win00001", ExpectedMetaSHA256: digest, GOOS: "windows",
			SleepFn: func(d time.Duration) { sleeps = append(sleeps, d) },
			WinMoveFn: func(src, dst string, replace bool) error {
				if info, statErr := os.Lstat(src); statErr == nil && info.IsDir() && replace {
					return syscall.EINVAL // 严格模拟 Windows MoveFileExW 拒绝目录携带 MOVEFILE_REPLACE_EXISTING
				}
				if filepath.Base(dst) == "displaykvm.exe" && flakyCount < 3 {
					flakyCount++
					return ErrTransientShareViolation
				}
				return os.Rename(src, dst)
			},
		})
		if err != nil {
			t.Fatalf("第 3 次退避重试后应成功: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(liveDir, "licenses", "displaykvm", "LICENSE")); string(got) != "lic-v2" {
			t.Fatalf("Windows 目录树未更新: got=%q", got)
		}
		wantBackoffs := []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond}
		if len(sleeps) != len(wantBackoffs) {
			t.Fatalf("退避次数错误: got=%v want=%v", sleeps, wantBackoffs)
		}
		for i, w := range wantBackoffs {
			if sleeps[i] != w {
				t.Fatalf("第 %d 次退避时长错误: got=%v want=%v", i, sleeps[i], w)
			}
		}
		if got, _ := os.ReadFile(filepath.Join(liveDir, "manifest.json")); string(got) != "meta-v2" {
			t.Fatalf("元数据未更新: got=%q", got)
		}
	})

	t.Run("kth_step_failure_on_metadata_rolls_back_all_exe_and_meta", func(t *testing.T) {
		root := t.TempDir()
		liveDir := filepath.Join(root, "winlive-rb")
		_ = os.MkdirAll(liveDir, 0o755)
		orig := map[string]string{
			"displaykvm.exe":              "gui-v1",
			"displaykvmd.exe":             "daemon-v1",
			"manifest.json":               "meta-v1",
			"README.txt":                  "readme-v1",
			"licenses/displaykvm/LICENSE": "lic-v1",
		}
		for k, v := range orig {
			full := filepath.Join(liveDir, filepath.FromSlash(k))
			_ = os.MkdirAll(filepath.Dir(full), 0o755)
			_ = os.WriteFile(full, []byte(v), 0o644)
		}
		meta, digest := setupStagedDirForCommit(t, liveDir, "", liveDir, "", TopologyWindowsDesktop, false, map[string]string{
			"displaykvm.exe":              "gui-v2",
			"displaykvmd.exe":             "daemon-v2",
			"manifest.json":               "meta-v2",
			"README.txt":                  "readme-v2",
			"licenses/displaykvm/LICENSE": "lic-v2",
		})
		err := CommitStagedUpdate(meta, CommitOptions{
			RunID: "win00002", ExpectedMetaSHA256: digest, GOOS: "windows",
			SleepFn: func(time.Duration) {},
			WinMoveFn: func(src, dst string, replace bool) error {
				if info, statErr := os.Lstat(src); statErr == nil && info.IsDir() && replace {
					return syscall.EINVAL // 正移与逆序回滚目录均严禁传 replace=true
				}
				if filepath.Base(dst) == "README.txt" && filepath.Dir(src) == filepath.Join(meta.StagedDir, stagePayloadDir) {
					return ErrTransientShareViolation // 仅在正向提交阶段耗尽 3 次退避，触发全量逆序回滚
				}
				return os.Rename(src, dst)
			},
		})
		if err == nil {
			t.Fatal("预期元数据替换耗尽重试失败")
		}
		for k, want := range orig {
			if got, _ := os.ReadFile(filepath.Join(liveDir, filepath.FromSlash(k))); string(got) != want {
				t.Fatalf("Windows 全量对称回滚失败 (%s): got=%q want=%q", k, got, want)
			}
		}
	})
}

func TestCleanupPostUpdateBackups(t *testing.T) {
	dir := t.TempDir()
	mustRemove := []string{
		".displaykvm-backup-12345678.bak",
		".displaykvm-prev-abcdef01",
		".displaykvm-relay-11223344.exe",
		"displaykvm.exe.old.deadbeef",
	}
	mustKeep := []string{"displaykvm", "user.old.txt", "settings.json"}
	for _, n := range mustRemove {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	for _, n := range mustKeep {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("keep"), 0o644)
	}
	if err := CleanupPostUpdateBackups(dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range mustRemove {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Fatalf("应已清理旧备份: %s", n)
		}
	}
	for _, n := range mustKeep {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("误删无关文件: %s", n)
		}
	}
}

func TestVerifyStagedLibAgainstSums_MissingLibDirBehavior(t *testing.T) {
	t.Run("rejects_missing_lib_dir_when_sums_expect_lib_entries", func(t *testing.T) {
		payload := t.TempDir()
		sumContent := strings.Repeat("a", 64) + "  lib/libfoo.so\n" + strings.Repeat("b", 64) + "  displaykvmd\n"
		if err := os.WriteFile(filepath.Join(payload, "SHA256SUMS.core"), []byte(sumContent), 0o600); err != nil {
			t.Fatal(err)
		}
		err := verifyStagedLibAgainstSums(payload, TopologyLinuxMerged)
		if err == nil || !strings.Contains(err.Error(), "lib/") {
			t.Fatalf("预期 lib/ 整目录缺失报错，实际: %v", err)
		}
	})

	t.Run("allows_missing_lib_dir_when_sums_have_zero_lib_entries", func(t *testing.T) {
		payload := t.TempDir()
		sumContent := strings.Repeat("b", 64) + "  displaykvmd\n"
		if err := os.WriteFile(filepath.Join(payload, "SHA256SUMS"), []byte(sumContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyStagedLibAgainstSums(payload, TopologyCoreOnly); err != nil {
			t.Fatalf("SHA256SUMS 无 lib/ 条目时应允许缺失 lib/，实际: %v", err)
		}
	})
}
