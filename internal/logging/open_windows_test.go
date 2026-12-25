//go:build windows

package logging

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/orzlee/displayKvm/internal/winsec"
)

func TestOpenWindowsAccessMaskAndShareMode(t *testing.T) {
	const fileWriteData uint32 = 0x00000002

	if windowsLogAppendAccess&windowsFileAppendData == 0 {
		t.Fatalf("windowsLogAppendAccess (%#x) must include FILE_APPEND_DATA (%#x)", windowsLogAppendAccess, windowsFileAppendData)
	}
	if windowsLogAppendAccess&winsec.GenericWrite != 0 {
		t.Fatalf("windowsLogAppendAccess (%#x) must not include GENERIC_WRITE (%#x)", windowsLogAppendAccess, winsec.GenericWrite)
	}
	if windowsLogAppendAccess&fileWriteData != 0 {
		t.Fatalf("windowsLogAppendAccess (%#x) must not include FILE_WRITE_DATA (%#x)", windowsLogAppendAccess, fileWriteData)
	}

	wantShare := uint32(syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE)
	if windowsLogShareMode&wantShare != wantShare {
		t.Fatalf("windowsLogShareMode (%#x) must include FILE_SHARE_READ|FILE_SHARE_WRITE (%#x)", windowsLogShareMode, wantShare)
	}
}

func TestOpenWindowsACLPolicy(t *testing.T) {
	const sampleSID = "S-1-5-21-1000-2000-3000-1001"
	policy := windowsLogFileACLPolicy(sampleSID)
	if policy.CurrentSID != sampleSID {
		t.Fatalf("CurrentSID = %q, want %q", policy.CurrentSID, sampleSID)
	}
	if policy.Owner != winsec.OwnerCurrentOrAdmin {
		t.Fatalf("Owner = %v, want OwnerCurrentOrAdmin", policy.Owner)
	}
	if !policy.PrivateOnly {
		t.Fatalf("PrivateOnly = false, want true")
	}
	if policy.AllowAddSubdirectory {
		t.Fatalf("AllowAddSubdirectory = true, want false")
	}
	if !policy.RejectUnknownMaskBits {
		t.Fatalf("RejectUnknownMaskBits = false, want true")
	}
}

func TestOpenWindowsAppendPreservesExistingContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "displaykvm.log")

	f1, size1, err := openAppendPrivateFile(path)
	if err != nil {
		t.Fatalf("first openAppendPrivateFile() error: %v", err)
	}
	if size1 != 0 {
		_ = f1.Close()
		t.Fatalf("initial size = %d, want 0", size1)
	}
	if _, err := f1.WriteString("line-one\n"); err != nil {
		_ = f1.Close()
		t.Fatalf("first write error: %v", err)
	}
	if err := f1.Close(); err != nil {
		t.Fatalf("first close error: %v", err)
	}

	f2, size2, err := openAppendPrivateFile(path)
	if err != nil {
		t.Fatalf("second openAppendPrivateFile() error: %v", err)
	}
	if size2 != int64(len("line-one\n")) {
		_ = f2.Close()
		t.Fatalf("reopened size = %d, want %d", size2, len("line-one\n"))
	}
	if _, err := f2.WriteString("line-two\n"); err != nil {
		_ = f2.Close()
		t.Fatalf("second write error: %v", err)
	}
	if err := f2.Close(); err != nil {
		t.Fatalf("second close error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if got := string(data); got != "line-one\nline-two\n" {
		t.Fatalf("file content = %q, want %q", got, "line-one\nline-two\n")
	}
}
