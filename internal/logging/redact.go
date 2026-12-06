package logging

import (
	"context"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"unicode"
)

// RedactedValue 是敏感信息脱敏后的固定占位文本。
const RedactedValue = "[REDACTED]"

// maxRedactDepth 限制嵌套容器（map/slice/LogValuer）最大递归深度，防止自引用结构导致栈溢出。
const maxRedactDepth = 16

// 键名子串黑名单（统一小写匹配）。
var sensitiveKeySubstrings = []string{
	"token",
	"secret",
	"password",
	"passwd",
	"authorization",
	"cookie",
	"credential",
	"api_key",
	"apikey",
	"private_key",
	"privatekey",
	"access_key",
	"accesskey",
	"session_id",
	"sessionid",
}

// 键名分词黑名单（按 _/-/. 与驼峰切分后精确匹配，避免误伤 author 等普通单词）。
var sensitiveKeySegments = map[string]struct{}{
	"auth":   {},
	"pwd":    {},
	"bearer": {},
	"jwt":    {},
}

// sensitiveInlineKeyExpr 匹配内联键值对与 URL 查询参数中的敏感键名：
// 1. 允许合法前缀/后缀（如 session_token、csrf_token、user_password、x_api_key、x-api-key）；
// 2. 对 auth/pwd 要求起止边界或下划线/连字符分隔，避免误伤 author=、authority=、cwd= 等普通字段。
const sensitiveInlineKeyExpr = `(?:` +
	`[a-z0-9_-]*(?:token|secret|password|passwd|authorization|cookie|credential|api[_-]?key|private[_-]?key|access[_-]?key|session[_-]?id)[a-z0-9_-]*` +
	`|(?:[a-z0-9_-]*[_-])?(?:auth|pwd)(?:[_-][a-z0-9_-]*)?` +
	`)`

var (
	// 匹配 URL 查询参数中的敏感字段，避免吞掉后续 &param=val 参数。
	querySecretPattern = regexp.MustCompile(`(?i)([?&]` + sensitiveInlineKeyExpr + `=)([^&#\s]+)`)
	// 匹配文本中的 key=value / key: value（含 Authorization: Bearer/Basic ... 及嵌套 JSON 键值对）形式敏感字段。
	// 前置 (^|[^A-Za-z0-9_-]) 保证键名从完整标识符起始，防止从非敏感词中间截断匹配。
	inlineSecretKVPattern = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_-])(` + sensitiveInlineKeyExpr + `)("|')?(\s*[=:]\s*)(?:(?:bearer|basic)\s+)?("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s,;}\]&#]+)`)
	// 匹配独立的 Bearer/Basic <value> 令牌。
	bearerOrBasicPattern = regexp.MustCompile(`(?i)\b(bearer|basic)\s+([^\s"';,&]+)`)
	// 匹配典型三段式 JWT 令牌。
	jwtPattern = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
)

// RedactHandler 包装任意 slog.Handler，在落盘前对敏感键名、嵌套分组、LogValuer 及消息/值中的令牌模式执行稳定脱敏。
type RedactHandler struct {
	inner            slog.Handler
	inSensitiveGroup bool
}

// NewRedactHandler 创建脱敏处理器，包装底层 JSON 或 Text slog.Handler 而不破坏结构化格式。
func NewRedactHandler(inner slog.Handler) *RedactHandler {
	return &RedactHandler{inner: inner}
}

// Enabled 直接委托给底层处理器。
func (h *RedactHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle 克隆并脱敏日志消息与所有属性（含嵌套 Group 与 LogValuer）后委托底层处理器输出。
func (h *RedactHandler) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, redactString(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(redactAttr(a, h.inSensitiveGroup, 0))
		return true
	})
	return h.inner.Handle(ctx, clean)
}

// WithAttrs 对通过 Logger.With 预绑定的属性同样执行脱敏，防止预置上下文令牌绕过 Handle 过滤。
func (h *RedactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	redacted := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		redacted[i] = redactAttr(a, h.inSensitiveGroup, 0)
	}
	return &RedactHandler{
		inner:            h.inner.WithAttrs(redacted),
		inSensitiveGroup: h.inSensitiveGroup,
	}
}

// WithGroup 传递分组并在分组名本身属于敏感键时标记其下所有属性均需脱敏。
func (h *RedactHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &RedactHandler{
		inner:            h.inner.WithGroup(name),
		inSensitiveGroup: h.inSensitiveGroup || isSensitiveKey(name),
	}
}

// redactAttr 递归脱敏单个 slog.Attr，全程透传 depth 以防 Group 与容器/LogValuer 互引用绕过深度限制。
// 必须先调用 Value.Resolve() 展开自定义 slog.LogValuer，防止延迟求值对象把明文令牌绕过脱敏层直接交给底层 Handler。
func redactAttr(a slog.Attr, forceRedact bool, depth int) slog.Attr {
	if a.Equal(slog.Attr{}) {
		return a
	}
	if depth >= maxRedactDepth {
		return slog.String(a.Key, RedactedValue)
	}

	resolved := a.Value.Resolve()
	sensitive := forceRedact || isSensitiveKey(a.Key)

	if resolved.Kind() == slog.KindGroup {
		groupAttrs := resolved.Group()
		out := make([]slog.Attr, len(groupAttrs))
		for i, child := range groupAttrs {
			out[i] = redactAttr(child, sensitive, depth+1)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}

	if sensitive {
		return slog.String(a.Key, RedactedValue)
	}

	return slog.Attr{Key: a.Key, Value: redactValue(resolved, depth)}
}

func redactValue(v slog.Value, depth int) slog.Value {
	if depth >= maxRedactDepth {
		return slog.StringValue(RedactedValue)
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(redactString(v.String()))
	case slog.KindAny:
		return redactAnyValue(v, depth)
	default:
		return v
	}
}

func redactAnyValue(v slog.Value, depth int) slog.Value {
	raw := v.Any()
	if raw == nil {
		return v
	}
	redacted := redactGoValue(raw, depth)
	return slog.AnyValue(redacted)
}

// redactGoValue 递归脱敏任意常见 Go 容器与值类型（含 []string、[]any、[]byte、error、slog.LogValuer、
// map[string]string、map[string][]string、map[string]any 及 http.Header 等自定义命名 map/slice 类型）。
// 所有容器均返回新副本，绝不原地修改调用方传入的 map 或 slice。
func redactGoValue(raw any, depth int) any {
	if raw == nil {
		return nil
	}
	if depth >= maxRedactDepth {
		return RedactedValue
	}

	// 优先展开嵌套在 map/slice 中的 slog.LogValuer，防止延迟求值对象绕过脱敏层。
	if lv, ok := raw.(slog.LogValuer); ok {
		return redactResolvedLogValue(lv.LogValue().Resolve(), depth+1)
	}

	switch val := raw.(type) {
	case string:
		return redactString(val)
	case []byte:
		s := string(val)
		if redacted := redactString(s); redacted != s {
			return redacted
		}
		return val
	case error:
		s := val.Error()
		if redacted := redactString(s); redacted != s {
			return redacted
		}
		return val
	case []string:
		return redactStringSlice(val)
	case []any:
		return redactAnySlice(val, depth+1)
	case map[string]string:
		return redactStringMap(val)
	case map[string][]string:
		return redactStringSliceMap(val)
	case map[string]any:
		return redactAnyMap(val, depth+1)
	}

	// 处理自定义命名 map/slice 类型（例如 http.Header、url.Values 或业务自定义字符串切片）。
	rv := reflect.ValueOf(raw)
	switch rv.Kind() {
	case reflect.Map:
		if rv.IsNil() || rv.Type().Key().Kind() != reflect.String {
			return raw
		}
		return redactReflectStringMap(rv, depth+1)
	case reflect.Slice:
		if rv.IsNil() {
			return raw
		}
		elemType := rv.Type().Elem()
		if elemType.Kind() == reflect.Uint8 {
			// 自定义命名 []byte 类型。
			s := string(rv.Bytes())
			if redacted := redactString(s); redacted != s {
				return redacted
			}
			return raw
		}
		if elemType.Kind() == reflect.String {
			dst := make([]string, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				dst[i] = redactString(rv.Index(i).String())
			}
			return dst
		}
		if isPotentiallySensitiveKind(elemType.Kind()) {
			dst := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				dst[i] = redactGoValue(rv.Index(i).Interface(), depth+1)
			}
			return dst
		}
	}

	return raw
}

func redactResolvedLogValue(v slog.Value, depth int) any {
	if depth >= maxRedactDepth {
		return RedactedValue
	}
	switch v.Kind() {
	case slog.KindString:
		return redactString(v.String())
	case slog.KindGroup:
		attrs := v.Group()
		dst := make(map[string]any, len(attrs))
		for _, a := range attrs {
			if a.Equal(slog.Attr{}) {
				continue
			}
			// 严格透传 depth+1；redactAttr 已完成脱敏，非 Group 值直接取值避免重复递归脱敏。
			cleaned := redactAttr(a, false, depth+1)
			if cleaned.Value.Kind() == slog.KindGroup {
				dst[cleaned.Key] = groupValueToMap(cleaned.Value, depth+1)
			} else {
				dst[cleaned.Key] = cleaned.Value.Any()
			}
		}
		return dst
	case slog.KindAny:
		return redactGoValue(v.Any(), depth+1)
	default:
		return v.Any()
	}
}

// groupValueToMap 将已由 redactAttr 完成脱敏的嵌套 slog.KindGroup 转换为普通 map[string]any，不再二次脱敏。
func groupValueToMap(v slog.Value, depth int) any {
	if depth >= maxRedactDepth {
		return RedactedValue
	}
	attrs := v.Group()
	dst := make(map[string]any, len(attrs))
	for _, a := range attrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		if a.Value.Kind() == slog.KindGroup {
			dst[a.Key] = groupValueToMap(a.Value, depth+1)
		} else {
			dst[a.Key] = a.Value.Any()
		}
	}
	return dst
}

func redactStringSlice(src []string) []string {
	if src == nil {
		return nil
	}
	dst := make([]string, len(src))
	for i, s := range src {
		dst[i] = redactString(s)
	}
	return dst
}

func redactAllSliceEntries(n int) []string {
	dst := make([]string, n)
	for i := range dst {
		dst[i] = RedactedValue
	}
	return dst
}

func redactAnySlice(src []any, depth int) []any {
	if src == nil {
		return nil
	}
	dst := make([]any, len(src))
	for i, item := range src {
		dst[i] = redactGoValue(item, depth)
	}
	return dst
}

func redactStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		if isSensitiveKey(k) {
			dst[k] = RedactedValue
		} else {
			dst[k] = redactString(v)
		}
	}
	return dst
}

func redactStringSliceMap(src map[string][]string) map[string][]string {
	if src == nil {
		return nil
	}
	dst := make(map[string][]string, len(src))
	for k, vals := range src {
		if isSensitiveKey(k) {
			dst[k] = redactAllSliceEntries(len(vals))
		} else {
			dst[k] = redactStringSlice(vals)
		}
	}
	return dst
}

func redactAnyMap(src map[string]any, depth int) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		if isSensitiveKey(k) {
			dst[k] = RedactedValue
			continue
		}
		dst[k] = redactGoValue(v, depth)
	}
	return dst
}

func redactReflectStringMap(rv reflect.Value, depth int) any {
	elemType := rv.Type().Elem()
	// http.Header / url.Values 等底层为 map[string][]string 的命名类型保持 map[string][]string 输出形态。
	if elemType.Kind() == reflect.Slice && elemType.Elem().Kind() == reflect.String {
		dst := make(map[string][]string, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := iter.Key().String()
			sv := iter.Value()
			if isSensitiveKey(k) {
				dst[k] = redactAllSliceEntries(sv.Len())
				continue
			}
			vals := make([]string, sv.Len())
			for i := 0; i < sv.Len(); i++ {
				vals[i] = redactString(sv.Index(i).String())
			}
			dst[k] = vals
		}
		return dst
	}

	dst := make(map[string]any, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		k := iter.Key().String()
		if isSensitiveKey(k) {
			dst[k] = RedactedValue
			continue
		}
		dst[k] = redactGoValue(iter.Value().Interface(), depth)
	}
	return dst
}

func isPotentiallySensitiveKind(k reflect.Kind) bool {
	switch k {
	case reflect.String, reflect.Interface, reflect.Map, reflect.Slice, reflect.Struct, reflect.Pointer, reflect.Array:
		return true
	default:
		return false
	}
}

// isSensitiveKey 判断日志字段键名是否可能承载凭据或敏感令牌。
func isSensitiveKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, seg := range splitKeySegments(trimmed) {
		if _, ok := sensitiveKeySegments[seg]; ok {
			return true
		}
	}
	return false
}

// splitKeySegments 按常见分隔符与驼峰边界切分键名，返回小写分词列表。
func splitKeySegments(key string) []string {
	var segments []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			segments = append(segments, strings.ToLower(buf.String()))
			buf.Reset()
		}
	}

	var prev rune
	for i, r := range key {
		if r == '_' || r == '-' || r == '.' || r == '/' || unicode.IsSpace(r) {
			flush()
			prev = 0
			continue
		}
		if i > 0 && unicode.IsUpper(r) && prev != 0 && unicode.IsLower(prev) {
			flush()
		}
		buf.WriteRune(r)
		prev = r
	}
	flush()
	return segments
}

// redactString 对普通文本值与日志消息中的已知令牌模式执行稳定脱敏。
func redactString(s string) string {
	if s == "" {
		return s
	}
	out := querySecretPattern.ReplaceAllString(s, "${1}"+RedactedValue)
	out = inlineSecretKVPattern.ReplaceAllString(out, "${1}${2}${3}${4}"+RedactedValue)
	out = bearerOrBasicPattern.ReplaceAllString(out, "${1} "+RedactedValue)
	out = jwtPattern.ReplaceAllString(out, RedactedValue)
	return out
}
