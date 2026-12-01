package startup_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestSettingsLanguageChangesOnlyAfterDocumentAndSelectionAreConfirmed(t *testing.T) {
	for _, failure := range []string{"", "file", "unknown", "selection", "login"} {
		t.Run(failure, func(t *testing.T) {
			language, err := i18n.New("zh-CN", nil)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := unifiedSnapshot(filepath.Join(t.TempDir(), "language.json"), "before")
			backend := &memoryBackend{
				state:     initialState(),
				documents: map[string]settings.Snapshot{snapshot.Path: snapshot},
			}
			if failure == "file" || failure == "unknown" {
				backend.write = func(documentWrite) (settings.SaveResult, error) {
					if failure == "unknown" {
						return settings.SaveResult{}, errors.New("unknown")
					}
					return settings.SaveResult{Saved: boolean(false)}, errors.New("read only")
				}
			}
			if failure == "selection" || failure == "login" {
				backend.save = func(request startup.SaveRequest) (startup.SaveResult, error) {
					result := startup.SaveResult{Configuration: startup.Outcome{Attempted: true}}
					if failure == "login" {
						backend.state.ConfigPath, backend.state.ProfileExists = *request.ConfigPath, true
						result.Configuration.Succeeded = true
						result.Desktop = startup.Outcome{Attempted: true, Message: "system denied"}
					}
					return result, nil
				}
			}
			srv := newStartupAPI(t, backend, dialogStub{
				open: func(context.Context, string) (string, bool, error) { return snapshot.Path, false, nil },
			}, language, nil, nil)

			_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
			openRec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/open", nil)
			if openRec.Code != http.StatusOK {
				t.Fatalf("open profile=%d %s", openRec.Code, openRec.Body.String())
			}
			v := decodeSettings(t, openRec)
			putRec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
				"revision": v.Revision, "language": "en", "desktop_enabled": true,
			})
			want := "zh-CN"
			if failure == "" || failure == "login" {
				want = "en"
			}
			if language.Snapshot().Preference != want {
				t.Fatalf("未确认文档/选择不能切语言，独立登录项失败不能回滚语言：got=%s want=%s status=%d body=%s",
					language.Snapshot().Preference, want, putRec.Code, putRec.Body.String())
			}
			if len(backend.writes) != 1 || backend.writes[0].document.Desktop.Language != "en" || backend.writes[0].document.Runtime.ToolPath != "" {
				t.Fatal("语言必须保存在同一完整文档，不能要求普通用户填写程序路径")
			}
		})
	}
}

func TestSettingsLanguageDraftDoesNotApplyOnCanceledProfileOpenOrSaveAs(t *testing.T) {
	language, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, dialogStub{
		save: func(context.Context, string) (string, bool, error) { return "", true, nil },
	}, language, nil, nil)

	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	rec := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", nil)
	v := decodeSettings(t, rec)
	if rec.Code != http.StatusOK || !v.Canceled || language.Snapshot().Preference != "zh-CN" || len(backend.writes) != 0 || len(backend.saves) != 0 {
		t.Fatalf("取消另存不得写盘、保存启动项或改变当前语言：code=%d v=%+v", rec.Code, v)
	}
}

func TestSettingsOrdinaryEndpointDoesNotExposeRuntimeToolPaths(t *testing.T) {
	language, _ := i18n.New("en", nil)
	root := t.TempDir()
	cfgPath := filepath.Join(root, "settings.json")
	snap := unifiedSnapshot(cfgPath, "rev-1")
	snap.Document.Runtime = settings.RuntimeSettings{
		ToolPath:    filepath.Join(root, "m1ddc"),
		BusctlPath:  filepath.Join(root, "busctl"),
		UdevadmPath: filepath.Join(root, "udevadm"),
	}
	backend := &memoryBackend{
		state:     initialState(),
		documents: map[string]settings.Snapshot{cfgPath: snap},
	}
	backend.state.ConfigPath, backend.state.ProfileExists = cfgPath, true
	srv := newStartupAPI(t, backend, nil, language, nil, nil)

	rec := doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings get=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"tool_path", "busctl_path", "udevadm_path", "m1ddc"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("普通设置接口不得暴露运行时工具路径：%s", forbidden)
		}
	}
}

func TestSettingsLanguageSavePreservesAdvancedRuntimeAndDocumentSections(t *testing.T) {
	language, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	snapshot := unifiedSnapshot(filepath.Join(root, "advanced.json"), "before")
	snapshot.Document.Runtime = settings.RuntimeSettings{
		ToolPath:    filepath.Join(root, "control"),
		BusctlPath:  filepath.Join(root, "busctl"),
		UdevadmPath: filepath.Join(root, "udevadm"),
	}
	backend := &memoryBackend{
		state:     initialState(),
		documents: map[string]settings.Snapshot{snapshot.Path: snapshot},
	}
	backend.state.ConfigPath, backend.state.ProfileExists = snapshot.Path, true
	srv := newStartupAPI(t, backend, nil, language, nil, nil)

	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "language": "en",
	})
	expected := snapshot.Document
	expected.Desktop.Language = "en"
	if rec.Code != http.StatusOK || len(backend.writes) != 1 || !reflect.DeepEqual(backend.writes[0].document, expected) || len(backend.saves) != 0 || language.Snapshot().Preference != "en" {
		t.Fatalf("普通语言保存只能修改 desktop.language 并保留高级运行时路径：code=%d writes=%d saves=%d lang=%s",
			rec.Code, len(backend.writes), len(backend.saves), language.Snapshot().Preference)
	}
}
