package backend

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func assertNoRetryableInTree(t *testing.T, err error) {
	t.Helper()
	walkErrorTree(err, 0, func(node error) {
		if mErr, ok := node.(*model.Error); ok && mErr != nil && mErr.Retryable {
			t.Fatalf("错误树仍残留 Retryable=true 的 *model.Error 节点：%#v", mErr)
		}
	})
}

func walkErrorTree(err error, depth int, visit func(error)) {
	if err == nil || depth > maxWithoutRetryDepth+4 {
		return
	}
	visit(err)
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, sub := range multi.Unwrap() {
			walkErrorTree(sub, depth+1, visit)
		}
		return
	}
	if single, ok := err.(interface{ Unwrap() error }); ok {
		walkErrorTree(single.Unwrap(), depth+1, visit)
	}
}

func TestWithoutRetryNilAndNonRetryable(t *testing.T) {
	if got := WithoutRetry(nil); got != nil {
		t.Fatalf("WithoutRetry(nil) 应返回 nil，实际=%v", got)
	}
	plain := errors.New("plain error")
	if got := WithoutRetry(plain); got != plain {
		t.Fatalf("普通非重试错误应原样返回：got=%v want=%v", got, plain)
	}
	nonRetry := model.NewError(model.CodeNotFound, "not found", plain)
	if got := WithoutRetry(nonRetry); got != nonRetry {
		t.Fatalf("已非重试且子链无变更的 *model.Error 应原样返回")
	}
	var typedNil *model.Error
	if got := WithoutRetry(typedNil); got != nil {
		t.Fatalf("typed nil *model.Error 应安全返回 nil，实际=%#v", got)
	}
}

func TestWithoutRetryJoinedNonRetryableThenRetryable(t *testing.T) {
	cause1 := errors.New("first-cause")
	cause2 := errors.New("second-cause")
	first := model.NewError(model.CodeNotFound, "first non-retryable", cause1)
	second := model.NewError(model.CodeTransport, "second retryable", cause2)
	second.Field = "bus.i2c"
	second.Retryable = true

	joined := errors.Join(first, second)
	got := WithoutRetry(joined)

	assertNoRetryableInTree(t, got)
	if !second.Retryable {
		t.Fatal("WithoutRetry 不得原地修改原 *model.Error 指针")
	}
	if !errors.Is(got, cause1) || !errors.Is(got, cause2) {
		t.Fatalf("WithoutRetry 丢失多错原因链：%v", got)
	}
	var collected []*model.Error
	walkErrorTree(got, 0, func(node error) {
		if mErr, ok := node.(*model.Error); ok && mErr != nil {
			collected = append(collected, mErr)
		}
	})
	if len(collected) != 2 || collected[1].Field != "bus.i2c" || collected[1] == second {
		t.Fatalf("第二分支应被克隆并保留 Field，实际=%#v", collected)
	}
}

func TestWithoutRetrySingleWrapPreservesOuterMessage(t *testing.T) {
	rootCause := errors.New("ddc timeout")
	inner := model.NewError(model.CodeTransport, "transient read", rootCause)
	inner.Field = "vcp.60"
	inner.Retryable = true

	wrapped := fmt.Errorf("wrap outer context: %w", inner)
	got := WithoutRetry(wrapped)

	assertNoRetryableInTree(t, got)
	if !inner.Retryable {
		t.Fatal("WithoutRetry 不得修改内层原错误指针")
	}
	if !strings.Contains(got.Error(), "wrap outer context:") {
		t.Fatalf("单链包装必须保留外层文案，实际=%q", got.Error())
	}
	var classified *model.Error
	if !errors.As(got, &classified) || classified == inner || classified.Retryable || classified.Field != "vcp.60" {
		t.Fatalf("单链包装提取 *model.Error 异常：got=%#v", classified)
	}
	if !errors.Is(got, rootCause) {
		t.Fatalf("单链包装丢失底层 cause 链：%v", got)
	}
}

func TestWithoutRetryDoubleNestedModelErrorAndNestedJoin(t *testing.T) {
	root1 := errors.New("root-1")
	root2 := errors.New("root-2")
	inner := model.NewError(model.CodeTransport, "inner retryable", root1)
	inner.Retryable = true
	outer := model.NewError(model.CodeIO, "outer non-retryable", inner)
	outer.Field = "outer.field"
	outer.Retryable = false

	sibling := model.NewError(model.CodeTransport, "sibling retryable", root2)
	sibling.Retryable = true

	tree := errors.Join(fmt.Errorf("branch-a: %w", outer), sibling)
	got := WithoutRetry(tree)

	assertNoRetryableInTree(t, got)
	if !inner.Retryable || !sibling.Retryable {
		t.Fatal("原错误树节点不得被原地修改")
	}
	if !errors.Is(got, root1) || !errors.Is(got, root2) {
		t.Fatalf("嵌套树丢失根因：%v", got)
	}
	var foundOuter *model.Error
	if !errors.As(got, &foundOuter) || foundOuter == outer || foundOuter.Field != "outer.field" {
		t.Fatalf("外层 *model.Error 应因内层变更被克隆并保留 Field：got=%#v", foundOuter)
	}
	var foundInner *model.Error
	if !errors.As(foundOuter.Unwrap(), &foundInner) || foundInner == inner || foundInner.Retryable {
		t.Fatalf("双层嵌套内层 *model.Error 未清零 Retryable：got=%#v", foundInner)
	}
}

type cyclicError struct {
	next error
}

func (c *cyclicError) Error() string { return "cyclic" }
func (c *cyclicError) Unwrap() error { return c.next }

func TestWithoutRetryDepthLimitAndCycleSafety(t *testing.T) {
	// 自环错误必须在 maxWithoutRetryDepth 内安全终止且不发生栈溢出。
	cycle := &cyclicError{}
	cycle.next = cycle
	if got := WithoutRetry(cycle); got == nil {
		t.Fatal("自环错误返回不应为 nil")
	}

	// 超过深度上限（>32）的深包装链应安全终止；位于上限内的节点仍正常清零。
	within := model.NewError(model.CodeTransport, "within", nil)
	within.Retryable = true
	var err error = within
	for i := 0; i < maxWithoutRetryDepth-1; i++ {
		err = fmt.Errorf("lvl-%d: %w", i, err)
	}
	assertNoRetryableInTree(t, WithoutRetry(err))

	tooDeep := model.NewError(model.CodeTransport, "too-deep", nil)
	tooDeep.Retryable = true
	deepChain := error(tooDeep)
	for i := 0; i < maxWithoutRetryDepth+5; i++ {
		deepChain = fmt.Errorf("deep-%d: %w", i, deepChain)
	}
	if got := WithoutRetry(deepChain); got == nil {
		t.Fatal("超深错误链应安全返回非 nil")
	}
}
