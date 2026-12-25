//go:build darwin && cgo

package darwin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestNativeDarwinCapabilitiesAndRunCyclesSmoke(t *testing.T) {
	s := New()

	// 连续两次探测Capabilities，确保临时订阅创建与注销幂等且不依赖特定外设。
	for i := range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		caps, err := s.Capabilities(ctx)
		cancel()
		if err != nil {
			t.Fatalf("第%d次Capabilities探测失败: %v", i+1, err)
		}
		if len(caps) != 6 {
			t.Fatalf("第%d次Capabilities数量异常: %d", i+1, len(caps))
		}
		for _, cap := range caps {
			if err := cap.Validate(); err != nil {
				t.Fatalf("第%d次能力项校验失败: %+v %v", i+1, cap, err)
			}
		}
	}

	// 两轮短Run启停循环，覆盖CFRunLoopSource/IONotificationPort/IORegisterForSystemPower与单调棘轮生命周期。
	var prevObservedAt time.Time
	for round := range 2 {
		out := make(chan model.Event, 16)
		runCtx, cancelRun := context.WithCancel(context.Background())
		s.mu.Lock()
		started := s.changed
		s.mu.Unlock()
		done := make(chan error, 1)
		go func() { done <- s.Run(runCtx, out) }()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			cancelRun()
			t.Fatalf("第%d轮Run未在超时内启动", round+1)
		}

		snapCtx, cancelSnap := context.WithTimeout(context.Background(), 5*time.Second)
		baseline, err := s.Snapshot(snapCtx)
		cancelSnap()
		if err != nil {
			cancelRun()
			runErr := <-done
			t.Fatalf("第%d轮Snapshot失败: %v (Run: %v)", round+1, err, runErr)
		}
		if baseline.ObservedAt.IsZero() {
			cancelRun()
			<-done
			t.Fatalf("第%d轮基线缺少观测时间: %+v", round+1, baseline)
		}
		if baseline.SessionPresent != nil {
			cancelRun()
			<-done
			t.Fatalf("第%d轮SessionPresent应保持未知(nil): %+v", round+1, baseline)
		}
		if !prevObservedAt.IsZero() && !baseline.ObservedAt.After(prevObservedAt) {
			cancelRun()
			<-done
			t.Fatalf("第%d轮基线时间未严格推进: prev=%v cur=%v", round+1, prevObservedAt, baseline.ObservedAt)
		}
		prevObservedAt = baseline.ObservedAt

		// 短暂等待使dk_poll至少完成一轮50ms CFRunLoopRunInMode。
		select {
		case runErr := <-done:
			cancelRun()
			t.Fatalf("第%d轮Run在短轮询期间提前退出: %v", round+1, runErr)
		case <-time.After(80 * time.Millisecond):
		}

		cancelRun()
		select {
		case runErr := <-done:
			if !errors.Is(runErr, context.Canceled) {
				t.Fatalf("第%d轮Run取消后未返回Canceled: %v", round+1, runErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("第%d轮Run取消后超时未退出", round+1)
		}

		if _, err := s.Snapshot(context.Background()); !errors.Is(err, context.Canceled) {
			t.Fatalf("第%d轮Run结束后Snapshot未返回Canceled: %v", round+1, err)
		}
	}
}
