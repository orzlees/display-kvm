import type { CommitPhase, CommitStatus, RequestID } from '../types/api';

/**
 * 常驻后台热重载模式下，ApplyCommit 直接在同一活连接内完成换代并返回 phase='applied'
 * （alreadyConnected=true 时 0 次重连、0 次多余查询、零延迟瞬时完成）。
 * 仅当面对旧版断连后台或发生真实网络断开时，才执行有界只读 reconnect 与 commit/query 兜底，
 * 绝不重试或重放任何 apply*Commit 写请求，严格维持两阶段提交的防重放不变量。
 */

export const DEFAULT_RECONNECT_DELAYS_MS = [150, 250, 400, 600, 800] as const;
export const DEFAULT_QUERY_DELAYS_MS = [200, 400] as const;
const MAX_QUERY_ATTEMPTS = 3;

export interface ReconcileCommitOptions<TState> {
  commit: CommitStatus | null | undefined;
  /**
   * 设为 true 时跳过重连退避循环，直接进入只读 commit/query（用于手动查询且当前已连接场景）。
   * 若为 false（默认），每次 Apply 后均运行有界只读重连循环直至连接新运行代。
   */
  alreadyConnected?: boolean;
  /**
   * 设为 true 时即使初始 commit.phase 已为终态也会执行至少一次只读 queryCommit（用于手动点击查询）。
   */
  forceQuery?: boolean;
  /** 只读重连回调（调用 POST /api/v1/reconnect）；严禁在此回调中重放 apply。 */
  reconnect: () => Promise<unknown>;
  /** 可选的只读提交状态查询回调（调用 POST /api/v1/.../commit/query）。 */
  queryCommit?: (commitId: RequestID) => Promise<TState>;
  /** 从 queryCommit 返回值中提取 CommitStatus，默认读取 state.commit。 */
  extractCommit?: (state: TState) => CommitStatus | null | undefined;
  /** 重连前每次退避毫秒数，默认 5 次 [150, 250, 400, 600, 800]。 */
  reconnectDelaysMs?: readonly number[];
  /** 提交处于 applying 等中间态时，后续查询之间的退避毫秒数，最多 3 次查询。 */
  queryDelaysMs?: readonly number[];
  /** 可选自定义延时函数（便于单测快速执行）。 */
  sleep?: (ms: number) => Promise<void>;
  /** 可选取消信号，组件卸载时可提前中止轮询。 */
  signal?: AbortSignal;
}

export interface ReconcileCommitResult<TState> {
  reconnected: boolean;
  latestState: TState | null;
  latestCommit: CommitStatus | null;
  commitPhase: CommitPhase | undefined;
  error?: unknown;
}

function defaultSleep(ms: number, signal?: AbortSignal): Promise<void> {
  if (ms <= 0 || signal?.aborted) {
    return Promise.resolve();
  }
  return new Promise<void>((resolve) => {
    const onAbort = () => {
      window.clearTimeout(timer);
      resolve();
    };
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

function isReconnectConnected(result: unknown): boolean {
  if (result === false) {
    return false;
  }
  if (result && typeof result === 'object') {
    const rec = result as Record<string, unknown>;
    if ('connected' in rec && typeof rec.connected === 'boolean') {
      return rec.connected;
    }
    if ('view' in rec && rec.view && typeof rec.view === 'object') {
      const view = rec.view as Record<string, unknown>;
      if ('connected' in view && typeof view.connected === 'boolean') {
        return view.connected;
      }
    }
  }
  return true;
}

function defaultExtractCommit<TState>(state: TState): CommitStatus | null | undefined {
  if (state && typeof state === 'object' && 'commit' in state) {
    const candidate = (state as { commit?: CommitStatus | null }).commit;
    return candidate ?? null;
  }
  return undefined;
}

function isTerminalCommitPhase(phase: CommitPhase | undefined): boolean {
  return phase === 'applied' || phase === 'failed';
}

export async function reconcileAfterCommitApply<TState = unknown>(
  options: ReconcileCommitOptions<TState>,
): Promise<ReconcileCommitResult<TState>> {
  const {
    commit,
    alreadyConnected = false,
    forceQuery = false,
    reconnect,
    queryCommit,
    extractCommit = defaultExtractCommit,
    reconnectDelaysMs = DEFAULT_RECONNECT_DELAYS_MS,
    queryDelaysMs = DEFAULT_QUERY_DELAYS_MS,
    signal,
  } = options;

  const wait = (ms: number) => (options.sleep ? options.sleep(ms) : defaultSleep(ms, signal));

  let latestCommit: CommitStatus | null = commit ?? null;
  let commitPhase: CommitPhase | undefined = commit?.phase;
  let latestState: TState | null = null;
  let reconnected = alreadyConnected;
  let lastError: unknown;

  // 1. 有界只读重连循环：等待 displaykvmd 完成新 RuntimeGeneration 切换并重新建立连接。
  if (!reconnected) {
    for (let i = 0; i < reconnectDelaysMs.length; i++) {
      if (signal?.aborted) {
        break;
      }
      await wait(reconnectDelaysMs[i]);
      if (signal?.aborted) {
        break;
      }
      try {
        const res = await reconnect();
        if (signal?.aborted) {
          break;
        }
        if (isReconnectConnected(res)) {
          reconnected = true;
          lastError = undefined;
          break;
        }
      } catch (err) {
        lastError = err;
      }
    }
  }

  // 2. 重连成功后，如提交尚未确认 applied/failed（或显式强制查询），最多查询 3 次只读提交回执。
  const shouldQuery =
    reconnected &&
    Boolean(queryCommit) &&
    Boolean(latestCommit?.id) &&
    (forceQuery || !isTerminalCommitPhase(commitPhase));

  if (shouldQuery && queryCommit && latestCommit?.id) {
    const maxAttempts = Math.max(1, Math.min(MAX_QUERY_ATTEMPTS, queryDelaysMs.length + 1));
    for (let attempt = 0; attempt < maxAttempts; attempt++) {
      if (signal?.aborted) {
        break;
      }
      if (attempt > 0) {
        const delay = queryDelaysMs[attempt - 1] ?? queryDelaysMs[queryDelaysMs.length - 1] ?? 200;
        await wait(delay);
        if (signal?.aborted) {
          break;
        }
      }
      try {
        const state = await queryCommit(latestCommit.id);
        if (signal?.aborted) {
          break;
        }
        latestState = state;
        const extracted = extractCommit(state);
        if (extracted) {
          latestCommit = extracted;
          commitPhase = extracted.phase;
        }
        lastError = undefined;
        // 仅在终态（applied/failed）或 unknown 时提前结束，保留 maxAttempts 硬上限防无界轮询。
        if (isTerminalCommitPhase(commitPhase) || commitPhase === 'unknown') {
          break;
        }
      } catch (err) {
        lastError = err;
      }
    }
  }

  return {
    reconnected,
    latestState,
    latestCommit,
    commitPhase,
    ...(lastError !== undefined ? { error: lastError } : {}),
  };
}
