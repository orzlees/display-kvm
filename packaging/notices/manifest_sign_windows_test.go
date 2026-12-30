//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

const winErrorPrivilegeNotHeld = syscall.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD

func isWindowsSymlinkPrivilegeErr(err error) bool {
	return errors.Is(err, winErrorPrivilegeNotHeld)
}

// createWindowsJunctionFallback 在无符号链接创建特权（ERROR_PRIVILEGE_NOT_HELD=1314）时，
// 使用免特权 NTFS 目录联结（cmd /c mklink /J）构造真实重解析点，避免直接 t.Skip 跳过校验。
func createWindowsJunctionFallback(t *testing.T, linkPath, targetDir string) (string, bool) {
	t.Helper()
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("创建联结目标目录失败: %v", err)
	}
	comSpec := os.Getenv("ComSpec")
	if comSpec == "" {
		comSpec = "cmd.exe"
	}
	cmd := exec.Command(comSpec, "/c", "mklink", "/J", linkPath, targetDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J 创建免特权 NTFS 目录联结失败: %v (%s)", err, string(out))
	}
	// 确认 os.Lstat 将目录联结识别为非常规、非真目录重解析点（Go 1.23+ 为 ModeIrregular，旧版为 ModeSymlink）。
	info, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatalf("os.Lstat 目录联结失败: %v", err)
	}
	if info.Mode().IsRegular() || info.IsDir() {
		t.Fatalf("目录联结 %s 意外被识别为普通文件或真目录: mode=%v", linkPath, info.Mode())
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
	return linkPath, true
}
