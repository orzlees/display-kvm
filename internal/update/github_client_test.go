package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, srv *httptest.Server, extraHosts []string, nowFn func() time.Time) *GitHubClient {
	t.Helper()
	c, err := NewGitHubClient(GitHubClientOptions{
		APIBaseURL:       srv.URL,
		UserAgent:        "DisplayKVM/v26.01.05",
		HTTPClient:       srv.Client(),
		TestAllowedHosts: extraHosts,
		Now:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewGitHubClient 失败: %v", err)
	}
	return c
}

func TestSanitizeURLForLog(t *testing.T) {
	raw := "https://user:pass@release-assets.githubusercontent.com/dl/file.tar.gz?X-Amz-Signature=secret123&token=abc#frag"
	got := SanitizeURLForLog(raw)
	want := "https://release-assets.githubusercontent.com/dl/file.tar.gz"
	if got != want {
		t.Fatalf("SanitizeURLForLog = %q, want %q", got, want)
	}
	if strings.Contains(got, "secret123") || strings.Contains(got, "pass") || strings.Contains(got, "token") {
		t.Fatalf("脱敏失败，泄露敏感串: %q", got)
	}
	if SanitizeURLForLog("://bad") != "<invalid-url>" {
		t.Fatal("非法 URL 应返回 <invalid-url>")
	}
}

func TestNewGitHubClient_RejectsNonWhitelistAndHTTP(t *testing.T) {
	for _, bad := range []GitHubClientOptions{
		{APIBaseURL: "http://api.github.com"},
		{APIBaseURL: "https://evil.example.com"},
		{APIBaseURL: "https://api.github.com:8443"},
		{APIBaseURL: "https://user:pass@api.github.com"},
		{APIBaseURL: "https:api.github.com"},
		{APIBaseURL: "https://api.github.com?foo=bar"},
		{APIBaseURL: "https://api.github.com?"},
		{APIBaseURL: "https://api.github.com#frag"},
		{APIBaseURL: "https://api.github.com#"},
		{APIBaseURL: "https://127.0.0.1:8443?token=abc"},
		{APIBaseURL: "https://127.0.0.1:8443#frag"},
		{APIBaseURL: "https://api.github.com", TestAllowedHosts: []string{"127.0.0.1:443"}},
		{APIBaseURL: "https://127.0.0.1:8443", TestAllowedHosts: []string{"evil.example.com"}},
	} {
		if _, err := NewGitHubClient(bad); err == nil {
			t.Errorf("非法客户端配置应当拒绝: %+v", bad)
		}
	}
}

func TestCheckLatestRelease_Formal304And404(t *testing.T) {
	var seenUA, seenAccept, seenIfNoneMatch string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		seenAccept = r.Header.Get("Accept")
		seenIfNoneMatch = r.Header.Get("If-None-Match")
		switch r.Header.Get("If-None-Match") {
		case `"etag-304"`:
			w.Header().Set("ETag", `"etag-304"`)
			w.WriteHeader(http.StatusNotModified)
		case `"etag-304-no-header"`:
			w.WriteHeader(http.StatusNotModified)
		case `"etag-404"`:
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("ETag", `"etag-ok"`)
			_ = json.NewEncoder(w).Encode(ReleaseInfo{
				ID: 100, TagName: "v26.02.01", PublishedAt: "2026-02-01T10:00:00Z",
			})
		}
	}))
	defer srv.Close()

	client := newTestClient(t, srv, nil, nil)

	res, err := client.CheckLatestRelease(context.Background(), CheckRequest{ETag: `"etag-ok-prev"`})
	if err != nil || res.Release == nil || res.Release.TagName != "v26.02.01" || res.ETag != `"etag-ok"` {
		t.Fatalf("正式版查询失败: res=%+v err=%v", res, err)
	}
	if seenUA != "DisplayKVM/v26.01.05" || seenAccept != "application/vnd.github+json" || seenIfNoneMatch != `"etag-ok-prev"` {
		t.Fatalf("请求头不符: ua=%q accept=%q etag=%q", seenUA, seenAccept, seenIfNoneMatch)
	}

	res304, err := client.CheckLatestRelease(context.Background(), CheckRequest{ETag: `"etag-304"`})
	if err != nil || !res304.NotModified || res304.ETag != `"etag-304"` {
		t.Fatalf("304 处理失败: %+v err=%v", res304, err)
	}

	res304NoHdr, err := client.CheckLatestRelease(context.Background(), CheckRequest{ETag: ` "etag-304-no-header" `})
	if err != nil || !res304NoHdr.NotModified || res304NoHdr.ETag != `"etag-304-no-header"` {
		t.Fatalf("304 响应无 ETag 时应保留原请求 ETag: %+v err=%v", res304NoHdr, err)
	}

	res404, err := client.CheckLatestRelease(context.Background(), CheckRequest{ETag: `"etag-404"`})
	if err != nil || !res404.NoFormalRelease {
		t.Fatalf("404 应静默返回 NoFormalRelease=true 且零错误: %+v err=%v", res404, err)
	}
}

func TestCheckLatestRelease_PrereleaseTieBreakingAndFiltering(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "per_page=30" {
			t.Errorf("期望 per_page=30，实际 %q", r.URL.RawQuery)
		}
		list := []ReleaseInfo{
			{ID: 999, TagName: "v99.0.0", Draft: true, PublishedAt: "2026-12-01T00:00:00Z"},
			{ID: 998, TagName: "not-a-version", PublishedAt: "2026-12-01T00:00:00Z"},
			{ID: 10, TagName: "v26.02.01-rc.2", Prerelease: true, PublishedAt: "2026-02-01T09:00:00Z"},
			{ID: 11, TagName: "v26.02.01-rc.10", Prerelease: true, PublishedAt: "2026-02-01T08:00:00Z"},
			// 同版本同时间按 ReleaseID DESC 决胜
			{ID: 21, TagName: "v26.02.01-rc.10+build1", Prerelease: true, PublishedAt: "2026-02-01T10:00:00Z"},
			{ID: 25, TagName: "v26.02.01-rc.10+build2", Prerelease: true, PublishedAt: "2026-02-01T10:00:00Z"},
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	defer srv.Close()

	client := newTestClient(t, srv, nil, nil)
	res, err := client.CheckLatestRelease(context.Background(), CheckRequest{IncludePrerelease: true})
	if err != nil || res.Release == nil {
		t.Fatalf("预发布查询失败: %+v err=%v", res, err)
	}
	if res.Release.ID != 25 {
		t.Fatalf("决胜键应选出 ID=25，实际 ID=%d (tag=%s)", res.Release.ID, res.Release.TagName)
	}
}

func TestRateLimitParsingAndClamping(t *testing.T) {
	fixedNow := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	mode := ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "retry_int":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case "retry_clamp":
			w.Header().Set("Retry-After", "999999999999")
			w.WriteHeader(http.StatusTooManyRequests)
		case "retry_overflow_int64":
			w.Header().Set("Retry-After", "99999999999999999999999")
			w.WriteHeader(http.StatusTooManyRequests)
		case "retry_invalid_fallback_reset":
			w.Header().Set("Retry-After", "invalid")
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(fixedNow.Add(7*time.Minute).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		case "retry_date":
			w.Header().Set("Retry-After", fixedNow.Add(5*time.Minute).Format(http.TimeFormat))
			w.WriteHeader(http.StatusForbidden)
		case "x_ratelimit":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(fixedNow.Add(48*time.Hour).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		case "x_ratelimit_max_int64":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "9223372036854775807")
			w.WriteHeader(http.StatusForbidden)
		case "x_ratelimit_overflow_int64":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "99999999999999999999999")
			w.WriteHeader(http.StatusForbidden)
		case "x_ratelimit_past":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(fixedNow.Add(-5*time.Minute).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()

	client := newTestClient(t, srv, nil, func() time.Time { return fixedNow })

	for _, tc := range []struct {
		m    string
		want time.Duration
	}{
		{"retry_int", 120 * time.Second},
		{"retry_clamp", MaxRateLimitWait},
		{"retry_overflow_int64", MaxRateLimitWait},
		{"retry_invalid_fallback_reset", 7 * time.Minute},
		{"retry_date", 5 * time.Minute},
		{"x_ratelimit", MaxRateLimitWait},
		{"x_ratelimit_max_int64", MaxRateLimitWait},
		{"x_ratelimit_overflow_int64", MaxRateLimitWait},
		{"x_ratelimit_past", 0},
	} {
		mode = tc.m
		_, err := client.CheckLatestRelease(context.Background(), CheckRequest{})
		var rl *RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("%s 期望 *RateLimitError，实际 %v", tc.m, err)
		}
		if rl.RetryAfter != tc.want || !rl.ResetAt.Equal(fixedNow.Add(tc.want)) {
			t.Fatalf("%s RetryAfter=%v ResetAt=%v, want %v", tc.m, rl.RetryAfter, rl.ResetAt, tc.want)
		}
	}
}

func TestFetchSmallAsset_RedirectsLimitOversizeAndRedaction(t *testing.T) {
	var seenHeadersOnTarget http.Header
	targetSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeadersOnTarget = r.Header.Clone()
		_, _ = w.Write([]byte("signed-payload"))
	}))
	defer targetSrv.Close()
	targetU, _ := url.Parse(targetSrv.URL)

	plainHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("insecure"))
	}))
	defer plainHTTP.Close()

	var apiSrv *httptest.Server
	apiSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-ok":
			http.Redirect(w, r, targetSrv.URL+"/dl?X-Amz-Signature=topsecret", http.StatusFound)
		case "/redirect-evil":
			http.Redirect(w, r, "https://evil.example.com/a?X-Amz-Signature=secret999", http.StatusFound)
		case "/redirect-http":
			http.Redirect(w, r, plainHTTP.URL+"/plain?token=secret888", http.StatusFound)
		case "/loop":
			n, _ := strconv.Atoi(r.URL.Query().Get("n"))
			http.Redirect(w, r, fmt.Sprintf("%s/loop?n=%d&sig=secret777", apiSrv.URL, n+1), http.StatusFound)
		case "/oversize":
			_, _ = w.Write([]byte(strings.Repeat("x", 1024)))
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	// 信任两个测试 TLS 服务器证书（共用 InsecureSkipVerify 仅限本地 httptest）
	tr := apiSrv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	client, err := NewGitHubClient(GitHubClientOptions{
		APIBaseURL:       apiSrv.URL,
		HTTPClient:       &http.Client{Transport: tr, Timeout: 5 * time.Second},
		TestAllowedHosts: []string{targetU.Host},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 跨白名单 Host 重定向成功并剥离敏感头
	_, _, body, err := client.doBoundedGET(context.Background(), apiSrv.URL+"/redirect-ok", map[string]string{
		"Authorization": "Bearer should-strip",
		"If-None-Match": `"etag"`,
	}, 1024)
	if err != nil || string(body) != "signed-payload" {
		t.Fatalf("合法跨 Host 重定向失败: body=%q err=%v", string(body), err)
	}
	if seenHeadersOnTarget.Get("Authorization") != "" || seenHeadersOnTarget.Get("If-None-Match") != "" {
		t.Fatalf("跨 Host 重定向未剥离敏感头: %v", seenHeadersOnTarget)
	}
	// 2) 非白名单、HTTP 降级、超 5 跳重定向均拒绝且脱敏
	for _, tc := range []struct{ path, secret string }{
		{"/redirect-evil", "secret999"},
		{"/redirect-http", "secret888"},
		{"/loop?n=0&sig=secret777", "secret777"},
	} {
		if _, err := client.FetchSmallAsset(context.Background(), apiSrv.URL+tc.path, 1024); err == nil || strings.Contains(err.Error(), tc.secret) {
			t.Fatalf("%s 应拒绝且脱敏，实际: %v", tc.path, err)
		}
	}
	if _, err := client.FetchSmallAsset(context.Background(), apiSrv.URL+"/oversize", 512); err == nil {
		t.Fatal("超限响应体应当拒绝")
	}
	if _, err := client.FetchSmallAsset(context.Background(), apiSrv.URL+"/notfound", 512); !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("404 应返回 ErrAssetNotFound，实际: %v", err)
	}
}

func TestSanitizeHTTPError_RecursiveNestedURLError(t *testing.T) {
	inner := &url.Error{
		Op:  "Get",
		URL: "https://objects.githubusercontent.com/file?X-Amz-Signature=innersecret",
		Err: errors.New("connection reset"),
	}
	outer := &url.Error{
		Op:  "Get",
		URL: "https://api.github.com/repos/a/b?token=outersecret",
		Err: fmt.Errorf("redirect failed: %w", inner),
	}
	got := sanitizeHTTPError(outer, "https://api.github.com/fallback?sig=fallbacksecret").Error()
	for _, secret := range []string{"innersecret", "outersecret", "fallbacksecret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("递归脱敏失败，泄露 %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "https://objects.githubusercontent.com/file") {
		t.Fatalf("脱敏后应保留路径上下文: %s", got)
	}
}
