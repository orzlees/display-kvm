package startup_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/internal/settings"
)

func nativeJSONRequest(method, path, token string, body any) *http.Request {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	request := httptest.NewRequest(method, "wails://localhost"+path, &buf)
	// 模拟Wails资源服务器交给处理器时的真实形态：保留 Request.Host，清空 URL.Scheme/Host。
	request.URL.Scheme, request.URL.Host = "", ""
	request.RequestURI = request.URL.RequestURI()
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set(api.TokenHeader, token)
	}
	request.Header.Set("Origin", "wails://localhost")
	request.Header.Set("Referer", "wails://localhost/")
	return request
}

func TestNativeOriginSaveReachesBackendAfterWailsURLNormalization(t *testing.T) {
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))

	req := nativeJSONRequest(http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(backend.saves) != 1 || !backend.state.Desktop.Enabled {
		t.Fatalf("Wails原生请求没有实际保存：status=%d saves=%d state=%+v body=%s", rec.Code, len(backend.saves), backend.state, rec.Body.String())
	}
}

func TestNativeOriginAndRefererFilePickerReachesPickerWithoutSaving(t *testing.T) {
	for _, source := range []string{"Origin与Referer", "仅Referer"} {
		t.Run(source, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			backend := &memoryBackend{
				state:     initialState(),
				documents: map[string]settings.Snapshot{path: unifiedSnapshot(path, "read")},
			}
			picks := 0
			srv := newStartupAPI(t, backend, dialogStub{
				open: func(_ context.Context, field string) (string, bool, error) {
					picks++
					if field != "config" {
						t.Errorf("选择目标错误：%s", field)
					}
					return path, false, nil
				},
			}, nil, nil, nil)
			_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)

			req := nativeJSONRequest(http.MethodPost, "/api/v1/settings/profile/open", srv.Token(), nil)
			if source == "仅Referer" {
				req.Header.Del("Origin")
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || picks != 1 || len(backend.saves) != 0 {
				t.Fatalf("原生来源选择器未到达或意外保存：status=%d picks=%d saves=%d", rec.Code, picks, len(backend.saves))
			}
			if decodeSettings(t, rec).ConfigPath != path {
				t.Fatalf("应返回已选配置文件路径：%s", rec.Body.String())
			}
		})
	}
}

func TestNativeOriginPathHeaderStillReachesBackend(t *testing.T) {
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))

	req := nativeJSONRequest(http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	req.Header.Set("Origin", "wails://localhost/settings")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(backend.saves) != 1 {
		t.Fatalf("来源带路径时也应按 scheme/host 判断放行：status=%d saves=%d", rec.Code, len(backend.saves))
	}
}

func TestNativeOriginAndTokenRejectUntrustedRequestsBeforeSaveAndPicker(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"缺少令牌", func(r *http.Request) { r.Header.Del(api.TokenHeader) }},
		{"错误令牌", func(r *http.Request) { r.Header.Set(api.TokenHeader, "wrong-token") }},
		{"跨请求主机", func(r *http.Request) { r.Host = "other.example" }},
		{"伪造另一原生主机", func(r *http.Request) {
			r.Host = "other.example"
			r.Header.Set("Origin", "wails://other.example")
			r.Header.Set("Referer", "wails://other.example/")
		}},
		{"原生端口", func(r *http.Request) {
			r.Host = "localhost:8080"
			r.Header.Set("Origin", "wails://localhost:8080")
			r.Header.Set("Referer", "wails://localhost:8080/")
		}},
		{"跨来源主机", func(r *http.Request) { r.Header.Set("Origin", "wails://other.example") }},
		{"跨引用主机", func(r *http.Request) { r.Header.Set("Referer", "wails://other.example/") }},
		{"来源主机前缀", func(r *http.Request) { r.Header.Set("Origin", "wails://localhost.other.example") }},
		{"来源端口", func(r *http.Request) { r.Header.Set("Origin", "wails://localhost:80") }},
		{"引用端口", func(r *http.Request) { r.Header.Set("Referer", "wails://localhost:8080/") }},
		{"空来源", func(r *http.Request) { r.Header.Set("Origin", "null") }},
		{"空引用", func(r *http.Request) { r.Header.Set("Referer", "null") }},
		{"任意协议", func(r *http.Request) {
			r.Header.Set("Origin", "other://localhost")
			r.Header.Set("Referer", "other://localhost/")
		}},
		{"混合协议", func(r *http.Request) { r.Header.Set("Origin", "http://localhost") }},
		{"请求仍有HTTP协议", func(r *http.Request) { r.URL.Scheme = "http" }},
		{"请求仍有URL主机", func(r *http.Request) { r.URL.Host = "localhost" }},
		{"HTTPS请求冒充原生", func(r *http.Request) { r.TLS = &tls.ConnectionState{} }},
		{"跨站标记", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{"来源含用户信息", func(r *http.Request) { r.Header.Set("Origin", "wails://someone@localhost") }},
	} {
		for _, op := range []string{"save", "open"} {
			t.Run(scenario.name+"/"+op, func(t *testing.T) {
				backend := &memoryBackend{state: initialState()}
				picks := 0
				srv := newStartupAPI(t, backend, dialogStub{
					open: func(context.Context, string) (string, bool, error) {
						picks++
						return "/chosen/config.json", false, nil
					},
				}, nil, nil, nil)
				v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))

				var req *http.Request
				if op == "save" {
					req = nativeJSONRequest(http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
						"revision": v.Revision, "desktop_enabled": true,
					})
				} else {
					req = nativeJSONRequest(http.MethodPost, "/api/v1/settings/profile/open", srv.Token(), nil)
				}
				scenario.mutate(req)
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden || picks != 0 || len(backend.saves) != 0 {
					t.Fatalf("不可信来源或无效令牌触发了动作：status=%d picks=%d saves=%d", rec.Code, picks, len(backend.saves))
				}
			})
		}
	}
}

func TestHTTPAndHTTPSExactOriginStillReachBackend(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			backend := &memoryBackend{state: initialState()}
			srv := newStartupAPI(t, backend, nil, nil, nil, nil)
			v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))

			origin := scheme + "://desktop.local:38473"
			body, _ := json.Marshal(map[string]any{"revision": v.Revision, "desktop_enabled": true})
			req := httptest.NewRequest(http.MethodPut, origin+"/api/v1/settings", bytes.NewReader(body))
			req.URL.Scheme, req.URL.Host = "", ""
			if scheme == "https" {
				req.TLS = &tls.ConnectionState{}
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(api.TokenHeader, srv.Token())
			req.Header.Set("Origin", origin)
			req.Header.Set("Referer", origin+"/settings")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || len(backend.saves) != 1 {
				t.Fatalf("正常 %s 同源请求被拒：status=%d saves=%d body=%s", scheme, rec.Code, len(backend.saves), rec.Body.String())
			}
		})
	}
}

func TestHTTPOriginCannotCrossPortOrUseUnknownScheme(t *testing.T) {
	for _, scenario := range []struct{ target, origin, referer string }{
		{"http://desktop.local:38473/api/v1/settings", "http://desktop.local:38474", "http://desktop.local:38474/"},
		{"https://desktop.local:38473/api/v1/settings", "https://desktop.local:38474", "https://desktop.local:38474/"},
		{"other://localhost/api/v1/settings", "other://localhost", "other://localhost/"},
	} {
		t.Run(scenario.target+"/"+scenario.origin, func(t *testing.T) {
			backend := &memoryBackend{state: initialState()}
			srv := newStartupAPI(t, backend, nil, nil, nil, nil)
			v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))

			body, _ := json.Marshal(map[string]any{"revision": v.Revision, "desktop_enabled": true})
			req := httptest.NewRequest(http.MethodPut, scenario.target, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(api.TokenHeader, srv.Token())
			req.Header.Set("Origin", scenario.origin)
			req.Header.Set("Referer", scenario.referer)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || len(backend.saves) != 0 {
				t.Fatal("跨端口或任意协议请求不能修改本地设置")
			}
		})
	}
}
