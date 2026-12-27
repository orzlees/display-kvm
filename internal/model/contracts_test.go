package model_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestManagementProtocolAndGenerationContracts(t *testing.T) {
	probe := model.Request{Version: model.ProtocolVersion, ID: "probe", Token: strings.Repeat("A", 43), Operation: model.OperationManagementCapabilities}
	if err := probe.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(probe)
	if err != nil || strings.Contains(string(encoded), `"management"`) {
		t.Fatalf("旧后台探测不得带新字段: %s %v", encoded, err)
	}
	prepare := model.ManagementRequest{Action: model.ManagementPrepareConfig, ExpectedGeneration: "run-one", CommitID: "commit-run-one-a", Data: json.RawMessage(`{}`)}
	if err := prepare.Validate(); err != nil {
		t.Fatal(err)
	}
	prepare.ExpectedGeneration = "run-two"
	if err := prepare.Validate(); err == nil {
		t.Fatal("跨代提交ID必须拒绝")
	}
	query := model.ManagementRequest{Action: model.ManagementCommitStatus, ExpectedGeneration: "run-old", CommitID: "commit-run-one-a"}
	if err := query.Validate(); err != nil {
		t.Fatalf("旧运行代仍可查原ID: %v", err)
	}
	request := probe
	request.Operation, request.Management = model.OperationManagement, &query
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	request.Event = &model.Event{}
	if err := request.Validate(); err == nil {
		t.Fatal("管理与事件负载不能混合")
	}
	request.Event = nil
	request.Version++
	if err := request.Validate(); model.CodeOf(err) != model.CodeUnsupportedVersion {
		t.Fatalf("协议版本错误: %v", err)
	}
	unknown := model.ManagementResponse{Generation: "run-new", Commit: &model.CommitStatus{ID: query.CommitID, Phase: model.CommitUnknown}}
	if err := unknown.Validate(); err != nil || unknown.Commit.Saved != nil || unknown.Commit.Effective != nil {
		t.Fatalf("未知不能伪称已保存或失败: %+v %v", unknown, err)
	}
	shutdown := model.ManagementRequest{Action: model.ManagementActionShutdown}
	if err := shutdown.Validate(); err != nil {
		t.Fatalf("shutdown不应强制要求ExpectedGeneration: %v", err)
	}
	shutdownWire := probe
	shutdownWire.Operation, shutdownWire.Management = model.OperationManagement, &shutdown
	if err := shutdownWire.Validate(); err != nil {
		t.Fatalf("合法shutdown请求应通过协议校验: %v", err)
	}
}

func TestSwitchRequestRejectsAmbiguousSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  model.SwitchRequest
	}{
		{"missing correlation", model.SwitchRequest{TargetID: "work"}},
		{"missing target", model.SwitchRequest{ID: "req-1"}},
		{"two selectors", model.SwitchRequest{ID: "req-1", TargetID: "work", GroupID: "desk", DisplayIDs: []model.DisplayID{"left"}}},
		{"duplicate display", model.SwitchRequest{ID: "req-1", TargetID: "work", DisplayIDs: []model.DisplayID{"left", "left"}}},
		{"negative timeout", model.SwitchRequest{ID: "req-1", TargetID: "work", TimeoutMillis: -1}},
		{"unbounded timeout", model.SwitchRequest{ID: "req-1", TargetID: "work", TimeoutMillis: 30001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("应拒绝非法请求，得到 %v", err)
			}
		})
	}
	req := model.SwitchRequest{ID: "req-1", TargetID: "work"}
	if err := req.Validate(); err != nil || req.EffectiveTimeout() != 10*time.Second {
		t.Fatalf("省略选择器应选择目标的全部显示器，并使用有界默认超时：%v", err)
	}
	req.TimeoutMillis = 30000
	if err := req.Validate(); err != nil || req.EffectiveTimeout() != 30*time.Second {
		t.Fatalf("超时上界应被接受：%v", err)
	}
}

func TestInputSchemeRejectsUnknownAndMixedProtocols(t *testing.T) {
	for _, scheme := range []model.InputScheme{
		{ID: "future", Protocol: "future", VCPCode: 0x60, Value: 17},
		{ID: "wrong-code", Protocol: model.ProtocolVCP, VCPCode: 0x10, Value: 17},
		{ID: "mixed", Protocol: model.ProtocolLGInputAlt, VCPCode: 0x60, Value: 144},
		{ID: "zero", Protocol: model.ProtocolVCP, VCPCode: 0x60},
	} {
		if err := scheme.Validate(); err == nil {
			t.Fatalf("非法方案未被拒绝：%+v", scheme)
		}
	}
	for _, scheme := range []model.InputScheme{
		{ID: "standard", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
		{ID: "calibrated-lg", Protocol: model.ProtocolLGInputAlt, Value: 144},
	} {
		if err := scheme.Validate(); err != nil {
			t.Fatalf("有效方案被拒绝：%v", err)
		}
	}
}

func TestPerDisplayResultPreservesEvidenceAndCorrelation(t *testing.T) {
	when := time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC)
	value := uint16(17)
	result := model.SwitchResult{
		RequestID: "req-7",
		Displays: []model.DisplayResult{
			{DisplayID: "left", State: model.StateSent, DesiredValue: 17, SentAt: &when},
			{DisplayID: "right", State: model.StateFailed, DesiredValue: 17,
				Error: model.NewError(model.CodeUnreachable, "切走后控制通路不可达", nil)},
		},
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded model.SwitchResult
	if err := model.DecodeJSON(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.RequestID != "req-7" || decoded.Displays[0].State != model.StateSent || decoded.Displays[1].Error.Code != model.CodeUnreachable {
		t.Fatalf("关联、逐屏状态或失败原因丢失：%s", raw)
	}
	decoded.Displays[0].State = model.StateConfirmed
	if err := decoded.Validate(); err == nil {
		t.Fatal("没有读回证据时不能把已发送升级为已确认")
	}
	decoded.Displays[0].Observation = &model.InputObservation{Value: &value, ObservedAt: when}
	if err := decoded.Validate(); err != nil {
		t.Fatal(err)
	}
	decoded.Displays[0].Observation.ObservedAt = when.Add(-time.Second)
	if err := decoded.Validate(); err == nil {
		t.Fatal("旧缓存读回不能确认本次发送")
	}
	decoded.Displays[0].Observation.ObservedAt = when
	value = 15
	if err := decoded.Validate(); err == nil {
		t.Fatal("读回值不同不能确认")
	}
	value = 17
	decoded.Displays[1].DisplayID = "left"
	if err := decoded.Validate(); err == nil {
		t.Fatal("逐屏结果不能含重复逻辑ID")
	}
}

func TestErrorRetainsCauseAndCancellationClassification(t *testing.T) {
	err := model.NewError(model.CodeTransport, "操作已取消", context.Canceled)
	if !errors.Is(err, context.Canceled) || model.CodeOf(err) != model.CodeCanceled {
		t.Fatalf("取消原因应可追踪且统一分类：%v", err)
	}
	if got := model.CodeOf(model.NewError(model.CodeTransport, "超时", context.DeadlineExceeded)); got != model.CodeTimeout {
		t.Fatalf("超时误分类：%s", got)
	}
	raw, marshalErr := json.Marshal(err)
	if marshalErr != nil || strings.Contains(string(raw), "cause") {
		t.Fatalf("内部原因不应泄露到消息：%s, %v", raw, marshalErr)
	}
}

func validEndpoint() model.Endpoint {
	return model.Endpoint{
		Version: model.EndpointVersion, ProtocolVersion: model.ProtocolVersion,
		Network: "tcp4", Address: "127.0.0.1:49152",
		Token: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32))),
		PID:   42, StartedAt: time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC),
	}
}

func TestEndpointRejectsPublicOrUnusableAddresses(t *testing.T) {
	for _, address := range []string{"0.0.0.0:1", "192.168.1.2:42", "localhost:42", "[::1]:42", "127.0.0.1:0", "127.0.0.1:65536"} {
		t.Run(address, func(t *testing.T) {
			endpoint := validEndpoint()
			endpoint.Address = address
			if err := endpoint.Validate(); err == nil {
				t.Fatal("应拒绝非约定的回环端点或无效端口")
			}
		})
	}
	endpoint := validEndpoint()
	if err := endpoint.Validate(); err != nil {
		t.Fatal(err)
	}
	endpoint.Token = "short"
	if err := endpoint.Validate(); model.CodeOf(err) != model.CodeAuthenticationFailed {
		t.Fatalf("短令牌应拒绝：%v", err)
	}
}

func TestWireRequestVersionAuthenticationAndCorrelation(t *testing.T) {
	req := model.Request{
		Version: model.ProtocolVersion, ID: "request-1", Token: validEndpoint().Token,
		Operation: model.OperationSwitch,
		Switch:    &model.SwitchRequest{ID: "request-1", TargetID: "work"},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := model.DecodeRequest(raw)
	if err != nil || decoded.Switch.TargetID != "work" {
		t.Fatalf("请求往返失败：%v", err)
	}
	req.Switch.ID = "another-request"
	if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("内外关联ID不一致应拒绝：%v", err)
	}
	req.Version++
	if err := req.Validate(); model.CodeOf(err) != model.CodeUnsupportedVersion {
		t.Fatalf("不支持版本应明确分类：%v", err)
	}
	if _, err := model.DecodeRequest([]byte(strings.Repeat("x", model.MaxMessageBytes+1))); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超限请求应在解码前拒绝：%v", err)
	}
	req.Version = model.ProtocolVersion
	req.Switch.ID = req.ID
	req.Token = "short"
	if err := req.Validate(); model.CodeOf(err) != model.CodeAuthenticationFailed {
		t.Fatalf("请求短令牌必须拒绝：%v", err)
	}
	req.Token = validEndpoint().Token
	req.Operation = model.OperationEnumerate
	if err := req.Validate(); err == nil {
		t.Fatal("枚举操作不能夹带切换负载")
	}
}

func TestStrictJSONRejectsAmbiguousDocuments(t *testing.T) {
	for _, raw := range []string{
		`{"id":"first","id":"second"}`,
		`{"id":"first"} {"id":"second"}`,
		`{"id":"first","unknown":true}`,
		`{"id":"first","nested":{"a":1,"a":2}}`,
		`null`,
	} {
		var dst struct {
			ID string `json:"id"`
		}
		if err := model.DecodeJSON([]byte(raw), &dst); err == nil {
			t.Fatalf("歧义或非法JSON被接受：%s", raw)
		}
	}
	var nested map[string]any
	if err := model.DecodeJSON([]byte(`{"value":`+strings.Repeat("[", 66)+`0`+strings.Repeat("]", 66)+`}`), &nested); err == nil {
		t.Fatal("过深嵌套必须拒绝")
	}
	if err := model.DecodeJSON([]byte{'{', '"', 'i', 'd', '"', ':', '"', 0xff, '"', '}'}, &nested); err == nil {
		t.Fatal("无效UTF-8不能静默替换为其他标识")
	}
}

func TestResponseRoundTripRejectsCrossRequestAndMixedPayload(t *testing.T) {
	response := model.Response{
		Version: model.ProtocolVersion, ID: "req-9", Operation: model.OperationSwitch,
		SwitchResult: &model.SwitchResult{RequestID: "req-9", Displays: []model.DisplayResult{
			{DisplayID: "left", State: model.StateUnknown, DesiredValue: 17,
				Error: model.NewError(model.CodeUnsupportedOperation, "设备不支持读回", nil)},
		}},
	}
	raw, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := model.DecodeResponse(raw)
	if err != nil || decoded.SwitchResult.Displays[0].State != model.StateUnknown {
		t.Fatalf("未知结果及原因必须保留：%s, %v", raw, err)
	}
	response.SwitchResult.RequestID = "someone-else"
	if err := response.Validate(); err == nil {
		t.Fatal("响应不能装入另一请求的逐屏结果")
	}
	response.SwitchResult.RequestID = response.ID
	response.Error = model.NewError(model.CodeInternal, "失败", nil)
	if err := response.Validate(); err == nil {
		t.Fatal("请求级错误不能夹带成功负载")
	}
	response.SwitchResult = nil
	response.Error.Code = "future-error"
	if err := response.Validate(); err == nil {
		t.Fatal("未知错误类别不能静默接受")
	}
	if _, err := model.DecodeResponse([]byte(strings.Repeat("x", model.MaxMessageBytes+1))); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("响应同样必须限制体积：%v", err)
	}
	response.Operation = "future-op"
	response.Error = model.NewError(model.CodeUnsupportedOperation, "未知操作", nil)
	if err := response.Validate(); err != nil {
		t.Fatalf("未知操作应能关联明确拒绝：%v", err)
	}
}

func TestEventCarriesPlatformFactsWithoutAssumingUniqueUSBSerial(t *testing.T) {
	event := model.Event{
		ID: "event-1", Kind: model.EventUSBAdded, Source: "test-usb",
		ObservedAt: time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC),
		USB:        &model.USBDevice{VendorID: 0x1234, ProductID: 0x5678},
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("USB空序列号是合法现实：%v", err)
	}
	message := model.EventMessage{Version: model.ProtocolVersion, Event: event}
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var decoded model.EventMessage
	if err := model.DecodeJSON(raw, &decoded); err != nil || decoded.Event.USB.ProductID != 0x5678 {
		t.Fatalf("事件往返失败：%s, %v", raw, err)
	}
	event.Kind = model.EventCustom
	event.USB = nil
	if err := event.Validate(); err == nil {
		t.Fatal("自定义事件必须有用于筛选的名称")
	}
	capability := model.EventCapability{Kind: model.EventUSBAdded, Available: false}
	if err := capability.Validate(); err == nil {
		t.Fatal("不可用能力必须提供明确原因")
	}
}

func TestVCPContractsAndManagementActions(t *testing.T) {
	if model.VCPBrightness != 0x10 || model.VCPContrast != 0x12 || model.VCPVolume != 0x62 || model.VCPMute != 0x8D {
		t.Fatal("标准VCP常量值不符")
	}
	for _, req := range []model.VCPReadRequest{
		{DisplayID: "", Code: model.VCPBrightness},
		{DisplayID: "bad id", Code: model.VCPBrightness},
		{DisplayID: "left", Code: 0},
	} {
		if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法VCP读取请求应拒绝：%+v err=%v", req, err)
		}
	}
	for _, req := range []model.VCPWriteRequest{
		{DisplayID: "", Code: model.VCPBrightness, Value: 0},
		{DisplayID: "left", Code: 0, Value: 50},
	} {
		if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法VCP写入请求应拒绝：%+v err=%v", req, err)
		}
	}
	zeroWrite := model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 0}
	if err := zeroWrite.Validate(); err != nil {
		t.Fatalf("通用VCP写入必须允许0值：%v", err)
	}
	rawWrite, err := json.Marshal(zeroWrite)
	if err != nil {
		t.Fatal(err)
	}
	var decodedWrite model.VCPWriteRequest
	if err := model.DecodeJSON(rawWrite, &decodedWrite); err != nil || decodedWrite != zeroWrite {
		t.Fatalf("VCPWriteRequest JSON往返失败：%s %+v %v", rawWrite, decodedWrite, err)
	}
	when := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	maxVal := uint16(100)
	zeroVal := uint16(0)
	getResult := model.VCPResult{
		DisplayID: "left",
		Code:      model.VCPBrightness,
		Observation: &model.VCPObservation{
			Code:       model.VCPBrightness,
			Value:      0,
			MaxValue:   &maxVal,
			ObservedAt: when,
		},
	}
	if err := getResult.Validate(); err != nil {
		t.Fatalf("合法VCP读取结果被拒绝：%v", err)
	}
	cloned := getResult.Clone()
	*cloned.Observation.MaxValue = 50
	if *getResult.Observation.MaxValue != 100 {
		t.Fatal("VCPResult.Clone未深拷贝MaxValue指针")
	}
	rawGet, err := json.Marshal(getResult)
	if err != nil {
		t.Fatal(err)
	}
	var decodedGet model.VCPResult
	if err := model.DecodeJSON(rawGet, &decodedGet); err != nil || decodedGet.Observation == nil || decodedGet.Observation.Value != 0 || *decodedGet.Observation.MaxValue != 100 {
		t.Fatalf("VCP读取结果JSON往返失败：%s %+v %v", rawGet, decodedGet, err)
	}
	setResult := model.VCPResult{DisplayID: "left", Code: model.VCPVolume, Value: &zeroVal, SentAt: &when}
	if err := setResult.Validate(); err != nil {
		t.Fatalf("合法VCP写入结果被拒绝：%v", err)
	}
	rawSet, err := json.Marshal(setResult)
	if err != nil || !strings.Contains(string(rawSet), `"value":0`) {
		t.Fatalf("VCP写入结果必须保留显式0值：%s %v", rawSet, err)
	}
	for _, action := range []model.ManagementAction{model.ManagementVCPGet, model.ManagementVCPSet} {
		req := model.ManagementRequest{Action: action}
		if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("缺少ExpectedGeneration的%s应拒绝：%v", action, err)
		}
		req.ExpectedGeneration = "run-1"
		req.Data = rawWrite
		wire := model.Request{
			Version: model.ProtocolVersion, ID: "vcp-req-1", Token: validEndpoint().Token,
			Operation: model.OperationManagement, Management: &req,
		}
		if err := wire.Validate(); err != nil {
			t.Fatalf("合法%s管理请求应通过：%v", action, err)
		}
	}
}

type jsonValUnmarshaler struct {
	Raw string
}

func (v *jsonValUnmarshaler) UnmarshalJSON(data []byte) error {
	v.Raw = string(data)
	return nil
}

type jsonValueRecvUnmarshaler struct {
	Data string
}

func (jsonValueRecvUnmarshaler) UnmarshalJSON([]byte) error { return nil }

type textPtrUnmarshaler struct {
	Text string
}

func (t *textPtrUnmarshaler) UnmarshalText(text []byte) error {
	t.Text = string(text)
	return nil
}

type textValUnmarshaler struct {
	Text string
}

func (textValUnmarshaler) UnmarshalText([]byte) error { return nil }

func TestDecodeJSONStrictKeysAndRules(t *testing.T) {
	t.Run("精确标签与无标签导出字段大小写校验", func(t *testing.T) {
		type inner struct {
			Code string `json:"code_name"`
		}
		type diagLike struct {
			Display   inner
			Available bool
			Note      string `json:"note,omitempty"`
			Count     int    `json:"count,string"`
			Opt       int    `json:"opt,omitzero"`
			hidden    string
		}
		_ = diagLike{hidden: ""}
		var dst diagLike
		ok := `{"Display":{"code_name":"ok"},"Available":true,"note":"hi","count":"7","opt":3}`
		if err := model.DecodeJSON([]byte(ok), &dst); err != nil {
			t.Fatalf("合法对象应通过: %v", err)
		}
		for _, bad := range []string{
			`{"display":{"code_name":"ok"},"Available":true}`,
			`{"Display":{"CODE_NAME":"ok"},"Available":true}`,
			`{"Display":{"code_name":"ok"},"available":true}`,
			`{"Display":{"code_name":"ok"},"Note":"x"}`,
			`{"Display":{"code_name":"ok"},"hidden":"x"}`,
		} {
			var out diagLike
			if err := model.DecodeJSON([]byte(bad), &out); err == nil {
				t.Fatalf("应拒绝大小写不匹配或未导出字段: %s", bad)
			}
		}
	})

	t.Run("切片指针与map值递归校验且跳过map键和RawMessage和any", func(t *testing.T) {
		type item struct {
			ItemID string `json:"item_id"`
		}
		type wrap struct {
			Items []item          `json:"items"`
			Ptr   *item           `json:"ptr"`
			AnyM  map[string]any  `json:"any_m"`
			Raw   json.RawMessage `json:"raw"`
			Dyn   any             `json:"dyn"`
			MapS  map[string]item `json:"map_s"`
		}
		var out wrap
		ok := `{"items":[{"item_id":"a"}],"ptr":{"item_id":"b"},"any_m":{"AnyCase":1},"raw":{"Unknown":2},"dyn":{"Whatever":3},"map_s":{"k1":{"item_id":"c"}}}`
		if err := model.DecodeJSON([]byte(ok), &out); err != nil {
			t.Fatalf("合法复合结构应通过: %v", err)
		}
		for _, bad := range []string{
			`{"items":[{"ITEM_ID":"a"}]}`,
			`{"ptr":{"Item_Id":"b"}}`,
			`{"map_s":{"k1":{"ItemID":"c"}}}`,
			`{"raw":{"dup":1,"dup":2}}`,
		} {
			var d wrap
			if err := model.DecodeJSON([]byte(bad), &d); err == nil {
				t.Fatalf("应拒绝嵌套错误或RawMessage重复键: %s", bad)
			}
		}
	})

	t.Run("值与指针接收者Unmarshaler和TextUnmarshaler及time.Time跳过键枚举", func(t *testing.T) {
		type holder struct {
			When   time.Time                `json:"when"`
			PtrJ   jsonValUnmarshaler       `json:"ptr_j"`
			ValJ   jsonValueRecvUnmarshaler `json:"val_j"`
			PtrT   textPtrUnmarshaler       `json:"ptr_t"`
			ValT   textValUnmarshaler       `json:"val_t"`
			PtrPtr *jsonValUnmarshaler      `json:"ptr_ptr"`
		}
		var out holder
		ok := `{"when":"2026-12-25T01:00:00Z","ptr_j":{"AnyKey":1},"val_j":{"Other":2},"ptr_t":"abc","val_t":"def","ptr_ptr":{"Nested":3}}`
		if err := model.DecodeJSON([]byte(ok), &out); err != nil {
			t.Fatalf("自定义反序列化器应跳过字段键枚举: %v", err)
		}
		var bad holder
		if err := model.DecodeJSON([]byte(`{"When":"2026-12-25T01:00:00Z"}`), &bad); err == nil {
			t.Fatal("外层字段名大小写不匹配仍应拒绝")
		}
	})

	t.Run("精确区分json短横线忽略与字面键名", func(t *testing.T) {
		type dash struct {
			Ignore string `json:"-"`
			Dash   string `json:"-,"` //nolint:staticcheck // SA5008: 刻意验证 json:"-," 字面键名 "-"
		}
		var out dash
		if err := model.DecodeJSON([]byte(`{"-":"literal"}`), &out); err != nil || out.Dash != "literal" {
			t.Fatalf("json:\"-,\" 应接受字面键名 -: %v %+v", err, out)
		}
		for _, bad := range []string{`{"Ignore":"x"}`, `{"Dash":"x"}`} {
			var d dash
			if err := model.DecodeJSON([]byte(bad), &d); err == nil {
				t.Fatalf("不应接受被忽略或改名字段: %s", bad)
			}
		}
	})

	t.Run("匿名嵌入展开与顶层遮蔽及同深度冲突", func(t *testing.T) {
		type baseA struct {
			Shared string `json:"shared"`
			OnlyA  string `json:"only_a"`
			Name   string
		}
		type outer struct {
			baseA
			Shared string `json:"shared"`
			Skip   string `json:"-"`
		}
		var out outer
		if err := model.DecodeJSON([]byte(`{"shared":"top","only_a":"a","Name":"n"}`), &out); err != nil || out.Shared != "top" || out.OnlyA != "a" || out.Name != "n" {
			t.Fatalf("匿名嵌入与遮蔽失败: %v %+v", err, out)
		}
		type shadowDash struct {
			baseA
			OnlyA string `json:"-"`
		}
		var sd shadowDash
		if err := model.DecodeJSON([]byte(`{"only_a":"still_visible"}`), &sd); err != nil {
			t.Fatalf("json:\"-\"不应遮蔽嵌入字段: %v", err)
		}
		type BaseB struct {
			Dup string `json:"dup"`
		}
		type BaseC struct {
			Dup string `json:"dup"`
		}
		// 动态构造同深度同 json:"dup" 标签匿名嵌入冲突类型，避免静态 structtag 触发 go vet 报错。
		tb, tc := reflect.TypeOf(BaseB{}), reflect.TypeOf(BaseC{})
		conflictType := reflect.StructOf([]reflect.StructField{
			{Name: tb.Name(), Type: tb, Anonymous: true},
			{Name: tc.Name(), Type: tc, Anonymous: true},
		})
		cf := reflect.New(conflictType).Interface()
		if err := model.DecodeJSON([]byte(`{"dup":"x"}`), cf); err == nil {
			t.Fatal("同深度同标签匿名嵌入冲突字段应拒绝")
		}
		type uBaseB struct {
			Same string
		}
		type uBaseC struct {
			Same string
		}
		type uConflict struct {
			uBaseB
			uBaseC
		}
		var ucf uConflict
		if err := model.DecodeJSON([]byte(`{"Same":"x"}`), &ucf); err == nil {
			t.Fatal("同深度无标签匿名嵌入同名冲突字段应拒绝")
		}
		type BaseA struct {
			OnlyA string `json:"only_a"`
		}
		type namedEmbed struct {
			BaseA `json:"embedded"`
		}
		var ne namedEmbed
		if err := model.DecodeJSON([]byte(`{"embedded":{"only_a":"ok"}}`), &ne); err != nil {
			t.Fatalf("带显式名称的匿名嵌入不应拍平: %v", err)
		}
		if err := model.DecodeJSON([]byte(`{"only_a":"bad"}`), &ne); err == nil {
			t.Fatal("带显式名称的匿名嵌入子字段不应出现在顶层")
		}
		type unexportedNamedEmbed struct {
			baseA `json:"embedded"`
		}
		var une unexportedNamedEmbed
		if err := model.DecodeJSON([]byte(`{"embedded":{"only_a":"ok"}}`), &une); err != nil || une.OnlyA != "ok" {
			t.Fatalf("未导出匿名嵌入带显式名称应与 encoding/json 一致: %v %+v", err, une)
		}
		if err := model.DecodeJSON([]byte(`{"only_a":"bad"}`), &une); err == nil {
			t.Fatal("带显式名称的未导出匿名嵌入子字段不应出现在顶层")
		}
	})
}

func TestDisplayBindingLoggingDirAndMaxDisplays(t *testing.T) {
	if model.MaxDisplays != 64 {
		t.Fatalf("MaxDisplays 应为 64，实际为 %d", model.MaxDisplays)
	}

	// Display.Binding.Path 边界
	if err := (model.Display{ID: "d1", Name: "D1"}).Validate(); err != nil {
		t.Fatalf("Binding==nil 应放行: %v", err)
	}
	if err := (model.Display{ID: "d1", Name: "D1", Binding: &model.Binding{Path: "/dev/i2c-1"}}).Validate(); err != nil {
		t.Fatalf("有效绑定路径应放行: %v", err)
	}
	for _, blank := range []string{"", "   ", "\t\n"} {
		if err := (model.Display{ID: "d1", Name: "D1", Binding: &model.Binding{Path: blank}}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("空白绑定路径 %q 应拒绝: %v", blank, err)
		}
	}

	// ManagementLoggingConfig.Dir 边界
	absDir := filepath.Join(t.TempDir(), "logs")
	for _, okDir := range []string{"", absDir} {
		if err := (model.ManagementLoggingConfig{Dir: okDir, Level: "info", MaxSizeMB: 10}).Validate(); err != nil {
			t.Fatalf("合法日志目录 %q 应放行: %v", okDir, err)
		}
	}
	for _, badDir := range []string{"   ", " " + absDir, absDir + " ", "relative/logs", "./logs"} {
		if err := (model.ManagementLoggingConfig{Dir: badDir, Level: "info", MaxSizeMB: 10}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法日志目录 %q 应拒绝: %v", badDir, err)
		}
	}

	// SwitchRequest.DisplayIDs 容量边界：64 放行，65 拒绝
	ids64 := make([]model.DisplayID, model.MaxDisplays)
	for i := range ids64 {
		ids64[i] = model.DisplayID(fmt.Sprintf("disp-%d", i))
	}
	if err := (model.SwitchRequest{ID: "req-64", TargetID: "work", DisplayIDs: ids64}).Validate(); err != nil {
		t.Fatalf("64 台显示器应放行: %v", err)
	}
	ids65 := append(append([]model.DisplayID{}, ids64...), "disp-64")
	if err := (model.SwitchRequest{ID: "req-65", TargetID: "work", DisplayIDs: ids65}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("65 台显示器应返回 CodeInvalidRequest: %v", err)
	}
}

func baseValidManagementRequest(action model.ManagementAction) model.ManagementRequest {
	req := model.ManagementRequest{
		Action:             action,
		ExpectedGeneration: "run-1",
	}
	switch action {
	case model.ManagementPrepareConfig, model.ManagementPrepareRules, model.ManagementPrepareCalibration, model.ManagementPrepareSchedules:
		req.CommitID = "commit-run-1-abc"
	case model.ManagementApplyCommit, model.ManagementCommitStatus:
		req.CommitID = "commit-run-1-abc"
	}
	switch action {
	case model.ManagementTrialStep, model.ManagementTrialStop, model.ManagementPrepareCalibration:
		req.SessionID = "sess-1"
	}
	switch action {
	case model.ManagementTrialStep, model.ManagementPrepareCalibration:
		req.Confirmed = true
	}
	return req
}

func TestManagementRequestActionMatrix(t *testing.T) {
	allActions := []model.ManagementAction{
		model.ManagementSnapshotAction,
		model.ManagementDiagnose,
		model.ManagementCalibrationBegin,
		model.ManagementTrialBegin,
		model.ManagementTrialStep,
		model.ManagementTrialStop,
		model.ManagementPrepareConfig,
		model.ManagementPrepareRules,
		model.ManagementPrepareCalibration,
		model.ManagementApplyCommit,
		model.ManagementCommitStatus,
		model.ManagementPreviewRules,
		model.ManagementRuleRecords,
		model.ManagementSchedulesState,
		model.ManagementPrepareSchedules,
		model.ManagementPreviewStart,
		model.ManagementPreviewStatus,
		model.ManagementVCPGet,
		model.ManagementVCPSet,
		model.ManagementActionInputTest,
		model.ManagementActionShutdown,
		model.ManagementLoggingGet,
		model.ManagementLoggingSet,
		model.ManagementLoggingClean,
		model.ManagementHistoryList,
		model.ManagementHistoryUndo,
		model.ManagementHistoryRestore,
		model.ManagementHistorySetConfig,
		model.ManagementSettingsSet,
	}

	noDataActions := []model.ManagementAction{
		model.ManagementSnapshotAction,
		model.ManagementApplyCommit,
		model.ManagementCommitStatus,
		model.ManagementTrialStep,
		model.ManagementTrialStop,
		model.ManagementPrepareCalibration,
		model.ManagementRuleRecords,
		model.ManagementSchedulesState,
		model.ManagementPreviewStatus,
		model.ManagementActionShutdown,
		model.ManagementLoggingGet,
		model.ManagementHistoryList,
		model.ManagementHistoryUndo,
	}
	for _, action := range noDataActions {
		req := baseValidManagementRequest(action)
		for _, emptyData := range []json.RawMessage{nil, json.RawMessage("   \t"), json.RawMessage("null"), json.RawMessage(" null ")} {
			req.Data = emptyData
			if err := req.Validate(); err != nil {
				t.Fatalf("无 Data 动作 %s 传入空/null Data (%q) 应放行: %v", action, emptyData, err)
			}
		}
		for _, nonEmpty := range []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(`{"x":1}`), json.RawMessage(`1`)} {
			req.Data = nonEmpty
			if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("无 Data 动作 %s 夹带非空 Data (%q) 应拒绝: %v", action, nonEmpty, err)
			}
		}
	}

	// Confirmed 矩阵
	confirmRequired := map[model.ManagementAction]bool{
		model.ManagementTrialStep:          true,
		model.ManagementPrepareCalibration: true,
	}
	confirmAllowed := map[model.ManagementAction]bool{
		model.ManagementApplyCommit:   true,
		model.ManagementPrepareConfig: true,
	}
	for _, action := range allActions {
		req := baseValidManagementRequest(action)
		req.Confirmed = true
		if confirmRequired[action] || confirmAllowed[action] {
			if err := req.Validate(); err != nil {
				t.Fatalf("动作 %s 应允许 Confirmed=true: %v", action, err)
			}
		} else {
			if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("动作 %s 应拒绝 Confirmed=true: %v", action, err)
			}
		}
		if confirmRequired[action] {
			req.Confirmed = false
			if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("动作 %s 应要求 Confirmed=true: %v", action, err)
			}
		}
	}

	// CommitID 矩阵
	commitAllowed := map[model.ManagementAction]bool{
		model.ManagementPrepareConfig:      true,
		model.ManagementPrepareRules:       true,
		model.ManagementPrepareCalibration: true,
		model.ManagementPrepareSchedules:   true,
		model.ManagementApplyCommit:        true,
		model.ManagementCommitStatus:       true,
	}
	for _, action := range allActions {
		if commitAllowed[action] {
			continue
		}
		req := baseValidManagementRequest(action)
		req.CommitID = "commit-run-1-unexpected"
		if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非提交动作 %s 夹带 CommitID 应拒绝: %v", action, err)
		}
	}

	// SessionID 矩阵
	sessionRequired := map[model.ManagementAction]bool{
		model.ManagementTrialStep:          true,
		model.ManagementTrialStop:          true,
		model.ManagementPrepareCalibration: true,
	}
	preview := baseValidManagementRequest(model.ManagementPreviewStatus)
	preview.SessionID = ""
	if err := preview.Validate(); err != nil {
		t.Fatalf("preview_status 不带 SessionID 应放行: %v", err)
	}
	preview.SessionID = "preview-sess-1"
	if err := preview.Validate(); err != nil {
		t.Fatalf("preview_status 带合法 SessionID 应放行: %v", err)
	}
	preview.SessionID = "../bad"
	if err := preview.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("preview_status 带非法 SessionID 应拒绝: %v", err)
	}
	for _, action := range allActions {
		if sessionRequired[action] || action == model.ManagementPreviewStatus {
			continue
		}
		req := baseValidManagementRequest(action)
		req.SessionID = "sess-unexpected"
		if err := req.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非会话动作 %s 夹带 SessionID 应拒绝: %v", action, err)
		}
	}
}

func TestResultCapabilityAndCommitStatusSafetySubsets(t *testing.T) {
	when := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	val := uint16(50)
	vcpErr := model.NewError(model.CodeUnreachable, "读失败", nil)

	// VCPResult 成功/失败互斥
	if err := (model.VCPResult{DisplayID: "left", Code: model.VCPBrightness}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("空 VCPResult 应拒绝: %v", err)
	}
	if err := (model.VCPResult{DisplayID: "left", Code: model.VCPBrightness, Error: vcpErr}).Validate(); err != nil {
		t.Fatalf("纯失败 VCPResult 应放行: %v", err)
	}
	for name, bad := range map[string]model.VCPResult{
		"error+value":       {DisplayID: "left", Code: model.VCPBrightness, Value: &val, Error: vcpErr},
		"error+sent_at":     {DisplayID: "left", Code: model.VCPBrightness, SentAt: &when, Error: vcpErr},
		"error+observation": {DisplayID: "left", Code: model.VCPBrightness, Observation: &model.VCPObservation{Code: model.VCPBrightness, Value: 50, ObservedAt: when}, Error: vcpErr},
	} {
		if err := bad.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("%s 应拒绝: %v", name, err)
		}
	}

	// SwitchResult 非 nil Observation 统一校验且保留非确认态有效旧观测
	oldVal := uint16(15)
	oldObs := &model.InputObservation{Value: &oldVal, ObservedAt: when.Add(-time.Second)}
	if err := (model.SwitchResult{
		RequestID: "req-old-obs",
		Displays:  []model.DisplayResult{{DisplayID: "left", State: model.StateUnknown, DesiredValue: 17, SentAt: &when, Observation: oldObs, Error: vcpErr}},
	}).Validate(); err != nil {
		t.Fatalf("非确认态保留有效旧观测应放行: %v", err)
	}
	for _, state := range []model.ExecutionState{model.StateAccepted, model.StateSent, model.StateFailed, model.StateUnknown} {
		dr := model.DisplayResult{DisplayID: "left", State: state, DesiredValue: 17, Observation: &model.InputObservation{Value: &oldVal}}
		if state == model.StateSent {
			dr.SentAt = &when
		}
		if state == model.StateFailed || state == model.StateUnknown {
			dr.Error = vcpErr
		}
		if err := (model.SwitchResult{RequestID: "req-zero-obs", Displays: []model.DisplayResult{dr}}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("状态 %s 附带零时间戳 Observation 应拒绝: %v", state, err)
		}
	}

	// EventCapability.Reason TrimSpace
	if err := (model.EventCapability{Kind: model.EventUSBAdded, Available: false, Reason: "   \t"}).Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("纯空白不可用原因应拒绝: %v", err)
	}

	// CommitStatus 安全子集
	bTrue, bFalse := true, false
	okResp := func(c *model.CommitStatus) error {
		return (model.ManagementResponse{Generation: "run-1", Commit: c}).Validate()
	}
	if err := okResp(&model.CommitStatus{ID: "c1", Phase: model.CommitApplied}); err != nil {
		t.Fatalf("CommitApplied 允许 Saved/Effective 为 nil: %v", err)
	}
	if err := okResp(&model.CommitStatus{ID: "c1", Phase: model.CommitApplied, Saved: &bTrue, Effective: &bTrue, EffectiveGeneration: "run-2"}); err != nil {
		t.Fatalf("合法 CommitApplied 应放行: %v", err)
	}
	if err := okResp(&model.CommitStatus{ID: "c1", Phase: model.CommitApplied, Saved: &bTrue, Effective: &bTrue, EffectiveGeneration: "run-2", Error: vcpErr}); err != nil {
		t.Fatalf("CommitApplied 保留替换后同步 Error 诊断应兼容既有运行时契约: %v", err)
	}
	if err := okResp(&model.CommitStatus{ID: "c1", Phase: model.CommitUnknown, Effective: &bFalse, Error: vcpErr}); err != nil {
		t.Fatalf("CommitUnknown 携带 Effective=false 与 Error 必须继续兼容: %v", err)
	}
	for name, bad := range map[string]*model.CommitStatus{
		"bad prepared gen":    {ID: "c1", Phase: model.CommitAccepted, PreparedGeneration: "../bad"},
		"bad effective gen":   {ID: "c1", Phase: model.CommitApplied, EffectiveGeneration: "bad gen"},
		"failed without err":  {ID: "c1", Phase: model.CommitFailed},
		"applied saved=false": {ID: "c1", Phase: model.CommitApplied, Saved: &bFalse},
		"applied eff=false":   {ID: "c1", Phase: model.CommitApplied, Effective: &bFalse},
	} {
		if err := okResp(bad); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("%s 应拒绝: %v", name, err)
		}
	}
}

func TestManagementSettingsSetContracts(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	intPtr := func(i int) *int { return &i }
	absTool := filepath.Join(t.TempDir(), "m1ddc")

	// 1. 合法组合与 4 字段热键 JSON 往返
	hotkeys := []model.ManagementHotkeyBinding{{
		ID:          "hk-work",
		Enabled:     true,
		Accelerator: "Ctrl+Alt+1",
		Action:      model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"left"}},
	}}
	hkRaw, err := json.Marshal(hotkeys[0])
	if err != nil {
		t.Fatal(err)
	}
	var hkFields map[string]json.RawMessage
	if err := json.Unmarshal(hkRaw, &hkFields); err != nil {
		t.Fatal(err)
	}
	if len(hkFields) != 4 {
		t.Fatalf("ManagementHotkeyBinding 必须保持 4 字段 JSON 同形: got=%s", hkRaw)
	}
	for _, key := range []string{"id", "enabled", "accelerator", "action"} {
		if _, ok := hkFields[key]; !ok {
			t.Fatalf("ManagementHotkeyBinding 缺少字段 %q: %s", key, hkRaw)
		}
	}
	var hkRoundTrip model.ManagementHotkeyBinding
	if err := json.Unmarshal(hkRaw, &hkRoundTrip); err != nil || !reflect.DeepEqual(hkRoundTrip, hotkeys[0]) {
		t.Fatalf("ManagementHotkeyBinding JSON 往返不一致: got=%+v err=%v", hkRoundTrip, err)
	}

	valid := model.ManagementSettingsUpdateRequest{
		Language:        strPtr("zh-CN"),
		Theme:           strPtr("dark"),
		Hotkeys:         &hotkeys,
		HistoryMaxSteps: intPtr(20),
		ToolPath:        strPtr(absTool),
		BusctlPath:      strPtr(""),
		UdevadmPath:     strPtr(""),
		Source:          "desktop_settings",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("合法 settings_set 组合应放行: %v", err)
	}

	// 2. 边界值：empty hotkeys []、theme ""、history_max_steps 0/50
	emptyHK := []model.ManagementHotkeyBinding{}
	for name, okReq := range map[string]model.ManagementSettingsUpdateRequest{
		"empty hotkeys": {Hotkeys: &emptyHK},
		"empty theme":   {Theme: strPtr("")},
		"steps zero":    {HistoryMaxSteps: intPtr(0)},
		"steps max":     {HistoryMaxSteps: intPtr(50)},
		"lang system":   {Language: strPtr("system")},
	} {
		if err := okReq.Validate(); err != nil {
			t.Fatalf("合法边界 %s 应放行: %v", name, err)
		}
	}

	// 3. 负向校验矩阵
	tooManyHK := make([]model.ManagementHotkeyBinding, 257)
	for i := range tooManyHK {
		tooManyHK[i] = model.ManagementHotkeyBinding{
			ID:          fmt.Sprintf("hk-%d", i),
			Enabled:     true,
			Accelerator: fmt.Sprintf("Ctrl+Alt+%d", i),
			Action:      model.SwitchRequest{TargetID: "work"},
		}
	}
	dupHK := []model.ManagementHotkeyBinding{
		{ID: "hk-dup", Enabled: true, Accelerator: "Ctrl+1", Action: model.SwitchRequest{TargetID: "work"}},
		{ID: "hk-dup", Enabled: true, Accelerator: "Ctrl+2", Action: model.SwitchRequest{TargetID: "work"}},
	}
	presetIDHK := []model.ManagementHotkeyBinding{
		{ID: "hk-1", Enabled: true, Accelerator: "Ctrl+1", Action: model.SwitchRequest{ID: "req-1", TargetID: "work"}},
	}
	badAccelHK := []model.ManagementHotkeyBinding{
		{ID: "hk-1", Enabled: true, Accelerator: "Ctrl+1\n", Action: model.SwitchRequest{TargetID: "work"}},
	}
	emptyAccelHK := []model.ManagementHotkeyBinding{
		{ID: "hk-1", Enabled: true, Accelerator: "   ", Action: model.SwitchRequest{TargetID: "work"}},
	}
	badTargetHK := []model.ManagementHotkeyBinding{
		{ID: "hk-1", Enabled: true, Accelerator: "Ctrl+1", Action: model.SwitchRequest{TargetID: "../bad"}},
	}
	for name, badReq := range map[string]model.ManagementSettingsUpdateRequest{
		"empty patch":        {},
		"empty language":     {Language: strPtr("")},
		"invalid language":   {Language: strPtr("fr")},
		"invalid theme":      {Theme: strPtr("blue")},
		"steps negative":     {HistoryMaxSteps: intPtr(-1)},
		"steps over max":     {HistoryMaxSteps: intPtr(51)},
		"relative tool path": {ToolPath: strPtr("relative/m1ddc")},
		"padded busctl path": {BusctlPath: strPtr(" " + absTool)},
		"ctrl udevadm path":  {UdevadmPath: strPtr(absTool + "\x00")},
		"ctrl source":        {Language: strPtr("en"), Source: "bad\nsource"},
		"too many hotkeys":   {Hotkeys: &tooManyHK},
		"dup hotkey id":      {Hotkeys: &dupHK},
		"preset action id":   {Hotkeys: &presetIDHK},
		"ctrl accelerator":   {Hotkeys: &badAccelHK},
		"empty accelerator":  {Hotkeys: &emptyAccelHK},
		"invalid target id":  {Hotkeys: &badTargetHK},
	} {
		if err := badReq.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法请求 %s 应拒绝: %v", name, err)
		}
	}

	// 4. 结果校验
	if err := (model.ManagementSettingsUpdateResult{SettingsPath: absTool, HistoryMaxSteps: 10}).Validate(); err != nil {
		t.Fatalf("合法结果应放行: %v", err)
	}
	for name, badRes := range map[string]model.ManagementSettingsUpdateResult{
		"ctrl path":  {SettingsPath: absTool + "\n", HistoryMaxSteps: 10},
		"steps low":  {SettingsPath: absTool, HistoryMaxSteps: -1},
		"steps high": {SettingsPath: absTool, HistoryMaxSteps: 51},
	} {
		if err := badRes.Validate(); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法结果 %s 应拒绝: %v", name, err)
		}
	}
}
