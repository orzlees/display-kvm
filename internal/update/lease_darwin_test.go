//go:build darwin

package update

import (
	"testing"
	"time"
)

func TestParseDarwinPSStatAndLstart(t *testing.T) {
	// 1) 僵尸进程（Z+）与死亡进程（X）必须判死
	for _, raw := range []string{
		"Z+   Tue Dec 29 19:38:42 2026\n",
		"ZN   Tue Dec 29 19:38:42 2026\n",
		"X    Tue Dec 29 19:38:42 2026\n",
		"",
		"Ss+",
		"Ss+  not-a-timestamp\n",
	} {
		if ts, ok := parseDarwinPSStatAndLstart(raw); ok || ts != 0 {
			t.Fatalf("输入 %q 应返回 (0, false)，实际 (%d, %t)", raw, ts, ok)
		}
	}

	// 2) 存活进程且包含单数日双空格（`Mon Jan  5`）必须返回精确 UTC 纳秒时间戳
	const aliveLine = "Ss+  Mon Jan  5 09:05:01 2026\n"
	want := time.Date(2026, time.January, 5, 9, 5, 1, 0, time.UTC).UnixNano()
	got, ok := parseDarwinPSStatAndLstart(aliveLine)
	if !ok || got != want {
		t.Fatalf("存活输出 %q 解析失败: got=(%d, %t) want=(%d, true)", aliveLine, got, ok, want)
	}
}
