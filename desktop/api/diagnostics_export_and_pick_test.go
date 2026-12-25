package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/model"
)

type stubNativeDialogs struct {
	pickPath     string
	pickCanceled bool
	pickErr      error
	pickKinds    []string

	savePath      string
	saveCanceled  bool
	saveErr       error
	saveSuggested []string
}

func (d *stubNativeDialogs) PickFile(_ context.Context, kind string) (string, bool, error) {
	d.pickKinds = append(d.pickKinds, kind)
	if d.pickErr != nil {
		return "", false, d.pickErr
	}
	return d.pickPath, d.pickCanceled, nil
}

func (d *stubNativeDialogs) SaveFile(_ context.Context, suggestedPath string) (string, bool, error) {
	d.saveSuggested = append(d.saveSuggested, suggestedPath)
	if d.saveErr != nil {
		return "", false, d.saveErr
	}
	return d.savePath, d.saveCanceled, nil
}

func TestDiagnosticsExportSaveAsNativeDialog(t *testing.T) {
	fc := newFakeClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}

	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "diag-report.json")
	dialogs := &stubNativeDialogs{savePath: outPath}

	srv, err := api.NewServer(api.Options{
		Service: svc,
		Dialogs: dialogs,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.Close()

	// 先运行后端诊断以填充待脱敏的设备敏感字段（序列号、路径）。
	recRun := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/run", srv.Token(), map[string]any{})
	if recRun.Code != http.StatusOK {
		t.Fatalf("run diagnostics status=%d body=%s", recRun.Code, recRun.Body.String())
	}

	// GET /api/v1/diagnostics 应报告 can_save_file=true。
	recGet := doJSON(t, srv, http.MethodGet, "/api/v1/diagnostics", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("get diagnostics status=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var stateResp struct {
		CanSaveFile bool `json:"can_save_file"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &stateResp); err != nil {
		t.Fatal(err)
	}
	if !stateResp.CanSaveFile {
		t.Fatal("注入 DialogBridge 后 can_save_file 必须为 true")
	}

	// 缺少 CSRF 令牌必须被 403 拒绝。
	recNoTok := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", "", map[string]any{})
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("缺少令牌应返回 403，实际 %d", recNoTok.Code)
	}

	// 正常通过原生另存为对话框写入脱敏 JSON 文件。
	recSave := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
	if recSave.Code != http.StatusOK {
		t.Fatalf("save diagnostics status=%d body=%s", recSave.Code, recSave.Body.String())
	}
	var saveResp struct {
		Saved    bool   `json:"saved"`
		Canceled bool   `json:"canceled"`
		Path     string `json:"path"`
		Bytes    int    `json:"bytes"`
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(recSave.Body.Bytes(), &saveResp); err != nil {
		t.Fatal(err)
	}
	if !saveResp.Saved || saveResp.Canceled || saveResp.Path != outPath || saveResp.Bytes <= 0 || saveResp.Filename != "diag-report.json" {
		t.Fatalf("导出返回字段异常: %+v", saveResp)
	}
	if len(dialogs.saveSuggested) != 1 || !strings.Contains(filepath.Base(dialogs.saveSuggested[0]), "displaykvm-diagnostics-") {
		t.Fatalf("建议保存文件名不符合规范: %v", dialogs.saveSuggested)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("读取导出文件失败: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, `"redacted": true`) {
		t.Fatalf("导出内容缺少 redacted 标记: %s", content)
	}
	for _, secret := range []string{"SN-SECRET-001", "SN-SECRET-002", "/dev/i2c-1", "Left Monitor"} {
		if strings.Contains(content, secret) {
			t.Fatalf("导出脱敏报告意外泄露敏感字段 %q", secret)
		}
	}

	// 用户取消原生对话框返回 saved=false, canceled=true。
	dialogs.saveCanceled = true
	dialogs.savePath = ""
	recCancel := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
	if recCancel.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", recCancel.Code, recCancel.Body.String())
	}
	var cancelResp struct {
		Saved    bool `json:"saved"`
		Canceled bool `json:"canceled"`
	}
	if err := json.Unmarshal(recCancel.Body.Bytes(), &cancelResp); err != nil {
		t.Fatal(err)
	}
	if cancelResp.Saved || !cancelResp.Canceled {
		t.Fatalf("取消状态异常: %+v", cancelResp)
	}

	// 原生对话框失败返回 503。
	dialogs.saveCanceled = false
	dialogs.saveErr = errors.New("native save failed")
	recErr := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
	if recErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("对话框失败应返回 503，实际 %d", recErr.Code)
	}

	// 请求体直传非空合法绝对路径也必须返回 400 且零写盘，强制经原生 SaveFile 对话框导出。
	dialogs.saveErr = nil
	directPath := filepath.Join(outDir, "direct-bypass.json")
	recDirect := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{"path": directPath})
	if recDirect.Code != http.StatusBadRequest {
		t.Fatalf("直传非空 req.Path 应返回 400，实际 %d body=%s", recDirect.Code, recDirect.Body.String())
	}
	if _, statErr := os.Stat(directPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("直传 req.Path 被拒后不得写入文件: err=%v", statErr)
	}

	// 经 dialogs.savePath 注入各类危险路径，真实覆盖 writeDiagnosticsFileAtomically 防护分支。
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "relative", path: "relative.json"},
		{name: "directory", path: outDir},
		{name: "non-json", path: filepath.Join(outDir, "diag-report.txt")},
	} {
		dialogs.savePath = tc.path
		recBad := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("savePath=%s 应返回 400，实际 %d body=%s", tc.name, recBad.Code, recBad.Body.String())
		}
	}

	if runtime.GOOS != "windows" {
		linkPath := filepath.Join(outDir, "link.json")
		if err := os.Symlink(outPath, linkPath); err == nil {
			dialogs.savePath = linkPath
			recLink := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
			if recLink.Code != http.StatusBadRequest {
				t.Fatalf("符号链接目标应返回 400，实际 %d body=%s", recLink.Code, recLink.Body.String())
			}
		}
		realSub := filepath.Join(outDir, "real-sub")
		linkSub := filepath.Join(outDir, "link-sub")
		if err := os.Mkdir(realSub, 0o700); err == nil {
			if err := os.Symlink(realSub, linkSub); err == nil {
				dialogs.savePath = filepath.Join(linkSub, "diag.json")
				recParentLink := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{})
				if recParentLink.Code != http.StatusBadRequest {
					t.Fatalf("末端父目录为符号链接应返回 400，实际 %d body=%s", recParentLink.Code, recParentLink.Body.String())
				}
			}
		}
	}

	// 验证存在非空 req.Path 即使无原生对话框仍按 400 拒绝。
	recBadNoDlg := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/export", srv.Token(), map[string]any{"path": filepath.Join(outDir, "x.json")})
	if recBadNoDlg.Code != http.StatusBadRequest {
		t.Fatalf("req.Path 应返回 400，实际 %d", recBadNoDlg.Code)
	}
	var badResp api.ErrorResponse
	_ = json.Unmarshal(recBadNoDlg.Body.Bytes(), &badResp)
	if badResp.Code != model.CodeInvalidRequest || badResp.Field != "path" {
		t.Fatalf("req.Path 错误响应字段异常: %+v", badResp)
	}

	// 未注入原生对话框时返回 501。
	noDlgSrv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	defer noDlgSrv.Close()
	recNoDlg := doJSON(t, noDlgSrv, http.MethodPost, "/api/v1/diagnostics/export", noDlgSrv.Token(), map[string]any{})
	if recNoDlg.Code != http.StatusNotImplemented {
		t.Fatalf("无原生对话框时应返回 501，实际 %d", recNoDlg.Code)
	}
}

func TestSettingsRuntimePickToolEndpoint(t *testing.T) {
	dialogs := &stubNativeDialogs{pickPath: "/opt/homebrew/bin/m1ddc"}
	srv, err := api.NewServer(api.Options{
		Dialogs: dialogs,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer srv.Close()

	// GET /api/v1/settings/runtime 应暴露 can_pick=true。
	recGet := doJSON(t, srv, http.MethodGet, "/api/v1/settings/runtime", "", nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("get runtime status=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var rtResp struct {
		CanPick bool `json:"can_pick"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &rtResp); err != nil {
		t.Fatal(err)
	}
	if !rtResp.CanPick {
		t.Fatal("注入 DialogBridge 后 runtime can_pick 必须为 true")
	}

	// 缺少 CSRF 令牌被 403 拒绝。
	recNoTok := doJSON(t, srv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", "", map[string]any{"field": "tool_path"})
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("缺少令牌应返回 403，实际 %d", recNoTok.Code)
	}

	// 非法字段名被 400 拒绝。
	recBadField := doJSON(t, srv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", srv.Token(), map[string]any{"field": "evil_path"})
	if recBadField.Code != http.StatusBadRequest {
		t.Fatalf("非法字段应返回 400，实际 %d", recBadField.Code)
	}

	// 正常选择工具路径。
	recPick := doJSON(t, srv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", srv.Token(), map[string]any{"field": "tool_path"})
	if recPick.Code != http.StatusOK {
		t.Fatalf("pick tool status=%d body=%s", recPick.Code, recPick.Body.String())
	}
	var pickResp struct {
		Field    string `json:"field"`
		Path     string `json:"path"`
		Canceled bool   `json:"canceled"`
	}
	if err := json.Unmarshal(recPick.Body.Bytes(), &pickResp); err != nil {
		t.Fatal(err)
	}
	if pickResp.Field != "tool_path" || pickResp.Path != "/opt/homebrew/bin/m1ddc" || pickResp.Canceled {
		t.Fatalf("选择结果异常: %+v", pickResp)
	}
	if len(dialogs.pickKinds) != 1 || dialogs.pickKinds[0] != "tool" {
		t.Fatalf("必须以 kind=tool 调用 PickFile: %v", dialogs.pickKinds)
	}

	// 取消选择。
	dialogs.pickPath = ""
	dialogs.pickCanceled = true
	recCancel := doJSON(t, srv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", srv.Token(), map[string]any{"field": "busctl_path"})
	if recCancel.Code != http.StatusOK {
		t.Fatalf("cancel pick status=%d body=%s", recCancel.Code, recCancel.Body.String())
	}
	if err := json.Unmarshal(recCancel.Body.Bytes(), &pickResp); err != nil {
		t.Fatal(err)
	}
	if !pickResp.Canceled || pickResp.Path != "" {
		t.Fatalf("取消选择状态异常: %+v", pickResp)
	}

	// 原生对话框失败返回 503。
	dialogs.pickCanceled = false
	dialogs.pickErr = errors.New("picker unavailable")
	recErr := doJSON(t, srv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", srv.Token(), map[string]any{"field": "udevadm_path"})
	if recErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("原生选择失败应返回 503，实际 %d", recErr.Code)
	}

	// 未注入 DialogBridge 返回 501。
	noDlgSrv, err := api.NewServer(api.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer noDlgSrv.Close()
	recNoDlg := doJSON(t, noDlgSrv, http.MethodPost, "/api/v1/settings/runtime/pick-tool", noDlgSrv.Token(), map[string]any{"field": "tool_path"})
	if recNoDlg.Code != http.StatusNotImplemented {
		t.Fatalf("无原生选择器应返回 501，实际 %d", recNoDlg.Code)
	}
}
