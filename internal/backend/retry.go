package backend

import (
	"github.com/orzlee/displayKvm/internal/model"
)

const maxWithoutRetryDepth = 32

type nonRetryableWrapper struct {
	msg string
	err error
}

func (w nonRetryableWrapper) Error() string { return w.msg }
func (w nonRetryableWrapper) Unwrap() error { return w.err }

type nonRetryableMultiWrapper struct {
	msg  string
	errs []error
}

func (w nonRetryableMultiWrapper) Error() string   { return w.msg }
func (w nonRetryableMultiWrapper) Unwrap() []error { return w.errs }

// WithoutRetry 对错误树执行后序全树无短路变换，将所有 *model.Error 节点的 Retryable 置为 false。
// 变换全程不原地修改任何既有错误指针，保留外层文案、Field 与 errors.Is/As 错误链，
// 并以 maxWithoutRetryDepth=32 防止异常自环导致栈溢出。
func WithoutRetry(err error) error {
	next, _ := withoutRetryDepth(err, 0)
	return next
}

func withoutRetryDepth(err error, depth int) (error, bool) {
	if err == nil || depth >= maxWithoutRetryDepth {
		return err, false
	}

	if classified, ok := err.(*model.Error); ok {
		if classified == nil {
			return nil, false
		}
		nextCause, causeChanged := withoutRetryDepth(classified.Unwrap(), depth+1)
		if !classified.Retryable && !causeChanged {
			return classified, false
		}
		return classified.CloneWithCause(nextCause, false), true
	}

	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		subs := multi.Unwrap()
		next := make([]error, 0, len(subs))
		changed := false
		for _, sub := range subs {
			nextSub, subChanged := withoutRetryDepth(sub, depth+1)
			if subChanged {
				changed = true
			}
			if nextSub != nil {
				next = append(next, nextSub)
			}
		}
		if !changed {
			return err, false
		}
		return nonRetryableMultiWrapper{msg: err.Error(), errs: next}, true
	}

	if single, ok := err.(interface{ Unwrap() error }); ok {
		inner := single.Unwrap()
		if inner == nil {
			return err, false
		}
		nextInner, innerChanged := withoutRetryDepth(inner, depth+1)
		if !innerChanged {
			return err, false
		}
		return nonRetryableWrapper{msg: err.Error(), err: nextInner}, true
	}

	return err, false
}
