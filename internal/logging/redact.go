package logging

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// RedactedValue 是敏感信息脱敏后的固定占位文本。
const RedactedValue = "[REDACTED]"

// maxRedactDepth 限制嵌套容器（map/slice/array/struct/pointer/LogValuer）最大递归深度，防止深层结构导致栈溢出。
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
	return redactAttrWithStack(a, forceRedact, depth, nil)
}

func redactAttrWithStack(a slog.Attr, forceRedact bool, depth int, activePtrs map[uintptr]struct{}) slog.Attr {
	if a.Equal(slog.Attr{}) {
		return a
	}
	if depth >= maxRedactDepth {
		return slog.String(a.Key, RedactedValue)
	}

	sensitive := forceRedact || isSensitiveKey(a.Key)
	if a.Value.Kind() == slog.KindLogValuer {
		// 先拦截顶层 typed nil LogValuer，避免 a.Value.Resolve() 调用 nil 接收者触发 panic 与栈追踪泄漏。
		if rv := reflect.ValueOf(a.Value.Any()); rv.Kind() == reflect.Pointer && rv.IsNil() {
			if sensitive {
				return slog.String(a.Key, RedactedValue)
			}
			return slog.Any(a.Key, nil)
		}
	}
	resolved := a.Value.Resolve()

	if resolved.Kind() == slog.KindGroup {
		groupAttrs := resolved.Group()
		out := make([]slog.Attr, len(groupAttrs))
		for i, child := range groupAttrs {
			out[i] = redactAttrWithStack(child, sensitive, depth+1, activePtrs)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}

	if sensitive {
		return slog.String(a.Key, RedactedValue)
	}

	return slog.Attr{Key: a.Key, Value: redactValueWithStack(resolved, depth, activePtrs)}
}

func redactValueWithStack(v slog.Value, depth int, activePtrs map[uintptr]struct{}) slog.Value {
	if depth >= maxRedactDepth {
		return slog.StringValue(RedactedValue)
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(redactString(v.String()))
	case slog.KindAny:
		raw := v.Any()
		if raw == nil {
			return v
		}
		return slog.AnyValue(redactGoValueWithStack(raw, depth, activePtrs))
	default:
		return v
	}
}

// redactGoValue 递归脱敏任意常见 Go 容器与值类型（含 []string、[]any、[]byte、error、slog.LogValuer、
// *url.URL/url.URL、fmt.Stringer、结构体、指针、数组、自定义字符串及自定义命名 map/slice 类型）。
// 所有容器均返回新副本，绝不原地修改调用方传入的 map、slice 或 *url.URL。
func redactGoValue(raw any, depth int) any {
	return redactGoValueWithStack(raw, depth, nil)
}

// redactGoValueWithStack 维护当前递归链路的指针祖先栈 activePtrs（进入登记、返回删除），
// 以区分真正的循环引用与非循环 DAG 共享节点，避免误将同一对象第二次出现替换为 RedactedValue。
func redactGoValueWithStack(raw any, depth int, activePtrs map[uintptr]struct{}) any {
	if raw == nil {
		return nil
	}
	if depth >= maxRedactDepth {
		return RedactedValue
	}

	// 纯非指针快路径置于 reflect.ValueOf 之前，减少常见标量与内置容器的反射开销。
	switch val := raw.(type) {
	case string:
		return redactString(val)
	case []byte:
		s := string(val)
		if redacted := redactString(s); redacted != s {
			return redacted
		}
		return val
	case time.Time, time.Duration:
		// 置于 fmt.Stringer 检查之前，保留 slog.JSONHandler 的 RFC3339 与原生时长格式。
		return raw
	case url.URL:
		return redactURL(&val)
	case []string:
		return redactStringSlice(val)
	case []any:
		return redactAnySlice(val, depth+1, activePtrs)
	case map[string]string:
		return redactStringMap(val)
	case map[string][]string:
		return redactStringSliceMap(val)
	case map[string]any:
		return redactAnyMap(val, depth+1, activePtrs)
	}

	rv := reflect.ValueOf(raw)
	if rv.Kind() == reflect.Pointer {
		// 必须在断言 slog.LogValuer/error/fmt.Stringer 之前拦截 typed nil 指针，防止 (*url.URL)(nil).String() 等 panic。
		if rv.IsNil() {
			return nil
		}
		// 零大小类型可能共享 runtime.zerobase 地址且不可能含字段构成环，仅对 Size() > 0 的指针判环。
		if rv.Type().Elem().Size() > 0 {
			addr := rv.Pointer()
			if activePtrs != nil {
				if _, seen := activePtrs[addr]; seen {
					return RedactedValue
				}
			} else {
				activePtrs = make(map[uintptr]struct{}, 4)
			}
			activePtrs[addr] = struct{}{}
			defer delete(activePtrs, addr)
		}
	}

	// 非 nil *time.Time 直接放行，避免被提升方法集命中的 fmt.Stringer 转为非 RFC3339 调试字符串。
	if _, ok := raw.(*time.Time); ok {
		return raw
	}

	// 优先展开嵌套在容器中的 slog.LogValuer，防止延迟求值对象绕过脱敏层。
	if lv, ok := raw.(slog.LogValuer); ok {
		return redactResolvedLogValue(lv.LogValue().Resolve(), depth+1, activePtrs)
	}
	if err, ok := raw.(error); ok {
		s := err.Error()
		redacted := redactString(s)
		if redacted != s {
			return redacted
		}
		// 仅顶层且未实现 json.Marshaler/encoding.TextMarshaler 的 error 保留原对象（兼容 slog 原生 error 语义）；
		// 容器内嵌 error（depth > 0）或自定义编组器须返回脱敏文本，防止 encoding/json 输出 "{}" 或直接序列化导出字段。
		if depth == 0 {
			if _, isJSON := raw.(json.Marshaler); !isJSON {
				if _, isText := raw.(encoding.TextMarshaler); !isText {
					return err
				}
			}
		}
		return redacted
	}
	// *url.URL 专有分支置于通用 fmt.Stringer 之前，先脱敏 userinfo 口令再走 redactString 处理查询参数。
	if u, ok := raw.(*url.URL); ok {
		return redactURL(u)
	}
	// 其余实现 fmt.Stringer 的类型统一输出脱敏后字符串，避免 JSONHandler 绕过 String() 直接序列化敏感导出字段。
	if s, ok := raw.(fmt.Stringer); ok {
		return redactString(s.String())
	}

	// 处理自定义命名类型与结构体/指针/定长数组。
	switch rv.Kind() {
	case reflect.String:
		return redactString(rv.String())
	case reflect.Pointer:
		return redactGoValueWithStack(rv.Elem().Interface(), depth+1, activePtrs)
	case reflect.Array:
		return redactArray(raw, rv, depth+1, activePtrs)
	case reflect.Struct:
		return redactStruct(rv, depth+1, activePtrs)
	case reflect.Map:
		if rv.IsNil() || rv.Type().Key().Kind() != reflect.String {
			return raw
		}
		return redactReflectStringMap(rv, depth+1, activePtrs)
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
				dst[i] = redactGoValueWithStack(rv.Index(i).Interface(), depth+1, activePtrs)
			}
			return dst
		}
	}

	return raw
}

// redactURL 复制并脱敏 *url.URL 的 userinfo 口令后再执行 redactString 处理查询参数，防止明文口令绕过。
func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	redacted := u.Redacted()
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			// 标准库 Redacted() 使用固定 "xxxxx" 占位且不改原对象；直接将 RedactedValue 传入 UserPassword 会被 URL 转义为 %5BREDACTED%5D。
			prefixEnd := -1
			if idx := strings.Index(redacted, "://"); idx >= 0 {
				prefixEnd = idx + 3
			} else if strings.HasPrefix(redacted, "//") {
				prefixEnd = 2
			}
			if prefixEnd >= 0 {
				rest := redacted[prefixEnd:]
				if at := strings.IndexByte(rest, '@'); at >= 0 {
					if colon := strings.LastIndexByte(rest[:at], ':'); colon >= 0 {
						redacted = redacted[:prefixEnd+colon+1] + RedactedValue + rest[at:]
					}
				}
			}
		}
	}
	return redactString(redacted)
}

func redactArray(raw any, rv reflect.Value, depth int, activePtrs map[uintptr]struct{}) any {
	elemType := rv.Type().Elem()
	if elemType.Kind() == reflect.Uint8 {
		buf := make([]byte, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			buf[i] = byte(rv.Index(i).Uint())
		}
		s := string(buf)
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
			dst[i] = redactGoValueWithStack(rv.Index(i).Interface(), depth, activePtrs)
		}
		return dst
	}
	return raw
}

func redactStruct(rv reflect.Value, depth int, activePtrs map[uintptr]struct{}) map[string]any {
	rt := rv.Type()
	dst := make(map[string]any, rt.NumField())
	redactStructFields(rv, dst, depth, activePtrs)
	return dst
}

func redactStructFields(rv reflect.Value, dst map[string]any, depth int, activePtrs map[uintptr]struct{}) {
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if !field.IsExported() {
			// 匿名嵌入未导出结构体时，其内部导出字段会被 encoding/json 提升序列化，需安全展开避免泄漏。
			if field.Anonymous && field.Type.Kind() == reflect.Struct {
				if depth >= maxRedactDepth {
					dst[field.Name] = RedactedValue
					continue
				}
				redactStructFields(rv.Field(i), dst, depth+1, activePtrs)
			}
			continue
		}
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		jsonKey, _, _ := strings.Cut(tag, ",")
		outKey := field.Name
		if jsonKey != "" {
			outKey = jsonKey
		}
		if isSensitiveKey(field.Name) || (jsonKey != "" && isSensitiveKey(jsonKey)) {
			dst[outKey] = RedactedValue
			continue
		}
		dst[outKey] = redactGoValueWithStack(rv.Field(i).Interface(), depth, activePtrs)
	}
}

func redactResolvedLogValue(v slog.Value, depth int, activePtrs map[uintptr]struct{}) any {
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
			// 严格透传 depth+1 与 activePtrs；redactAttrWithStack 已完成脱敏，非 Group 值直接取值避免重复递归脱敏。
			cleaned := redactAttrWithStack(a, false, depth+1, activePtrs)
			if cleaned.Value.Kind() == slog.KindGroup {
				dst[cleaned.Key] = groupValueToMap(cleaned.Value, depth+1)
			} else {
				dst[cleaned.Key] = cleaned.Value.Any()
			}
		}
		return dst
	case slog.KindAny:
		return redactGoValueWithStack(v.Any(), depth+1, activePtrs)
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

func redactAnySlice(src []any, depth int, activePtrs map[uintptr]struct{}) []any {
	if src == nil {
		return nil
	}
	dst := make([]any, len(src))
	for i, item := range src {
		dst[i] = redactGoValueWithStack(item, depth, activePtrs)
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

func redactAnyMap(src map[string]any, depth int, activePtrs map[uintptr]struct{}) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		if isSensitiveKey(k) {
			dst[k] = RedactedValue
			continue
		}
		dst[k] = redactGoValueWithStack(v, depth, activePtrs)
	}
	return dst
}

func redactReflectStringMap(rv reflect.Value, depth int, activePtrs map[uintptr]struct{}) any {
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
		dst[k] = redactGoValueWithStack(iter.Value().Interface(), depth, activePtrs)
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
// 先执行零假阴性特征字符短路：RedactedValue 不含任何触发特征字符，因此可基于原串一次性判定。
func redactString(s string) string {
	if s == "" {
		return s
	}
	hasEqual := strings.IndexByte(s, '=') >= 0
	hasColon := strings.IndexByte(s, ':') >= 0
	hasQuerySep := hasEqual && (strings.IndexByte(s, '?') >= 0 || strings.IndexByte(s, '&') >= 0)
	hasSpace := len(s) >= 7 && strings.IndexAny(s, " \t\n\r\f") >= 0
	hasJWTHint := len(s) >= 29 && strings.Contains(s, "eyJ") && strings.IndexByte(s, '.') >= 0

	if !hasEqual && !hasColon && !hasSpace && !hasJWTHint {
		return s
	}

	out := s
	if hasQuerySep {
		out = querySecretPattern.ReplaceAllString(out, "${1}"+RedactedValue)
	}
	if hasEqual || hasColon {
		out = inlineSecretKVPattern.ReplaceAllString(out, "${1}${2}${3}${4}"+RedactedValue)
	}
	// 用 b/B 而非 ASCII lowercase("basic") 过滤：Unicode SimpleFold 中 b/B 闭合互折叠，可避免漏掉含 ſ(U+017F) 的 (?i)basic。
	if hasSpace && strings.IndexAny(out, "bB") >= 0 {
		out = bearerOrBasicPattern.ReplaceAllString(out, "${1} "+RedactedValue)
	}
	if hasJWTHint {
		out = jwtPattern.ReplaceAllString(out, RedactedValue)
	}
	return out
}
