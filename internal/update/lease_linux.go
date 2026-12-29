//go:build linux

package update

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

var (
	linuxBootOnce sync.Once
	linuxBootSec  int64
)

func readLinuxBootTimeSec() int64 {
	linuxBootOnce.Do(func() {
		raw, err := os.ReadFile("/proc/stat")
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "btime ") {
				if sec, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64); err == nil && sec > 0 {
					linuxBootSec = sec
					return
				}
			}
		}
	})
	return linuxBootSec
}

func platformProcessStartTime(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return 0, false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	text := string(raw)
	closeIdx := strings.LastIndexByte(text, ')')
	if closeIdx < 0 || closeIdx+1 >= len(text) {
		return 0, false
	}
	fields := strings.Fields(text[closeIdx+1:])
	// fields[0] 为第 3 列 state，fields[19] 为第 22 列 starttime（自开机起的时钟滴答数）。
	if len(fields) <= 19 || fields[0] == "Z" || fields[0] == "X" {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks < 0 {
		return 0, false
	}
	btime := readLinuxBootTimeSec()
	return btime*1_000_000_000 + ticks*10_000_000, true
}
