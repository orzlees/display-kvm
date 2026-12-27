package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type secretLogValuer struct {
	secret string
}

func (s secretLogValuer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("ipc_token", s.secret),
		slog.String("note", "Bearer "+s.secret),
		slog.String("safe", "ok"),
	)
}

func TestRedactHandlerTextAndJSON(t *testing.T) {
	secrets := []string{
		"tok-alpha-999",
		"ipc-secret-888",
		"Basic dXNlcjpwYXNz",
		"my-password-777",
		"sid=cookie-secret-666",
		"api-key-555",
		"auth-header-444",
		"nested-secret-333",
		"with-attr-token-222",
		"valuer-secret-111",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.sigSecretPayload999",
	}

	for _, format := range []string{FormatText, FormatJSON} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer
			var base slog.Handler
			if format == FormatJSON {
				base = slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
			} else {
				base = slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
			}
			logger := slog.New(NewRedactHandler(base)).
				With("ipc_token", "with-attr-token-222").
				With("author", "displaykvm-team")

			callerMap := map[string]string{
				"token":  "tok-alpha-999",
				"target": "HDMI-1",
			}

			logger.Warn(
				"ipc auth failed for url=http://127.0.0.1/api?ipc_token=ipc-secret-888&keep=yes jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.sigSecretPayload999",
				"token", "tok-alpha-999",
				"authorization", "Basic dXNlcjpwYXNz",
				"secret", "ipc-secret-888",
				"password", "my-password-777",
				"cookie", "sid=cookie-secret-666",
				"api_key", "api-key-555",
				"auth_header", "auth-header-444",
				"display_id", "DELL-U2723QE",
				"headers", callerMap,
				"err", errors.New("rejected Authorization: Bearer tok-alpha-999"),
				"valuer", secretLogValuer{secret: "valuer-secret-111"},
				slog.Group("ipc",
					slog.String("client_secret", "nested-secret-333"),
					slog.Int("port", 8080),
				),
			)

			// 嵌套敏感分组（WithGroup("auth")）下所有键均应脱敏。
			logger.WithGroup("auth").Info("group check", "value", "nested-secret-333")

			out := buf.String()
			for _, sec := range secrets {
				if strings.Contains(out, sec) {
					t.Fatalf("%s output leaked plaintext secret %q:\n%s", format, sec, out)
				}
			}

			// 确认正常非敏感字段与查询参数未被误伤。
			for _, mustKeep := range []string{"displaykvm-team", "DELL-U2723QE", "HDMI-1", "keep=yes", RedactedValue} {
				if !strings.Contains(out, mustKeep) {
					t.Fatalf("%s output missing expected text %q:\n%s", format, mustKeep, out)
				}
			}

			// 确认脱敏未篡改调用方传入的 map。
			if callerMap["token"] != "tok-alpha-999" {
				t.Fatalf("callerMap was mutated: %v", callerMap)
			}

			// JSON 模式下每一行必须是合法 JSON，结构未被破坏。
			if format == FormatJSON {
				lines := strings.Split(strings.TrimSpace(out), "\n")
				if len(lines) != 2 {
					t.Fatalf("expected 2 JSON lines, got %d", len(lines))
				}
				for i, line := range lines {
					var obj map[string]any
					if err := json.Unmarshal([]byte(line), &obj); err != nil {
						t.Fatalf("line %d invalid JSON (%v): %s", i, err, line)
					}
				}
			}
		})
	}
}

func TestRedactEndToEndOnDisk(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Dir = dir
	cfg.FileBase = "displaykvmd"
	cfg.Format = FormatJSON

	mgr, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	const rawToken = "dkvm_super_secret_ipc_token_987654321"
	mgr.Logger().Warn("ipc handshake",
		"ipc_token", rawToken,
		"authorization", "Bearer "+rawToken,
		slog.Group("nested", slog.String("secret", rawToken)),
	)

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	diskBytes, err := os.ReadFile(mgr.ActivePath())
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	diskStr := string(diskBytes)
	if strings.Contains(diskStr, rawToken) {
		t.Fatalf("disk log leaked plaintext token:\n%s", diskStr)
	}
	if !strings.Contains(diskStr, RedactedValue) {
		t.Fatalf("disk log missing %s placeholder:\n%s", RedactedValue, diskStr)
	}
}

func TestRedactContainersAndNestedValues(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	strSlice := []string{"ok-item", "Bearer slice-bearer-secret", "session_token=slice-token-secret"}
	rawBytes := []byte("user_password=nested-bytes-secret")
	anySlice := []any{
		"safe",
		rawBytes,
		secretLogValuer{secret: "nested-slice-valuer-secret"},
		map[string]string{"x_api_key": "nested-map-secret", "author": "alice"},
	}
	header := http.Header{
		"Authorization": []string{"Bearer hdr-bearer-secret", "Basic hdr-basic-secret"},
		"Set-Cookie":    []string{"sid=hdr-cookie-secret"},
		"X-Trace":       []string{"trace-ok", "http://127.0.0.1/cb?csrf_token=hdr-csrf-secret&author=bob"},
	}
	query := url.Values{
		"session_token": []string{"url-val-secret"},
		"display":       []string{"DP-1"},
	}
	nestedMap := map[string]any{
		"raw_bytes":     rawBytes,
		"nested_valuer": secretLogValuer{secret: "nested-map-valuer-secret"},
		"headers":       header,
		"items":         anySlice,
		"plain_slice":   strSlice,
		"author":        "alice",
	}

	logger.Warn("container check",
		"str_slice", strSlice,
		"any_slice", anySlice,
		"http_header", header,
		"url_values", query,
		"nested_map", nestedMap,
	)

	out := buf.String()
	leaks := []string{
		"slice-bearer-secret",
		"slice-token-secret",
		"nested-bytes-secret",
		"nested-slice-valuer-secret",
		"nested-map-secret",
		"hdr-bearer-secret",
		"hdr-basic-secret",
		"hdr-cookie-secret",
		"hdr-csrf-secret",
		"url-val-secret",
		"nested-map-valuer-secret",
	}
	for _, sec := range leaks {
		if strings.Contains(out, sec) {
			t.Fatalf("output leaked secret %q:\n%s", sec, out)
		}
	}

	// 验证合法 JSON 与非敏感字段完整保留。
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &obj); err != nil {
		t.Fatalf("invalid JSON output (%v):\n%s", err, out)
	}
	for _, keep := range []string{"ok-item", "trace-ok", "DP-1", "alice", "author=bob"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("output missing non-sensitive value %q:\n%s", keep, out)
		}
	}

	// 验证调用方传入的 slice/map/http.Header/[]byte 均未被原地修改。
	if strSlice[1] != "Bearer slice-bearer-secret" || strSlice[2] != "session_token=slice-token-secret" {
		t.Fatalf("strSlice mutated in place: %v", strSlice)
	}
	if string(rawBytes) != "user_password=nested-bytes-secret" {
		t.Fatalf("rawBytes mutated in place: %q", string(rawBytes))
	}
	if header.Get("Authorization") != "Bearer hdr-bearer-secret" || header["Authorization"][1] != "Basic hdr-basic-secret" {
		t.Fatalf("http.Header mutated in place: %v", header)
	}
	if query.Get("session_token") != "url-val-secret" {
		t.Fatalf("url.Values mutated in place: %v", query)
	}
	if m, ok := anySlice[3].(map[string]string); !ok || m["x_api_key"] != "nested-map-secret" {
		t.Fatalf("nested map inside anySlice mutated in place: %v", anySlice[3])
	}
}

func TestRedactInlineAndQueryPrefixedKeys(t *testing.T) {
	input := "session_token=sec1 csrf_token=sec2 user_password=sec3 x_api_key=sec4 x-api-key: sec5 x_auth=sec6 user_pwd=sec7 " +
		"url=http://127.0.0.1/api?session_token=q1&csrf_token=q2&user_password=q3&x_api_key=q4&x_auth=q5&author=alice&authority=host&cwd=/tmp/app " +
		"author=alice authority=local coauthor=bob my_author=carol cwd=/tmp/work"

	got := redactString(input)

	for _, sec := range []string{"sec1", "sec2", "sec3", "sec4", "sec5", "sec6", "sec7", "q1", "q2", "q3", "q4", "q5"} {
		if strings.Contains(got, sec) {
			t.Fatalf("redactString leaked %q in %q", sec, got)
		}
	}

	// 普通非敏感键名（尤其是 author/authority/coauthor/my_author/cwd）必须完整保留。
	for _, keep := range []string{
		"author=alice",
		"authority=host",
		"authority=local",
		"coauthor=bob",
		"my_author=carol",
		"cwd=/tmp/app",
		"cwd=/tmp/work",
	} {
		if !strings.Contains(got, keep) {
			t.Fatalf("redactString falsely redacted %q in %q", keep, got)
		}
	}
}

type cyclicGroupValuer struct {
	target map[string]any
	secret string
}

func (c *cyclicGroupValuer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("ipc_token", c.secret),
		slog.Any("back_ref", c.target),
	)
}

func TestRedactCyclicStructures(t *testing.T) {
	// 1. 自引用 map[string]any。
	selfMap := map[string]any{
		"token": "secret-self-map",
		"ok":    "map-alive",
	}
	selfMap["self"] = selfMap

	// 2. 自引用 []any。
	selfSlice := make([]any, 2)
	selfSlice[0] = "session_token=secret-self-slice"
	selfSlice[1] = selfSlice

	// 3. LogValuer(Group) <-> map[string]any 互引用环路。
	mutualMap := map[string]any{"label": "mutual-cycle"}
	mutualValuer := &cyclicGroupValuer{
		target: mutualMap,
		secret: "secret-mutual-valuer",
	}
	mutualMap["valuer"] = mutualValuer

	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	logger.Warn("cyclic structures",
		"self_map", selfMap,
		"self_slice", selfSlice,
		"mutual_map", mutualMap,
		"mutual_valuer", mutualValuer,
	)

	out := buf.String()
	for _, sec := range []string{"secret-self-map", "secret-self-slice", "secret-mutual-valuer"} {
		if strings.Contains(out, sec) {
			t.Fatalf("cyclic output leaked secret %q:\n%s", sec, out)
		}
	}
	if !strings.Contains(out, RedactedValue) {
		t.Fatalf("cyclic output missing %s truncation/redaction marker:\n%s", RedactedValue, out)
	}
	if !strings.Contains(out, "map-alive") || !strings.Contains(out, "mutual-cycle") {
		t.Fatalf("cyclic output missing non-sensitive fields:\n%s", out)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("cyclic output is not valid JSON (%v):\n%s", err, out)
	}
}

type customSecretString string

type embeddedUnexportedBase struct {
	EmbeddedToken string `json:"embedded_token"`
	EmbeddedNote  string `json:"embedded_note"`
}

type sampleStruct struct {
	embeddedUnexportedBase
	PublicName string `json:"name"`
	SecretCode string `json:"code"`
	AliasTok   string `json:"access_token"`
	Ignored    string `json:"-"`
	DashField  string `json:"-,"` //nolint:staticcheck // SA5008: 刻意验证 json:"-," 字面键名 "-"
	Note       string
	unexported string
}

type cyclicNode struct {
	Name  string      `json:"name"`
	Token string      `json:"token"`
	Next  *cyclicNode `json:"next"`
}

type dagLeaf struct {
	Label string `json:"label"`
	Token string `json:"token"`
}

type dagRoot struct {
	First  *dagLeaf `json:"first"`
	Second *dagLeaf `json:"second"`
}

type leakyStringer struct {
	Secret string
}

func (l *leakyStringer) String() string {
	return "Bearer " + l.Secret
}

type customPointerError struct {
	msg string
}

func (e *customPointerError) Error() string {
	return e.msg
}

func TestRedactStructPointerArrayCustomString(t *testing.T) {
	if maxRedactDepth != 16 {
		t.Fatalf("maxRedactDepth = %d, want 16", maxRedactDepth)
	}

	s := sampleStruct{
		embeddedUnexportedBase: embeddedUnexportedBase{
			EmbeddedToken: "embed-tok-secret",
			EmbeddedNote:  "embed-ok",
		},
		PublicName: "display-1",
		SecretCode: "field-name-secret",
		AliasTok:   "json-tag-secret",
		Ignored:    "ignored-secret",
		DashField:  "dash-keep",
		Note:       "Bearer note-bearer-secret",
		unexported: "unexported-secret",
	}

	// 非循环 DAG 共享指针：两处都应完整保留非敏感字段且两处均脱敏敏感字段。
	shared := &dagLeaf{Label: "shared-ok", Token: "dag-leaf-secret"}
	dag := dagRoot{First: shared, Second: shared}

	// 循环结构体指针。
	cyc := &cyclicNode{Name: "cycle-root", Token: "cycle-node-secret"}
	cyc.Next = cyc

	// 嵌套二级指针。
	inner := &dagLeaf{Label: "double-ptr-ok", Token: "double-ptr-secret"}
	doublePtr := &inner

	// 自定义字符串与定长数组。
	customStr := customSecretString("session_token=custom-str-secret keep=ok")
	strArr := [3]string{"arr-ok", "Bearer arr-bearer-secret", "password=arr-pass-secret"}
	leafArr := [2]*dagLeaf{shared, {Label: "arr-leaf-ok", Token: "arr-leaf-secret"}}
	var secretByteArr [24]byte
	copy(secretByteArr[:], "token=byte-arr-secret-12")
	plainByteArr := [4]byte{1, 2, 3, 4}

	// 实现 fmt.Stringer 且带敏感导出字段的结构体（JSONHandler 下亦不得泄漏 Secret）。
	strgr := &leakyStringer{Secret: "stringer-leaky-secret"}

	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger.Warn("reflection coverage",
		"struct", s,
		"dag", dag,
		"cycle", cyc,
		"double_ptr", doublePtr,
		"custom_str", customStr,
		"str_arr", strArr,
		"leaf_arr", leafArr,
		"secret_bytes", secretByteArr,
		"plain_bytes", plainByteArr,
		"stringer", strgr,
	)

	out := buf.String()
	leaks := []string{
		"embed-tok-secret",
		"field-name-secret",
		"json-tag-secret",
		"ignored-secret",
		"note-bearer-secret",
		"unexported-secret",
		"dag-leaf-secret",
		"cycle-node-secret",
		"double-ptr-secret",
		"custom-str-secret",
		"arr-bearer-secret",
		"arr-pass-secret",
		"arr-leaf-secret",
		"byte-arr-secret-12",
		"stringer-leaky-secret",
	}
	for _, sec := range leaks {
		if strings.Contains(out, sec) {
			t.Fatalf("output leaked secret %q:\n%s", sec, out)
		}
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid JSON (%v):\n%s", err, out)
	}

	// 验证 json:"-" 字段被忽略，json:"-," 保留为 "-"，非敏感字段保留。
	structObj, ok := parsed["struct"].(map[string]any)
	if !ok {
		t.Fatalf("struct not serialized as object: %#v", parsed["struct"])
	}
	if _, exists := structObj["Ignored"]; exists {
		t.Fatalf("json:\"-\" field should be omitted: %#v", structObj)
	}
	if _, exists := structObj["unexported"]; exists {
		t.Fatalf("unexported field should be omitted: %#v", structObj)
	}
	if structObj["-"] != "dash-keep" || structObj["name"] != "display-1" || structObj["embedded_note"] != "embed-ok" {
		t.Fatalf("unexpected struct fields: %#v", structObj)
	}
	if structObj["code"] != RedactedValue || structObj["access_token"] != RedactedValue || structObj["embedded_token"] != RedactedValue {
		t.Fatalf("sensitive struct fields not redacted: %#v", structObj)
	}

	// 验证 DAG 共享指针第二次出现未被误替换为 RedactedValue。
	dagObj, ok := parsed["dag"].(map[string]any)
	if !ok {
		t.Fatalf("dag not serialized as object: %#v", parsed["dag"])
	}
	for _, side := range []string{"first", "second"} {
		leafObj, ok := dagObj[side].(map[string]any)
		if !ok {
			t.Fatalf("dag.%s should be object (DAG node falsely redacted?): %#v", side, dagObj[side])
		}
		if leafObj["label"] != "shared-ok" || leafObj["token"] != RedactedValue {
			t.Fatalf("unexpected dag.%s: %#v", side, leafObj)
		}
	}

	// 验证循环结构体在 next 处截断为 RedactedValue 且根字段完整。
	cycObj, ok := parsed["cycle"].(map[string]any)
	if !ok || cycObj["name"] != "cycle-root" || cycObj["token"] != RedactedValue || cycObj["next"] != RedactedValue {
		t.Fatalf("unexpected cycle object: %#v", parsed["cycle"])
	}

	// 验证数组、嵌套指针、自定义字符串与 stringer 保留非敏感内容。
	for _, keep := range []string{"double-ptr-ok", "keep=ok", "arr-ok", "arr-leaf-ok"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("output missing expected text %q:\n%s", keep, out)
		}
	}
	if _, ok := parsed["plain_bytes"].([]any); !ok {
		t.Fatalf("plain_bytes should remain array, got %#v", parsed["plain_bytes"])
	}
	if parsed["stringer"] != "Bearer "+RedactedValue {
		t.Fatalf("stringer = %#v, want %q", parsed["stringer"], "Bearer "+RedactedValue)
	}
}

func TestRedactURLAndNilPointers(t *testing.T) {
	uWithPass, err := url.Parse("http://alice:secret@127.0.0.1/api?token=t1&author=bob")
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}
	uVal, err := url.Parse("http://alice:valpass@127.0.0.1/api?api_key=k2&keep=yes")
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}
	uEmptyUser, err := url.Parse("http://:emptyuserpass@127.0.0.1/api")
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}
	uRel, err := url.Parse("//alice:relpass@127.0.0.1/api?token=rt")
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}
	uNoPass, err := url.Parse("http://alice@127.0.0.1/api?author=bob")
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}

	var nilURL *url.URL
	var nilTime *time.Time
	var nilStringer *leakyStringer
	var nilValuer *cyclicGroupValuer
	var nilErr *customPointerError

	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger.Warn("url and nil pointers",
		"url_ptr", uWithPass,
		"url_val", *uVal,
		"url_empty_user", uEmptyUser,
		"url_rel", uRel,
		"url_no_pass", uNoPass,
		"nil_url", nilURL,
		"nil_time", nilTime,
		"nil_stringer", nilStringer,
		"nil_valuer", nilValuer,
		"nil_err", nilErr,
	)

	out := buf.String()
	for _, sec := range []string{"secret", "t1", "valpass", "k2", "emptyuserpass", "relpass", "rt"} {
		if strings.Contains(out, sec) {
			t.Fatalf("URL output leaked secret %q:\n%s", sec, out)
		}
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid JSON (%v):\n%s", err, out)
	}
	if parsed["url_ptr"] != "http://alice:[REDACTED]@127.0.0.1/api?token=[REDACTED]]&author=bob" {
		t.Fatalf("url_ptr = %#v", parsed["url_ptr"])
	}
	if parsed["url_val"] != "http://alice:[REDACTED]@127.0.0.1/api?api_key=[REDACTED]]&keep=yes" {
		t.Fatalf("url_val = %#v", parsed["url_val"])
	}
	if parsed["url_empty_user"] != "http://:[REDACTED]@127.0.0.1/api" {
		t.Fatalf("url_empty_user = %#v", parsed["url_empty_user"])
	}
	if parsed["url_rel"] != "//alice:[REDACTED]@127.0.0.1/api?token=[REDACTED]]" {
		t.Fatalf("url_rel = %#v", parsed["url_rel"])
	}
	if parsed["url_no_pass"] != "http://alice@127.0.0.1/api?author=bob" {
		t.Fatalf("url_no_pass = %#v", parsed["url_no_pass"])
	}
	for _, k := range []string{"nil_url", "nil_time", "nil_stringer", "nil_valuer", "nil_err"} {
		if parsed[k] != nil {
			t.Fatalf("%s = %#v, want nil", k, parsed[k])
		}
	}
	// 确认原 *url.URL 未被原地修改。
	if pw, ok := uWithPass.User.Password(); !ok || pw != "secret" {
		t.Fatalf("uWithPass was mutated: %q", uWithPass.String())
	}
}

func TestRedactTimeDurationErrorSemantics(t *testing.T) {
	ts := time.Date(2026, 12, 25, 12, 34, 56, 789000000, time.UTC)
	tsPtr := &ts
	dur := 1500 * time.Millisecond
	plainErr := errors.New("connection refused")
	secretErr := errors.New("auth failed: Bearer err-tok-secret")

	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger.Info("semantics",
		"time_val", ts,
		"time_ptr", tsPtr,
		"duration", dur,
		"plain_err", plainErr,
		// 使用非敏感键名 conn_err，确保走到 error 值脱敏分支而非被键名直接覆盖。
		"conn_err", secretErr,
	)

	out := buf.String()
	if strings.Contains(out, "err-tok-secret") {
		t.Fatalf("secretErr leaked:\n%s", out)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid JSON (%v):\n%s", err, out)
	}

	// time.Time 与非 nil *time.Time 在 JSONHandler 下必须保留 RFC3339 格式而非 String() 调试格式。
	for _, k := range []string{"time_val", "time_ptr"} {
		str, ok := parsed[k].(string)
		if !ok {
			t.Fatalf("%s = %#v, want RFC3339 string", k, parsed[k])
		}
		got, err := time.Parse(time.RFC3339Nano, str)
		if err != nil || !got.Equal(ts) {
			t.Fatalf("%s = %q not RFC3339 equal to %v (err=%v)", k, str, ts, err)
		}
	}
	// time.Duration 保持原生数值（纳秒）。
	if got, ok := parsed["duration"].(float64); !ok || int64(got) != int64(dur) {
		t.Fatalf("duration = %#v, want %d", parsed["duration"], dur)
	}
	if parsed["plain_err"] != "connection refused" {
		t.Fatalf("plain_err = %#v", parsed["plain_err"])
	}
	if parsed["conn_err"] != "auth failed: Bearer "+RedactedValue {
		t.Fatalf("conn_err = %#v", parsed["conn_err"])
	}
	// 普通 error 直接走既有分支返回原 error 对象。
	if got := redactGoValue(plainErr, 0); got != plainErr {
		t.Fatalf("plainErr object identity changed: %#v", got)
	}
}

type jsonMarshalerError struct {
	Msg    string
	Secret string
}

func (e jsonMarshalerError) Error() string { return e.Msg }
func (e jsonMarshalerError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Msg    string `json:"msg"`
		Secret string `json:"secret"`
	}{Msg: e.Msg, Secret: e.Secret})
}

type textMarshalerError struct {
	Msg    string
	Secret string
}

func (e textMarshalerError) Error() string                { return e.Msg }
func (e textMarshalerError) MarshalText() ([]byte, error) { return []byte(e.Secret), nil }

func TestRedactEmbeddedAndMarshalerErrors(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger.Info("errors",
		"errs", []error{errors.New("io")},
		"any_errs", []any{errors.New("timeout")},
		"json_err", jsonMarshalerError{Msg: "rpc failed", Secret: "top-secret-json"},
		"text_err", textMarshalerError{Msg: "parse failed", Secret: "top-secret-text"},
	)

	out := buf.String()
	if strings.Contains(out, "top-secret-json") || strings.Contains(out, "top-secret-text") {
		t.Fatalf("marshaler error leaked secret:\n%s", out)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("invalid JSON (%v):\n%s", err, out)
	}
	errs, ok := parsed["errs"].([]any)
	if !ok || len(errs) != 1 || errs[0] != "io" {
		t.Fatalf("errs = %#v, want [\"io\"]", parsed["errs"])
	}
	anyErrs, ok := parsed["any_errs"].([]any)
	if !ok || len(anyErrs) != 1 || anyErrs[0] != "timeout" {
		t.Fatalf("any_errs = %#v, want [\"timeout\"]", parsed["any_errs"])
	}
	if parsed["json_err"] != "rpc failed" {
		t.Fatalf("json_err = %#v, want \"rpc failed\"", parsed["json_err"])
	}
	if parsed["text_err"] != "parse failed" {
		t.Fatalf("text_err = %#v, want \"parse failed\"", parsed["text_err"])
	}
}

func TestRedactDepthLimit(t *testing.T) {
	// 构造 20 层嵌套 map（超过 maxRedactDepth = 16）。
	deep := map[string]any{"leaf": "deep-leaf-secret"}
	for i := 0; i < 20; i++ {
		deep = map[string]any{"next": deep}
	}
	// 构造 6 层嵌套 map（未超限，正常保留非敏感内容）。
	shallow := map[string]any{"ok": "shallow-alive"}
	for i := 0; i < 6; i++ {
		shallow = map[string]any{"next": shallow}
	}

	gotDeep := redactGoValue(deep, 0)
	cur := gotDeep
	reachedLimit := false
	for i := 0; i < 25; i++ {
		if cur == RedactedValue {
			reachedLimit = true
			break
		}
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("unexpected node at depth %d: %#v", i, cur)
		}
		cur = m["next"]
	}
	if !reachedLimit {
		t.Fatalf("expected depth > %d to return %q", maxRedactDepth, RedactedValue)
	}

	encoded, _ := json.Marshal(gotDeep)
	if strings.Contains(string(encoded), "deep-leaf-secret") {
		t.Fatalf("deep secret leaked: %s", encoded)
	}

	encodedShallow, _ := json.Marshal(redactGoValue(shallow, 0))
	if !strings.Contains(string(encodedShallow), "shallow-alive") {
		t.Fatalf("shallow value unexpectedly redacted: %s", encodedShallow)
	}
}

func TestRedactStringFastPathBoundaries(t *testing.T) {
	const minValidJWT = "eyJ12345678.eyJ12345678.12345678" // 32 bytes
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain no hint", in: "DELL-U2723QE", want: "DELL-U2723QE"},
		{name: "plain spaces no b", in: "hello display world", want: "hello display world"},
		// 与既有正则链完全等价：querySecretPattern 替换为 [REDACTED] 后，inlineSecretKVPattern 因排除 ']' 会再次命中末尾产生 "]]"。
		{name: "query min hit qmark", in: "?pwd=a", want: "?pwd=" + RedactedValue + "]"},
		{name: "query min hit amp", in: "&pwd=a", want: "&pwd=" + RedactedValue + "]"},
		{name: "query safe key", in: "?author=alice&cwd=/tmp", want: "?author=alice&cwd=/tmp"},
		{name: "inline eq min", in: "pwd=a", want: "pwd=" + RedactedValue},
		{name: "inline colon min", in: "pwd:a", want: "pwd:" + RedactedValue},
		{name: "inline missing sep", in: "pwd secret", want: "pwd secret"},
		{name: "basic min len 7", in: "basic x", want: "basic " + RedactedValue},
		{name: "bearer upper", in: "BEARER tok", want: "BEARER " + RedactedValue},
		{name: "bearer form feed", in: "Bearer\ftok", want: "Bearer " + RedactedValue},
		{name: "basic unicode long s", in: "ba\u017fic tok", want: "ba\u017fic " + RedactedValue},
		{name: "bearer too short", in: "bear x", want: "bear x"},
		{name: "bearer no space", in: "bearerx", want: "bearerx"},
		{name: "jwt min 32 hit", in: minValidJWT, want: RedactedValue},
		{name: "jwt too short 28", in: "eyJ12345.eyJ12345.1234567890", want: "eyJ12345.eyJ12345.1234567890"},
		{name: "jwt missing eyJ", in: "aaa12345678.bbb12345678.12345678", want: "aaa12345678.bbb12345678.12345678"},
		{name: "jwt missing dot", in: "eyJ12345678XeyJ12345678X12345678", want: "eyJ12345678XeyJ12345678X12345678"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactString(tc.in); got != tc.want {
				t.Fatalf("redactString(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
