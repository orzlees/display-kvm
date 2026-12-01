import { describe, expect, it, vi } from 'vitest';
import {
  DEFAULT_QUERY_DELAYS_MS,
  DEFAULT_RECONNECT_DELAYS_MS,
  reconcileAfterCommitApply,
} from '../commitSync';
import type { CommitStatus } from '../../types/api';

function makeCommit(overrides?: Partial<CommitStatus>): CommitStatus {
  return {
    id: 'commit-1',
    kind: 'prepare_config',
    phase: 'applying',
    prepared_generation: 'gen-1',
    saved: true,
    effective: null,
    ...overrides,
  };
}

describe('reconcileAfterCommitApply', () => {
  it('backs off read-only reconnect attempts until connected, then queries commit until applied', async () => {
    const delays: number[] = [];
    const sleep = vi.fn(async (ms: number) => {
      delays.push(ms);
    });

    let reconnectCalls = 0;
    const reconnect = vi.fn(async () => {
      reconnectCalls++;
      if (reconnectCalls < 3) {
        throw new Error('daemon restarting');
      }
      return { view: { connected: true } };
    });

    let queryCalls = 0;
    const queryCommit = vi.fn(async (id: string) => {
      queryCalls++;
      if (queryCalls === 1) {
        return { commit: makeCommit({ id, phase: 'applying' }) };
      }
      return {
        commit: makeCommit({
          id,
          phase: 'applied',
          effective_generation: 'gen-2',
          saved: true,
          effective: true,
        }),
      };
    });

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'applying' }),
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('applied');
    expect(result.latestCommit?.effective_generation).toBe('gen-2');
    expect(result.latestState).toEqual({
      commit: expect.objectContaining({ id: 'commit-1', phase: 'applied' }),
    });
    expect(reconnect).toHaveBeenCalledTimes(3);
    expect(queryCommit).toHaveBeenCalledTimes(2);
    expect(queryCommit).toHaveBeenCalledWith('commit-1');
    // 前 3 次重连退避 150, 250, 400；第 2 次查询前退避 200
    expect(delays).toEqual([
      DEFAULT_RECONNECT_DELAYS_MS[0],
      DEFAULT_RECONNECT_DELAYS_MS[1],
      DEFAULT_RECONNECT_DELAYS_MS[2],
      DEFAULT_QUERY_DELAYS_MS[0],
    ]);
  });

  it('still reconnects when apply returned phase=applied without querying commit again', async () => {
    const sleep = vi.fn(async () => {});
    const reconnect = vi.fn(async () => ({ view: { connected: true } }));
    const queryCommit = vi.fn();

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'applied', saved: true, effective: true }),
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('applied');
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(queryCommit).not.toHaveBeenCalled();
  });

  it('stops cleanly after bounded reconnect retries without throwing or querying', async () => {
    const delays: number[] = [];
    const sleep = vi.fn(async (ms: number) => {
      delays.push(ms);
    });
    const reconnect = vi.fn(async () => {
      throw new Error('offline');
    });
    const queryCommit = vi.fn();

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'applying' }),
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(false);
    expect(result.commitPhase).toBe('applying');
    expect(result.latestState).toBeNull();
    expect(result.error).toBeInstanceOf(Error);
    expect(reconnect).toHaveBeenCalledTimes(DEFAULT_RECONNECT_DELAYS_MS.length);
    expect(delays).toEqual([...DEFAULT_RECONNECT_DELAYS_MS]);
    expect(queryCommit).not.toHaveBeenCalled();
  });

  it('bounds follow-up queryCommit calls to 3 attempts when commit stays applying', async () => {
    const sleep = vi.fn(async () => {});
    const reconnect = vi.fn(async () => ({ view: { connected: true } }));
    const queryCommit = vi.fn(async (id: string) => ({
      commit: makeCommit({ id, phase: 'applying' }),
    }));

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'applying' }),
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('applying');
    expect(queryCommit).toHaveBeenCalledTimes(3);
  });

  it('stops immediately when queryCommit returns phase=failed', async () => {
    const sleep = vi.fn(async () => {});
    const reconnect = vi.fn(async () => ({ view: { connected: true } }));
    const queryCommit = vi.fn(async (id: string) => ({
      commit: makeCommit({
        id,
        phase: 'failed',
        effective: false,
        error: { code: 'io', message: 'disk full' },
      }),
    }));

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'applying' }),
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('failed');
    expect(result.latestCommit?.error?.message).toBe('disk full');
    expect(queryCommit).toHaveBeenCalledTimes(1);
  });

  it('supports alreadyConnected + forceQuery for manual status refresh', async () => {
    const sleep = vi.fn(async () => {});
    const reconnect = vi.fn();
    const queryCommit = vi.fn(async (id: string) => ({
      commit: makeCommit({ id, phase: 'applied', saved: true, effective: true }),
    }));

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({ phase: 'unknown' }),
      alreadyConnected: true,
      forceQuery: true,
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('applied');
    expect(reconnect).not.toHaveBeenCalled();
    expect(queryCommit).toHaveBeenCalledTimes(1);
  });

  it('completes instantaneously with zero reconnects and zero queries on resident hot-reload', async () => {
    const sleep = vi.fn(async () => {});
    const reconnect = vi.fn();
    const queryCommit = vi.fn();

    const result = await reconcileAfterCommitApply({
      commit: makeCommit({
        phase: 'applied',
        effective_generation: 'gen-2',
        saved: true,
        effective: true,
      }),
      alreadyConnected: true,
      reconnect,
      queryCommit,
      sleep,
    });

    expect(result.reconnected).toBe(true);
    expect(result.commitPhase).toBe('applied');
    expect(result.latestCommit?.effective_generation).toBe('gen-2');
    expect(reconnect).not.toHaveBeenCalled();
    expect(queryCommit).not.toHaveBeenCalled();
    expect(sleep).not.toHaveBeenCalled();
  });
});
