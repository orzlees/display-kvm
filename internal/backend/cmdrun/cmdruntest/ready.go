package cmdruntest

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// Windows 瞬态文件锁错误码（ERROR_ACCESS_DENIED=5, ERROR_SHARING_VIOLATION=32）。
	// 仅允许在 goos=="windows" 门禁下匹配，避免与 Unix EIO(5)/EPIPE(32) 数值混淆。
	winErrAccessDenied     = syscall.Errno(5)
	winErrSharingViolation = syscall.Errno(32)

	writeRenameMaxAttempts = 20
	writeRenameRetryDelay  = 10 * time.Millisecond
	waitPollInterval       = 5 * time.Millisecond
)

// isWindowsTransientLockErr 判断错误是否属于 Windows 文件竞态常见的瞬态锁错误。
// 写端仅重试此类瞬态锁错误，严禁放行 os.ErrNotExist 等路径类错误。
func isWindowsTransientLockErr(goos string, err error) bool {
	if goos != "windows" || err == nil {
		return false
	}
	return errors.Is(err, winErrSharingViolation) || errors.Is(err, winErrAccessDenied)
}

// IsTransientReadyFileErrForOS 判断读端在指定目标系统下是否遇到可重试的瞬态错误。
func IsTransientReadyFileErrForOS(goos string, err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, os.ErrNotExist) || isWindowsTransientLockErr(goos, err)
}

// IsTransientReadyFileErr 判断读端在当前宿主系统下是否遇到可重试的瞬态错误。
func IsTransientReadyFileErr(err error) bool {
	return IsTransientReadyFileErrForOS(runtime.GOOS, err)
}

func parseReadyPID(data []byte) (int, error) {
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return 0, fmt.Errorf("invalid ready pid %q: empty", string(data))
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("invalid ready pid %q: non-digit character", raw)
		}
	}
	pid, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid ready pid %q: %w", raw, err)
	}
	if pid <= 0 {
		return 0, fmt.Errorf("invalid ready pid %q: must be positive", raw)
	}
	return pid, nil
}

// WriteReadyPID 通过写临时文件再原子重命名发布子进程 PID，并在 Windows 下对瞬态文件锁执行有界重试。
func WriteReadyPID(readyPath string, pid int) error {
	return writeReadyPIDForOS(runtime.GOOS, readyPath, pid, os.WriteFile, os.Rename, os.Remove, time.Sleep)
}

func writeReadyPIDForOS(
	goos string,
	readyPath string,
	pid int,
	writeFile func(string, []byte, os.FileMode) error,
	rename func(string, string) error,
	remove func(string) error,
	sleep func(time.Duration),
) error {
	if readyPath == "" {
		return errors.New("ready path must not be empty")
	}
	if pid <= 0 {
		return fmt.Errorf("ready pid must be positive: %d", pid)
	}
	pending := readyPath + ".pending"
	if err := writeFile(pending, []byte(strconv.Itoa(pid)), 0o600); err != nil {
		return fmt.Errorf("write pending ready file %s: %w", pending, err)
	}
	var lastErr error
	for attempt := 0; attempt < writeRenameMaxAttempts; attempt++ {
		err := rename(pending, readyPath)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isWindowsTransientLockErr(goos, err) {
			break
		}
		if attempt < writeRenameMaxAttempts-1 {
			sleep(writeRenameRetryDelay)
		}
	}
	_ = remove(pending)
	return fmt.Errorf("rename ready file %s: %w", readyPath, lastErr)
}

// WaitReadyPID 轮询等待就绪 PID 文件出现并可读，在进程提前结束或超时前均执行末次读取避免竞态误判。
func WaitReadyPID(readyPath string, timeout time.Duration, processDone <-chan struct{}) (int, error) {
	return waitReadyPIDForOS(runtime.GOOS, readyPath, timeout, processDone, os.ReadFile)
}

func waitReadyPIDForOS(
	goos string,
	readyPath string,
	timeout time.Duration,
	processDone <-chan struct{},
	readFile func(string) ([]byte, error),
) (int, error) {
	if readyPath == "" {
		return 0, errors.New("ready path must not be empty")
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("wait timeout must be positive: %v", timeout)
	}
	tryRead := func() (int, bool, error) {
		data, err := readFile(readyPath)
		if err == nil {
			pid, parseErr := parseReadyPID(data)
			return pid, true, parseErr
		}
		if IsTransientReadyFileErrForOS(goos, err) {
			return 0, false, err
		}
		return 0, true, fmt.Errorf("read ready file %s: %w", readyPath, err)
	}

	deadlineTimer := time.NewTimer(timeout)
	defer deadlineTimer.Stop()
	pollTicker := time.NewTicker(waitPollInterval)
	defer pollTicker.Stop()

	var lastErr error
	for {
		pid, terminal, err := tryRead()
		if terminal {
			return pid, err
		}
		lastErr = err
		select {
		case <-processDone:
			if pid, terminal, finalErr := tryRead(); terminal {
				return pid, finalErr
			} else if !errors.Is(finalErr, os.ErrNotExist) {
				lastErr = finalErr
			}
			return 0, formatWaitFailure("process exited before ready file", readyPath, lastErr)
		case <-deadlineTimer.C:
			if pid, terminal, finalErr := tryRead(); terminal {
				return pid, finalErr
			} else if !errors.Is(finalErr, os.ErrNotExist) {
				lastErr = finalErr
			}
			return 0, formatWaitFailure("timed out waiting for ready file", readyPath, lastErr)
		case <-pollTicker.C:
		}
	}
}

func formatWaitFailure(reason, readyPath string, lastErr error) error {
	if lastErr != nil && !errors.Is(lastErr, os.ErrNotExist) {
		return fmt.Errorf("%s %s (last transient error: %w)", reason, readyPath, lastErr)
	}
	return fmt.Errorf("%s %s", reason, readyPath)
}
