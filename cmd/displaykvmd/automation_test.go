package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const automationConfigDocument = `{"version":3,"displays":[{"id":"left","name":"左屏","identity":{"manufacturer":"ABC","serial":"same"}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"工作机","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[{"id":"desk","name":"桌面","display_ids":["left"]}]}`

const automationRulesDocument = `{"version":1,"rules":[{"id":"dock-work","enabled":true,"priority":100,"debounce_ms":250,"cooldown_ms":3000,"when":{"usb_present":true,"usb":{"vendor_id":1234,"product_id":5678}},"action":{"target_id":"work","group_id":"desk"}}]}`

func automationConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Load(strings.NewReader(automationConfigDocument))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestManagementAutomationUsesSchedulerComposition(t *testing.T) {
	m, cfg, rules, root, physical := managementFixture(t)
	before, err := encodeManagedConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, snapshot := managementStart(t, m, cfg, rules, root)
	m.mu.Lock()
	engine := m.current.engine
	m.mu.Unlock()
	if !snapshot.EngineAvailable || engine == nil {
		t.Fatal("完整文档规则未由真实后台构造调度引擎")
	}
	physical.mu.Lock()
	writes := physical.sets
	physical.mu.Unlock()
	after, err := encodeManagedConfig(cfg)
	if err != nil || !bytes.Equal(before, after) || writes != 0 {
		t.Fatalf("自动化初始化改变同源配置或写入硬件: writes=%d err=%v", writes, err)
	}
}

type flakyResumeSource struct {
	attempt      atomic.Int32
	allowRecover chan struct{}
	secret       string
}

func (*flakyResumeSource) Name() string { return "flaky-resume-source" }

func (s *flakyResumeSource) Capabilities(ctx context.Context) ([]model.EventCapability, error) {
	if s.attempt.Add(1) == 1 {
		return nil, errors.New("probe failed secret=" + s.secret)
	}
	select {
	case <-s.allowRecover:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []model.EventCapability{
		{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}},
	}, nil
}

func (*flakyResumeSource) Run(ctx context.Context, _ chan<- model.Event) error {
	<-ctx.Done()
	return ctx.Err()
}

func (*flakyResumeSource) Snapshot(ctx context.Context) (daemon.Baseline, error) {
	if err := ctx.Err(); err != nil {
		return daemon.Baseline{}, err
	}
	return daemon.Baseline{ObservedAt: time.Now()}, nil
}

func TestManagementAutomationSourceDegradedWithoutScheduleAndResumeRecovery(t *testing.T) {
	const secretToken = "PRIVATE-SOURCE-TOKEN-XYZ"

	t.Run("disabled_or_unconfigured_schedule_reports_degraded_source", func(t *testing.T) {
		m, cfg, rules, root, _ := managementFixture(t)
		m.schedules = nil
		src := &flakyResumeSource{allowRecover: make(chan struct{}), secret: secretToken}
		var closeOnce sync.Once
		t.Cleanup(func() { closeOnce.Do(func() { close(src.allowRecover) }) })
		m.registerSources = func(service *daemon.Daemon, _ options) error {
			return service.RegisterEventSource(func() daemon.Source { return src })
		}

		_, snapshot := managementStart(t, m, cfg, rules, root)
		if snapshot.Timer.Configured || snapshot.Timer.Running || snapshot.Timer.ResumeAvailable || snapshot.Timer.SkipGuaranteed {
			t.Fatalf("未启用日程且恢复源故障时 Timer 状态异常: %+v", snapshot.Timer)
		}
		if !strings.Contains(snapshot.Timer.Reason, "没有真实恢复来源") {
			t.Fatalf("未启用日程时仍须提示恢复源缺失: reason=%q", snapshot.Timer.Reason)
		}
		if !strings.Contains(snapshot.Timer.Reason, "事件来源降级：") {
			t.Fatalf("未透出 SourceErrors 降级摘要: reason=%q", snapshot.Timer.Reason)
		}
		if strings.Contains(snapshot.Timer.Reason, secretToken) {
			t.Fatalf("Timer.Reason 泄漏底层来源原始错误: reason=%q", snapshot.Timer.Reason)
		}
		m.mu.Lock()
		round := m.current
		m.mu.Unlock()
		if round == nil || len(round.service.SourceErrors()) == 0 || round.service.SourceErrors()[0] == nil {
			t.Fatalf("首轮探测失败后 round.service.SourceErrors() 应记录非空错误")
		}
	})

	t.Run("enabled_schedule_recovers_skip_guaranteed_without_reload", func(t *testing.T) {
		m, cfg, rules, root, _ := managementFixture(t)
		clock := time.Now().UTC().Add(6 * time.Hour).Format("15:04")
		m.schedules = []scheduler.Schedule{
			{
				ID:       "direct-work",
				Enabled:  true,
				Time:     clock,
				Timezone: "UTC",
				Action:   &model.SwitchRequest{TargetID: "work"},
			},
		}
		src := &flakyResumeSource{allowRecover: make(chan struct{}), secret: secretToken}
		var closeOnce sync.Once
		allow := func() { closeOnce.Do(func() { close(src.allowRecover) }) }
		t.Cleanup(allow)
		m.registerSources = func(service *daemon.Daemon, _ options) error {
			return service.RegisterEventSource(func() daemon.Source { return src })
		}

		connection, initial := managementStart(t, m, cfg, rules, root)
		if !initial.Timer.Configured || !initial.Timer.Running || initial.Timer.ResumeAvailable || initial.Timer.SkipGuaranteed {
			t.Fatalf("首轮恢复源失败时初始 Timer 状态异常: %+v", initial.Timer)
		}
		if !strings.Contains(initial.Timer.Reason, "直连切换动作") {
			t.Fatalf("Timer.Reason 应覆盖日程直连动作文案: reason=%q", initial.Timer.Reason)
		}
		if !strings.Contains(initial.Timer.Reason, "事件来源降级：") || strings.Contains(initial.Timer.Reason, secretToken) {
			t.Fatalf("Timer.Reason 降级摘要或脱敏不符合预期: reason=%q", initial.Timer.Reason)
		}

		// 放行第 2 轮重连探测，确认无需热重载即动态恢复 ResumeAvailable 与 SkipGuaranteed。
		allow()
		var recovered model.ManagementSnapshot
		managementWait(t, func() bool {
			resp, err := connection.Management(context.Background(), model.ManagementRequest{Action: model.ManagementSnapshotAction})
			if err != nil || resp.Snapshot == nil {
				return false
			}
			recovered = *resp.Snapshot
			return recovered.Timer.ResumeAvailable && recovered.Timer.SkipGuaranteed
		})
		if recovered.Generation != initial.Generation {
			t.Fatalf("事件源重连自愈不应触发运行代重载: before=%s after=%s", initial.Generation, recovered.Generation)
		}
		if strings.Contains(recovered.Timer.Reason, "事件来源降级") || strings.Contains(recovered.Timer.Reason, "没有真实恢复来源") {
			t.Fatalf("事件源恢复后 Timer.Reason 不应保留降级告警: reason=%q", recovered.Timer.Reason)
		}
		m.mu.Lock()
		round := m.current
		m.mu.Unlock()
		for _, sourceErr := range round.service.SourceErrors() {
			if sourceErr != nil {
				t.Fatalf("事件源恢复后 SourceErrors() 应清零: got=%v", sourceErr)
			}
		}
	})
}
