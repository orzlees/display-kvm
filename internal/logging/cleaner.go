package logging

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// maxRetentionDurationDays 是 time.Duration（int64 纳秒）按 24 小时换算不溢出的最大整天数（106751 天 ≈ 292 年）。
// 当 retentionDays 超过该值时，直接乘以 24*time.Hour 会发生 int64 溢出导致 cutoff 落到未来并误删全部归档。
const maxRetentionDurationDays = math.MaxInt64 / int64(24*time.Hour)

// CleanResult 表示单次日志清理的结果统计。
type CleanResult struct {
	RemovedFiles int   `json:"removed_files"`
	FreedBytes   int64 `json:"freed_bytes"`
}

// CleanDir 按严格归档文件名白名单清理 dir 中超过 retentionDays 天的历史归档文件。
// 仅匹配 `<base>-YYYYMMDD-HHMMSS[.NNN].log`（且时间戳字段为合法日期时间）的普通文件；
// 同名活跃日志 `<base>.log`、无关文件、子目录与任意符号链接（无论是否指向目录外）一律保持原样。
func CleanDir(dir string, fileBases []string, retentionDays int) (CleanResult, error) {
	return cleanDirAt(dir, fileBases, retentionDays, time.Now())
}

func cleanDirAt(dir string, fileBases []string, retentionDays int, now time.Time) (CleanResult, error) {
	return cleanDirAtWithLimit(dir, fileBases, retentionDays, 0, now)
}

type archiveCandidate struct {
	name     string
	fullPath string
	modTime  time.Time
	size     int64
}

func cleanDirAtWithLimit(dir string, fileBases []string, retentionDays, maxArchives int, now time.Time) (CleanResult, error) {
	var result CleanResult

	dir, err := resolveLogDir(dir)
	if err != nil {
		return result, err
	}

	if retentionDays < MinRetentionDays {
		return result, fmt.Errorf("%w: retention_days %d must be >= %d", ErrInvalidConfig, retentionDays, MinRetentionDays)
	}
	if maxArchives < 0 {
		return result, fmt.Errorf("%w: max_archives %d must be >= 0", ErrInvalidConfig, maxArchives)
	}
	if len(fileBases) == 0 {
		fileBases = []string{DefaultFileBase}
	}

	patterns, err := compileArchivePatterns(fileBases)
	if err != nil {
		return result, err
	}

	// 拒绝跟随指向其他位置的符号链接目录，防止把清理范围重定向到用户非日志目录。
	dirInfo, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return result, fmt.Errorf("%w: %w: refusing to clean symlink directory %q", ErrUnsafePath, os.ErrPermission, dir)
	}
	if !dirInfo.IsDir() {
		return result, fmt.Errorf("%w: %w: clean target %q is not a directory", ErrUnsafePath, os.ErrPermission, dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return result, err
	}

	// 保留天数超过 time.Duration 可表达上限时仅跳过过期时间判断（防止 int64 溢出误删），
	// 但仍须继续执行 maxArchives > 0 的归档总数量上限淘汰。
	skipExpiry := int64(retentionDays) > maxRetentionDurationDays
	var cutoff time.Time
	if !skipExpiry {
		cutoff = now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	}
	var errs []error
	var remaining []archiveCandidate

	for _, entry := range entries {
		name := entry.Name()
		if !matchesAnyArchivePattern(name, patterns) {
			continue
		}

		fullPath := filepath.Join(dir, name)
		// 必须使用 Lstat 而非 Stat，确保伪装成合法归档名的符号链接绝不会被跟随或误删。
		info, statErr := os.Lstat(fullPath)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			errs = append(errs, statErr)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() || !info.Mode().IsRegular() {
			continue
		}

		if !skipExpiry && isArchiveExpired(info.ModTime(), cutoff, retentionDays) {
			size := info.Size()
			if removeErr := os.Remove(fullPath); removeErr != nil {
				if errors.Is(removeErr, os.ErrNotExist) {
					continue
				}
				errs = append(errs, removeErr)
				continue
			}
			result.RemovedFiles++
			result.FreedBytes += size
			continue
		}

		if maxArchives > 0 {
			remaining = append(remaining, archiveCandidate{
				name:     name,
				fullPath: fullPath,
				modTime:  info.ModTime(),
				size:     info.Size(),
			})
		}
	}

	if maxArchives > 0 && len(remaining) > maxArchives {
		sort.Slice(remaining, func(i, j int) bool {
			if !remaining[i].modTime.Equal(remaining[j].modTime) {
				return remaining[i].modTime.Before(remaining[j].modTime)
			}
			return remaining[i].name < remaining[j].name
		})
		excess := len(remaining) - maxArchives
		for _, item := range remaining[:excess] {
			if removeErr := os.Remove(item.fullPath); removeErr != nil {
				if errors.Is(removeErr, os.ErrNotExist) {
					continue
				}
				errs = append(errs, removeErr)
				continue
			}
			result.RemovedFiles++
			result.FreedBytes += item.size
		}
	}

	return result, errors.Join(errs...)
}

func compileArchivePatterns(fileBases []string) ([]*regexp.Regexp, error) {
	patterns := make([]*regexp.Regexp, 0, len(fileBases))
	seen := make(map[string]struct{}, len(fileBases))
	for _, raw := range fileBases {
		base := strings.TrimSpace(raw)
		if base == "" {
			base = DefaultFileBase
		}
		if err := validateFileBase(base); err != nil {
			return nil, err
		}
		if _, dup := seen[base]; dup {
			continue
		}
		seen[base] = struct{}{}
		expr := `^` + regexp.QuoteMeta(base) + `-(\d{8})-(\d{6})(?:\.(\d{3}))?\.log$`
		patterns = append(patterns, regexp.MustCompile(expr))
	}
	return patterns, nil
}

func matchesAnyArchivePattern(name string, patterns []*regexp.Regexp) bool {
	for _, re := range patterns {
		m := re.FindStringSubmatch(name)
		if len(m) < 3 {
			continue
		}
		// 额外校验日期时间合法性，过滤形如 `<base>-99999999-999999.log` 的非本组件伪造文件。
		if _, err := time.ParseInLocation("20060102-150405", m[1]+"-"+m[2], time.Local); err == nil {
			return true
		}
	}
	return false
}

// isArchiveExpired 判断归档文件按修改时间是否已过期。
// 当 retentionDays == 0 时，不晚于当前时间的归档全部视为可清理（适配低精度文件系统时间戳）。
func isArchiveExpired(modTime, cutoff time.Time, retentionDays int) bool {
	if retentionDays == 0 {
		return !modTime.After(cutoff)
	}
	return modTime.Before(cutoff)
}

// periodicCleaner 管理后台周期清理 goroutine 的启停生命周期。
// 后台协程仅持有启动时的只读参数快照，不访问 Manager 锁，因此 Stop() 绝不会产生死锁。
type periodicCleaner struct {
	stopCh chan struct{}
	doneCh chan struct{}
}

func startPeriodicCleaner(
	dir string,
	fileBase string,
	retentionDays int,
	maxArchives int,
	interval time.Duration,
	nowFn func() time.Time,
	onError func(error),
) *periodicCleaner {
	if interval <= 0 {
		interval = DefaultCleanupInterval
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	c := &periodicCleaner{
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go func() {
		defer close(c.doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-c.stopCh:
				return
			case <-ticker.C:
				if _, err := cleanDirAtWithLimit(dir, []string{fileBase}, retentionDays, maxArchives, nowFn()); err != nil && onError != nil {
					onError(err)
				}
			}
		}
	}()
	return c
}

// Stop 通知后台清理协程退出并阻塞等待其完全释放，保证 Close/Reconfigure 无 goroutine 泄漏。
func (c *periodicCleaner) Stop() {
	if c == nil {
		return
	}
	close(c.stopCh)
	<-c.doneCh
}
