package update

import (
	"errors"
	"net/url"
	"strings"
)

// ReleaseRepoURLPrefix 是官方 GitHub 仓库根路径前缀（带尾部斜杠）。
const ReleaseRepoURLPrefix = "https://github.com/orzlees/display-kvm/"

const releaseRepoPath = "/orzlees/display-kvm"

// ValidateReleaseURL 严格校验官方 GitHub 仓库发布页外链：
// 仅允许 https、精确主机 github.com、无 userinfo、路径为 /orzlees/display-kvm 或 /orzlees/display-kvm/...，
// 且不含空白、控制字符、反斜杠或任何原始/编码后的路径穿越片段。
func ValidateReleaseURL(rawURL string) error {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return errors.New("发布页链接格式无效")
	}
	for _, r := range rawURL {
		if r <= 0x20 || r == 0x7f || r == '\\' {
			return errors.New("发布页链接包含非法空白或控制字符")
		}
	}
	if !strings.HasPrefix(rawURL, "https://") {
		return errors.New("发布页链接必须使用 https 协议")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "github.com") || parsed.User != nil || parsed.Opaque != "" {
		return errors.New("发布页链接主机或协议不受信任")
	}
	if parsed.Path != releaseRepoPath && !strings.HasPrefix(parsed.Path, releaseRepoPath+"/") {
		return errors.New("仅允许打开官方仓库 https://github.com/orzlees/display-kvm/ 下的发布链接")
	}
	rawPath := parsed.EscapedPath()
	if rawPath != releaseRepoPath && !strings.HasPrefix(rawPath, releaseRepoPath+"/") {
		return errors.New("发布页链接路径不在官方仓库范围内")
	}
	lowerRawPath := strings.ToLower(rawPath)
	if strings.Contains(lowerRawPath, "%2e") || strings.Contains(lowerRawPath, "%2f") || strings.Contains(lowerRawPath, "%5c") {
		return errors.New("发布页链接路径不允许包含编码穿越字符")
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == "." || seg == ".." {
			return errors.New("发布页链接路径不允许包含穿越段")
		}
	}
	return nil
}
