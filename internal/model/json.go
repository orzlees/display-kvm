package model

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
	structFieldsCache   sync.Map // map[reflect.Type]map[string]reflect.Type，构建后严格只读
)

// DecodeJSON供配置和消息复用严格的对象解码。重复键在不同语言中可能取首值或
// 末值，未知字段或大小写拼写误差可能掩盖错误；因此在产生任何业务动作前一并拒绝。
// 调用者必须先限制输入字节数；深度另限64，避免小体积深嵌套造成递归资源风险。
func DecodeJSON(data []byte, destination any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || !utf8.Valid(trimmed) {
		return fmt.Errorf("JSON必须为单个非null的UTF-8对象")
	}
	var targetType reflect.Type
	if destination != nil {
		targetType = reflect.TypeOf(destination)
	}
	scanner := json.NewDecoder(bytes.NewReader(trimmed))
	scanner.UseNumber()
	if err := scanJSONValue(scanner, 0, targetType); err != nil {
		return err
	}
	if _, err := scanner.Token(); err != io.EOF {
		return fmt.Errorf("JSON对象后存在额外内容")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination)
}

func scanJSONValue(decoder *json.Decoder, depth int, targetType reflect.Type) error {
	if depth > 64 {
		return fmt.Errorf("JSON嵌套深度超过64")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	unwrapped, skip := unwrapTypeForKeys(targetType)
	switch delimiter {
	case '{':
		var structFields map[string]reflect.Type
		var mapElemType reflect.Type
		if !skip && unwrapped != nil {
			switch unwrapped.Kind() {
			case reflect.Struct:
				structFields = exactStructFields(unwrapped)
			case reflect.Map:
				mapElemType = unwrapped.Elem()
			}
		}
		keys := make(map[string]bool)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok || keys[key] {
				return fmt.Errorf("JSON对象含重复或非法字段")
			}
			keys[key] = true
			var childType reflect.Type
			if structFields != nil {
				ft, exists := structFields[key]
				if !exists {
					return fmt.Errorf("JSON对象含未知或大小写不匹配的字段: %s", key)
				}
				childType = ft
			} else if mapElemType != nil {
				childType = mapElemType
			}
			if err := scanJSONValue(decoder, depth+1, childType); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return fmt.Errorf("JSON对象未正确结束")
		}
	case '[':
		var elemType reflect.Type
		if !skip && unwrapped != nil && (unwrapped.Kind() == reflect.Slice || unwrapped.Kind() == reflect.Array) {
			elemType = unwrapped.Elem()
		}
		for decoder.More() {
			if err := scanJSONValue(decoder, depth+1, elemType); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return fmt.Errorf("JSON数组未正确结束")
		}
	default:
		return fmt.Errorf("非法JSON结束符")
	}
	return nil
}

// hasCustomUnmarshaler同时检测值类型与指针类型：Go的encoding/json在字段为值类型时
// 仍会取地址调用指针接收者的UnmarshalJSON/UnmarshalText（例如time.Time、json.RawMessage）。
func hasCustomUnmarshaler(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) {
		return true
	}
	if t.Kind() != reflect.Pointer {
		ptr := reflect.PointerTo(t)
		if ptr.Implements(jsonUnmarshalerType) || ptr.Implements(textUnmarshalerType) {
			return true
		}
	}
	return false
}

func unwrapTypeForKeys(t reflect.Type) (reflect.Type, bool) {
	for t != nil {
		if hasCustomUnmarshaler(t) {
			return nil, true
		}
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
			continue
		}
		break
	}
	return t, false
}

type jsonFieldCandidate struct {
	depth  int
	tagged bool
	typ    reflect.Type
	ambig  bool
}

// exactStructFields按Go encoding/json的可见性与遮蔽规则收集结构体允许的精确大小写键名。
// 跳过未导出非匿名字段与json:"-"；通过strings.Cut剥离标签选项，保留json:"-,"的字面键名"-"；
// 无标签导出字段按原字段名精确匹配；匿名嵌入结构体按广度优先展开。
func exactStructFields(root reflect.Type) map[string]reflect.Type {
	if cached, ok := structFieldsCache.Load(root); ok {
		return cached.(map[string]reflect.Type)
	}
	type queueItem struct {
		typ   reflect.Type
		depth int
	}
	candidates := make(map[string]jsonFieldCandidate)
	visited := map[reflect.Type]bool{root: true}
	queue := []queueItem{{typ: root, depth: 0}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		for i := 0; i < cur.typ.NumField(); i++ {
			sf := cur.typ.Field(i)
			isUnexported := sf.PkgPath != ""
			ft := sf.Type
			if sf.Anonymous {
				if ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if isUnexported && ft.Kind() != reflect.Struct {
					continue
				}
			} else if isUnexported {
				continue
			}

			tag := sf.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if sf.Anonymous && name == "" && ft.Kind() == reflect.Struct && !hasCustomUnmarshaler(sf.Type) {
				if !visited[ft] {
					visited[ft] = true
					queue = append(queue, queueItem{typ: ft, depth: cur.depth + 1})
				}
				continue
			}
			tagged := name != ""
			fieldName := name
			if fieldName == "" {
				fieldName = sf.Name
			}
			existing, exists := candidates[fieldName]
			if !exists || cur.depth < existing.depth || (cur.depth == existing.depth && tagged && !existing.tagged) {
				candidates[fieldName] = jsonFieldCandidate{
					depth:  cur.depth,
					tagged: tagged,
					typ:    sf.Type,
				}
			} else if cur.depth == existing.depth && tagged == existing.tagged {
				// 同深度且同标签优先级冲突时与encoding/json dominantField一致，视为不可见字段。
				existing.ambig = true
				candidates[fieldName] = existing
			}
		}
	}

	fields := make(map[string]reflect.Type, len(candidates))
	for name, c := range candidates {
		if !c.ambig {
			fields[name] = c.typ
		}
	}
	actual, _ := structFieldsCache.LoadOrStore(root, fields)
	return actual.(map[string]reflect.Type)
}
