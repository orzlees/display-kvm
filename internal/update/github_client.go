package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
)

const (
	DefaultGitHubAPIBaseURL = "https://api.github.com"
	MaxAPIResponseBytes     = 2 * 1024 * 1024
	MaxRedirects            = 5
	MaxRateLimitWait        = 24 * time.Hour
	DefaultHTTPTimeout      = 30 * time.Second
)

var (
	ErrAssetNotFound         = errors.New("远端资产不存在 (404)")
	sensitiveRedirectHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization", "If-None-Match"}
	defaultAllowedHosts      = map[string]struct{}{
		"api.github.com": {}, "github.com": {}, "objects.githubusercontent.com": {},
		"release-assets.githubusercontent.com": {}, "codeload.github.com": {},
	}
)

type RateLimitError struct {
	StatusCode int
	RetryAfter time.Duration
	ResetAt    time.Time
	URL        string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("GitHub API 限流 (HTTP %d, url=%s, retry_after=%s)", e.StatusCode, e.URL, e.RetryAfter)
}

type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
	ContentType        string `json:"content_type"`
}

type ReleaseInfo struct {
	ID           int64          `json:"id"`
	TagName      string         `json:"tag_name"`
	Name         string         `json:"name"`
	Draft        bool           `json:"draft"`
	Prerelease   bool           `json:"prerelease"`
	PublishedAt  string         `json:"published_at"`
	HTMLURL      string         `json:"html_url"`
	Body         string         `json:"body"`
	Assets       []ReleaseAsset `json:"assets"`
	ParsedVer    Version        `json:"-"`
	PublishedUTC time.Time      `json:"-"`
}

type CheckRequest struct {
	IncludePrerelease bool
	ETag              string
}
type CheckResult struct {
	NotModified, NoFormalRelease bool
	ETag                         string
	Release                      *ReleaseInfo
}
type GitHubClientOptions struct {
	Repo, APIBaseURL, UserAgent string
	HTTPClient                  *http.Client
	TestAllowedHosts            []string
	Now                         func() time.Time
}
type GitHubClient struct {
	repo, apiBaseURL, userAgent string
	httpClient                  *http.Client
	testMode                    bool
	allowedTestHosts            map[string]struct{}
	now                         func() time.Time
}

// NewGitHubClient 创建带严格 HTTPS + Host 白名单与重定向保护的 GitHubClient。
func NewGitHubClient(opts GitHubClientOptions) (*GitHubClient, error) {
	repo, ua, nowFn := opts.Repo, strings.TrimSpace(opts.UserAgent), opts.Now
	if repo == "" {
		repo = buildinfo.ReleaseRepo
	}
	if !isValidRepoSlug(repo) {
		return nil, fmt.Errorf("无效仓库标识: %q", repo)
	}
	if ua == "" {
		ua = "DisplayKVM/" + buildinfo.Version
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	c := &GitHubClient{repo: repo, userAgent: ua, now: nowFn}
	if err := c.configureBaseAndHosts(opts.APIBaseURL, opts.TestAllowedHosts); err != nil {
		return nil, err
	}
	var tr http.RoundTripper
	timeout := DefaultHTTPTimeout
	if opts.HTTPClient != nil {
		tr = opts.HTTPClient.Transport
		if opts.HTTPClient.Timeout > 0 {
			timeout = opts.HTTPClient.Timeout
		}
	}
	c.httpClient = &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: c.checkRedirect}
	return c, nil
}

// SanitizeURLForLog 剥离 URL 的查询串、Fragment 与 Userinfo，仅保留 scheme://host/path。
func SanitizeURLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<invalid-url>"
	}
	return (&url.URL{Scheme: strings.ToLower(u.Scheme), Host: u.Host, Path: u.Path}).String()
}

// CheckLatestRelease 检查官方仓库的最新正式版或含预发布版的最高版本。
func (c *GitHubClient) CheckLatestRelease(ctx context.Context, req CheckRequest) (CheckResult, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", c.apiBaseURL, c.repo)
	if req.IncludePrerelease {
		endpoint = fmt.Sprintf("%s/repos/%s/releases?per_page=30", c.apiBaseURL, c.repo)
	}
	headers := map[string]string{"Accept": "application/vnd.github+json"}
	if etag := strings.TrimSpace(req.ETag); etag != "" {
		headers["If-None-Match"] = etag
	}
	status, respHeaders, body, err := c.doBoundedGET(ctx, endpoint, headers, MaxAPIResponseBytes)
	if err != nil {
		return CheckResult{}, err
	}
	respETag := respHeaders.Get("ETag")
	if status == http.StatusNotModified {
		if respETag == "" {
			respETag = strings.TrimSpace(req.ETag)
		}
		return CheckResult{NotModified: true, ETag: respETag}, nil
	}
	if status == http.StatusNotFound && !req.IncludePrerelease {
		return CheckResult{NoFormalRelease: true, ETag: respETag}, nil
	}
	if rlErr := c.parseRateLimitError(status, respHeaders, endpoint); rlErr != nil {
		return CheckResult{}, rlErr
	}
	if status != http.StatusOK {
		return CheckResult{}, fmt.Errorf("GitHub API 返回异常状态 %d (%s)", status, SanitizeURLForLog(endpoint))
	}
	rel, err := parseReleaseResponse(body, req.IncludePrerelease)
	return CheckResult{NoFormalRelease: err == nil && rel == nil, ETag: respETag, Release: rel}, err
}

func (c *GitHubClient) FetchSmallAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > MaxAPIResponseBytes {
		return nil, fmt.Errorf("无效小文件下载上限: %d", maxBytes)
	}
	status, respHeaders, body, err := c.doBoundedGET(ctx, rawURL, nil, maxBytes)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrAssetNotFound, SanitizeURLForLog(rawURL))
	}
	if rlErr := c.parseRateLimitError(status, respHeaders, rawURL); rlErr != nil {
		return nil, rlErr
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("下载更新元数据失败 (HTTP %d, %s)", status, SanitizeURLForLog(rawURL))
	}
	return body, nil
}

// DownloadArchiveToFile 强制经由 HTTPS + Host 白名单重定向与 URL 脱敏流式下载归档至 destPath，
// 边写盘边计算 SHA-256（绝不 io.ReadAll）；超 maxBytes 或任意失败时立即截断报错并删除临时文件。
func (c *GitHubClient) DownloadArchiveToFile(ctx context.Context, rawURL, destPath string, maxBytes int64) (int64, string, error) {
	if maxBytes <= 0 || maxBytes > MaxArchiveBytes {
		return 0, "", fmt.Errorf("无效归档下载上限: %d", maxBytes)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return 0, "", errors.New("归档下载地址无效")
	}
	if err := c.validateURL(parsed); err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return 0, "", fmt.Errorf("构造归档下载请求失败 (%s)", SanitizeURLForLog(rawURL))
	}
	req.Header.Set("User-Agent", c.userAgent)
	dlClient := *c.httpClient
	if dlClient.Timeout == DefaultHTTPTimeout {
		dlClient.Timeout = 10 * time.Minute
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return 0, "", sanitizeHTTPError(err, rawURL)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, "", fmt.Errorf("%w: %s", ErrAssetNotFound, SanitizeURLForLog(rawURL))
	}
	if rlErr := c.parseRateLimitError(resp.StatusCode, resp.Header, rawURL); rlErr != nil {
		return 0, "", rlErr
	}
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("下载更新归档失败 (HTTP %d, %s)", resp.StatusCode, SanitizeURLForLog(rawURL))
	}
	if resp.ContentLength > maxBytes {
		return 0, "", fmt.Errorf("归档声明大小超限 (%d > %d, %s)", resp.ContentLength, maxBytes, SanitizeURLForLog(rawURL))
	}
	return streamArchiveResponse(resp.Body, destPath, maxBytes, rawURL)
}

func streamArchiveResponse(body io.Reader, destPath string, maxBytes int64, rawURL string) (int64, string, error) {
	out, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("创建归档临时文件失败: %w", err)
	}
	cleanup := func(cause error) (int64, string, error) {
		_ = out.Close()
		_ = os.Remove(destPath)
		return 0, "", cause
	}
	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	written, err := io.CopyBuffer(io.MultiWriter(out, hasher), io.LimitReader(body, maxBytes+1), buf)
	if err != nil {
		return cleanup(fmt.Errorf("流式写入归档失败 (%s): %w", SanitizeURLForLog(rawURL), sanitizeHTTPError(err, rawURL)))
	}
	if written > maxBytes {
		return cleanup(fmt.Errorf("归档实际大小超过上限 (%d 字节, %s)", maxBytes, SanitizeURLForLog(rawURL)))
	}
	if err := out.Sync(); err != nil {
		return cleanup(fmt.Errorf("同步归档文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(destPath)
		return 0, "", fmt.Errorf("关闭归档文件失败: %w", err)
	}
	return written, hex.EncodeToString(hasher.Sum(nil)), nil
}

func (c *GitHubClient) configureBaseAndHosts(rawBase string, testHosts []string) error {
	if rawBase == "" {
		rawBase = DefaultGitHubAPIBaseURL
	}
	u, err := url.Parse(rawBase)
	if err != nil || strings.ToLower(u.Scheme) != "https" || u.Host == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(rawBase, "?#") {
		return errors.New("APIBaseURL 必须为不含凭证、查询串或片段的 HTTPS 地址")
	}
	c.apiBaseURL = strings.TrimRight(rawBase, "/")
	if !isLoopbackHostname(u.Hostname()) {
		if len(testHosts) > 0 {
			return errors.New("测试白名单仅允许配合回环 HTTPS APIBaseURL 使用")
		}
		return c.validateURL(u)
	}
	c.testMode, c.allowedTestHosts = true, map[string]struct{}{strings.ToLower(u.Host): {}}
	for _, h := range testHosts {
		tu, err := url.Parse("https://" + strings.TrimSpace(h))
		if err != nil || tu.Host == "" || !isLoopbackHostname(tu.Hostname()) {
			return fmt.Errorf("测试白名单仅允许回环地址: %q", h)
		}
		c.allowedTestHosts[strings.ToLower(tu.Host)] = struct{}{}
	}
	return nil
}

func (c *GitHubClient) validateURL(u *url.URL) error {
	if u == nil || strings.ToLower(u.Scheme) != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("仅允许不含凭证的 HTTPS 请求 (%s)", SanitizeURLForLog(fmt.Sprint(u)))
	}
	if c.testMode {
		if _, ok := c.allowedTestHosts[strings.ToLower(u.Host)]; !ok {
			return fmt.Errorf("目标 Host 不在测试白名单内 (%s)", SanitizeURLForLog(u.String()))
		}
		return nil
	}
	if _, ok := defaultAllowedHosts[strings.ToLower(u.Hostname())]; !ok || (u.Port() != "" && u.Port() != "443") {
		return fmt.Errorf("目标 Host/端口不在官方白名单内 (%s)", SanitizeURLForLog(u.String()))
	}
	return nil
}

func (c *GitHubClient) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return fmt.Errorf("重定向次数超过上限 (%d)", MaxRedirects)
	}
	if err := c.validateURL(req.URL); err != nil {
		return err
	}
	if len(via) > 0 && !strings.EqualFold(via[len(via)-1].URL.Host, req.URL.Host) {
		for _, hdr := range sensitiveRedirectHeaders {
			req.Header.Del(hdr)
		}
	}
	return nil
}

func (c *GitHubClient) doBoundedGET(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64) (int, http.Header, []byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return 0, nil, nil, errors.New("请求地址无效")
	}
	if err := c.validateURL(parsed); err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("构造请求失败 (%s)", SanitizeURLForLog(rawURL))
	}
	req.Header.Set("User-Agent", c.userAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, sanitizeHTTPError(err, rawURL)
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxBytes {
		return 0, nil, nil, fmt.Errorf("响应体声明大小超限 (%d > %d, %s)", resp.ContentLength, maxBytes, SanitizeURLForLog(rawURL))
	}
	limited, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || int64(len(limited)) > maxBytes {
		if err != nil {
			return 0, nil, nil, fmt.Errorf("读取响应体失败 (%s): %w", SanitizeURLForLog(rawURL), sanitizeHTTPError(err, rawURL))
		}
		return 0, nil, nil, fmt.Errorf("响应体实际大小超限 (%d 字节, %s)", maxBytes, SanitizeURLForLog(rawURL))
	}
	return resp.StatusCode, resp.Header.Clone(), limited, nil
}

func (c *GitHubClient) parseRateLimitError(status int, h http.Header, rawURL string) *RateLimitError {
	retryRaw, remaining, resetRaw := strings.TrimSpace(h.Get("Retry-After")), strings.TrimSpace(h.Get("X-RateLimit-Remaining")), strings.TrimSpace(h.Get("X-RateLimit-Reset"))
	if (status != http.StatusTooManyRequests && status != http.StatusForbidden) || (status == http.StatusForbidden && retryRaw == "" && remaining != "0") {
		return nil
	}
	now := c.now().UTC()
	wait, parsed := parseRetryAfter(retryRaw, now)
	if !parsed && remaining == "0" && resetRaw != "" {
		wait = parseRateLimitReset(resetRaw, now)
	}
	return &RateLimitError{StatusCode: status, RetryAfter: wait, ResetAt: now.Add(wait), URL: SanitizeURLForLog(rawURL)}
}

func parseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	if raw == "" {
		return 0, false
	}
	if sec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Duration(min(max(sec, 0), int64(MaxRateLimitWait/time.Second))) * time.Second, true
	} else if errors.Is(err, strconv.ErrRange) && isASCIIDigits(raw) {
		return MaxRateLimitWait, true
	}
	if t, err := http.ParseTime(raw); err == nil {
		return min(max(t.Sub(now), 0), MaxRateLimitWait), true
	}
	return 0, false
}

func parseRateLimitReset(raw string, now time.Time) time.Duration {
	if unixSec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		nowSec := now.Unix()
		if unixSec <= nowSec {
			return 0
		}
		// 先按整数差值钳制，避免 unixSec 接近 math.MaxInt64 时触发 Go time.Unix 内部 sec+unixToInternal 溢出回绕为负时间
		if uint64(unixSec)-uint64(nowSec) > uint64(MaxRateLimitWait/time.Second) {
			return MaxRateLimitWait
		}
		return min(max(time.Unix(unixSec, 0).UTC().Sub(now), 0), MaxRateLimitWait)
	} else if errors.Is(err, strconv.ErrRange) && isASCIIDigits(raw) {
		return MaxRateLimitWait
	}
	return 0
}

func hydrateRelease(rel *ReleaseInfo) error {
	ver, err := ParseVersion(rel.TagName)
	if err != nil {
		return err
	}
	rel.ParsedVer = ver
	if t, err := time.Parse(time.RFC3339, rel.PublishedAt); err == nil {
		rel.PublishedUTC = t.UTC()
	}
	return nil
}

func parseReleaseResponse(body []byte, includePrerelease bool) (*ReleaseInfo, error) {
	if !includePrerelease {
		var rel ReleaseInfo
		if err := json.Unmarshal(body, &rel); err != nil {
			return nil, fmt.Errorf("解析最新 Release JSON 失败: %w", err)
		}
		if err := hydrateRelease(&rel); err != nil {
			return nil, fmt.Errorf("最新 Release 标签 %q 无效: %w", rel.TagName, err)
		}
		return &rel, nil
	}
	var list []ReleaseInfo
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("解析 Release 列表 JSON 失败: %w", err)
	}
	var best *ReleaseInfo
	for i := range list {
		if cand := list[i]; !cand.Draft && hydrateRelease(&cand) == nil && (best == nil || isReleaseHigher(&cand, best)) {
			best = &cand
		}
	}
	return best, nil
}

func isReleaseHigher(a, b *ReleaseInfo) bool {
	if c := a.ParsedVer.Compare(b.ParsedVer); c != 0 {
		return c > 0
	}
	if !a.PublishedUTC.Equal(b.PublishedUTC) {
		return a.PublishedUTC.After(b.PublishedUTC)
	}
	return a.ID > b.ID
}

func sanitizeHTTPError(err error, fallbackURL string) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		clean := SanitizeURLForLog(urlErr.URL)
		if clean == "<invalid-url>" {
			clean = SanitizeURLForLog(fallbackURL)
		}
		inner := urlErr.Err
		var nested *url.Error
		if errors.As(inner, &nested) {
			inner = sanitizeHTTPError(inner, clean)
		}
		return fmt.Errorf("%s %s: %w", urlErr.Op, clean, inner)
	}
	return fmt.Errorf("请求 %s 失败: %w", SanitizeURLForLog(fallbackURL), err)
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}
