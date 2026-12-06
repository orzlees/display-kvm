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
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

type sseEvent struct {
	name string
	data []byte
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
	for ch := range s.clients {
		select {
		case ch <- ev:
		default:
			// 慢消费者丢弃单帧中间事件，避免阻塞桌面主状态流；前端收到后续通知会读取完整快照。
			dropped++
		}
	}
	if dropped > 0 {
		slog.Debug("慢消费者 SSE 队列已满，已丢弃中间事件帧", "event", name, "dropped", dropped)
	}
}

func (s *Server) watchChanges() {
	svcChanges := s.service.Changes()
	langChanges := s.language.Changes()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-svcChanges:
			s.Broadcast("desktop:state", s.workbenchSnapshot())
		case <-langChanges:
			s.Broadcast("desktop:language", s.catalog())
		}
	}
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
	ch := make(chan sseEvent, 16)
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
	s.clients[ch] = struct{}{}
	s.sseMu.Unlock()
	// 无论正常取消、服务关闭还是写帧出错，退出时统一摘除并关闭通道，杜绝订阅者泄漏。
	defer func() {
		s.sseMu.Lock()
		if _, exists := s.clients[ch]; exists {
			delete(s.clients, ch)
			close(ch)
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
		select {
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		case <-heartbeat.C:
			if err := writeSSEFrame(w, flusher, ": ping\n\n"); err != nil {
				logSSEWriteError(r.Context(), "heartbeat", err)
				return
			}
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := writeSSEFrame(w, flusher, "event: %s\ndata: %s\n\n", ev.name, ev.data); err != nil {
				logSSEWriteError(r.Context(), ev.name, err)
				return
			}
		}
	}
}
