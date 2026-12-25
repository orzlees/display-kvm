package automation

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func decisionFromSnapshot(ruleID string, action model.SwitchRequest, scope []model.DisplayID, event *model.Event, reason string) Decision {
	decision := Decision{
		RuleID:     ruleID,
		Reason:     reason,
		Request:    cloneRequest(action),
		DisplayIDs: append([]model.DisplayID(nil), scope...),
	}
	if event != nil {
		decision.EventID = event.ID
	}
	return decision
}

func (e *Engine) decision(ruleID string, event *model.Event, reason string) Decision {
	idx, ok := e.ruleIndex[ruleID]
	if !ok {
		return decisionFromSnapshot(ruleID, model.SwitchRequest{}, nil, event, reason)
	}
	return decisionFromSnapshot(ruleID, e.rules[idx].Action, e.scopes[ruleID], event, reason)
}

func (e *Engine) recordCandidate(pending candidate, reason string, request model.SwitchRequest, result *model.SwitchResult, err error) {
	decision := e.decision(pending.ruleID, pending.event, reason)
	if request.ID != "" {
		decision.Request = cloneRequest(request)
	}
	e.addRecord(Record{
		Trigger:  pending.trigger,
		Event:    pending.event,
		Decision: decision,
		Result:   result,
		Error:    operationError(err, "自动化动作失败"),
	})
}

func (e *Engine) recordJob(job switchJob, reason string, result *model.SwitchResult, err error) {
	action := job.action
	if job.request.ID != "" {
		action = job.request
	}
	decision := decisionFromSnapshot(job.ruleID, action, job.scope, job.candidate.event, reason)
	e.addRecord(Record{
		Trigger:  job.candidate.trigger,
		Event:    job.candidate.event,
		Decision: decision,
		Result:   result,
		Error:    operationError(err, "自动化动作失败"),
	})
}

func operationError(err error, message string) *model.Error {
	if err == nil {
		return nil
	}
	detail := message
	var classified *model.Error
	// 仅拼接通过 Validate() 的公开 *model.Error.Message；普通错误仍只输出固定文案防泄密。
	if errors.As(err, &classified) && classified != nil && classified.Validate() == nil {
		detail = message + ": " + strings.TrimSpace(classified.Message)
	}
	return model.NewError(model.CodeOf(err), detail, err)
}

func (e *Engine) addRecord(record Record) {
	record.At = e.clock.Now()
	record = cloneRecord(record)
	if e.records == nil {
		e.records = make([]Record, recordLimit)
	}
	if e.recordLen == recordLimit {
		// 显式清零淘汰位释放指针引用，避免环形槽长期滞留旧证据对象。
		e.records[e.recordHead] = Record{}
		e.records[e.recordHead] = record
		e.recordHead = (e.recordHead + 1) % recordLimit
		return
	}
	idx := (e.recordHead + e.recordLen) % recordLimit
	e.records[idx] = record
	e.recordLen++
}

// adjudicate 由真实分发和只读预览共用，只输出判定、不改变任何候选。
// 即使高优先级正在冷却或防抖，也保留本轮声明，禁止旁落到低优先级相反动作。
func (e *Engine) adjudicate(pendingByRule map[string]candidate, state usbState, now time.Time) []adjudication {
	claimed := make(map[model.DisplayID]bool)
	var results []adjudication
	for _, rule := range e.rules {
		pending, exists := pendingByRule[rule.ID]
		if !exists {
			continue
		}
		if !candidateValid(state, rule, pending.event) {
			results = append(results, adjudication{pending, "state_changed"})
			continue
		}
		conflict := false
		for _, id := range e.scopes[rule.ID] {
			conflict = conflict || claimed[id]
		}
		if conflict {
			results = append(results, adjudication{pending, "conflict"})
			continue
		}
		for _, id := range e.scopes[rule.ID] {
			claimed[id] = true
		}
		// 先判 pending.wait 再判 blocked，防止防抖未结束时被冷却或 in_flight 提前丢弃或错报。
		reason := "ready"
		if pending.wait.remaining(now) > 0 {
			reason = "pending"
		} else if blocked := e.blocked(rule.ID, now); blocked != "" {
			reason = blocked
		}
		results = append(results, adjudication{pending, reason})
	}
	return results
}

func (e *Engine) ready(now time.Time) ([]switchJob, time.Duration) {
	var jobs []switchJob
	next := time.Duration(-1)
	for _, result := range e.adjudicate(e.pending, e.state, now) {
		pending, reason := result.candidate, result.reason
		ruleID := pending.ruleID
		if reason == "pending" {
			if remaining := pending.wait.remaining(now); next < 0 || remaining < next {
				next = remaining
			}
			continue
		}
		idx, exists := e.ruleIndex[ruleID]
		if !exists {
			delete(e.pending, ruleID)
			continue
		}
		rule := e.rules[idx]
		if (reason == "in_flight" || reason == "cooldown") && rule.When.USBPresent != nil {
			// 状态规则阻塞期保留候选：in_flight 依赖 <-completed 唤醒（禁设 0ms 定时），
			// cooldown 仅对正剩余时长取跨规则最小值设定时。
			if reason == "cooldown" {
				if rem := e.cooldownRemaining(ruleID, now); rem > 0 && (next < 0 || rem < next) {
					next = rem
				}
			}
			if pending.lastBlocked != reason {
				pending.lastBlocked = reason
				e.pending[ruleID] = pending
				slog.Debug("自动化规则裁决暂被阻塞，保留状态候选",
					"rule_id", ruleID,
					"reason", reason,
					"trigger", pending.trigger,
				)
				e.recordCandidate(pending, reason, model.SwitchRequest{}, nil, nil)
			}
			continue
		}
		delete(e.pending, ruleID)
		if reason != "ready" {
			slog.Debug("自动化规则裁决未触发",
				"rule_id", ruleID,
				"reason", reason,
				"trigger", pending.trigger,
			)
			e.recordCandidate(pending, reason, model.SwitchRequest{}, nil, nil)
			continue
		}
		var randomID [16]byte
		if _, err := rand.Read(randomID[:]); err != nil {
			slog.Error("生成自动化切屏请求ID失败", "rule_id", ruleID, "error", err)
			e.recordCandidate(pending, "rejected", model.SwitchRequest{}, nil, model.NewError(model.CodeInternal, "生成自动化请求ID失败", err))
			continue
		}
		scope := append([]model.DisplayID(nil), e.scopes[ruleID]...)
		action := cloneRequest(rule.Action)
		request := cloneRequest(rule.Action)
		request.ID = model.RequestID("automation-" + hex.EncodeToString(randomID[:]))
		until := localDelay{now, time.Duration(rule.CooldownMillis) * time.Millisecond}
		e.ruleUntil[ruleID], e.inFlight[ruleID] = until, true
		for _, id := range scope {
			e.displayUntil[id], e.busy[id] = until, true
		}
		eventID := ""
		if pending.event != nil {
			eventID = pending.event.ID
		}
		slog.Info("自动化规则触发并提交切屏请求",
			"rule_id", ruleID,
			"event_id", eventID,
			"request_id", request.ID,
			"target_id", request.TargetID,
			"displays", len(scope),
			"trigger", pending.trigger,
		)
		job := switchJob{
			candidate: pending,
			request:   request,
			ruleID:    ruleID,
			action:    action,
			scope:     scope,
		}
		e.recordJob(job, "submitted", nil, nil)
		jobs = append(jobs, job)
	}
	return jobs, next
}

// cooldownRemaining 取规则自身与作用域内各屏冷却剩余的正时长最大值。
func (e *Engine) cooldownRemaining(ruleID string, now time.Time) time.Duration {
	maxRem := e.ruleUntil[ruleID].remaining(now)
	for _, id := range e.scopes[ruleID] {
		if rem := e.displayUntil[id].remaining(now); rem > maxRem {
			maxRem = rem
		}
	}
	return maxRem
}

func (e *Engine) blocked(ruleID string, now time.Time) string {
	if e.inFlight[ruleID] {
		return "in_flight"
	}
	for _, id := range e.scopes[ruleID] {
		if e.busy[id] {
			return "in_flight"
		}
	}
	if e.cooldownRemaining(ruleID, now) > 0 {
		return "cooldown"
	}
	return ""
}

// Preview 在锁内只读当前快照，在局部副本模拟 USB 事实；不生成请求 ID，不记录、
// 不建定时器，也不调用 Switch/Rescan。需要补扫时只给出原因，由真实 Run 负责执行。
func (e *Engine) Preview(event model.Event) ([]Decision, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	state := e.state.copy()
	event = *cloneEvent(&event)
	rejected := ""
	if e.seen[event.Source+"\x00"+event.ID] {
		rejected = "duplicate"
	} else if isUSB(&event) {
		reason, changed := state.apply(event)
		if !changed {
			rejected = reason
		}
	} else if event.Kind != model.EventCustom {
		key := event.Source + "\x00" + string(event.Kind) + "\x00" + event.Name
		if at, exists := e.namedAt[key]; exists && !event.ObservedAt.After(at) {
			rejected = "stale"
		}
	}
	if event.Kind == model.EventResume {
		state.known = false
	}
	now := e.clock.Now()
	trial := make(map[string]candidate, len(e.pending))
	for ruleID, pending := range e.pending {
		trial[ruleID] = pending
	}
	posByID := make(map[string]int, len(e.rules))
	decisions := make([]Decision, 0, len(e.rules))
	for index, rule := range e.rules {
		posByID[rule.ID] = index
		reason := "no_match"
		matches := eventMatches(rule.When, &event)
		if rule.When.USBPresent != nil {
			matches = isUSB(&event) && state.condition(rule.When)
			if matches && e.stateMatches[rule.ID] {
				matches, reason = false, "unchanged_state"
			}
			if !state.known {
				reason = "state_unknown"
			}
		}
		if !rule.Enabled {
			reason = "disabled"
		} else if rejected != "" {
			reason = rejected
		} else if matches {
			trial[rule.ID] = candidate{ruleID: rule.ID, event: &event, trigger: "preview", wait: localDelay{now, time.Duration(rule.DebounceMillis) * time.Millisecond}}
		}
		decisions = append(decisions, e.decision(rule.ID, &event, reason))
	}
	if rejected == "" {
		for _, result := range e.adjudicate(trial, state, now) {
			pos, ok := posByID[result.candidate.ruleID]
			if !ok {
				continue
			}
			decisions[pos] = e.decision(result.candidate.ruleID, result.candidate.event, result.reason)
		}
	}
	return decisions, nil
}
