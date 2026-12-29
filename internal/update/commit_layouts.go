package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func commitMacOSAppLayout(meta StagedReadyMeta, runID string, opts CommitOptions) error {
	liveApp := filepath.Clean(meta.AppBundleDir)
	parentDir := filepath.Dir(liveApp)
	stagedAppName, err := findUniqueStagedAppBundle(filepath.Join(meta.StagedDir, stagePayloadDir))
	if err != nil {
		return err
	}
	stagedApp := filepath.Join(meta.StagedDir, stagePayloadDir, stagedAppName)
	backupPath := filepath.Join(parentDir, backupAppPrefix+runID+backupAppSuffix)

	swapErr := opts.DarwinSwapFn(stagedApp, liveApp)
	if swapErr == nil {
		// RENAME_SWAP 成功后原旧版 .app 位于 stagedApp，立即改名为隐藏非 .app 备份以防 Spotlight/Launchpad 索引。
		if err := opts.RenameFn(stagedApp, backupPath); err != nil {
			_ = opts.DarwinSwapFn(stagedApp, liveApp)
			return fmt.Errorf("隐藏备份旧版 macOS .app 失败（已反向换回）: %w", err)
		}
		if err := syncDirBestEffort(parentDir); err != nil {
			_ = opts.RenameFn(backupPath, stagedApp)
			_ = opts.DarwinSwapFn(stagedApp, liveApp)
			return fmt.Errorf("同步 macOS 应用父目录失败（已反向换回）: %w", err)
		}
		return nil
	}
	if !isExchangeFallbackErr(swapErr) {
		return fmt.Errorf("macOS RENAME_SWAP 原子交换失败: %w", swapErr)
	}
	if err := opts.RenameFn(liveApp, backupPath); err != nil {
		return fmt.Errorf("降级备份旧版 macOS .app 失败: %w", err)
	}
	if err := opts.RenameFn(stagedApp, liveApp); err != nil {
		_ = opts.RenameFn(backupPath, liveApp)
		return fmt.Errorf("降级提交新版 macOS .app 失败（已还原旧版）: %w", err)
	}
	_ = syncDirBestEffort(parentDir)
	return nil
}

func commitLinuxLayout(meta StagedReadyMeta, runID string, opts CommitOptions) error {
	payloadDir := filepath.Join(meta.StagedDir, stagePayloadDir)
	installDir := filepath.Clean(meta.InstallDir)
	backupDir := filepath.Join(installDir, backupPrevPrefix+runID)
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		return fmt.Errorf("创建 Linux 回滚备份目录失败: %w", err)
	}
	var undo []func() error
	rollback := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			_ = undo[i]()
		}
		_ = syncDirBestEffort(installDir)
	}

	if meta.NativeToolsChanged {
		stagedLib := filepath.Join(payloadDir, "lib")
		if _, err := os.Stat(stagedLib); err == nil {
			if err := swapLinuxLibDir(stagedLib, filepath.Join(installDir, "lib"), filepath.Join(backupDir, "lib"), opts, &undo); err != nil {
				rollback()
				return err
			}
		}
	}

	names, err := orderedLinuxCommitNames(payloadDir, meta.NativeToolsChanged)
	if err != nil {
		rollback()
		return err
	}
	if err := replaceTopLevelEntries(payloadDir, installDir, backupDir, names, opts.RenameFn, &undo); err != nil {
		rollback()
		return err
	}
	_ = syncDirBestEffort(installDir)
	return nil
}

func swapLinuxLibDir(stagedLib, liveLib, backupLib string, opts CommitOptions, undo *[]func() error) error {
	if _, err := os.Lstat(liveLib); errors.Is(err, os.ErrNotExist) {
		if err := opts.RenameFn(stagedLib, liveLib); err != nil {
			return fmt.Errorf("首次落盘 Linux lib/ 失败: %w", err)
		}
		*undo = append(*undo, func() error { return opts.RenameFn(liveLib, stagedLib) })
		return nil
	}
	exErr := opts.LinuxExchangeFn(stagedLib, liveLib)
	if exErr == nil {
		if err := opts.RenameFn(stagedLib, backupLib); err != nil {
			_ = opts.LinuxExchangeFn(stagedLib, liveLib)
			return fmt.Errorf("迁移旧版 Linux lib/ 至备份目录失败: %w", err)
		}
		*undo = append(*undo, func() error {
			if err := opts.RenameFn(backupLib, stagedLib); err != nil {
				return err
			}
			if err := opts.LinuxExchangeFn(stagedLib, liveLib); err != nil {
				tmp := backupLib + ".rev"
				if e := opts.RenameFn(liveLib, tmp); e != nil {
					return e
				}
				if e := opts.RenameFn(stagedLib, liveLib); e != nil {
					_ = opts.RenameFn(tmp, liveLib)
					return e
				}
				return opts.RenameFn(tmp, stagedLib)
			}
			return nil
		})
		return nil
	}
	if !isExchangeFallbackErr(exErr) {
		return fmt.Errorf("Linux RENAME_EXCHANGE 交换 lib/ 失败: %w", exErr)
	}
	if err := opts.RenameFn(liveLib, backupLib); err != nil {
		return fmt.Errorf("Linux lib/ 降级备份失败: %w", err)
	}
	*undo = append(*undo, func() error { return opts.RenameFn(backupLib, liveLib) })
	if err := opts.RenameFn(stagedLib, liveLib); err != nil {
		return fmt.Errorf("Linux lib/ 降级替换失败: %w", err)
	}
	*undo = append(*undo, func() error { return opts.RenameFn(liveLib, stagedLib) })
	return nil
}

func commitCoreUnixLayout(meta StagedReadyMeta, runID string, opts CommitOptions) error {
	payloadDir := filepath.Join(meta.StagedDir, stagePayloadDir)
	installDir := filepath.Clean(meta.InstallDir)
	backupDir := filepath.Join(installDir, backupPrevPrefix+runID)
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		return fmt.Errorf("创建核心回滚备份目录失败: %w", err)
	}
	entries, err := os.ReadDir(payloadDir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var undo []func() error
	if err := replaceTopLevelEntries(payloadDir, installDir, backupDir, names, opts.RenameFn, &undo); err != nil {
		for i := len(undo) - 1; i >= 0; i-- {
			_ = undo[i]()
		}
		_ = syncDirBestEffort(installDir)
		return err
	}
	_ = syncDirBestEffort(installDir)
	return nil
}

func commitWindowsLayout(meta StagedReadyMeta, runID string, opts CommitOptions) error {
	payloadDir := filepath.Join(meta.StagedDir, stagePayloadDir)
	installDir := filepath.Clean(meta.InstallDir)
	backupDir := filepath.Join(installDir, backupPrevPrefix+runID)
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		return fmt.Errorf("创建 Windows 回滚备份目录失败: %w", err)
	}
	entries, err := os.ReadDir(payloadDir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// .exe 优先，其余全部顶层元数据与目录按字典序紧随其后，全量对称备份替换（Carbon R3-[P2-1]）。
	sort.Slice(names, func(i, j int) bool {
		ei, ej := strings.HasSuffix(strings.ToLower(names[i]), ".exe"), strings.HasSuffix(strings.ToLower(names[j]), ".exe")
		if ei != ej {
			return ei
		}
		return names[i] < names[j]
	})
	moveRetry := func(src, dst string) error {
		return winMoveWithRetry(src, dst, opts.WinMoveFn, opts.SleepFn)
	}
	var undo []func() error
	if err := replaceTopLevelEntries(payloadDir, installDir, backupDir, names, moveRetry, &undo); err != nil {
		for i := len(undo) - 1; i >= 0; i-- {
			_ = undo[i]()
		}
		return err
	}
	return nil
}

func winMoveWithRetry(src, dst string, moveFn func(string, string, bool) error, sleepFn func(time.Duration)) error {
	// Windows MoveFileExW 对目录传 MOVEFILE_REPLACE_EXISTING 会失败，目录移动（含正移与逆序回滚）必须传 replace=false。
	replace := true
	if info, err := os.Lstat(src); err == nil && info.IsDir() {
		replace = false
	}
	err := moveFn(src, dst, replace)
	for i := 0; err != nil && i < len(winCommitRetryBackoffs); i++ {
		if !isTransientShareErr(err) {
			return err
		}
		sleepFn(winCommitRetryBackoffs[i])
		err = moveFn(src, dst, replace)
	}
	return err
}

func replaceTopLevelEntries(payloadDir, installDir, backupDir string, names []string, moveFn func(string, string) error, undo *[]func() error) error {
	for _, name := range names {
		staged, live, backup := filepath.Join(payloadDir, name), filepath.Join(installDir, name), filepath.Join(backupDir, name)
		if _, err := os.Lstat(live); err == nil {
			if err := moveFn(live, backup); err != nil {
				return fmt.Errorf("备份旧文件失败 (%s): %w", name, err)
			}
			b, l := backup, live
			*undo = append(*undo, func() error { return moveFn(b, l) })
		}
		if err := moveFn(staged, live); err != nil {
			return fmt.Errorf("替换新文件失败 (%s): %w", name, err)
		}
		l, s := live, staged
		*undo = append(*undo, func() error { return moveFn(l, s) })
	}
	return nil
}

func orderedLinuxCommitNames(payloadDir string, nativeToolsChanged bool) ([]string, error) {
	entries, err := os.ReadDir(payloadDir)
	if err != nil {
		return nil, err
	}
	skipNative := map[string]bool{"ddcutil": true, "busctl": true, "udevadm": true, "bundled-tools.json": true, "sources": true}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if name == "lib" || (!nativeToolsChanged && skipNative[name]) {
			continue
		}
		names = append(names, name)
	}
	rank := func(name string) int {
		if skipNative[name] {
			return 1
		}
		if name == "displaykvm" || name == "displaykvmd" || name == "displaykvm-cli" {
			return 2
		}
		return 3
	}
	sort.Slice(names, func(i, j int) bool {
		if ri, rj := rank(names[i]), rank(names[j]); ri != rj {
			return ri < rj
		}
		return names[i] < names[j]
	})
	return names, nil
}
