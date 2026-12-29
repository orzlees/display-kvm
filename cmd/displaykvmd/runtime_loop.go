package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"reflect"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func (m *runtimeManager) run(ctx context.Context, cfg config.Config, rules []automation.Rule) error {
	round, listener, residentAddr, token, err := m.startResidentServer(ctx, cfg, rules)
	if err != nil {
		return err
	}
	slog.Info("displaykvmd 常驻IPC服务已启动", "address", residentAddr, "generation", round.generation)

	serverCtx, cancelServer := context.WithCancel(ctx)
	serverExited := make(chan struct{})
	var serverErr error
	go func() {
		defer close(serverExited)
		serverErr = ipc.Serve(serverCtx, listener, token, m.dispatch)
	}()
	defer func() {
		m.stopUpdateManager()
		cancelServer()
		_ = listener.Close()
		<-serverExited
	}()

	for {
		select {
		case <-ctx.Done():
			slog.Info("displaykvmd 收到上下文取消，开始优雅退出", "generation", round.generation)
			return m.shutdownServerAndRound(round, cancelServer, listener, serverExited, true)
		case <-m.shutdownCh:
			slog.Info("displaykvmd 执行管理停机并排空在途响应", "generation", round.generation)
			m.drainForShutdown(ctx, round)
			return m.shutdownServerAndRound(round, cancelServer, listener, serverExited, true)
		case <-serverExited:
			roundErr := m.stopRoundAndWait(round)
			if ctx.Err() != nil {
				return nil
			}
			slog.Error("常驻IPC服务意外退出", "generation", round.generation, "error", ipc.PublicError(serverErr))
			if roundErr != nil && roundErr != context.Canceled {
				return errors.Join(serverErr, roundErr)
			}
			return serverErr
		case err := <-round.done:
			cancelServer()
			_ = listener.Close()
			m.closeRound(round)
			round.previewWG.Wait()
			m.operations.Wait()
			<-serverExited
			if err != nil && err != context.Canceled {
				slog.Error("当前运行代意外退出", "generation", round.generation, "error", ipc.PublicError(err))
			}
			return err
		case commit := <-m.requests:
			nextRound, stopErr := m.applyCommit(ctx, round, residentAddr, commit)
			if stopErr != nil {
				return stopErr
			}
			round = nextRound
		}
	}
}

func (m *runtimeManager) startResidentServer(ctx context.Context, cfg config.Config, rules []automation.Rule) (*runtimeRound, net.Listener, string, string, error) {
	round, err := m.startRound(ctx, cfg, rules, m.schedules)
	if err != nil {
		return nil, nil, "", "", err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		m.closeRound(round)
		<-round.done
		round.previewWG.Wait()
		slog.Error("创建后台回环监听失败", "error", err)
		return nil, nil, "", "", model.NewError(model.CodeTransport, "创建后台回环监听失败", err)
	}
	residentAddr := listener.Addr().String()
	endpoint, err := m.instance.PublishRuntime(residentAddr, cfg)
	if err != nil {
		_ = listener.Close()
		m.closeRound(round)
		<-round.done
		round.previewWG.Wait()
		slog.Error("发布后台私有端点失败", "address", residentAddr, "error", ipc.PublicError(err))
		return nil, nil, "", "", err
	}
	m.mu.Lock()
	m.current = round
	m.mu.Unlock()
	return round, listener, residentAddr, endpoint.Token, nil
}

func (m *runtimeManager) drainForShutdown(ctx context.Context, round *runtimeRound) {
	// 先排空当前已受理响应（含 shutdown ACK 自身写帧），再关闭监听与运行代，
	// 保证客户端可靠收到响应帧且 defer instance.Close 干净删除 endpoint.json 并释放 instance.lock。
	drainCtx, finishDrain := context.WithTimeout(ctx, model.MaxRequestTimeout+model.ResponseTimeout)
	defer finishDrain()
	if drainErr := m.drain(drainCtx, round.service); drainErr != nil {
		slog.Warn("管理停机排空在途响应未完全成功，继续关闭服务", "generation", round.generation, "error", ipc.PublicError(drainErr))
	}
}

func (m *runtimeManager) stopRoundAndWait(round *runtimeRound) error {
	m.closeRound(round)
	err := <-round.done
	round.previewWG.Wait()
	m.operations.Wait()
	return err
}

func (m *runtimeManager) shutdownServerAndRound(round *runtimeRound, cancelServer context.CancelFunc, listener net.Listener, serverExited <-chan struct{}, ignoreCanceled bool) error {
	m.stopUpdateManager()
	cancelServer()
	_ = listener.Close()
	err := m.stopRoundAndWait(round)
	<-serverExited
	if ignoreCanceled && err == context.Canceled {
		return nil
	}
	return err
}

// applyCommit 在唯一主循环中串行执行排空 -> 建立热重载屏障 -> 关闭旧轮次 -> 持久化 -> 启动新轮次 -> 发布新配置 -> 释放屏障。
// 若排空失败，旧轮次继续保持运行并返回原 round；若换代中途出现不可恢复错误，返回非 nil 错误终止后台。
func (m *runtimeManager) applyCommit(ctx context.Context, round *runtimeRound, residentAddr string, commit *managedCommit) (*runtimeRound, error) {
	slog.Info("开始执行后台运行代热重载",
		"commit_id", commit.status.ID,
		"kind", commit.status.Kind,
		"from_generation", round.generation,
	)
	if !m.drainForCommit(ctx, round, commit) {
		return round, nil
	}
	// Drain 通过后立即建立热重载请求屏障，确保换代窗口内到达常驻监听器的请求
	// 干净等待新轮次与新配置全部就绪后再派发，实现零断连进程内热重载。
	reloadDone := m.beginReloadBarrier()

	if stopErr := m.teardownRoundForCommit(round, commit); stopErr != nil {
		m.releaseReloadBarrier(commit, reloadDone, false)
		return nil, stopErr
	}
	nextCfg, nextRules, nextSchedules, err := m.persistOrReloadForCommit(ctx, commit)
	if err != nil {
		m.releaseReloadBarrier(commit, reloadDone, false)
		return nil, err
	}
	newRound, err := m.startAndPublishNextRound(ctx, residentAddr, commit, nextCfg, nextRules, nextSchedules)
	if err != nil {
		m.releaseReloadBarrier(commit, reloadDone, false)
		return nil, err
	}

	fromGen := round.generation
	m.mu.Lock()
	m.current = newRound
	matches, shouldFinalizeHistory := m.recordCommitOutcomeLocked(commit, newRound, nextCfg, nextRules, nextSchedules)
	m.mu.Unlock()

	// 先在 m.mu 锁外完成历史撤销消费与步数裁剪（避免 commit.doc 提前置空跳过收尾，并严守 settingsMu 锁序），
	// 再于 m.mu 锁内释放提交载荷、失效旧代草稿并关闭 reloadDone 屏障。
	if shouldFinalizeHistory {
		m.finalizeHistoryRollback(ctx, commit)
		m.reloadUpdateManagerFromSettings()
	}
	m.releaseReloadBarrier(commit, reloadDone, true)

	slog.Info("后台运行代热重载完成",
		"commit_id", commit.status.ID,
		"kind", commit.status.Kind,
		"from_generation", fromGen,
		"to_generation", newRound.generation,
		"effective", matches,
	)
	return newRound, nil
}

func (m *runtimeManager) drainForCommit(ctx context.Context, round *runtimeRound, commit *managedCommit) bool {
	// Prepare 已在独立请求中应答。Apply 不在处理器内等待自身的响应，而由此
	// 唯一管理循环等最终帧通知；此时不能取消旧 life，否则队列虽保留了逐屏结果，
	// 原连接却已被关闭。最长业务期限加写帧期限只是排空上界，不是猜测完成的宽限期。
	drainCtx, finishDrain := context.WithTimeout(ctx, model.MaxRequestTimeout+model.ResponseTimeout)
	drainErr := m.drain(drainCtx, round.service)
	finishDrain()
	if drainErr == nil {
		return true
	}
	// Drain 失败会撤销准入门禁，旧队列及连接仍由原轮次拥有。未调用保存，
	// 因而 saved=false 可确认；不能因超时创建第二轮次或强行断开在途结果。
	slog.Warn("热重载排空旧轮次失败，已取消换代并保留原运行代",
		"commit_id", commit.status.ID,
		"generation", round.generation,
		"error", ipc.PublicError(drainErr),
	)
	m.finishCommit(commit, model.CommitFailed, known(false), known(false), "", drainErr)
	now := time.Now()
	m.mu.Lock()
	commit.expires = now.Add(managementLifetime)
	commit.releasePayloadsLocked()
	for _, other := range m.commits {
		m.expireCommit(other)
	}
	m.applying = false
	m.mu.Unlock()
	return false
}

func (m *runtimeManager) beginReloadBarrier() chan struct{} {
	reloadDone := make(chan struct{})
	m.mu.Lock()
	m.reloadDone = reloadDone
	m.mu.Unlock()
	return reloadDone
}

func (m *runtimeManager) releaseReloadBarrier(commit *managedCommit, reloadDone chan struct{}, clearSessions bool) {
	now := time.Now()
	m.mu.Lock()
	commit.expires = now.Add(managementLifetime)
	commit.releasePayloadsLocked()
	for _, other := range m.commits {
		m.expireCommit(other)
	}
	m.applying = false
	if clearSessions {
		for id, session := range m.sessions {
			if session.trial != nil {
				session.trial.Stop()
			}
			delete(m.sessions, id)
		}
	}
	if m.reloadDone == reloadDone {
		m.reloadDone = nil
		close(reloadDone)
	}
	m.mu.Unlock()
}

func (m *runtimeManager) teardownRoundForCommit(round *runtimeRound, commit *managedCommit) error {
	// 物理恢复期（closeRound 至 round.done/previewWG/operations 全部完成前）保持 m.current == round，
	// 守护活动预览恢复归属不变量；全部等待完成后、releaseReloadBarrier 之前置空 m.current，
	// 防止后续换代失败唤醒 dispatch 时将新请求路由到已关闭的旧运行代。
	stopErr := m.stopRoundAndWait(round)
	m.mu.Lock()
	if m.current == round {
		m.current = nil
	}
	m.mu.Unlock()
	if stopErr != nil && stopErr != context.Canceled {
		slog.Error("热重载关闭旧运行代失败", "commit_id", commit.status.ID, "generation", round.generation, "error", ipc.PublicError(stopErr))
		m.finishCommit(commit, model.CommitFailed, known(false), known(false), "", stopErr)
		return stopErr
	}
	return nil
}

func (m *runtimeManager) persistOrReloadForCommit(ctx context.Context, commit *managedCommit) (config.Config, []automation.Rule, []scheduler.Schedule, error) {
	nextCfg, nextRules, nextSchedules, err := m.persist(ctx, commit)
	if err == nil {
		return nextCfg, nextRules, nextSchedules, nil
	}
	slog.Warn("热重载保存配置失败，尝试重读磁盘当前配置恢复运行代",
		"commit_id", commit.status.ID,
		"error", ipc.PublicError(err),
	)
	// 已关闭的队列绝不复用。只有实际文件能重新严格解码并验证交叉引用，
	// 才以该内容恢复全新一轮；无法证明时停留 unknown 并停止后台。
	nextCfg, nextRules, nextSchedules, err = m.reload()
	if err != nil {
		slog.Error("热重载失败后重读磁盘配置失败，后台停止", "commit_id", commit.status.ID, "error", ipc.PublicError(err))
		return config.Config{}, nil, nil, err
	}
	return nextCfg, nextRules, nextSchedules, nil
}

func (m *runtimeManager) startAndPublishNextRound(
	ctx context.Context,
	residentAddr string,
	commit *managedCommit,
	nextCfg config.Config,
	nextRules []automation.Rule,
	nextSchedules []scheduler.Schedule,
) (*runtimeRound, error) {
	newRound, startErr := m.startRound(ctx, nextCfg, nextRules, nextSchedules)
	if startErr != nil {
		m.mu.Lock()
		saved := commit.status.Saved
		m.mu.Unlock()
		slog.Error("热重载启动新运行代失败", "commit_id", commit.status.ID, "error", ipc.PublicError(startErr))
		m.finishCommit(commit, model.CommitFailed, saved, known(false), "", startErr)
		return nil, startErr
	}
	if _, pubErr := m.instance.PublishRuntime(residentAddr, nextCfg); pubErr != nil {
		m.closeRound(newRound)
		<-newRound.done
		newRound.previewWG.Wait()
		m.mu.Lock()
		saved := commit.status.Saved
		m.mu.Unlock()
		slog.Error("热重载发布新运行代配置快照失败", "commit_id", commit.status.ID, "generation", newRound.generation, "error", ipc.PublicError(pubErr))
		m.finishCommit(commit, model.CommitFailed, saved, known(false), "", pubErr)
		return nil, pubErr
	}
	return newRound, nil
}

func (m *runtimeManager) recordCommitOutcomeLocked(
	commit *managedCommit,
	newRound *runtimeRound,
	nextCfg config.Config,
	nextRules []automation.Rule,
	nextSchedules []scheduler.Schedule,
) (matches bool, shouldFinalizeHistory bool) {
	switch commit.status.Kind {
	case model.ManagementPrepareRules:
		matches = reflect.DeepEqual(nextRules, commit.rules)
	case model.ManagementPrepareSchedules:
		// 日程提交只能以真实重建使用的日程判断生效；配置不变不能作为证据。
		matches = reflect.DeepEqual(nextSchedules, commit.schedules)
	case model.ManagementHistoryUndo, model.ManagementHistoryRestore:
		matches = commit.doc != nil &&
			reflect.DeepEqual(nextCfg, commit.doc.Configuration) &&
			rulesEqual(nextRules, commit.doc.Rules) &&
			schedulesEqual(nextSchedules, commit.doc.Schedules)
	default:
		matches = reflect.DeepEqual(nextCfg, commit.cfg)
	}
	if matches {
		commit.status.Effective, commit.status.EffectiveGeneration = known(true), newRound.generation
		if commit.status.Saved != nil && *commit.status.Saved {
			commit.status.Phase = model.CommitApplied
			shouldFinalizeHistory = commit.status.Kind == model.ManagementHistoryUndo || commit.status.Kind == model.ManagementHistoryRestore
		}
	} else {
		commit.status.Effective, commit.status.EffectiveGeneration = known(false), ""
	}
	return matches, shouldFinalizeHistory
}
