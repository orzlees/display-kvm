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
