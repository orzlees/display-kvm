package cmdruntest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIsTransientReadyFileErrTruthTable(t *testing.T) {
	otherErr := errors.New("boom")
	wrappedSharing := &os.PathError{Op: "open", Path: "ready", Err: winErrSharingViolation}
	wrappedAccess := fmt.Errorf("rename blocked: %w", winErrAccessDenied)
	wrappedNotExist := &os.PathError{Op: "open", Path: "ready", Err: os.ErrNotExist}
	wrappedPerm := &os.PathError{Op: "open", Path: "ready", Err: os.ErrPermission}

	cases := []struct {
		name      string
		goos      string
		err       error
		wantLock  bool
		wantReady bool
	}{
		{"windows_nil", "windows", nil, false, false},
		{"windows_sharing_violation", "windows", winErrSharingViolation, true, true},
		{"windows_wrapped_sharing", "windows", wrappedSharing, true, true},
		{"windows_access_denied", "windows", winErrAccessDenied, true, true},
		{"windows_wrapped_access", "windows", wrappedAccess, true, true},
		{"windows_not_exist", "windows", wrappedNotExist, false, true},
		{"windows_permission", "windows", wrappedPerm, false, false},
		{"windows_other", "windows", otherErr, false, false},

		{"darwin_sharing_violation", "darwin", winErrSharingViolation, false, false},
		{"darwin_access_denied", "darwin", winErrAccessDenied, false, false},
		{"darwin_not_exist", "darwin", wrappedNotExist, false, true},
		{"darwin_permission", "darwin", wrappedPerm, false, false},
		{"darwin_other", "darwin", otherErr, false, false},

		{"linux_sharing_violation", "linux", winErrSharingViolation, false, false},
		{"linux_access_denied", "linux", winErrAccessDenied, false, false},
		{"linux_not_exist", "linux", wrappedNotExist, false, true},
		{"linux_permission", "linux", wrappedPerm, false, false},
		{"linux_other", "linux", otherErr, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isWindowsTransientLockErr(tc.goos, tc.err); got != tc.wantLock {
				t.Fatalf("isWindowsTransientLockErr(%q, %v) = %t, want %t", tc.goos, tc.err, got, tc.wantLock)
			}
			if got := IsTransientReadyFileErrForOS(tc.goos, tc.err); got != tc.wantReady {
				t.Fatalf("IsTransientReadyFileErrForOS(%q, %v) = %t, want %t", tc.goos, tc.err, got, tc.wantReady)
			}
		})
	}

	if !IsTransientReadyFileErr(os.ErrNotExist) {
		t.Fatal("IsTransientReadyFileErr must treat os.ErrNotExist as transient on every OS")
	}
	if IsTransientReadyFileErr(otherErr) {
		t.Fatal("IsTransientReadyFileErr must reject generic errors")
	}
	if got, want := IsTransientReadyFileErr(winErrSharingViolation), runtime.GOOS == "windows"; got != want {
		t.Fatalf("IsTransientReadyFileErr(Errno(32)) = %t, want %t on %s", got, want, runtime.GOOS)
	}
}

func TestWriteReadyPIDForOS(t *testing.T) {
	t.Run("windows_retries_transient_twice_then_succeeds", func(t *testing.T) {
		var attempts, sleeps int
		var removed bool
		var wrotePath string
		var wroteData []byte

		err := writeReadyPIDForOS(
			"windows",
			"/tmp/ready",
			4321,
			func(path string, data []byte, perm os.FileMode) error {
				wrotePath = path
				wroteData = append([]byte(nil), data...)
				return nil
			},
			func(oldpath, newpath string) error {
				attempts++
				if attempts == 1 {
					return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: winErrSharingViolation}
				}
				if attempts == 2 {
					return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: winErrAccessDenied}
				}
				return nil
			},
			func(path string) error {
				removed = true
				return nil
			},
			func(d time.Duration) {
				sleeps++
			},
		)
		if err != nil {
			t.Fatalf("expected success after transient retries, got %v", err)
		}
		if wrotePath != "/tmp/ready.pending" || string(wroteData) != "4321" {
			t.Fatalf("unexpected pending write: path=%q data=%q", wrotePath, string(wroteData))
		}
		if attempts != 3 || sleeps != 2 || removed {
			t.Fatalf("unexpected counts: attempts=%d sleeps=%d removed=%t", attempts, sleeps, removed)
		}
	})

	t.Run("windows_exhausts_20_attempts_without_trailing_sleep", func(t *testing.T) {
		var attempts, sleeps int
		var removedPath string

		err := writeReadyPIDForOS(
			"windows",
			"/tmp/ready",
			42,
			func(string, []byte, os.FileMode) error { return nil },
			func(oldpath, newpath string) error {
				attempts++
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: winErrSharingViolation}
			},
			func(path string) error {
				removedPath = path
				return nil
			},
			func(time.Duration) {
				sleeps++
			},
		)
		if !errors.Is(err, winErrSharingViolation) {
			t.Fatalf("expected wrapped sharing violation, got %v", err)
		}
		if attempts != 20 || sleeps != 19 || removedPath != "/tmp/ready.pending" {
			t.Fatalf("unexpected exhaustion state: attempts=%d sleeps=%d removed=%q", attempts, sleeps, removedPath)
		}
	})

	t.Run("windows_not_exist_fails_immediately", func(t *testing.T) {
		var attempts, sleeps int
		var removed bool

		err := writeReadyPIDForOS(
			"windows",
			"/tmp/ready",
			42,
			func(string, []byte, os.FileMode) error { return nil },
			func(string, string) error {
				attempts++
				return os.ErrNotExist
			},
			func(string) error {
				removed = true
				return nil
			},
			func(time.Duration) {
				sleeps++
			},
		)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist, got %v", err)
		}
		if attempts != 1 || sleeps != 0 || !removed {
			t.Fatalf("write end must not retry os.ErrNotExist: attempts=%d sleeps=%d removed=%t", attempts, sleeps, removed)
		}
	})

	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos+"_sharing_violation_fails_immediately", func(t *testing.T) {
			var attempts, sleeps int
			var removed bool

			err := writeReadyPIDForOS(
				goos,
				"/tmp/ready",
				42,
				func(string, []byte, os.FileMode) error { return nil },
				func(string, string) error {
					attempts++
					return winErrSharingViolation
				},
				func(string) error {
					removed = true
					return nil
				},
				func(time.Duration) {
					sleeps++
				},
			)
			if !errors.Is(err, winErrSharingViolation) {
				t.Fatalf("expected Errno(32), got %v", err)
			}
			if attempts != 1 || sleeps != 0 || !removed {
				t.Fatalf("%s must not retry Errno(32): attempts=%d sleeps=%d removed=%t", goos, attempts, sleeps, removed)
			}
		})
	}

	t.Run("invalid_arguments", func(t *testing.T) {
		if err := WriteReadyPID("", 10); err == nil {
			t.Fatal("empty readyPath must fail")
		}
		if err := WriteReadyPID("/tmp/ready", 0); err == nil {
			t.Fatal("non-positive pid must fail")
		}
	})

	t.Run("real_write_publishes_ready_and_cleans_pending", func(t *testing.T) {
		readyPath := filepath.Join(t.TempDir(), "ready")
		if err := WriteReadyPID(readyPath, 9876); err != nil {
			t.Fatalf("WriteReadyPID failed: %v", err)
		}
		data, err := os.ReadFile(readyPath)
		if err != nil {
			t.Fatalf("read readyPath failed: %v", err)
		}
		if string(data) != "9876" {
			t.Fatalf("unexpected ready file content: %q", string(data))
		}
		if _, err := os.Stat(readyPath + ".pending"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("pending file must be cleaned up, stat err=%v", err)
		}
	})
}

func TestWaitReadyPIDForOS(t *testing.T) {
	t.Run("windows_retries_not_exist_and_lock_errors_then_parses_crlf", func(t *testing.T) {
		seq := []struct {
			data []byte
			err  error
		}{
			{nil, &os.PathError{Op: "open", Path: "ready", Err: os.ErrNotExist}},
			{nil, &os.PathError{Op: "open", Path: "ready", Err: winErrSharingViolation}},
			{nil, &os.PathError{Op: "open", Path: "ready", Err: winErrAccessDenied}},
			{[]byte("42\r\n"), nil},
		}
		var calls int
		pid, err := waitReadyPIDForOS("windows", "/tmp/ready", 200*time.Millisecond, nil, func(string) ([]byte, error) {
			idx := calls
			calls++
			if idx >= len(seq) {
				idx = len(seq) - 1
			}
			return seq[idx].data, seq[idx].err
		})
		if err != nil || pid != 42 || calls != 4 {
			t.Fatalf("got pid=%d err=%v calls=%d, want pid=42 err=nil calls=4", pid, err, calls)
		}
	})

	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos+"_sharing_violation_fails_on_first_call", func(t *testing.T) {
			var calls int
			_, err := waitReadyPIDForOS(goos, "/tmp/ready", 200*time.Millisecond, nil, func(string) ([]byte, error) {
				calls++
				return nil, winErrSharingViolation
			})
			if !errors.Is(err, winErrSharingViolation) || calls != 1 {
				t.Fatalf("%s must fail immediately: calls=%d err=%v", goos, calls, err)
			}
		})
	}

	t.Run("process_done_final_read_returns_valid_pid", func(t *testing.T) {
		processDone := make(chan struct{})
		var calls int
		pid, err := waitReadyPIDForOS("windows", "/tmp/ready", 200*time.Millisecond, processDone, func(string) ([]byte, error) {
			calls++
			if calls == 1 {
				close(processDone)
				return nil, os.ErrNotExist
			}
			return []byte("77\r\n"), nil
		})
		if err != nil || pid != 77 || calls != 2 {
			t.Fatalf("expected final read after processDone to succeed: pid=%d err=%v calls=%d", pid, err, calls)
		}
	})

	t.Run("process_done_final_read_preserves_corrupt_pid_error", func(t *testing.T) {
		processDone := make(chan struct{})
		var calls int
		_, err := waitReadyPIDForOS("windows", "/tmp/ready", 200*time.Millisecond, processDone, func(string) ([]byte, error) {
			calls++
			if calls == 1 {
				close(processDone)
				return nil, os.ErrNotExist
			}
			return []byte("not-a-pid"), nil
		})
		if err == nil || !strings.Contains(err.Error(), "invalid ready pid") || calls != 2 {
			t.Fatalf("expected corrupt pid parse error on final read, got err=%v calls=%d", err, calls)
		}
	})

	t.Run("process_done_still_locked_reports_last_transient_error", func(t *testing.T) {
		processDone := make(chan struct{})
		close(processDone)
		var calls int
		_, err := waitReadyPIDForOS("windows", "/tmp/ready", 200*time.Millisecond, processDone, func(string) ([]byte, error) {
			calls++
			return nil, &os.PathError{Op: "open", Path: "ready", Err: winErrSharingViolation}
		})
		if err == nil || !errors.Is(err, winErrSharingViolation) || !strings.Contains(err.Error(), "last transient error") {
			t.Fatalf("expected processDone failure with wrapped lastErr, got %v", err)
		}
		if calls != 2 {
			t.Fatalf("expected initial read + final read on processDone, got calls=%d", calls)
		}
	})

	t.Run("timeout_with_last_sharing_violation_reports_wrapped_error", func(t *testing.T) {
		_, err := waitReadyPIDForOS("windows", "/tmp/ready", 25*time.Millisecond, nil, func(string) ([]byte, error) {
			return nil, &os.PathError{Op: "open", Path: "ready", Err: winErrSharingViolation}
		})
		if err == nil || !errors.Is(err, winErrSharingViolation) || !strings.Contains(err.Error(), "last transient error") {
			t.Fatalf("expected timeout with last transient error wrapped, got %v", err)
		}
	})

	t.Run("invalid_arguments", func(t *testing.T) {
		if _, err := WaitReadyPID("", time.Second, nil); err == nil {
			t.Fatal("empty readyPath must fail")
		}
		if _, err := WaitReadyPID("/tmp/ready", 0, nil); err == nil {
			t.Fatal("non-positive timeout must fail")
		}
	})

	t.Run("real_write_and_wait_roundtrip", func(t *testing.T) {
		readyPath := filepath.Join(t.TempDir(), "ready")
		if err := WriteReadyPID(readyPath, 13579); err != nil {
			t.Fatalf("WriteReadyPID failed: %v", err)
		}
		pid, err := WaitReadyPID(readyPath, 200*time.Millisecond, nil)
		if err != nil || pid != 13579 {
			t.Fatalf("WaitReadyPID = (%d, %v), want (13579, nil)", pid, err)
		}
	})
}

func TestParseReadyPID(t *testing.T) {
	if pid, err := parseReadyPID([]byte("42\r\n")); err != nil || pid != 42 {
		t.Fatalf("parseReadyPID(\"42\\r\\n\") = (%d, %v), want (42, nil)", pid, err)
	}

	invalid := []string{"0", "-1", "+42", "", "   ", "12 34", "abc", "42x", "99999999999999999999999999"}
	for _, raw := range invalid {
		if pid, err := parseReadyPID([]byte(raw)); err == nil {
			t.Fatalf("parseReadyPID(%q) unexpectedly succeeded with pid=%d", raw, pid)
		}
	}
}
