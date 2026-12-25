package presentation

import (
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestI18nResultProjectionPreservesEvidenceAndDiagnostic(t *testing.T) {
	manager, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	sent := time.Now()
	value := uint16(17)
	diagnostic := model.NewError(model.CodeUnreachable, "设备原始诊断", nil)
	diagnostic.Field, diagnostic.Retryable = "display_id", true
	result := model.DisplayResult{DisplayID: "left", State: model.StateUnknown, SentAt: &sent,
		Observation: &model.InputObservation{Value: &value, ObservedAt: sent.Add(-time.Second)}, Error: diagnostic}
	row := ResultView{DisplayID: result.DisplayID, ManualConfirmed: true}
	ApplyResultWithCatalog(&row, result, manager.Snapshot())
	chinese := row.Detail
	if row.State != "unknown" || row.SentAt != result.SentAt || row.Observation != result.Observation || !row.ManualConfirmed || row.Diagnostic == nil || row.Diagnostic.Code != diagnostic.Code || row.Diagnostic.Message != diagnostic.Message || row.Diagnostic.Field != diagnostic.Field || !row.Diagnostic.Retryable {
		t.Fatal("翻译不能改变发送、历史观测、人工确认或诊断证据")
	}
	if err := manager.SetPreference("en"); err != nil {
		t.Fatal(err)
	}
	ApplyResultWithCatalog(&row, result, manager.Snapshot())
	if row.Detail == chinese || row.Detail != manager.Snapshot().Text("error.unreachable", nil) || row.Diagnostic.Detail != diagnostic.Error() {
		t.Fatal("结果重投影必须更新语言并保留原诊断")
	}
}

func TestI18nResultProjectionDoesNotPromoteInvalidObservation(t *testing.T) {
	manager, err := i18n.New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	zero := time.Time{}
	row := ResultView{}
	ApplyResultWithCatalog(&row, model.DisplayResult{State: model.StateUnknown, SentAt: &zero, Observation: &model.InputObservation{}}, manager.Snapshot())
	if row.SentAt != nil || row.Observation != nil || row.State != "unknown" {
		t.Fatal("语言投影不能把无效时间或空观测提升为有效证据")
	}
}

func TestApplyResultStateFailedUsesInternalErrorDetail(t *testing.T) {
	for _, pref := range []string{"zh-CN", "en"} {
		manager, err := i18n.New(pref, nil)
		if err != nil {
			t.Fatal(err)
		}
		catalog := manager.Snapshot()
		row := ResultView{DisplayID: "left"}
		ApplyResultWithCatalog(&row, model.DisplayResult{DisplayID: "left", State: model.StateFailed}, catalog)
		if row.Label != catalog.Text("app.result.failed", nil) || row.Tone != "error" {
			t.Fatalf("%s StateFailed 标签或色调不符: %+v", pref, row)
		}
		if row.Detail != catalog.Text("error.internal", nil) {
			t.Fatalf("%s StateFailed 无 Error 时应使用 error.internal，得到 %q", pref, row.Detail)
		}
		if row.Detail == catalog.Text("app.result.unknown_detail", nil) {
			t.Fatalf("%s StateFailed 不得再误用 unknown_detail", pref)
		}
	}

	// 旧入口 ApplyResult 同样使用 error.internal 中文文案，并在有 Error 时保留原始 Message。
	zhMgr, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	var noErrRow ResultView
	ApplyResult(&noErrRow, model.DisplayResult{DisplayID: "left", State: model.StateFailed})
	if noErrRow.Detail != zhMgr.Snapshot().Text("error.internal", nil) || noErrRow.Tone != "error" {
		t.Fatalf("ApplyResult 无 Error 时文案不符: %+v", noErrRow)
	}
	var withErrRow ResultView
	ApplyResult(&withErrRow, model.DisplayResult{
		DisplayID: "left",
		State:     model.StateFailed,
		Error:     model.NewError(model.CodeUnreachable, "显示器无响应", nil),
	})
	if withErrRow.Detail != "显示器无响应" || withErrRow.Diagnostic == nil || withErrRow.Diagnostic.Code != model.CodeUnreachable {
		t.Fatalf("ApplyResult 带 Error 时应保留原始消息与诊断: %+v", withErrRow)
	}
}

func TestApplyResultConcurrentSafe(t *testing.T) {
	zhMgr, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantFailedDetail := zhMgr.Snapshot().Text("error.internal", nil)
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				var failed ResultView
				ApplyResult(&failed, model.DisplayResult{DisplayID: "left", State: model.StateFailed})
				if failed.Detail != wantFailedDetail || failed.Tone != "error" {
					errs <- "StateFailed detail mismatch: " + failed.Detail
					return
				}
				var confirmed ResultView
				ApplyResult(&confirmed, model.DisplayResult{DisplayID: "left", State: model.StateConfirmed})
				if confirmed.Tone != "success" {
					errs <- "StateConfirmed tone mismatch: " + confirmed.Tone
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}
