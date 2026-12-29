package model

import (
	"errors"
	"reflect"
	"testing"
)

func TestErrorCloneWithCauseNilReceiver(t *testing.T) {
	var nilErr *Error
	if got := nilErr.CloneWithCause(errors.New("cause"), false); got != nil {
		t.Fatalf("nil 接收者调用 CloneWithCause 必须返回 nil，实际=%#v", got)
	}
}

func TestErrorCloneWithCausePreservesFieldsAndImmutability(t *testing.T) {
	origCause := errors.New("orig-cause")
	nextCause := errors.New("next-cause")
	orig := NewError(CodeTransport, "transport failed", origCause)
	orig.Field = "display.input"
	orig.Retryable = true

	cloned := orig.CloneWithCause(nextCause, false)
	if cloned == nil || cloned == orig {
		t.Fatalf("CloneWithCause 必须返回独立新指针：orig=%p cloned=%p", orig, cloned)
	}
	if cloned.Code != orig.Code || cloned.Message != orig.Message || cloned.Field != orig.Field {
		t.Fatalf("CloneWithCause 丢失基础字段：orig=%#v cloned=%#v", orig, cloned)
	}
	if cloned.Retryable {
		t.Fatalf("CloneWithCause 未按参数更新 Retryable：cloned=%#v", cloned)
	}
	if !errors.Is(cloned, nextCause) || errors.Is(cloned, origCause) {
		t.Fatalf("CloneWithCause 未替换为新 cause：unwrap=%v", cloned.Unwrap())
	}
	if !orig.Retryable || !errors.Is(orig, origCause) {
		t.Fatalf("CloneWithCause 不得修改原错误对象：orig=%#v unwrap=%v", orig, orig.Unwrap())
	}
}

func TestErrorStructFieldCountSentinel(t *testing.T) {
	// 字段数哨兵：model.Error 新增字段（尤其是指针/切片/map 字段）时必须显式复核
	// CloneWithCause 的结构体值浅拷贝是否仍然安全，然后更新此期望值。
	const expectedFields = 5
	if got := reflect.TypeFor[Error]().NumField(); got != expectedFields {
		t.Fatalf("model.Error 字段数由 %d 变为 %d，请复核 CloneWithCause 浅拷贝语义并同步更新哨兵", expectedFields, got)
	}
}
