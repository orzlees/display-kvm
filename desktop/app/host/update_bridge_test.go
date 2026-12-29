package host

import (
	"sync"
	"testing"
	"time"
)

func TestValidateReleaseURL(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"官方仓库根路径无尾斜杠", "https://github.com/orzlees/display-kvm", false},
		{"官方仓库根路径带尾斜杠", "https://github.com/orzlees/display-kvm/", false},
		{"合法发布页标签链接", "https://github.com/orzlees/display-kvm/releases/tag/v1.0.0", false},
		{"合法发布列表链接", "https://github.com/orzlees/display-kvm/releases", false},
		{"空字符串", "", true},
		{"同前缀恶意仓库绕过", "https://github.com/orzlees/display-kvm-evil/releases", true},
		{"无尾斜杠恶意仓库绕过", "https://github.com/orzlees/display-kvm-evil", true},
		{"点号拼接绕过", "https://github.com/orzlees/display-kvm.evil/releases", true},
		{"明文路径穿越", "https://github.com/orzlees/display-kvm/../other", true},
		{"小写百分号编码穿越", "https://github.com/orzlees/display-kvm/%2e%2e/other", true},
		{"大写百分号编码穿越", "https://github.com/orzlees/display-kvm/%2E%2E/other", true},
		{"编码斜杠绕过", "https://github.com/orzlees/display-kvm%2f..%2fother", true},
		{"携带 userinfo 欺骗", "https://user@github.com/orzlees/display-kvm/releases", true},
		{"明文 HTTP 协议", "http://github.com/orzlees/display-kvm/releases", true},
		{"非法主机", "https://evil.example/orzlees/display-kvm/releases", true},
		{"显式端口非标准主机", "https://github.com:443/orzlees/display-kvm/releases", true},
		{"包含换行控制字符", "https://github.com/orzlees/display-kvm/releases\nhttps://evil.example", true},
		{"包含回车控制字符", "https://github.com/orzlees/display-kvm/releases\r", true},
		{"包含NUL控制字符", "https://github.com/orzlees/display-kvm/releases\x00", true},
		{"包含制表符", "https://github.com/orzlees/display-kvm/releases\t", true},
		{"包含内部空格", "https://github.com/orzlees/display-kvm/releases tag", true},
		{"包含反斜杠", `https://github.com/orzlees/display-kvm\..\other`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateReleaseURL(tc.url)
			if tc.wantErr && err == nil {
				t.Fatalf("期望拒绝非法链接 %q，实际放行", tc.url)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("期望放行合法链接 %q，实际报错: %v", tc.url, err)
			}
		})
	}
}

func TestUpdateBridge_RequestQuitForUpdate_OnceAndOrder(t *testing.T) {
	var mu sync.Mutex
	var events []string
	done := make(chan struct{})

	bridge := NewUpdateBridge(func() {
		mu.Lock()
		events = append(events, "cancelApp")
		mu.Unlock()
	})
	bridge.bindQuit(func() {
		mu.Lock()
		events = append(events, "quit")
		mu.Unlock()
		close(done)
	})

	// 并发与重复调用均必须由 sync.Once 保证只触发一次，且先 cancelApp 后 quit。
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bridge.RequestQuitForUpdate(10 * time.Millisecond)
		}()
	}
	wg.Wait()
	bridge.RequestQuitForUpdate(0)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 RequestQuitForUpdate 执行超时")
	}
	// 短暂等待确认不会有二次调用追加。
	time.Sleep(30 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 || events[0] != "cancelApp" || events[1] != "quit" {
		t.Fatalf("期望严格按序执行 [cancelApp quit] 仅一次，实际: %v", events)
	}
}
