package automation

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
)

const (
	recordLimit     = 256
	replayLimit     = 1024
	scanBufferLimit = 128
)

// Decision 描述规则裁决，不代替逐屏 ExecutionState，也不声称显示器画面成功。
// Request 只在 submitted/completed 记录中有新 ID；预览保留空 ID，不消耗随机数。
type Decision struct {
	RuleID     string              `json:"rule_id,omitempty"`
	EventID    string              `json:"event_id,omitempty"`
	Reason     string              `json:"reason"`
	Request    model.SwitchRequest `json:"request"`
	DisplayIDs []model.DisplayID   `json:"display_ids,omitempty"`
}

type Record struct {
	At       time.Time           `json:"at"`
	Trigger  string              `json:"trigger"`
	Event    *model.Event        `json:"event,omitempty"`
	Decision Decision            `json:"decision"`
	Result   *model.SwitchResult `json:"result,omitempty"`
	Error    *model.Error        `json:"error,omitempty"`
}

type engineClock interface {
	Now() time.Time
	NewTimer(time.Duration) engineTimer
}

type engineTimer interface {
	C() <-chan time.Time
	Stop()
}

type localClock struct{}
type localTimer struct{ timer *time.Timer }

func (localClock) Now() time.Time                       { return time.Now() }
func (localClock) NewTimer(d time.Duration) engineTimer { return localTimer{time.NewTimer(d)} }
func (t localTimer) C() <-chan time.Time                { return t.timer.C }
func (t localTimer) Stop()                              { t.timer.Stop() }

type candidate struct {
	ruleID      string
	event       *model.Event
	trigger     string
	wait        localDelay
	lastBlocked string
}

type stringRing struct {
	items []string
	head  int
	count int
}

func (r *stringRing) push(limit int, key string) (string, bool) {
	if r.items == nil {
		r.items = make([]string, limit)
	}
	if r.count == limit {
		evicted := r.items[r.head]
		r.items[r.head] = key
		r.head = (r.head + 1) % limit
		return evicted, true
	}
	idx := (r.head + r.count) % limit
	r.items[idx] = key
	r.count++
	return "", false
}

// 时长始终与本地起点比较，不构造未来墙钟时间。time.Time.Add 在极长合法时长下
// 可能丢弃单调部分；用 Now.Sub 保留单调差值，防止校时绕过冷却或提前结束防抖。
type localDelay struct {
	started  time.Time
	duration time.Duration
}

func (d localDelay) remaining(now time.Time) time.Duration {
	if d.duration <= 0 {
		return 0
	}
	elapsed := now.Sub(d.started)
	if elapsed >= d.duration {
		return 0
	}
	if elapsed < 0 {
		return d.duration
	}
	return d.duration - elapsed
}

type switchJob struct {
	candidate candidate
	request   model.SwitchRequest
	ruleID    string
	action    model.SwitchRequest
	scope     []model.DisplayID
}

type adjudication struct {
	candidate candidate
	reason    string
}

type scanOutcome struct {
	seq      uint64
	baseline daemon.Baseline
	err      error
}

// Engine 仅通过后台 Runtime 进入 switcher 队列的单写入者。Run 拥有本实例的工作生命周期，
// 锁只保护规则状态与查询快照；绝不能持锁调用 Switch/Rescan 等可能阻塞的外部钩子。
type Engine struct {
	mu           sync.Mutex
	runtime      daemon.AutomationRuntime
	config       config.Config
	rules        []Rule
	ruleIndex    map[string]int
	scopes       map[string][]model.DisplayID
	clock        engineClock
	started      bool
	wake         chan struct{}
	state        usbState
	pending      map[string]candidate
	inFlight     map[string]bool
	busy         map[model.DisplayID]bool
	ruleUntil    map[string]localDelay
	displayUntil map[model.DisplayID]localDelay
	stateMatches map[string]bool
	seen         map[string]bool
	seenOrder    stringRing
	namedAt      map[string]time.Time
	namedOrder   stringRing
	scanning     bool
	scanAgain    bool
	buffered     []model.Event
	records      []Record
	recordHead   int
	recordLen    int
}

func New(rt daemon.AutomationRuntime, cfg config.Config, rules []Rule) (*Engine, error) {
	if rt.Events == nil || rt.Switch == nil || rt.Rescan == nil {
		return nil, model.NewError(model.CodeInvalidConfig, "自动化需要后台事件、切换和新轮次补扫钩子", nil)
	}
	cfg, rules = cloneConfig(cfg), cloneRules(rules)
	if err := validateRulesWithLimit(cfg, rules, maxEffectiveRules); err != nil {
		return nil, err
	}
	e := &Engine{
		runtime:      rt,
		config:       cfg,
		rules:        rules,
		ruleIndex:    make(map[string]int, len(rules)),
		scopes:       make(map[string][]model.DisplayID, len(rules)),
		clock:        localClock{},
		wake:         make(chan struct{}, 1),
		pending:      make(map[string]candidate),
		inFlight:     make(map[string]bool),
		busy:         make(map[model.DisplayID]bool),
		ruleUntil:    make(map[string]localDelay),
		displayUntil: make(map[model.DisplayID]localDelay),
		stateMatches: make(map[string]bool),
		seen:         make(map[string]bool),
		namedAt:      make(map[string]time.Time),
	}
	for _, rule := range rules {
		scope, err := ResolveActionScope(cfg, rule.Action)
		if err != nil {
			return nil, err
		}
		e.scopes[rule.ID] = scope
	}
	e.sortRulesLocked()
	return e, nil
}

func (e *Engine) sortRulesLocked() {
	sort.Slice(e.rules, func(i, j int) bool {
		if e.rules[i].Priority != e.rules[j].Priority {
			return e.rules[i].Priority > e.rules[j].Priority
		}
		return e.rules[i].ID < e.rules[j].ID
	})
	clear(e.ruleIndex)
	for i, rule := range e.rules {
		e.ruleIndex[rule.ID] = i
	}
}

// UpsertRule 在运行期动态新增或覆盖规则（上限为 maxEffectiveRules）。
// 更新同 ID 规则会先记录并清理旧候选与状态匹配标记，保留在途占位与冷却以防绕过。
// 运行期且 USB 状态已知时，插入或启用 USBPresent 状态规则会即时重评并唤醒主循环。
func (e *Engine) UpsertRule(rule Rule) error {
	cloned := cloneRules([]Rule{rule})[0]
	if err := validateRule("rule", cloned); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	scope, err := ResolveActionScope(e.config, cloned.Action)
	if err != nil {
		return ruleError("rule.action", "规则动作引用或显示器选择无效", err)
	}
	idx, exists := e.ruleIndex[cloned.ID]
	if !exists && len(e.rules) >= maxEffectiveRules {
		return ruleError("rules", fmt.Sprintf("规则数量超过上限 %d", maxEffectiveRules), nil)
	}
	if exists {
		if prev, ok := e.pending[cloned.ID]; ok {
			e.recordCandidate(prev, "canceled", model.SwitchRequest{}, nil, nil)
			delete(e.pending, cloned.ID)
		}
		delete(e.stateMatches, cloned.ID)
		e.rules[idx] = cloned
	} else {
		e.rules = append(e.rules, cloned)
	}
	e.scopes[cloned.ID] = scope
	e.sortRulesLocked()
	// 仅重评当前动态写入的 USBPresent 规则，避免触发其他无关规则的记录；严守纯内存操作不引入跨锁调用。
	if e.started && e.state.known && cloned.Enabled && cloned.When.USBPresent != nil {
		if e.evaluateRuleLocked(cloned, nil, "upsert", true, e.clock.Now()) {
			select {
			case e.wake <- struct{}{}:
			default:
			}
		}
	}
	return nil
}

// RemoveRule 移除规则及其候选、状态匹配与作用域快照。
// 保留 inFlight 与 ruleUntil（以及 busy 与 displayUntil），防止移除后重添绕过冷却或并发双发。
func (e *Engine) RemoveRule(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	idx, exists := e.ruleIndex[id]
	if !exists {
		return
	}
	if prev, ok := e.pending[id]; ok {
		e.recordCandidate(prev, "canceled", model.SwitchRequest{}, nil, nil)
		delete(e.pending, id)
	}
	delete(e.stateMatches, id)
	delete(e.scopes, id)
	last := len(e.rules) - 1
	e.rules[idx] = e.rules[last]
	e.rules[last] = Rule{}
	e.rules = e.rules[:last]
	e.sortRulesLocked()
}

// Run 只运行一次，返回前取消并等待自己创建的全部工作，不关闭后台拥有的通道。
// 冷却在调用 Switch 前占位，既覆盖 switcher 队列中的排队时间，也覆盖提交后结果不确定的窗口。
func (e *Engine) Run(ctx context.Context) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return model.NewError(model.CodeInvalidRequest, "同一自动化实例只能Run一次", nil)
	}
	e.started = true
	ruleCount := len(e.rules)
	e.mu.Unlock()
	slog.Info("自动化规则引擎已启动", "rules", ruleCount)

	life, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
		e.mu.Lock()
		for _, pending := range e.pending {
			e.recordCandidate(pending, "canceled", model.SwitchRequest{}, nil, nil)
		}
		clear(e.pending)
		clear(e.buffered)
		e.scanning, e.buffered = false, nil
		e.mu.Unlock()
		slog.Info("自动化规则引擎已停止", "rules", ruleCount)
	}()
	scanned := make(chan scanOutcome, 1)
	completed := make(chan struct{}, 1)
	sourceSignals := e.runtime.SourceSignals
	var scanSeq uint64
	var sourceDegraded bool
	// 此闭包仅在主循环持锁时调用。外部补扫在独立工作中执行，期间继续消费长期
	// 来源；有界缓存溢出或再次唤醒时废弃该轮结果，再取新基线，不能重播旧快照。
	startScan := func() {
		seq := scanSeq
		e.scanning = true
		e.invalidateUSB()
		e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_started"}})
		slog.Debug("自动化规则引擎启动USB基线补扫")
		workers.Add(1)
		go func() {
			defer workers.Done()
			baseline, err := e.runtime.Rescan(life)
			if err != nil && life.Err() != nil {
				// 退出仍须保留来源回收错误的本地根因；主循环可能已选择取消分支，
				// 不能要求它继续消费补扫结果才能留下诊断证据。
				e.mu.Lock()
				e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_failed"}, Error: operationError(err, "退出时补扫或来源回收失败")})
				e.mu.Unlock()
			}
			// Baseline 可能包含来源持有的切片，回到状态循环前先取得自己的副本。
			baseline.USBDevices = append([]model.USBDevice(nil), baseline.USBDevices...)
			if baseline.SessionPresent != nil {
				present := *baseline.SessionPresent
				baseline.SessionPresent = &present
			}
			scanned <- scanOutcome{seq: seq, baseline: baseline, err: err}
		}()
	}
	e.mu.Lock()
	if life.Err() == nil {
		startScan()
	}
	e.mu.Unlock()
	for {
		if err := life.Err(); err != nil {
			return err
		}
		e.mu.Lock()
		now := e.clock.Now()
		jobs, next := e.ready(now)
		var timer engineTimer
		var timerC <-chan time.Time
		if next >= 0 {
			timer = e.clock.NewTimer(next - e.clock.Now().Sub(now))
			timerC = timer.C()
		}
		e.mu.Unlock()
		for _, job := range jobs {
			workers.Add(1)
			go func(job switchJob) {
				defer workers.Done()
				e.switchOne(life, job)
				select {
				case completed <- struct{}{}:
				default:
				}
			}(job)
		}
		var result error
		select {
		case <-life.Done():
			result = life.Err()
		case <-timerC:
		case <-completed:
		case <-e.wake:
		case sig, ok := <-sourceSignals:
			if !ok {
				// 通道关闭后置 nil，防止 select 空转。
				sourceSignals = nil
				break
			}
			e.mu.Lock()
			switch sig {
			case daemon.SourceDegraded:
				sourceDegraded = true
				scanSeq++
				e.scanAgain = false
				clear(e.buffered)
				e.buffered = nil
				e.invalidateUSB()
				slog.Info("自动化规则引擎收到事件源降级信号，已失效USB状态并等待恢复", "scan_seq", scanSeq)
			case daemon.SourceRecovered:
				sourceDegraded = false
				slog.Info("自动化规则引擎收到事件源恢复信号，准备重新补扫USB基线", "scanning", e.scanning)
				if e.scanning {
					e.scanAgain = true
				} else {
					startScan()
				}
			}
			e.mu.Unlock()
		case event, open := <-e.runtime.Events:
			if !open {
				result = model.NewError(model.CodeBackendUnavailable, "后台事件通道已关闭", nil)
				break
			}
			if err := event.Validate(); err != nil {
				result = model.NewError(model.CodeInvalidRequest, "自动化收到非法事件", err)
				break
			}
			e.mu.Lock()
			needScan := e.observe(*cloneEvent(&event), true)
			if needScan && !sourceDegraded {
				if e.scanning {
					e.scanAgain = true
				} else {
					startScan()
				}
			}
			e.mu.Unlock()
		case outcome := <-scanned:
			e.mu.Lock()
			e.scanning = false
			if e.scanAgain {
				e.scanAgain = false
				if sourceDegraded {
					clear(e.buffered)
					e.buffered = nil
					e.invalidateUSB()
					slog.Info("自动化基线补扫结果因事件源降级被丢弃，等待恢复后补扫", "outcome_seq", outcome.seq, "scan_seq", scanSeq)
					e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "事件源降级前补扫轮次已丢弃")})
				} else {
					slog.Debug("自动化基线补扫结果被新一轮补扫取代")
					e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "被新补扫取代的轮次失败")})
					startScan()
				}
			} else if sourceDegraded || outcome.seq != scanSeq {
				// 降级或序号过期时严禁调 e.state.baseline，防止旧基线覆写 known=true 或重播脏缓冲。
				clear(e.buffered)
				e.buffered = nil
				e.invalidateUSB()
				slog.Info("自动化基线补扫结果因事件源降级或序号过期被丢弃", "outcome_seq", outcome.seq, "scan_seq", scanSeq, "source_degraded", sourceDegraded)
				e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "事件源降级前的过期补扫轮次已丢弃")})
			} else {
				if outcome.err == nil {
					outcome.err = e.state.baseline(outcome.baseline)
				}
				if outcome.err != nil {
					e.invalidateUSB()
					clear(e.buffered)
					e.buffered = nil
					slog.Warn("自动化USB基线补扫失败，状态保持未知", "code", model.CodeOf(outcome.err), "error", outcome.err)
					e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_failed"}, Error: operationError(outcome.err, "新轮次补扫失败，USB状态保持未知")})
				} else {
					slog.Debug("自动化USB基线补扫完成",
						"usb_known", outcome.baseline.USBKnown,
						"usb_devices", len(outcome.baseline.USBDevices),
						"buffered_events", len(e.buffered),
					)
					e.evaluate(nil, "baseline", true)
					buffered := e.buffered
					e.buffered = nil
					needScan := false
					for _, event := range buffered {
						if e.observe(event, false) {
							needScan = true
						}
					}
					e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_completed"}})
					if needScan {
						startScan()
					}
				}
			}
			e.mu.Unlock()
		}
		if timer != nil {
			timer.Stop()
		}
		if result != nil {
			return result
		}
	}
}

func (e *Engine) observe(event model.Event, remember bool) bool {
	slog.Debug("自动化引擎收到事件",
		"event_id", event.ID,
		"kind", event.Kind,
		"source", event.Source,
		"name", event.Name,
	)
	e.addRecord(Record{Trigger: "event", Event: &event, Decision: Decision{EventID: event.ID, Reason: "observed"}})
	if remember {
		key := event.Source + "\x00" + event.ID
		if e.seen[key] {
			slog.Debug("自动化引擎跳过重复事件", "event_id", event.ID, "source", event.Source)
			e.addRecord(Record{Trigger: "event", Event: &event, Decision: Decision{EventID: event.ID, Reason: "duplicate"}})
			return false
		}
		if evicted, ok := e.seenOrder.push(replayLimit, key); ok {
			delete(e.seen, evicted)
		}
		e.seen[key] = true
	}
	if isUSB(&event) {
		if e.scanning {
			if len(e.buffered) == scanBufferLimit {
				slog.Warn("自动化补扫期间USB事件缓存溢出，将重新触发补扫", "limit", scanBufferLimit)
				clear(e.buffered)
				e.buffered = nil
				e.scanAgain = true
			}
			e.buffered = append(e.buffered, event)
			e.addRecord(Record{Trigger: "event", Event: &event, Decision: Decision{EventID: event.ID, Reason: "rescan_pending"}})
			return false
		}
		reason, changed := e.state.apply(event)
		if !changed {
			e.addRecord(Record{Trigger: "event", Event: &event, Decision: Decision{EventID: event.ID, Reason: reason}})
			if reason == "rescan_required" {
				slog.Warn("USB事件与当前基线不一致，触发重新补扫", "event_id", event.ID, "kind", event.Kind)
				e.invalidateUSB()
				return true
			}
			return false
		}
		e.evaluate(&event, "event", true)
		return false
	}
	// EventCustom 免进 namedAt 墙钟水位，避免 NTP 回拨或同秒不同 ID 被误丢；重复 (Source, ID) 仍由 e.seen 拦截。
	if event.Kind != model.EventCustom {
		// 命名事件按来源/种类/名称维护有界观测水位；同刻重投不延长防抖。
		// 不同来源的时钟不能互相排序，所以不使用全局最后事件时间。
		key := event.Source + "\x00" + string(event.Kind) + "\x00" + event.Name
		if at, exists := e.namedAt[key]; exists && !event.ObservedAt.After(at) {
			slog.Debug("自动化引擎跳过过期命名事件", "event_id", event.ID, "kind", event.Kind, "source", event.Source)
			e.addRecord(Record{Trigger: "event", Event: &event, Decision: Decision{EventID: event.ID, Reason: "stale"}})
			return false
		}
		if _, exists := e.namedAt[key]; !exists {
			if evicted, ok := e.namedOrder.push(replayLimit, key); ok {
				delete(e.namedAt, evicted)
			}
		}
		e.namedAt[key] = event.ObservedAt
	}
	if event.Kind == model.EventResume {
		e.invalidateUSB()
	}
	e.evaluate(&event, "event", false)
	return event.Kind == model.EventResume
}

func (e *Engine) invalidateUSB() {
	e.state.known = false
	clear(e.stateMatches)
	for ruleID, pending := range e.pending {
		if idx, ok := e.ruleIndex[ruleID]; ok && e.rules[idx].When.USB != nil {
			e.recordCandidate(pending, "state_unknown", model.SwitchRequest{}, nil, nil)
			delete(e.pending, ruleID)
		}
	}
}

func (e *Engine) evaluate(event *model.Event, trigger string, stateChanged bool) {
	now := e.clock.Now()
	for ruleID, pending := range e.pending {
		idx, ok := e.ruleIndex[ruleID]
		if !ok || !candidateValid(e.state, e.rules[idx], pending.event) {
			e.recordCandidate(pending, "state_changed", model.SwitchRequest{}, nil, nil)
			delete(e.pending, ruleID)
		}
	}
	for _, rule := range e.rules {
		e.evaluateRuleLocked(rule, event, trigger, stateChanged, now)
	}
}

func (e *Engine) evaluateRuleLocked(rule Rule, event *model.Event, trigger string, stateChanged bool, now time.Time) bool {
	pending := candidate{ruleID: rule.ID, event: event, trigger: trigger, wait: localDelay{now, time.Duration(rule.DebounceMillis) * time.Millisecond}}
	if !rule.Enabled {
		e.recordCandidate(pending, "disabled", model.SwitchRequest{}, nil, nil)
		return false
	}
	matches := false
	if rule.When.USBPresent != nil {
		if !stateChanged {
			return false
		}
		matches = e.state.condition(rule.When)
		wasMatching := e.stateMatches[rule.ID]
		e.stateMatches[rule.ID] = matches
		// 状态规则表达条件从不满足/未知变为满足，而不是任意 USB 事件。
		// 例如扩展坞一直存在时插入键盘，不能延长扩展坞的防抖或再次切换。
		if matches && wasMatching {
			e.recordCandidate(pending, "unchanged_state", model.SwitchRequest{}, nil, nil)
			return false
		}
	} else {
		matches = eventMatches(rule.When, event)
	}
	if !matches {
		e.recordCandidate(pending, "no_match", model.SwitchRequest{}, nil, nil)
		return false
	}
	if previous, exists := e.pending[rule.ID]; exists {
		e.recordCandidate(previous, "replaced", model.SwitchRequest{}, nil, nil)
	}
	pending.event = cloneEvent(event)
	e.pending[rule.ID] = pending
	e.recordCandidate(pending, "pending", model.SwitchRequest{}, nil, nil)
	return true
}

func (e *Engine) switchOne(ctx context.Context, job switchJob) {
	ruleID := job.ruleID
	operation, cancel := context.WithTimeout(ctx, job.request.EffectiveTimeout())
	defer cancel()
	var result model.SwitchResult
	err := operation.Err()
	if err == nil {
		result, err = e.runtime.Switch(operation, cloneRequest(job.request))
		if err == nil {
			err = result.Validate()
			if err == nil && result.RequestID != job.request.ID {
				err = model.NewError(model.CodeInvalidRequest, "切换结果关联ID与自动化请求不一致", nil)
			}
		}
	}
	// Runtime 是唯一执行入口。错误或 unknown 都不能证明未发送，所以无论结果如何
	// 仅释放在途占位，绝不清除冷却、不重试、不反向切换，也不修改 switcher 队列的逐屏事实。
	e.mu.Lock()
	delete(e.inFlight, ruleID)
	for _, id := range job.scope {
		delete(e.busy, id)
	}
	e.recordJob(job, "completed", &result, err)
	e.mu.Unlock()

	if err != nil {
		slog.Warn("自动化规则切屏执行失败",
			"rule_id", ruleID,
			"request_id", job.request.ID,
			"target_id", job.request.TargetID,
			"code", model.CodeOf(err),
			"error", err,
		)
		return
	}
	slog.Info("自动化规则切屏执行完成",
		"rule_id", ruleID,
		"request_id", job.request.ID,
		"target_id", job.request.TargetID,
		"displays", len(result.Displays),
	)
}

// Records 返回最近 256 条记录的深副本；无订阅通道或落盘副作用。
func (e *Engine) Records() []Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	records := make([]Record, e.recordLen)
	for i := 0; i < e.recordLen; i++ {
		idx := (e.recordHead + i) % recordLimit
		records[i] = cloneRecord(e.records[idx])
	}
	return records
}
