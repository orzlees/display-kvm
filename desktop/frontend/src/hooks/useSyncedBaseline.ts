import { useCallback, useEffect, useRef, useState } from 'react';

function defaultIsEqual<T>(a: T, b: T): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) {
    return false;
  }
  try {
    return JSON.stringify(a) === JSON.stringify(b);
  } catch {
    return false;
  }
}

export interface UseSyncedBaselineOptions<T> {
  /** 最新服务端远端快照 */
  remote: T;
  /** 可选受控脏标记；传入 true 时远端更新仅静默刷新基线并标记 remoteUpdated，绝不覆盖本地草稿 */
  dirty?: boolean;
  /** 自定义等值比较函数 */
  isEqual?: (a: T, b: T) => boolean;
}

export interface UseSyncedBaselineResult<T> {
  baseline: T;
  draft: T;
  setDraft: (next: T | ((prev: T) => T)) => void;
  isDirty: boolean;
  remoteUpdated: boolean;
  acceptRemote: () => void;
  resetToBaseline: () => void;
}

/**
 * 双层基线同步 Hook：
 * - 分离维护远端 baseline 与本地编辑 draft；
 * - 本地无未保存修改时，远端快照变化自动同步至 draft；
 * - 本地存在未保存修改（dirty=true）时，仅静默更新 baseline 并置 remoteUpdated=true，避免覆盖用户草稿。
 */
export function useSyncedBaseline<T>({
  remote,
  dirty,
  isEqual = defaultIsEqual,
}: UseSyncedBaselineOptions<T>): UseSyncedBaselineResult<T> {
  const [baseline, setBaseline] = useState<T>(remote);
  const [draft, setDraftState] = useState<T>(remote);
  const [remoteUpdated, setRemoteUpdated] = useState(false);

  const baselineRef = useRef<T>(baseline);
  baselineRef.current = baseline;
  const draftRef = useRef<T>(draft);
  draftRef.current = draft;
  const dirtyPropRef = useRef<boolean | undefined>(dirty);
  dirtyPropRef.current = dirty;
  const isEqualRef = useRef(isEqual);
  isEqualRef.current = isEqual;

  useEffect(() => {
    const eq = isEqualRef.current;
    if (eq(remote, baselineRef.current)) {
      return;
    }
    const isCurrentlyDirty =
      dirtyPropRef.current !== undefined
        ? dirtyPropRef.current
        : !eq(draftRef.current, baselineRef.current);

    baselineRef.current = remote;
    setBaseline(remote);

    if (isCurrentlyDirty) {
      setRemoteUpdated(true);
    } else {
      draftRef.current = remote;
      setDraftState(remote);
      setRemoteUpdated(false);
    }
  }, [remote]);

  const setDraft = useCallback((next: T | ((prev: T) => T)) => {
    setDraftState((prev) => {
      const resolved = typeof next === 'function' ? (next as (prevState: T) => T)(prev) : next;
      draftRef.current = resolved;
      return resolved;
    });
  }, []);

  const acceptRemote = useCallback(() => {
    const latest = baselineRef.current;
    draftRef.current = latest;
    setDraftState(latest);
    setRemoteUpdated(false);
  }, []);

  const resetToBaseline = useCallback(() => {
    const latest = baselineRef.current;
    draftRef.current = latest;
    setDraftState(latest);
    setRemoteUpdated(false);
  }, []);

  const isDirty = dirty !== undefined ? dirty : !isEqual(draft, baseline);

  return {
    baseline,
    draft,
    setDraft,
    isDirty,
    remoteUpdated,
    acceptRemote,
    resetToBaseline,
  };
}
