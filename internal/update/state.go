package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	StateSchemaVersion   = 1
	StateFileName        = "update-state.json"
	LockFileName         = "update.lock"
	StagedReadyFileName  = "staged-ready.json"
	MaxStateBytes        = 64 * 1024
	MaxReleaseNotesBytes = 4096
	StageDirPrefix       = ".displaykvm-stage-"
)

// UpdateStatus 描述更新状态机的全部持久化状态。
type UpdateStatus string

const (
	StatusIdle                 UpdateStatus = "idle"
	StatusChecking             UpdateStatus = "checking"
	StatusUpToDate             UpdateStatus = "up_to_date"
	StatusAvailable            UpdateStatus = "available"
	StatusAvailableManualOnly  UpdateStatus = "available_manual_only"
	StatusDownloading          UpdateStatus = "downloading"
	StatusStaging              UpdateStatus = "staging"
	StatusStagedPendingRestart UpdateStatus = "staged_pending_restart"
	StatusApplying             UpdateStatus = "applying"
	StatusAppliedRelaunching   UpdateStatus = "applied_relaunching"
	StatusFailed               UpdateStatus = "failed"

	RoleDaemon  = "daemon"
	RoleDesktop = "desktop"
	RoleCLI     = "cli"
	RoleRelay   = "relay"
)

// ErrLockBusy 表示跨进程 update.lock 当前正被其他持锁者占用。
var ErrLockBusy = errors.New("更新锁已被其他进程占用")

// HolderLease 绑定持锁进程的 PID、启动时间戳与角色，用于跨进程崩溃自愈并防 PID 复用误判。
type HolderLease struct {
	PID               int    `json:"pid"`
	StartedAtUnixNano int64  `json:"started_at_unix_nano"`
	Role              string `json:"role"`
}

// State 为全仓共享的私有更新状态快照（update-state.json）。
type State struct {
	SchemaVersion         int          `json:"schema_version"`
	Status                UpdateStatus `json:"status"`
	Reason                string       `json:"reason,omitempty"`
	DiagnosticCode        string       `json:"diagnostic_code,omitempty"`
	Topology              Topology     `json:"topology,omitempty"`
	InstallDir            string       `json:"install_dir,omitempty"`
	LastDesktopInstallDir string       `json:"last_desktop_install_dir,omitempty"`
	ETag                  string       `json:"etag,omitempty"`
	ETagIncludePrerelease bool         `json:"etag_include_prerelease,omitempty"`
	LastCheckedAt         *time.Time   `json:"last_checked_at,omitempty"`
	NextAllowedCheckAt    *time.Time   `json:"next_allowed_check_at,omitempty"`
	TargetVersion         string       `json:"target_version,omitempty"`
	TargetPrerelease      bool         `json:"target_prerelease,omitempty"`
	PublishedAt           string       `json:"published_at,omitempty"`
	ReleaseURL            string       `json:"release_url,omitempty"`
	ReleaseNotes          string       `json:"release_notes,omitempty"`
	AssetNames            []string     `json:"asset_names,omitempty"`
	StagedDir             string       `json:"staged_dir,omitempty"`
	StagedMetaSHA256      string       `json:"staged_meta_sha256,omitempty"`
	Holder                *HolderLease `json:"holder,omitempty"`
	LastErrorCode         string       `json:"last_error_code,omitempty"`
	LastErrorMessage      string       `json:"last_error_message,omitempty"`
	LastErrorAt           *time.Time   `json:"last_error_at,omitempty"`
}

// StagedFileEntry 描述暂存目录中待提交的单个文件或校验目标及其预期摘要。
type StagedFileEntry struct {
	RelPath    string `json:"rel_path"`
	TargetPath string `json:"target_path"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable,omitempty"`
	Category   string `json:"category,omitempty"` // binary | tool | lib | meta | app
}

// StagedReadyMeta 描述已完整校验并就绪的暂存更新元数据（staged-ready.json）。
type StagedReadyMeta struct {
	SchemaVersion      int               `json:"schema_version"`
	Version            string            `json:"version"`
	Topology           Topology          `json:"topology"`
	InstallDir         string            `json:"install_dir"`
	AppBundleDir       string            `json:"app_bundle_dir,omitempty"`
	StagedDir          string            `json:"staged_dir"`
	AssetNames         []string          `json:"asset_names"`
	RelayRelPath       string            `json:"relay_rel_path,omitempty"`
	RelaySHA256        string            `json:"relay_sha256,omitempty"`
	NativeToolsChanged bool              `json:"native_tools_changed,omitempty"`
	ChecksumFiles      map[string]string `json:"checksum_files,omitempty"`
	Files              []StagedFileEntry `json:"files,omitempty"`
	CreatedAt          string            `json:"created_at"`
}

// LockHandle 表示已取得的跨进程 update.lock 排他锁。
type LockHandle struct {
	file *os.File
}

// IsActiveStatus 判断状态是否属于需要持有租约的活跃执行态。
func IsActiveStatus(status UpdateStatus) bool {
	return status == StatusChecking || status == StatusDownloading || status == StatusStaging || status == StatusApplying
}

// DefaultStateDir 返回跨进程私有更新状态目录：<os.UserConfigDir()>/DisplayKVM/update。
func DefaultStateDir() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", model.NewError(model.CodePermissionDenied, "无法定位用户配置目录", err)
	}
	if cfgDir == "" || !filepath.IsAbs(cfgDir) {
		return "", model.NewError(model.CodePermissionDenied, "用户配置目录必须为有效绝对路径", nil)
	}
	return filepath.Join(filepath.Clean(cfgDir), "DisplayKVM", "update"), nil
}

func StateFilePath(stateDir string) string   { return filepath.Join(stateDir, StateFileName) }
func LockFilePath(stateDir string) string    { return filepath.Join(stateDir, LockFileName) }
func StagedReadyPath(stateDir string) string { return filepath.Join(stateDir, StagedReadyFileName) }
func NewIdleState() State                    { return State{SchemaVersion: StateSchemaVersion, Status: StatusIdle} }

// Clone 返回 State 的深拷贝，防止调用方修改指针或切片字段污染内部状态。
func (s State) Clone() State {
	cp := s
	if s.LastCheckedAt != nil {
		t := *s.LastCheckedAt
		cp.LastCheckedAt = &t
	}
	if s.NextAllowedCheckAt != nil {
		t := *s.NextAllowedCheckAt
		cp.NextAllowedCheckAt = &t
	}
	if s.LastErrorAt != nil {
		t := *s.LastErrorAt
		cp.LastErrorAt = &t
	}
	if s.Holder != nil {
		h := *s.Holder
		cp.Holder = &h
	}
	if s.AssetNames != nil {
		cp.AssetNames = append([]string(nil), s.AssetNames...)
	}
	return cp
}

// TruncateReleaseNotes 清洗控制字符并在 UTF-8 字符边界安全截断至 <=4096 字节。
func TruncateReleaseNotes(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(raw), MaxReleaseNotesBytes))
	for _, r := range raw {
		if r == '\r' || (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			continue
		}
		if size := utf8.RuneLen(r); size <= 0 || b.Len()+size > MaxReleaseNotesBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ReadStateSnapshot 为全仓唯一允许读取 update-state.json 的统一入口。
func ReadStateSnapshot(path string) (State, error) {
	data, err := readPrivateStateFile(path, MaxStateBytes)
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(bytes.TrimSpace(data), &st); err != nil {
		return State{}, fmt.Errorf("解析更新状态文件失败: %w", err)
	}
	if st.SchemaVersion != StateSchemaVersion {
		return State{}, fmt.Errorf("不支持的更新状态模式版本: %d", st.SchemaVersion)
	}
	if st.Status == "" {
		st.Status = StatusIdle
	}
	return st, nil
}

// WriteStateAtomic 校验大小并经平台私有原子写盘持久化到 update-state.json。
func WriteStateAtomic(stateDir string, st State) error {
	st.SchemaVersion = StateSchemaVersion
	if st.Status == "" {
		st.Status = StatusIdle
	}
	st.ReleaseNotes = TruncateReleaseNotes(st.ReleaseNotes)
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("编码更新状态失败: %w", err)
	}
	encoded = append(encoded, '\n')
	if len(encoded) > MaxStateBytes {
		return fmt.Errorf("更新状态超过上限 (%d > %d)", len(encoded), MaxStateBytes)
	}
	return writePrivateFileAtomic(stateDir, StateFileName, encoded)
}

// WriteStagedReadyAtomic 校验大小并经平台私有原子写盘将 staged-ready.json 持久化到状态目录，
// 返回实际落盘的规范 JSON 字节与十六进制 SHA-256 摘要，便于调用方同步写入暂存目录副本。
func WriteStagedReadyAtomic(stateDir string, meta StagedReadyMeta) ([]byte, string, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, "", errors.New("更新状态目录不能为空")
	}
	if meta.SchemaVersion == 0 {
		meta.SchemaVersion = StateSchemaVersion
	}
	encoded, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("编码 staged-ready.json 失败: %w", err)
	}
	encoded = append(encoded, '\n')
	if len(encoded) > MaxStateBytes {
		return nil, "", fmt.Errorf("staged-ready.json 超过大小上限 (%d > %d)", len(encoded), MaxStateBytes)
	}
	if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, encoded); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(encoded)
	return encoded, hex.EncodeToString(sum[:]), nil
}

// AcquireLockBlocking 在有界超时与 ctx 取消范围内轮询获取跨进程 update.lock。
func AcquireLockBlocking(ctx context.Context, stateDir string, timeout time.Duration) (*LockHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	handle, err := TryAcquireLock(stateDir)
	if err == nil || !errors.Is(err, ErrLockBusy) || timeout <= 0 {
		return handle, err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for backoff := 20 * time.Millisecond; ; {
		wait := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			wait.Stop()
			return nil, ctx.Err()
		case <-deadline.C:
			wait.Stop()
			return nil, ErrLockBusy
		case <-wait.C:
		}
		if handle, err = TryAcquireLock(stateDir); err == nil || !errors.Is(err, ErrLockBusy) {
			return handle, err
		}
		backoff = min(backoff*2, 100*time.Millisecond)
	}
}
