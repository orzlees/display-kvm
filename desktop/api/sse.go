package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	maxSSEClients       = 32
	sseClientBufferSize = 16
	sseThrottleCooldown = 25 * time.Millisecond
)

type sseEvent struct {
	name string
	data []byte
}

type sseClient struct {
	ch       chan sseEvent
	overflow atomic.Bool
	wake     chan struct{}
}

// BroadcastState 主动向 SSE 与宿主推送最新工作台状态快照（供启动就绪与窗口聚焦兜底同步）。
func (s *Server) BroadcastState() {
	s.Broadcast("desktop:state", s.workbenchSnapshot())
}

// Broadcast 将状态/语言/主题/热键变更推送至所有 SSE 订阅者与原生宿主事件总线。
func (s *Server) Broadcast(name string, payload any) {
	if s.host != nil {
		s.host.EmitEvent(name, payload)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("序列化桌面 SSE 广播负载失败", "event", name, "error", err)
		return
	}
	ev := sseEvent{name: name, data: encoded}
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.closed {
		return
	}
	dropped := 0
	for c := range s.clients {
		select {
		case c.ch <- ev:
		default:
			// 慢消费者队列已满时标记 overflow 并唤醒写循环，由写循环先排空旧帧再补推权威快照，避免尾帧丢失或旧帧倒灌。
			c.overflow.Store(true)
			select {
			case c.wake <- struct{}{}:
			default:
			}
			dropped++
		}
	}
	if dropped > 0 {
		slog.Debug("慢消费者 SSE 队列已满，已标记溢出等待回拉权威快照", "event", name, "dropped", dropped)
	}
}

func (s *Server) watchChanges() {
	svcChanges := s.service.Changes()
	langChanges := s.language.Changes()
	var (
		timer   *time.Timer
		timerCh <-chan time.Time
		cooling bool
		dirty   bool
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-svcChanges:
			if !cooling {
				// leading 帧 0ms 立即推送，随后进入 25ms 冷却窗口合并突发事件，尾帧在到期时补发一次。
				s.Broadcast("desktop:state", s.workbenchSnapshot())
				cooling = true
				timer = time.NewTimer(sseThrottleCooldown)
				timerCh = timer.C
			} else {
				dirty = true
			}
		case <-timerCh:
			timer = nil
			timerCh = nil
			if dirty {
				dirty = false
				s.Broadcast("desktop:state", s.workbenchSnapshot())
				timer = time.NewTimer(sseThrottleCooldown)
				timerCh = timer.C
			} else {
				cooling = false
			}
		case <-langChanges:
			s.Broadcast("desktop:language", s.catalog())
		}
	}
}

func drainSSEChannel(ch <-chan sseEvent) bool {
	for {
		select {
		case _, open := <-ch:
			if !open {
				return false
			}
		default:
			return true
		}
	}
}

func (s *Server) writeAuthoritativeSSESnapshot(ctx context.Context, w io.Writer, flusher http.Flusher) error {
	wb := s.workbenchSnapshot()
	// 溢出回拉直读内存外观字段，严禁在 SSE 写循环调用会触发磁盘 I/O 的 ensureLoaded。
	theme := wb.View.Appearance
	if theme == "" {
		theme = "system"
	}
	events := []struct {
		name    string
		payload any
	}{
		{name: "desktop:state", payload: wb},
		{name: "desktop:language", payload: s.catalog()},
		{name: "desktop:theme", payload: map[string]string{"theme": theme}},
		{name: "desktop:hotkeys", payload: s.currentHotkeyStatuses()},
		{name: "desktop:update", payload: s.updateSnapshotForSSE(ctx)},
		{name: "settings:history", payload: map[string]any{"action": "resync"}},
	}
	for _, ev := range events {
		data, err := json.Marshal(ev.payload)
		if err != nil {
			slog.Warn("序列化 SSE 溢出回拉快照失败", "event", ev.name, "error", err)
			continue
		}
		if err := writeSSEFrame(w, flusher, "event: %s\ndata: %s\n\n", ev.name, data); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) flushSSEOverflow(ctx context.Context, w io.Writer, flusher http.Flusher, c *sseClient) (closed bool, err error) {
	for c.overflow.Swap(false) {
		if !drainSSEChannel(c.ch) {
			return true, nil
		}
		if err := s.writeAuthoritativeSSESnapshot(ctx, w, flusher); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (s *Server) sseClientCount() int {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	return len(s.clients)
}

func writeSSEFrame(w io.Writer, flusher http.Flusher, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func logSSEWriteError(ctx context.Context, eventName string, err error) {
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		slog.Debug("SSE 订阅连接已随客户端断开终止写入", "event", eventName, "error", err)
		return
	}
	slog.Warn("SSE 推送写入失败，主动断开并清理订阅连接", "event", eventName, "error", err)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeInternal,
			message: "当前响应不支持 SSE 流式刷新",
		})
		return
	}
	c := &sseClient{
		ch:   make(chan sseEvent, sseClientBufferSize),
		wake: make(chan struct{}, 1),
	}
	s.sseMu.Lock()
	if s.closed {
		s.sseMu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "API 服务已关闭",
		})
		return
	}
	if len(s.clients) >= maxSSEClients {
		s.sseMu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeBackendUnavailable,
			message: "实时事件订阅连接数已达上限",
		})
		return
	}
	s.clients[c] = struct{}{}
	s.sseMu.Unlock()
	// 无论正常取消、服务关闭还是写帧出错，退出时统一摘除并关闭通道，杜绝订阅者泄漏。
	defer func() {
		s.sseMu.Lock()
		if _, exists := s.clients[c]; exists {
			delete(s.clients, c)
			close(c.ch)
		}
		s.sseMu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	ready, err := json.Marshal(map[string]any{
		"revision": s.workbenchSnapshot().View.Revision,
		"platform": runtime.GOOS,
	})
	if err != nil {
		slog.Warn("序列化 SSE ready 事件失败，断开订阅连接", "error", err)
		return
	}
	if err := writeSSEFrame(w, flusher, "event: ready\ndata: %s\n\n", ready); err != nil {
		logSSEWriteError(r.Context(), "ready", err)
		return
	}

	interval := s.sseHeartbeatInterval
	if interval <= 0 {
		interval = defaultSSEHeartbeatInterval
	}
	heartbeat := time.NewTicker(interval)
	defer heartbeat.Stop()
	for {
		if closed, err := s.flushSSEOverflow(r.Context(), w, flusher, c); closed {
			return
		} else if err != nil {
			logSSEWriteError(r.Context(), "resync", err)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		case <-c.wake:
			continue
		case <-heartbeat.C:
			if err := writeSSEFrame(w, flusher, ": ping\n\n"); err != nil {
				logSSEWriteError(r.Context(), "heartbeat", err)
				return
			}
		case ev, open := <-c.ch:
			if !open {
				return
			}
			// 写帧前复核 overflow，防止在消费通道瞬间队列已发生溢出而把旧帧倒灌至客户端。
			if c.overflow.Load() {
				continue
			}
			if err := writeSSEFrame(w, flusher, "event: %s\ndata: %s\n\n", ev.name, ev.data); err != nil {
				logSSEWriteError(r.Context(), ev.name, err)
				return
			}
		}
	}
}
