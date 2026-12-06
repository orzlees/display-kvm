package automation

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func (e *Engine) decision(index int, event *model.Event, reason string) Decision {
	decision := Decision{
		RuleID:     e.rules[index].ID,
		Reason:     reason,
		Request:    cloneRequest(e.rules[index].Action),
		DisplayIDs: append([]model.DisplayID(nil), e.scopes[index]...),
	}
	if event != nil {
		decision.EventID = event.ID
	}
	return decision
}

func (e *Engine) recordCandidate(pending candidate, reason string, request model.SwitchRequest, result *model.SwitchResult, err error) {
	decision := e.decision(pending.index, pending.event, reason)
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

func operationError(err error, message string) *model.Error {
	if err == nil {
		return nil
	}
	return model.NewError(model.CodeOf(err), message, err)
}

func (e *Engine) addRecord(record Record) {
	record.At = e.clock.Now()
	record = cloneRecord(record)
	if len(e.records) == recordLimit {
		copy(e.records, e.records[1:])
		e.records[len(e.records)-1] = record
	} else {
		e.records = append(e.records, record)
	}
}

// adjudicate 由真实分发和只读预览共用，只输出判定、不改变任何候选。
// 即使高优先级正在冷却或防抖，也保留本轮声明，禁止旁落到低优先级相反动作。
func (e *Engine) adjudicate(pendingByRule map[int]candidate, state usbState, now time.Time) []adjudication {
	claimed := make(map[model.DisplayID]bool)
	var results []adjudication
	for index := range e.rules {
		pending, exists := pendingByRule[index]
		if !exists {
			continue
		}
		if !candidateValid(state, e.rules[index], pending.event) {
			results = append(results, adjudication{pending, "state_changed"})
			continue
		}
		conflict := false
		for _, id := range e.scopes[index] {
			conflict = conflict || claimed[id]
		}
		if conflict {
			results = append(results, adjudication{pending, "conflict"})
			continue
		}
		for _, id := range e.scopes[index] {
			claimed[id] = true
		}
		reason := e.blocked(index, now)
		if reason == "" {
			reason = "ready"
			if pending.wait.remaining(now) > 0 {
				reason = "pending"
			}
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
		index := pending.index
		if reason == "pending" {
			if remaining := pending.wait.remaining(now); next < 0 || remaining < next {
				next = remaining
			}
			continue
		}
		delete(e.pending, index)
		if reason != "ready" {
			slog.Debug("自动化规则裁决未触发",
				"rule_id", e.rules[index].ID,
				"reason", reason,
				"trigger", pending.trigger,
			)
			e.recordCandidate(pending, reason, model.SwitchRequest{}, nil, nil)
			continue
		}
		var randomID [16]byte
		if _, err := rand.Read(randomID[:]); err != nil {
			slog.Error("生成自动化切屏请求ID失败", "rule_id", e.rules[index].ID, "error", err)
			e.recordCandidate(pending, "rejected", model.SwitchRequest{}, nil, model.NewError(model.CodeInternal, "生成自动化请求ID失败", err))
			continue
		}
		request := cloneRequest(e.rules[index].Action)
		request.ID = model.RequestID("automation-" + hex.EncodeToString(randomID[:]))
		until := localDelay{now, time.Duration(e.rules[index].CooldownMillis) * time.Millisecond}
		e.ruleUntil[index], e.inFlight[index] = until, true
		for _, id := range e.scopes[index] {
			e.displayUntil[id], e.busy[id] = until, true
		}
		eventID := ""
		if pending.event != nil {
			eventID = pending.event.ID
		}
		slog.Info("自动化规则触发并提交切屏请求",
			"rule_id", e.rules[index].ID,
			"event_id", eventID,
			"request_id", request.ID,
			"target_id", request.TargetID,
			"displays", len(e.scopes[index]),
			"trigger", pending.trigger,
		)
		e.recordCandidate(pending, "submitted", request, nil, nil)
		jobs = append(jobs, switchJob{candidate: pending, request: request})
	}
	return jobs, next
}

func (e *Engine) blocked(index int, now time.Time) string {
	if e.inFlight[index] {
		return "in_flight"
	}
	for _, id := range e.scopes[index] {
		if e.busy[id] {
			return "in_flight"
		}
	}
	if e.ruleUntil[index].remaining(now) > 0 {
		return "cooldown"
	}
	for _, id := range e.scopes[index] {
		if e.displayUntil[id].remaining(now) > 0 {
			return "cooldown"
		}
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
	} else {
		key := event.Source + "\x00" + string(event.Kind) + "\x00" + event.Name
		if at, exists := e.namedAt[key]; exists && !event.ObservedAt.After(at) {
			rejected = "stale"
		}
	}
	if event.Kind == model.EventResume {
		state.known = false
	}
	now := e.clock.Now()
	trial := make(map[int]candidate, len(e.pending))
	for index, pending := range e.pending {
		trial[index] = pending
	}
	decisions := make([]Decision, 0, len(e.rules))
	for index, rule := range e.rules {
		reason := "no_match"
		matches := eventMatches(rule.When, &event)
		if rule.When.USBPresent != nil {
			matches = isUSB(&event) && state.condition(rule.When)
			if matches && e.stateMatches[index] {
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
			trial[index] = candidate{index: index, event: &event, trigger: "preview", wait: localDelay{now, time.Duration(rule.DebounceMillis) * time.Millisecond}}
		}
		decisions = append(decisions, e.decision(index, &event, reason))
	}
	if rejected == "" {
		for _, result := range e.adjudicate(trial, state, now) {
			index := result.candidate.index
			decisions[index] = e.decision(index, result.candidate.event, result.reason)
		}
	}
	return decisions, nil
}
