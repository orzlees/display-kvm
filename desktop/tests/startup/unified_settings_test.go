package startup_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/settings"
)

func unifiedSnapshot(path, revision string) settings.Snapshot {
	return settings.Snapshot{Path: path, Document: settings.NewDocument(), Revision: settings.Revision(revision)}
}

func TestUnifiedSettingsNewCanceledOrFailedDoesNotChangePosition(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		t.Run(map[bool]string{true: "取消", false: "失败"}[canceled], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "new.json")
			backend := &memoryBackend{
				state: initialState(),
				write: func(documentWrite) (settings.SaveResult, error) {
					return settings.SaveResult{Saved: boolean(false)}, errors.New("无法保存文件")
				},
			}
			srv := newStartupAPI(t, backend, dialogStub{
				save: func(_ context.Context, suggested string) (string, bool, error) {
					if !strings.HasSuffix(suggested, "settings.json") {
						t.Errorf("缺少建议文件名：%s", suggested)
					}
					return path, canceled, nil
				},
			}, nil, nil, nil)
			_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
			rec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/new", nil)
			if canceled {
				v := decodeSettings(t, rec)
				if rec.Code != http.StatusOK || !v.Canceled || v.ConfigPath != "" || len(backend.writes) != 0 {
					t.Fatalf("取消新建不得写盘或改变位置：code=%d v=%+v writes=%d", rec.Code, v, len(backend.writes))
				}
			} else if rec.Code == http.StatusOK {
				t.Fatalf("文档写失败必须返回冲突错误：%d %s", rec.Code, rec.Body.String())
			}
			if len(backend.saves) != 0 {
				t.Fatal("取消或文档写失败不能保存启动选择")
			}
		})
	}
}

func TestUnifiedSettingsNewAllowsBundledToolAndSavesSelectionOnlyOnExplicitSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.json")
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, dialogStub{
		save: func(context.Context, string) (string, bool, error) { return path, false, nil },
	}, nil, nil, nil)

	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	newRec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/new", nil)
	if newRec.Code != http.StatusOK || len(backend.writes) != 1 || len(backend.saves) != 0 {
		t.Fatalf("新建仅保存合法文档，不自动选择启动或开启服务：code=%d writes=%d saves=%d", newRec.Code, len(backend.writes), len(backend.saves))
	}
	if err := backend.writes[0].document.Validate(); err != nil {
		t.Fatal(err)
	}
	if backend.writes[0].document.Runtime.ToolPath != "" {
		t.Fatal("包内工具位置不能作为安装绝对路径写入完整文档")
	}
	v := decodeSettings(t, newRec)
	if v.ConfigPath != path {
		t.Fatalf("新建后应选中新文档路径：%+v", v)
	}
	saveRec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "service_enabled": true,
	})
	if saveRec.Code != http.StatusOK || len(backend.writes) != 1 || len(backend.saves) != 1 || !reflect.DeepEqual(backend.events, []string{"document", "settings"}) {
		t.Fatalf("显式保存必须先确认文档再保存选择和开关：code=%d events=%v", saveRec.Code, backend.events)
	}
	request := backend.saves[0]
	if request.ConfigPath == nil || *request.ConfigPath != path || request.ServiceEnabled == nil || !*request.ServiceEnabled || request.DesktopEnabled != nil {
		t.Fatalf("包内工具的运行就绪校验应交给后台启用操作：%+v", request)
	}
}

func TestUnifiedSettingsLoadIsReadOnlyAndBadLoadKeepsState(t *testing.T) {
	root := t.TempDir()
	goodPath, badPath := filepath.Join(root, "good.json"), filepath.Join(root, "bad.json")
	backend := &memoryBackend{
		state:          initialState(),
		documents:      map[string]settings.Snapshot{goodPath: unifiedSnapshot(goodPath, "r1")},
		documentErrors: map[string]error{badPath: errors.New("配置文件格式无法识别")},
	}
	paths := []string{goodPath, badPath, ""}
	calls := 0
	srv := newStartupAPI(t, backend, dialogStub{
		open: func(context.Context, string) (string, bool, error) {
			p := paths[calls]
			calls++
			return p, p == "", nil
		},
	}, nil, nil, nil)
	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)

	r1 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/open", nil)
	if r1.Code != http.StatusOK || decodeSettings(t, r1).ConfigPath != goodPath {
		t.Fatalf("加载合法配置失败：%d %s", r1.Code, r1.Body.String())
	}
	r2 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/open", nil)
	if r2.Code != http.StatusBadRequest {
		t.Fatalf("加载坏文件必须报错：%d", r2.Code)
	}
	r3 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/open", nil)
	v3 := decodeSettings(t, r3)
	if r3.Code != http.StatusOK || !v3.Canceled || v3.ConfigPath != goodPath {
		t.Fatalf("失败和取消均不得丢弃之前已加载路径：code=%d v=%+v", r3.Code, v3)
	}
	if len(backend.writes) != 0 || len(backend.saves) != 0 || calls != 3 {
		t.Fatal("加载、失败和取消均不得写文件或启动项")
	}
}

func TestUnifiedSettingsSaveAsRequiresExplicitOverwriteAndCancelPreservesDraft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.json")
	backend := &memoryBackend{
		state:     initialState(),
		documents: map[string]settings.Snapshot{path: unifiedSnapshot(path, "original")},
	}
	srv := newStartupAPI(t, backend, dialogStub{
		save: func(context.Context, string) (string, bool, error) { return path, false, nil },
	}, nil, nil, nil)

	// 先在未落盘草稿上调整语言/主题
	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	_ = doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{"language": "zh-CN", "theme": "dark"})

	// 另存至已存在目标 -> 必须返回 overwrite_required=true 且零写盘
	rec1 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	v1 := decodeSettings(t, rec1)
	if rec1.Code != http.StatusOK || !v1.OverwriteRequired || len(backend.writes) != 0 {
		t.Fatalf("发现已存在目标不能直接覆盖：code=%d v=%+v writes=%d", rec1.Code, v1, len(backend.writes))
	}

	// 取消覆盖必须保留内存草稿（language=zh-CN, theme=dark）
	cancelRec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/cancel-overwrite", nil)
	vc := decodeSettings(t, cancelRec)
	if cancelRec.Code != http.StatusOK || vc.OverwriteRequired || vc.Language != "zh-CN" || vc.Theme != "dark" || len(backend.writes) != 0 {
		t.Fatalf("取消覆盖必须保留草稿且零写盘：%+v writes=%d", vc, len(backend.writes))
	}

	// 再次另存并显式确认覆盖 -> 基于目标原 Revision 写入当前草稿
	_ = doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	confRec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", map[string]any{"confirmed": true})
	if confRec.Code != http.StatusOK || len(backend.writes) != 1 || backend.writes[0].revision != "original" || backend.writes[0].document.Desktop.Language != "zh-CN" || backend.writes[0].document.Desktop.Theme != "dark" {
		t.Fatalf("覆盖必须基于已确认目标版本且保存当前草稿：code=%d writes=%+v", confRec.Code, backend.writes)
	}
	if len(backend.saves) != 0 {
		t.Fatal("文档另存不能混同启动选择")
	}
}

func TestUnifiedSettingsInvalidDestinationCannotBeOverwritten(t *testing.T) {
	for _, reason := range []string{"未知版本", "缺少完整配置分区"} {
		t.Run(reason, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.json")
			backend := &memoryBackend{
				state:          initialState(),
				documentErrors: map[string]error{path: errors.New(reason)},
			}
			srv := newStartupAPI(t, backend, dialogStub{
				save: func(context.Context, string) (string, bool, error) { return path, false, nil },
			}, nil, nil, nil)
			_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
			rec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
			if rec.Code != http.StatusConflict || len(backend.writes) != 0 {
				t.Fatalf("无法读取的完整配置不得提供覆盖入口：code=%d writes=%d", rec.Code, len(backend.writes))
			}
			// 尝试强行 confirm-overwrite 必须拒绝
			conf := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", map[string]any{"confirmed": true})
			if conf.Code != http.StatusConflict || len(backend.writes) != 0 {
				t.Fatal("不可读目标不得被 confirm-overwrite 绕过")
			}
		})
	}
}

func TestUnifiedSettingsUnknownFileWriteRequiresExplicitReloadWithoutRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.json")
	backend := &memoryBackend{
		state: initialState(),
		write: func(documentWrite) (settings.SaveResult, error) {
			return settings.SaveResult{}, errors.New("写入结果未知")
		},
	}
	srv := newStartupAPI(t, backend, dialogStub{
		save: func(context.Context, string) (string, bool, error) { return path, false, nil },
	}, nil, nil, nil)
	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)

	rec1 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	if rec1.Code != http.StatusServiceUnavailable && rec1.Code != http.StatusConflict {
		t.Fatalf("未知写入应报错并锁存 fileUnknown：%d", rec1.Code)
	}
	rec2 := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	if rec2.Code != http.StatusConflict || len(backend.writes) != 1 {
		t.Fatalf("文件结果未知不能重发写入：code=%d writes=%d", rec2.Code, len(backend.writes))
	}

	// 显式重新读取确认文件不存在后，才允许再次尝试保存
	rel := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/reload", nil)
	if rel.Code != http.StatusOK || decodeSettings(t, rel).FileUnknown {
		t.Fatalf("显式重载后应解除 fileUnknown：%d %s", rel.Code, rel.Body.String())
	}
	_ = doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	if len(backend.writes) != 2 {
		t.Fatal("明确读回目标不存在后，应允许再次尝试保存")
	}
}

func TestUnifiedSettingsRuntimeEndpointIsolatesToolPaths(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	toolPath := filepath.Join(dir, "m1ddc")
	busctlPath := filepath.Join(dir, "busctl")
	doc := settings.NewDocument()
	doc.Runtime.ToolPath = toolPath
	doc.Desktop.Theme = "dark"

	backend := &memoryBackend{
		state:     initialState(),
		documents: map[string]settings.Snapshot{cfgPath: {Path: cfgPath, Revision: "r1", Document: doc}},
	}
	backend.state.ConfigPath, backend.state.ProfileExists = cfgPath, true
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)

	// /api/v1/settings/runtime 独立读写工具路径，且局部更新不清空未传字段或主题
	rtGet := doAPI(t, srv, http.MethodGet, "/api/v1/settings/runtime", nil)
	if rtGet.Code != http.StatusOK {
		t.Fatalf("runtime get=%d %s", rtGet.Code, rtGet.Body.String())
	}
	var gotRT struct {
		Path    string                   `json:"path"`
		Runtime settings.RuntimeSettings `json:"runtime"`
	}
	if err := json.Unmarshal(rtGet.Body.Bytes(), &gotRT); err != nil {
		t.Fatalf("解码 runtime 响应失败：%v body=%s", err, rtGet.Body.String())
	}
	if gotRT.Path != cfgPath || gotRT.Runtime.ToolPath != toolPath {
		t.Fatalf("runtime 响应路径不符：got path=%q tool=%q want path=%q tool=%q", gotRT.Path, gotRT.Runtime.ToolPath, cfgPath, toolPath)
	}
	rtPut := doAPI(t, srv, http.MethodPut, "/api/v1/settings/runtime", map[string]any{"busctl_path": busctlPath})
	if rtPut.Code != http.StatusOK {
		t.Fatalf("runtime put=%d %s", rtPut.Code, rtPut.Body.String())
	}
	saved := backend.documents[cfgPath].Document
	if saved.Runtime.ToolPath != toolPath || saved.Runtime.BusctlPath != busctlPath || saved.Desktop.Theme != "dark" {
		t.Fatalf("运行时局部更新破坏了其他字段：%+v", saved)
	}
}
