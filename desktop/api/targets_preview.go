package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func (m *targetsModule) hasActivePreviewLocked() bool {
	return m.previewPending || m.previewUnknown ||
		(m.preview != nil && (m.preview.State == "queued" || m.preview.State == "running"))
}

// hasActivePreview 采用双路径判定活动预览：
// 内存无活跃/未知预览时零 IPC/零 Reconnect 快返 false；
// 活跃或未知且非发包在途（!pending）时，不限制 Connected，只要服务空闲且取得 previewMu 即锁外对账一次再判，
// 防止跨页换代或断连超时后旧内存态永久死锁保存接口。
func (m *targetsModule) hasActivePreview(ctx context.Context) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	if !m.hasActivePreviewLocked() {
		m.mu.Unlock()
		return false
	}
	pending := m.previewPending
	seq := m.previewSeq
	sid := m.previewID
	gen := m.previewGeneration
	svc := m.service
	m.mu.Unlock()

	if !pending && svc != nil && !svc.Snapshot().Busy && m.previewMu.TryLock() {
		m.pollPreviewStatus(ctx, seq, sid, gen)
		m.previewMu.Unlock()
	}

	m.mu.Lock()
	active := m.hasActivePreviewLocked()
	m.mu.Unlock()
	return active
}

func (m *targetsModule) previewViewLocked() targetPreviewView {
	pv := targetPreviewView{
		SessionID: m.previewID,
		Unknown:   m.previewUnknown,
		Pending:   m.previewPending,
		Error:     m.previewError,
	}
	if m.preview != nil {
		cloned := m.preview.Clone()
		pv.Status = &cloned
		pv.Active = cloned.State == "queued" || cloned.State == "running"
	}
	return pv
}

func (s *Server) handleTargetsPreviewStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID model.TargetID `json:"target_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	if m.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	// 入口预对账放在 opMu.TryLock() 之前经 previewMu.TryLock() 执行，严守 opMu 与 previewMu 零嵌套。
	m.mu.Lock()
	shouldPrePoll := !m.previewPending && (m.previewUnknown || !m.previewChecked || (m.preview != nil && (m.preview.State == "queued" || m.preview.State == "running")))
	preSeq := m.previewSeq
	preSID := m.previewID
	preGen := m.previewGeneration
	m.mu.Unlock()
	if shouldPrePoll && !m.service.Snapshot().Busy && m.previewMu.TryLock() {
		m.pollPreviewStatus(r.Context(), preSeq, preSID, preGen)
		m.previewMu.Unlock()
	}

	if !s.tryLockTargetsOp(w) {
		return
	}
	postPollNeeded := false
	var postSeq uint64
	var postSID string
	var postGen model.RuntimeGeneration
	func() {
		defer m.opMu.Unlock()

		m.mu.Lock()
		// 获 opMu 后复核内存态：上一次预览尚在运行或结果未知时只返回状态视图，绝不重复发起第二次切换预览。
		if m.hasActivePreviewLocked() {
			view := m.viewLocked()
			m.mu.Unlock()
			s.writeJSON(w, http.StatusOK, view)
			return
		}
		if m.dirtyLocked() {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "5 秒安全预览仅支持已保存的目标，请先保存当前草稿"})
			return
		}
		m.mu.Unlock()

		snapshot, err := m.service.ManagementSnapshot(r.Context())
		if err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		var displays []model.DisplayID
		for _, target := range cfg.Targets {
			if target.ID == req.TargetID {
				for _, in := range target.Inputs {
					displays = append(displays, in.DisplayID)
				}
				break
			}
		}
		if len(displays) == 0 {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "target_id", message: "所选目标尚未保存或没有已映射的显示器"})
			return
		}
		reqID, err := coreclient.NewCommitID(snapshot.Generation)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
		data, err := json.Marshal(model.ManagementPreviewStartData{
			Request: model.SwitchRequest{
				ID:         reqID,
				TargetID:   req.TargetID,
				DisplayIDs: displays,
			},
		})
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}

		m.mu.Lock()
		m.previewSeq++
		startSeq := m.previewSeq
		m.previewID, m.preview, m.previewError = "", nil, nil
		m.previewGeneration, m.previewPending, m.previewUnknown = snapshot.Generation, true, true
		m.mu.Unlock()

		response, err := m.service.Management(r.Context(), model.ManagementRequest{
			Action:             model.ManagementPreviewStart,
			ExpectedGeneration: snapshot.Generation,
			Data:               data,
		})

		m.mu.Lock()
		// m.previewPending 严格仅表示当前 ManagementPreviewStart RPC 正在发包执行中；返回即先无条件清零。
		m.previewPending = false
		if err != nil {
			if !isAmbiguousTransportErr(err) {
				m.previewUnknown = false
				if !errors.Is(err, app.ErrBusy) {
					m.previewError = presentation.DiagnosticFromError(err)
				}
				m.mu.Unlock()
				s.writeError(w, 0, err)
				return
			}
			m.previewError = presentation.DiagnosticFromError(err)
			postPollNeeded = true
			postSeq = startSeq
			postSID = m.previewID
			postGen = m.previewGeneration
			m.mu.Unlock()
			return
		}
		if acceptErr := m.acceptPreviewLocked(response); acceptErr != nil {
			m.previewError = presentation.DiagnosticFromError(acceptErr)
			postPollNeeded = true
			postSeq = startSeq
			postSID = m.previewID
			postGen = m.previewGeneration
			m.mu.Unlock()
			return
		}
		view := m.viewLocked()
		m.mu.Unlock()
		s.writeJSON(w, http.StatusOK, view)
	}()

	if postPollNeeded {
		// 错误或畸形回执后的补查严格在释放 opMu 之后经 previewMu.TryLock() 执行。
		if !m.service.Snapshot().Busy && m.previewMu.TryLock() {
			m.pollPreviewStatus(r.Context(), postSeq, postSID, postGen)
			m.previewMu.Unlock()
		}
		m.mu.Lock()
		view := m.viewLocked()
		m.mu.Unlock()
		s.writeJSON(w, http.StatusOK, view)
	}
}

func (s *Server) handleTargetsPreviewStatus(w http.ResponseWriter, r *http.Request) {
	m := s.targets
	explicitQuery := false
	reqSID := r.URL.Query().Get("session_id")
	if reqSID != "" && !model.ValidID(reqSID) {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "session_id", message: "预览会话编号无效"})
		return
	}
	m.mu.Lock()
	if reqSID != "" {
		explicitQuery = true
		if reqSID != m.previewID {
			m.previewSeq++
			m.previewID = reqSID
			m.preview = nil
			m.previewGeneration = ""
			m.previewError = nil
			m.previewChecked = false
		}
	}
	active := m.preview != nil && (m.preview.State == "queued" || m.preview.State == "running")
	// 排除已达 completed/failed/cancelled 终态的常规轮询，防止后台清理过期会话后覆盖健康终态。
	needPoll := explicitQuery || m.previewPending || m.previewUnknown || !m.previewChecked || active || (m.previewID != "" && m.preview == nil)
	startSeq := m.previewSeq
	sid := m.previewID
	gen := m.previewGeneration
	svc := m.service
	m.mu.Unlock()

	if needPoll && svc != nil && !svc.Snapshot().Busy && m.previewMu.TryLock() {
		m.pollPreviewStatus(r.Context(), startSeq, sid, gen)
		m.previewMu.Unlock()
	}

	m.mu.Lock()
	view := m.previewViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, view)
}

// pollPreviewStatus 在调用方已持有 m.previewMu 且未持有 m.mu/m.opMu 的前提下锁外查询预览状态。
// 所有状态写回均以 m.previewSeq == startSeq 守卫，防止旧轮询覆盖新启动的预览会话。
func (m *targetsModule) pollPreviewStatus(ctx context.Context, startSeq uint64, sid string, gen model.RuntimeGeneration) {
	if m.service == nil {
		m.mu.Lock()
		if m.previewSeq == startSeq {
			m.previewUnknown = true
			m.previewError = presentation.DiagnosticFromError(model.NewError(model.CodeDaemonUnavailable, "共享后台服务不可用", nil))
		}
		m.mu.Unlock()
		return
	}
	if !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(ctx); err != nil {
			if errors.Is(err, app.ErrBusy) {
				return
			}
			m.mu.Lock()
			if m.previewSeq == startSeq {
				m.previewError = presentation.DiagnosticFromError(err)
			}
			m.mu.Unlock()
			return
		}
	}
	if gen != "" {
		if liveGen := m.service.ManagementGeneration(); liveGen != "" && liveGen != gen {
			m.mu.Lock()
			if m.previewSeq == startSeq {
				m.resetPreviewLocked()
			}
			m.mu.Unlock()
			return
		}
	}
	if gen == "" {
		snapshot, err := m.service.ManagementSnapshot(ctx)
		if err != nil {
			if errors.Is(err, app.ErrBusy) {
				return
			}
			m.mu.Lock()
			if m.previewSeq == startSeq {
				m.previewError = presentation.DiagnosticFromError(err)
			}
			m.mu.Unlock()
			return
		}
		gen = snapshot.Generation
		m.mu.Lock()
		if m.previewSeq != startSeq {
			m.mu.Unlock()
			return
		}
		m.previewGeneration = gen
		m.mu.Unlock()
	}
	response, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementPreviewStatus,
		ExpectedGeneration: gen,
		SessionID:          sid,
	})
	if err != nil {
		if errors.Is(err, app.ErrBusy) {
			return
		}
		if !isAmbiguousTransportErr(err) {
			if snap, snapErr := m.service.ManagementSnapshot(ctx); snapErr == nil {
				if gen != "" && snap.Generation != "" && snap.Generation != gen {
					m.mu.Lock()
					if m.previewSeq == startSeq {
						m.resetPreviewLocked()
					}
					m.mu.Unlock()
					return
				}
			} else if errors.Is(snapErr, app.ErrBusy) {
				return
			}
			if model.CodeOf(err) == model.CodeNotFound && sid != "" {
				m.mu.Lock()
				if m.previewSeq == startSeq {
					m.previewID = ""
					m.preview = nil
					m.previewError = nil
					m.previewPending = false
					m.previewUnknown = false
					m.previewChecked = true
				}
				m.mu.Unlock()
				return
			}
		}
		m.mu.Lock()
		if m.previewSeq == startSeq {
			m.previewError = presentation.DiagnosticFromError(err)
			if isAmbiguousTransportErr(err) {
				m.previewUnknown = true
			}
		}
		m.mu.Unlock()
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.previewSeq != startSeq {
		return
	}
	if gen != "" && response.Generation != "" && response.Generation != gen {
		m.resetPreviewLocked()
		return
	}
	if response.Session == nil && response.Generation == gen {
		m.previewID = ""
		m.preview = nil
		m.previewError = nil
		m.previewPending = false
		m.previewUnknown = false
		m.previewChecked = true
		return
	}
	if err := m.acceptPreviewLocked(response); err != nil {
		m.previewError = presentation.DiagnosticFromError(err)
		m.previewUnknown = true
	}
}

func (m *targetsModule) acceptPreviewLocked(response model.ManagementResponse) error {
	if response.Session == nil || response.Session.Kind != "input_preview" ||
		response.Session.Generation != m.previewGeneration || response.Generation != m.previewGeneration ||
		!model.ValidID(response.Session.ID) || (m.previewID != "" && response.Session.ID != m.previewID) {
		return model.NewError(model.CodeInvalidRequest, "后台预览会话回执无效", nil)
	}
	m.previewID = response.Session.ID
	var status model.InputPreviewStatus
	if err := json.Unmarshal(response.Data, &status); err != nil || !validInputPreviewStatus(status) {
		return model.NewError(model.CodeInvalidRequest, "后台预览状态负载无效", err)
	}
	m.preview, m.previewError = &status, nil
	m.previewPending, m.previewUnknown, m.previewChecked = false, false, true
	return nil
}

func validInputPreviewStatus(s model.InputPreviewStatus) bool {
	switch s.State {
	case "queued", "running", "completed", "failed", "cancelled":
	default:
		return false
	}
	switch s.Phase {
	case "queued", "pre_read", "switching", "holding", "restoring", "finished":
	default:
		return false
	}
	if !model.ValidID(string(s.TargetID)) {
		return false
	}
	for _, row := range s.Displays {
		if !model.ValidID(string(row.DisplayID)) {
			return false
		}
		switch row.SwitchStatus {
		case "pending", "skipped", "verified", "unknown", "failed":
		default:
			return false
		}
		switch row.RestoreStatus {
		case "pending", "not_needed", "restored", "unknown", "failed", "conflict":
		default:
			return false
		}
	}
	return true
}
