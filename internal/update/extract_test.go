package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type testArchiveEntry struct {
	Name     string
	Body     []byte
	Mode     int64
	Typeflag byte
	Linkname string
	IsDir    bool
}

func buildTarGz(t *testing.T, outPath string, entries []testArchiveEntry) string {
	t.Helper()
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.Typeflag
		if tf == 0 {
			if e.IsDir {
				tf = tar.TypeDir
			} else {
				tf = tar.TypeReg
			}
		}
		mode := e.Mode
		if mode == 0 {
			if e.IsDir {
				mode = 0o755
			} else {
				mode = 0o644
			}
		}
		hdr := &tar.Header{
			Name:     e.Name,
			Mode:     mode,
			Size:     int64(len(e.Body)),
			Typeflag: tf,
			Linkname: e.Linkname,
		}
		if tf == tar.TypeDir || tf == tar.TypeSymlink || tf == tar.TypeLink || tf == tar.TypeFifo {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write(e.Body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return outPath
}

func buildZip(t *testing.T, outPath string, entries []testArchiveEntry) string {
	t.Helper()
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, e := range entries {
		fh := &zip.FileHeader{Name: e.Name, Method: zip.Deflate}
		mode := os.FileMode(e.Mode)
		if mode == 0 {
			if e.IsDir {
				mode = os.ModeDir | 0o755
			} else {
				mode = 0o644
			}
		}
		fh.SetMode(mode)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Body) > 0 {
			if _, err := w.Write(e.Body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return outPath
}

func TestExtractArchiveSafe_RejectsTraversalLinksConflicts(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		entries []testArchiveEntry
		asZip   bool
	}{
		{"tar_traversal", []testArchiveEntry{{Name: "pkg/../evil", Body: []byte("x")}}, false},
		{"tar_abs", []testArchiveEntry{{Name: "/etc/passwd", Body: []byte("x")}}, false},
		{"tar_backslash", []testArchiveEntry{{Name: `pkg/a\b`, Body: []byte("x")}}, false},
		{"tar_nul_ctrl", []testArchiveEntry{{Name: "pkg/a\x01b", Body: []byte("x")}}, false},
		{"tar_symlink", []testArchiveEntry{{Name: "pkg/lnk", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}, false},
		{"tar_hardlink", []testArchiveEntry{{Name: "pkg/a", Body: []byte("x")}, {Name: "pkg/b", Typeflag: tar.TypeLink, Linkname: "pkg/a"}}, false},
		{"tar_fifo", []testArchiveEntry{{Name: "pkg/pipe", Typeflag: tar.TypeFifo}}, false},
		{"tar_dup_path", []testArchiveEntry{{Name: "pkg/a.txt", Body: []byte("1")}, {Name: "pkg/A.txt", Body: []byte("2")}}, false},
		{"tar_file_dir_conflict", []testArchiveEntry{{Name: "pkg/sub", Body: []byte("1")}, {Name: "pkg/sub/x", Body: []byte("2")}}, false},
		{"tar_multi_stem", []testArchiveEntry{{Name: "pkg1/a", Body: []byte("1")}, {Name: "pkg2/b", Body: []byte("2")}}, false},
		{"zip_traversal", []testArchiveEntry{{Name: "pkg/../../evil", Body: []byte("x")}}, true},
		{"zip_symlink", []testArchiveEntry{{Name: "pkg/lnk", Body: []byte("/etc/passwd"), Mode: int64(os.ModeSymlink | 0o777)}}, true},
		{"zip_drive_prefix", []testArchiveEntry{{Name: "C:pkg/a.txt", Body: []byte("x")}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var arch string
			if tc.asZip {
				arch = buildZip(t, filepath.Join(dir, tc.name+".zip"), tc.entries)
			} else {
				arch = buildTarGz(t, filepath.Join(dir, tc.name+".tar.gz"), tc.entries)
			}
			outDir := filepath.Join(dir, "out-"+tc.name)
			if _, err := ExtractArchiveSafe(arch, outDir); err == nil {
				t.Fatalf("%s: 预期拒绝非法归档，但实际放行", tc.name)
			}
			if leftover, _ := os.ReadDir(outDir); len(leftover) != 0 {
				t.Fatalf("%s: 失败后未清空解压残留: %d", tc.name, len(leftover))
			}
		})
	}
}

func TestExtractArchiveSafe_BombsRejected(t *testing.T) {
	dir := t.TempDir()

	t.Run("entry_count_bomb", func(t *testing.T) {
		arch := filepath.Join(dir, "many.tar.gz")
		f, err := os.Create(arch)
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for i := 0; i < MaxExtractEntries+1; i++ {
			hdr := &tar.Header{Name: fmt.Sprintf("pkg/d%05d/", i), Mode: 0o755, Typeflag: tar.TypeDir}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
		}
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		out := filepath.Join(dir, "out-many")
		if _, err := ExtractArchiveSafe(arch, out); err == nil {
			t.Fatal("超过 10000 条目的归档必须被拒绝")
		}
		if entries, _ := os.ReadDir(out); len(entries) != 0 {
			t.Fatalf("条目炸弹中止后应清空目录，残留=%d", len(entries))
		}
	})

	t.Run("size_bomb_declared_and_stream", func(t *testing.T) {
		// 使用高度可压缩的全零 gzip 流构造超过 MaxExtractTotalBytes 的 tar 条目（压缩后仅 ~500 KiB）。
		arch := filepath.Join(dir, "bomb.tar.gz")
		f, err := os.Create(arch)
		if err != nil {
			t.Fatal(err)
		}
		gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
		tw := tar.NewWriter(gz)
		total := int64(MaxExtractTotalBytes + 1024*1024)
		if err := tw.WriteHeader(&tar.Header{Name: "pkg/big.bin", Mode: 0o644, Size: total, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		zeros := make([]byte, 1024*1024)
		for rem := total; rem > 0; {
			chunk := int64(len(zeros))
			if rem < chunk {
				chunk = rem
			}
			if _, err := tw.Write(zeros[:chunk]); err != nil {
				t.Fatal(err)
			}
			rem -= chunk
		}
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()

		out := filepath.Join(dir, "out-bomb")
		if _, err := ExtractArchiveSafe(arch, out); err == nil {
			t.Fatal("体积超过 512 MiB 的压缩炸弹必须被拒绝")
		}
		if entries, _ := os.ReadDir(out); len(entries) != 0 {
			t.Fatalf("体积炸弹中止后应清空目录，残留=%d", len(entries))
		}
	})
}

func TestExtractArchiveSafe_10000EntriesHeapDeltaUnder2MiB(t *testing.T) {
	dir := t.TempDir()
	arch := filepath.Join(dir, "tenk.tar.gz")
	f, err := os.Create(arch)
	if err != nil {
		t.Fatal(err)
	}
	gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	const count = MaxExtractEntries
	body := []byte("ok")
	for i := 0; i < count; i++ {
		hdr := &tar.Header{
			Name:     fmt.Sprintf("pkg/d%02d/f%05d", i%10, i),
			Mode:     0o644,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "out-10k")
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	files, err := ExtractArchiveSafe(arch, out)
	if err != nil {
		t.Fatalf("10000 条目流式解压失败: %v", err)
	}
	if len(files) != count {
		t.Fatalf("解压文件数不匹配: got=%d want=%d", len(files), count)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	var delta uint64
	if after.HeapAlloc > before.HeapAlloc {
		delta = after.HeapAlloc - before.HeapAlloc
	}
	const maxDelta = 2 * 1024 * 1024
	if delta >= maxDelta {
		t.Fatalf("10000 条目流式解压堆增量超限: delta=%d bytes (>= 2 MiB)", delta)
	}
}

func TestVerifyExtractedSHA256SUMS(t *testing.T) {
	dir := t.TempDir()
	aData := []byte("hello displaykvm")
	bData := []byte("nested payload")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), aData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.txt"), bData, 0o644); err != nil {
		t.Fatal(err)
	}
	sumA := sha256.Sum256(aData)
	sumB := sha256.Sum256(bData)
	sums := fmt.Sprintf("%s  a.bin\n%s  sub/b.txt\n", hex.EncodeToString(sumA[:]), hex.EncodeToString(sumB[:]))
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyExtractedSHA256SUMS(dir); err != nil {
		t.Fatalf("合法 SHA256SUMS 校验失败: %v", err)
	}
	// 多余未登记文件必须报错
	extra := filepath.Join(dir, "extra.tmp")
	if err := os.WriteFile(extra, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyExtractedSHA256SUMS(dir); err == nil {
		t.Fatal("未登记多余文件必须被拦截")
	}
	_ = os.Remove(extra)
	// 篡改内容必须报错
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyExtractedSHA256SUMS(dir); err == nil {
		t.Fatal("文件内容与 SHA256SUMS 不一致必须被拦截")
	}
}

func TestVerifyExtractedSHA256SUMS_RejectsRootSymlinkAndEmptyDirs(t *testing.T) {
	setupValidDir := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "payload")
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		aData := []byte("bin-data")
		bData := []byte("sub-data")
		if err := os.WriteFile(filepath.Join(dir, "a.bin"), aData, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sub", "b.txt"), bData, 0o644); err != nil {
			t.Fatal(err)
		}
		sumA := sha256.Sum256(aData)
		sumB := sha256.Sum256(bData)
		sums := fmt.Sprintf("%s  a.bin\n%s  sub/b.txt\n", hex.EncodeToString(sumA[:]), hex.EncodeToString(sumB[:]))
		if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("unlisted_top_level_empty_dir_rejected", func(t *testing.T) {
		dir := setupValidDir(t)
		if err := os.MkdirAll(filepath.Join(dir, "extra_empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := VerifyExtractedSHA256SUMS(dir); err == nil || !strings.Contains(err.Error(), "多余目录") {
			t.Fatalf("顶层未登记空目录必须被拦截，实际: %v", err)
		}
	})

	t.Run("unlisted_nested_empty_dir_rejected", func(t *testing.T) {
		dir := setupValidDir(t)
		if err := os.MkdirAll(filepath.Join(dir, "sub", "nested_empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := VerifyExtractedSHA256SUMS(dir); err == nil || !strings.Contains(err.Error(), "多余目录") {
			t.Fatalf("嵌套未登记空目录必须被拦截，实际: %v", err)
		}
	})

	t.Run("root_dir_symlink_rejected", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("符号链接创建需 Unix 环境或管理员权限")
		}
		realDir := setupValidDir(t)
		linkDir := filepath.Join(t.TempDir(), "payload-link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if err := VerifyExtractedSHA256SUMS(linkDir); err == nil || !strings.Contains(err.Error(), "符号链接") {
			t.Fatalf("载荷根目录为符号链接时必须被拦截，实际: %v", err)
		}
	})
}

func TestDownloadArchiveToFile_StreamRedirectAndOversizeCleanup(t *testing.T) {
	payload := bytes.Repeat([]byte("displaykvm-archive-"), 2048)
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, srv.URL+"/file?X-Amz-Signature=top-secret-token", http.StatusFound)
		case "/file":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/badhost":
			http.Redirect(w, r, "https://evil.example.com/pkg.tar.gz?token=leak", http.StatusFound)
		}
	}))
	defer srv.Close()

	client, err := NewGitHubClient(GitHubClientOptions{
		APIBaseURL: srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "ok.tar.gz")
	size, gotHex, err := client.DownloadArchiveToFile(context.Background(), srv.URL+"/redirect", dst, MaxArchiveBytes)
	if err != nil {
		t.Fatalf("合法重定向流式下载失败: %v", err)
	}
	if size != int64(len(payload)) || gotHex != wantHex {
		t.Fatalf("下载摘要/大小不匹配: size=%d sha=%s", size, gotHex)
	}

	// 非白名单重定向必须拦截且脱敏查询串
	badDst := filepath.Join(dir, "bad.tar.gz")
	if _, _, err := client.DownloadArchiveToFile(context.Background(), srv.URL+"/badhost", badDst, MaxArchiveBytes); err == nil {
		t.Fatal("非白名单重定向必须被拒绝")
	} else if strings.Contains(err.Error(), "token=leak") {
		t.Fatalf("报错信息泄露敏感查询参数: %v", err)
	}

	// 超过 maxBytes 立即截断报错并删除临时文件
	overDst := filepath.Join(dir, "over.tar.gz")
	if _, _, err := client.DownloadArchiveToFile(context.Background(), srv.URL+"/file", overDst, 1024); err == nil {
		t.Fatal("超过 maxBytes 必须被截断报错")
	}
	if _, err := os.Stat(overDst); !os.IsNotExist(err) {
		t.Fatalf("超限临时文件未被清理: %v", err)
	}
}

func TestValidateSafeRelPath_RejectsDriveAndADSColons(t *testing.T) {
	cases := []struct {
		name    string
		rel     string
		wantErr bool
	}{
		{name: "valid_top_level_exe", rel: "displaykvmd.exe", wantErr: false},
		{name: "valid_nested_file", rel: "payload/displaykvmd.exe", wantErr: false},
		{name: "valid_macos_bundle_path", rel: "DisplayKvm.app/Contents/MacOS/displaykvm", wantErr: false},
		{name: "valid_version_dots_dashes", rel: "assets/v26.02.01-beta_1/file.json", wantErr: false},
		{name: "reject_drive_abs_slash", rel: "C:/evil/displaykvmd.exe", wantErr: true},
		{name: "reject_drive_relative", rel: "C:displaykvmd.exe", wantErr: true},
		{name: "reject_lowercase_drive_relative", rel: "d:sub/displaykvmd.exe", wantErr: true},
		{name: "reject_ntfs_ads_zone_identifier", rel: "payload/displaykvmd.exe:Zone.Identifier", wantErr: true},
		{name: "reject_ntfs_ads_data_stream", rel: "payload/file.txt::$DATA", wantErr: true},
		{name: "reject_leading_colon", rel: ":hidden", wantErr: true},
		{name: "reject_colon_in_dir_segment", rel: "sub/a:b/displaykvmd.exe", wantErr: true},
		{name: "reject_empty", rel: "", wantErr: true},
		{name: "reject_leading_slash", rel: "/etc/passwd", wantErr: true},
		{name: "reject_trailing_slash", rel: "payload/", wantErr: true},
		{name: "reject_backslash", rel: `payload\displaykvmd.exe`, wantErr: true},
		{name: "reject_parent_traversal", rel: "../evil", wantErr: true},
		{name: "reject_dot_segment", rel: "payload/./displaykvmd.exe", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSafeRelPath(tc.rel)
			if tc.wantErr && err == nil {
				t.Fatalf("validateSafeRelPath(%q) 预期拒绝，但实际放行", tc.rel)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateSafeRelPath(%q) 误杀合法路径: %v", tc.rel, err)
			}
		})
	}
}
