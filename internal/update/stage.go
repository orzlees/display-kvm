package update

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

const (
	coreMainModulePath = "github.com/orzlee/displayKvm"
	stagePayloadDir    = "payload"
)

// ArchiveDownloader 抽象阶段 1 所需的元数据与流式归档下载能力，*GitHubClient 默认实现。
type ArchiveDownloader interface {
	FetchSmallAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error)
	DownloadArchiveToFile(ctx context.Context, rawURL, destPath string, maxBytes int64) (int64, string, error)
}

// StageOptions 配置阶段 1 同卷预校验暂存的执行上下文与可注入测试钩子。
type StageOptions struct {
	Request           StageRequest
	Downloader        ArchiveDownloader
	GOOS, GOARCH      string
	AvailableDiskFn   func(string) (uint64, bool, error)
	WriteProbeFn      func(string) error
	SameVolumeFn      func(string, string) (bool, error)
	ReadBuildInfoFn   func(string) (*debug.BuildInfo, error)
	ClearQuarantineFn func(context.Context, string) error
	VerifyCodesignFn  func(context.Context, string) error
	Now               func() time.Time
}

// NewStageFunc 构造可直接挂入 ManagerOptions.StageFunc 的阶段 1 暂存回调。
func NewStageFunc(base StageOptions) func(context.Context, StageRequest) (StageResult, error) {
	return func(ctx context.Context, req StageRequest) (StageResult, error) {
		opts := base
		opts.Request = req
		return StageUpdate(ctx, opts)
	}
}

// StageUpdate 执行阶段 1 同卷预校验暂存：环境与空间预检 -> 同卷隐藏暂存目录 -> 四方校验下载与防炸弹解压
// -> Go BuildInfo 与平台特化校验 -> 权限/fsync -> 原子写出 staged-ready.json -> 清扫旧版暂存目录。
// 任一步失败立即删除本次半成品目录，对线上活体目录零写入。
func StageUpdate(ctx context.Context, opts StageOptions) (StageResult, error) {
	req, goos, goarch, err := normalizeStageOptions(&opts)
	if err != nil {
		return StageResult{}, err
	}
	var totalArchiveBytes int64
	for _, a := range req.Assets {
		totalArchiveBytes += a.Size
	}
	if err := preflightInstallDirWith(req.Topology, goos, goarch, totalArchiveBytes, PreflightOptions{
		AvailableDiskBytesFn: opts.AvailableDiskFn,
		WriteProbeFn:         opts.WriteProbeFn,
	}); err != nil {
		return StageResult{}, err
	}

	stageParent := stageParentDir(req.Topology)
	stageDir, err := createStageWorkDir(stageParent, req.Manifest.Version, opts.SameVolumeFn)
	if err != nil {
		return StageResult{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stageDir)
		}
	}()

	extractedDirs, err := downloadAndExtractAssets(ctx, opts.Downloader, req, stageDir)
	if err != nil {
		return StageResult{}, err
	}
	meta, err := assembleAndVerifyPayload(ctx, stageDir, extractedDirs, req, goos, goarch, opts)
	if err != nil {
		return StageResult{}, err
	}
	metaDigest, err := writeStagedReadyArtifacts(stageDir, stageParent, req.StateDir, meta)
	if err != nil {
		return StageResult{}, err
	}
	committed = true

	// Carbon R2 优化 2：新版本 staged-ready.json 原子就绪后，清扫同目录被取代的旧版暂存目录。
	_ = CleanupOrphanStageDirs(stageCandidateRoots(req.StateDir, req.InstallDir), stageDir)
	return StageResult{StagedDir: stageDir, StagedMetaSHA256: metaDigest}, nil
}

func normalizeStageOptions(opts *StageOptions) (StageRequest, string, string, error) {
	req := opts.Request
	if opts.Downloader == nil {
		return req, "", "", errors.New("未提供更新归档下载器")
	}
	if req.Release == nil || req.Manifest == nil || len(req.Assets) == 0 {
		return req, "", "", errors.New("暂存请求缺少发布元数据或目标资产")
	}
	if req.StateDir == "" || req.InstallDir == "" {
		return req, "", "", errors.New("暂存请求缺少状态目录或安装目录")
	}
	goos, goarch := firstNonEmpty(opts.GOOS, runtime.GOOS), firstNonEmpty(opts.GOARCH, runtime.GOARCH)
	if opts.SameVolumeFn == nil {
		opts.SameVolumeFn = isSameVolume
	}
	if opts.ReadBuildInfoFn == nil {
		opts.ReadBuildInfoFn = buildinfo.ReadFile
	}
	if opts.ClearQuarantineFn == nil {
		opts.ClearQuarantineFn = clearMacOSQuarantine
	}
	if opts.VerifyCodesignFn == nil {
		opts.VerifyCodesignFn = verifyMacOSCodesign
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return req, goos, goarch, nil
}

func createStageWorkDir(stageParent, version string, sameVolFn func(string, string) (bool, error)) (string, error) {
	safeVer := sanitizeVersionForDir(version)
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", fmt.Errorf("生成暂存目录随机后缀失败: %w", err)
	}
	stageDir := filepath.Join(stageParent, StageDirPrefix+safeVer+"-"+hex.EncodeToString(rnd[:]))
	if err := createPrivateStageDir(stageDir); err != nil {
		return "", err
	}
	same, err := sameVolFn(stageDir, stageParent)
	if err != nil || !same {
		_ = os.RemoveAll(stageDir)
		return "", fmt.Errorf("暂存目录与目标安装目录不在同一卷: %w", err)
	}
	return stageDir, nil
}

func downloadAndExtractAssets(ctx context.Context, dl ArchiveDownloader, req StageRequest, stageDir string) ([]string, error) {
	apiByName := make(map[string]ReleaseAsset, len(req.Release.Assets))
	for _, a := range req.Release.Assets {
		apiByName[a.Name] = a
	}
	extractedDirs := make([]string, 0, len(req.Assets))
	for i, manifestAsset := range req.Assets {
		apiAsset, ok := apiByName[manifestAsset.Name]
		if !ok || apiAsset.BrowserDownloadURL == "" {
			return nil, fmt.Errorf("Release 缺少目标资产下载地址: %s", manifestAsset.Name)
		}
		if apiAsset.Size > 0 && apiAsset.Size != manifestAsset.Size {
			return nil, fmt.Errorf("资产 API 大小与签名清单不一致 (%s: api=%d manifest=%d)", manifestAsset.Name, apiAsset.Size, manifestAsset.Size)
		}
		sidecarAsset, ok := apiByName[manifestAsset.Name+".sha256"]
		if !ok || sidecarAsset.BrowserDownloadURL == "" {
			return nil, fmt.Errorf("Release 缺少资产 .sha256 sidecar: %s.sha256", manifestAsset.Name)
		}
		rawSidecar, err := dl.FetchSmallAsset(ctx, sidecarAsset.BrowserDownloadURL, MaxSidecarBytes)
		if err != nil {
			return nil, fmt.Errorf("下载资产 sidecar 失败 (%s): %w", sidecarAsset.Name, err)
		}
		sidecarDigest, err := ParseSHA256Sidecar(rawSidecar, manifestAsset.Name)
		if err != nil || sidecarDigest != manifestAsset.SHA256 {
			return nil, fmt.Errorf("资产 .sha256 sidecar 与签名清单不一致 (%s)", manifestAsset.Name)
		}
		archivePath := filepath.Join(stageDir, fmt.Sprintf("dl-%d-%s", i, manifestAsset.Name))
		actualSize, actualSHA, err := dl.DownloadArchiveToFile(ctx, apiAsset.BrowserDownloadURL, archivePath, MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		if actualSize != manifestAsset.Size || actualSHA != manifestAsset.SHA256 {
			_ = os.Remove(archivePath)
			return nil, fmt.Errorf("下载归档四方校验失败 (%s: size=%d/%d)", manifestAsset.Name, actualSize, manifestAsset.Size)
		}
		extractSub := filepath.Join(stageDir, fmt.Sprintf("extract-%d", i))
		if _, err := ExtractArchiveSafe(archivePath, extractSub); err != nil {
			_ = os.Remove(archivePath)
			return nil, err
		}
		_ = os.Remove(archivePath)
		if err := VerifyExtractedSHA256SUMS(extractSub); err != nil {
			return nil, fmt.Errorf("归档包内 SHA256SUMS 校验失败 (%s): %w", manifestAsset.Name, err)
		}
		extractedDirs = append(extractedDirs, extractSub)
	}
	return extractedDirs, nil
}

func writeStagedReadyArtifacts(stageDir, stageParent, stateDir string, meta StagedReadyMeta) (string, error) {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", fmt.Errorf("编码 staged-ready.json 失败: %w", err)
	}
	raw = append(raw, '\n')
	if len(raw) > MaxStateBytes {
		return "", fmt.Errorf("staged-ready.json 超过大小上限 (%d > %d)", len(raw), MaxStateBytes)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])

	if err := writeFileAtomicSync(filepath.Join(stageDir, StagedReadyFileName), raw, 0o600); err != nil {
		return "", err
	}
	if err := syncDirBestEffort(stageDir); err != nil {
		return "", err
	}
	if err := syncDirBestEffort(stageParent); err != nil {
		return "", err
	}
	if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, raw); err != nil {
		return "", fmt.Errorf("同步状态目录 staged-ready.json 失败: %w", err)
	}
	return digest, nil
}

func writeFileAtomicSync(dst string, data []byte, perm fs.FileMode) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := dst + ".tmp-" + hex.EncodeToString(rnd[:])
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if n, err := f.Write(data); err != nil || n != len(data) {
		_ = f.Close()
		_ = os.Remove(tmp)
		if err == nil {
			err = io.ErrShortWrite
		}
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sanitizeVersionForDir(v string) string {
	var b strings.Builder
	for i := 0; i < len(v) && b.Len() < 40; i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func fileExistsRegular(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0
}
