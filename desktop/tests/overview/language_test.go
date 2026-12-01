package overview_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/tray"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestOverviewAndTrayLanguageChangeDoesNotRepeatOperations(t *testing.T) {
	f := fixture()
	s, srv := connected(t, f)
	choice := selectionReq(s, true)
	request(t, srv, http.MethodPost, "/api/v1/selection", choice, http.StatusOK)
	request(t, srv, http.MethodPost, "/api/v1/switch", choice, http.StatusAccepted)
	before := completed(t, s)
	f.mu.Lock()
	requests, configurations, enumerations := len(f.requests), f.configurations, f.enumerations
	f.mu.Unlock()
	controller := tray.NewWithLanguage(s, nil, nil, s.Language())
	chinese := controller.Entries()[0].Label
	if err := s.Language().SetPreference("en"); err != nil {
		t.Fatal(err)
	}
	after := request(t, srv, http.MethodGet, "/api/v1/overview", nil, http.StatusOK)
	if after.Generation != before.Generation || !reflect.DeepEqual(after.Selection, before.Selection) || after.RequestID != before.RequestID || after.Results[0].State != before.Results[0].State || after.Results[0].Name != before.Results[0].Name {
		t.Fatal("切换语言不能改变请求、选择、状态证据或用户名称")
	}
	if after.Results[0].Label != s.Language().Snapshot().Text("app.result.confirmed", nil) || controller.Entries()[0].Label == chinese {
		t.Fatal("概览动态结果与托盘必须消费同一语言快照")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != requests || f.configurations != configurations || f.enumerations != enumerations {
		t.Fatal("语言更新只能重投影已有状态，不能重连、枚举或重发切换")
	}
}

func TestOverviewLanguageCatalogAndDiagnosticAreStructured(t *testing.T) {
	language, err := i18n.New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture()
	f.enumerationError = model.NewError(model.CodeUnreachable, "原始设备诊断", errors.New("native failure"))
	s := app.NewWithLanguage(func() (app.Client, error) { return f, nil }, language)
	defer s.Close()
	srv, err := api.NewServer(api.Options{Service: s})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("bootstrap=%d %s", w.Code, w.Body.String())
	}
	var boot struct {
		Token string       `json:"token"`
		I18n  i18n.Catalog `json:"i18n"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.Token == "" || boot.I18n.Preference != "en" || boot.I18n.Locale != "en" || boot.I18n.Revision != language.Snapshot().Revision || len(boot.I18n.Messages) == 0 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("浏览器必须取得与服务/托盘一致且不可缓存的完整Catalog与会话令牌")
	}

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/reconnect", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.TokenHeader, boot.Token)
	srv.ServeHTTP(w, req)
	var result api.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusServiceUnavailable || result.Diagnostic == nil || result.Diagnostic.Code != model.CodeUnreachable || result.Diagnostic.Message != "原始设备诊断" || result.Error == "原始设备诊断" || result.Diagnostic.Detail == "" {
		t.Fatalf("摘要应翻译，错误代码和原始诊断不能删除或改写：code=%d resp=%+v", w.Code, result)
	}
}
