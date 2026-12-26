import { Contrast, Monitor, RefreshCw, Sun, Volume2, VolumeX } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Badge, Button, Card, CardHeader, Skeleton, Slider, Switch } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import { type DisplayID, VCP_CODE } from '../../types/api';
import { extractErrorMessage } from './format';

const VCP_DEBOUNCE_MS = 180;

interface VcpFeatureState {
  supported: boolean;
  loading: boolean;
  value: number;
  max: number;
  saving: boolean;
}

interface DisplayVcpState {
  loading: boolean;
  brightness: VcpFeatureState;
  contrast: VcpFeatureState;
  volume: VcpFeatureState;
  mute: VcpFeatureState;
}

function emptyFeature(defaultMax = 100): VcpFeatureState {
  return { supported: false, loading: true, value: 0, max: defaultMax, saving: false };
}

function initialDisplayVcpState(): DisplayVcpState {
  return {
    loading: true,
    brightness: emptyFeature(100),
    contrast: emptyFeature(100),
    volume: emptyFeature(100),
    mute: emptyFeature(2),
  };
}

type FeatureKey = 'brightness' | 'contrast' | 'volume' | 'mute';

const FEATURE_SPECS: Array<{ key: FeatureKey; code: number; defaultMax: number }> = [
  { key: 'brightness', code: VCP_CODE.BRIGHTNESS, defaultMax: 100 },
  { key: 'contrast', code: VCP_CODE.CONTRAST, defaultMax: 100 },
  { key: 'volume', code: VCP_CODE.VOLUME, defaultMax: 100 },
  { key: 'mute', code: VCP_CODE.MUTE, defaultMax: 2 },
];

const FEATURE_CODE_MAP: Record<FeatureKey, number> = {
  brightness: VCP_CODE.BRIGHTNESS,
  contrast: VCP_CODE.CONTRAST,
  volume: VCP_CODE.VOLUME,
  mute: VCP_CODE.MUTE,
};

interface DisplayWriteQueue {
  inFlight: boolean;
  // 按特性分槽存储待写尾帧（同特性覆盖、异特性按插入顺序 FIFO 串行发送）
  pending: Map<FeatureKey, number>;
  // 记录各特性最近一次经硬件读回或成功写入确认的值，用于失败回滚
  confirmed: Partial<Record<FeatureKey, number>>;
}

interface PendingTimerEntry {
  timer: number;
  displayId: DisplayID;
  key: FeatureKey;
  value: number;
}

// 客户端进程内缓存与世代号：按 display_id 保留已读取的 VCP 状态，切回标签页或重访显示器页时不重复轮询 DDC 总线；
// 调用 clearDisplayVcpCache() 时递增 vcpCacheEpoch，阻断重绑前旧屏在途慢写倒灌新缓存。
const vcpClientCache = new Map<DisplayID, DisplayVcpState>();
const writeQueues = new Map<DisplayID, DisplayWriteQueue>();
let vcpCacheEpoch = 0;

function getWriteQueue(displayId: DisplayID): DisplayWriteQueue {
  let q = writeQueues.get(displayId);
  if (!q) {
    q = { inFlight: false, pending: new Map(), confirmed: {} };
    writeQueues.set(displayId, q);
  }
  return q;
}

export function clearDisplayVcpCache(): void {
  vcpCacheEpoch += 1;
  vcpClientCache.clear();
  for (const [id, q] of writeQueues.entries()) {
    q.pending.clear();
    q.confirmed = {};
    if (!q.inFlight) {
      writeQueues.delete(id);
    }
  }
}

export interface DisplayVcpPanelProps {
  displayId: DisplayID;
  displayName: string;
}

/**
 * 单屏画质与音量控制面板（位于「显示器」页二级标签「画质与音量」）。
 * 仅在打开该标签页且无内存缓存时，严格按串行顺序逐项读取 0x10/0x12/0x62/0x8D，避免 DDC 总线并发争抢导致 OSD 跳动。
 */
export function DisplayVcpPanel({ displayId, displayName }: DisplayVcpPanelProps) {
  const { t, toast } = useApp();

  const [state, setState] = useState<DisplayVcpState>(
    () => vcpClientCache.get(displayId) ?? initialDisplayVcpState(),
  );
  const timersRef = useRef<Map<string, PendingTimerEntry>>(new Map());
  const readAbortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const activeDisplayRef = useRef<DisplayID>(displayId);
  activeDisplayRef.current = displayId;

  const syncCacheAndView = useCallback(
    (
      targetDisplayId: DisplayID,
      capturedEpoch: number,
      updater: (prev: DisplayVcpState) => DisplayVcpState,
    ) => {
      // 世代匹配前提下无条件写入/回滚 vcpClientCache[originId]，仅 React setState 守卫 mountedRef && activeDisplayRef
      if (capturedEpoch !== vcpCacheEpoch) {
        return;
      }
      const existingCache = vcpClientCache.get(targetDisplayId);
      if (existingCache && !existingCache.loading) {
        const nextCache = updater(existingCache);
        if (!nextCache.loading) {
          vcpClientCache.set(targetDisplayId, nextCache);
        }
      }
      if (mountedRef.current && activeDisplayRef.current === targetDisplayId) {
        setState((prev) => {
          if (prev.loading) return prev;
          const nextView = updater(prev);
          if (
            !nextView.loading &&
            capturedEpoch === vcpCacheEpoch &&
            vcpClientCache.has(targetDisplayId)
          ) {
            vcpClientCache.set(targetDisplayId, nextView);
          }
          return nextView;
        });
      }
    },
    [],
  );

  const drainWriteQueue = useCallback(
    (targetDisplayId: DisplayID) => {
      const queue = writeQueues.get(targetDisplayId);
      if (!queue || queue.inFlight) return;
      const iter = queue.pending.entries().next();
      if (iter.done) {
        return;
      }

      const [key, value] = iter.value;
      queue.pending.delete(key);
      const code = FEATURE_CODE_MAP[key];
      const capturedEpoch = vcpCacheEpoch;
      queue.inFlight = true;

      // 发起当前活跃屏的写入前取消在途读取，防止慢读回覆写乐观状态或争抢 DDC 总线
      if (activeDisplayRef.current === targetDisplayId) {
        readAbortRef.current?.abort();
      }

      void (async () => {
        try {
          const resp = await api.setDisplayVCP(targetDisplayId, { code, value });
          if (capturedEpoch !== vcpCacheEpoch) return;

          if (resp.result.error) {
            if (resp.result.error.code === 'unsupported_operation') {
              syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
                ...cur,
                [key]: { ...cur[key], supported: false, saving: queue.pending.has(key) },
              }));
              return;
            }
            if (mountedRef.current) {
              toast({ title: resp.result.error.message, tone: 'danger' });
            }
            if (!queue.pending.has(key)) {
              const rollbackVal = queue.confirmed[key];
              syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
                ...cur,
                [key]: {
                  ...cur[key],
                  value: typeof rollbackVal === 'number' ? rollbackVal : cur[key].value,
                  saving: false,
                },
              }));
            }
            return;
          }

          const confirmedVal =
            resp.result.observation !== undefined
              ? resp.result.observation.value
              : typeof resp.result.value === 'number'
                ? resp.result.value
                : value;

          queue.confirmed[key] = confirmedVal;

          if (!queue.pending.has(key)) {
            syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
              ...cur,
              [key]: { ...cur[key], value: confirmedVal, saving: false },
            }));
          }
        } catch (err) {
          if (capturedEpoch !== vcpCacheEpoch) return;
          if (err instanceof ApiError && err.code === 'unsupported_operation') {
            syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
              ...cur,
              [key]: { ...cur[key], supported: false, saving: queue.pending.has(key) },
            }));
            return;
          }
          if (mountedRef.current) {
            toast({ title: extractErrorMessage(err), tone: 'danger' });
          }
          if (!queue.pending.has(key)) {
            const rollbackVal = queue.confirmed[key];
            syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
              ...cur,
              [key]: {
                ...cur[key],
                value: typeof rollbackVal === 'number' ? rollbackVal : cur[key].value,
                saving: false,
              },
            }));
          }
        } finally {
          queue.inFlight = false;
          if (queue.pending.size > 0) {
            drainWriteQueue(targetDisplayId);
          }
        }
      })();
    },
    [syncCacheAndView, toast],
  );

  const enqueueVcpWrite = useCallback(
    (targetDisplayId: DisplayID, key: FeatureKey, nextValue: number) => {
      const capturedEpoch = vcpCacheEpoch;
      const queue = getWriteQueue(targetDisplayId);
      // 首次写入若尚无 confirmed 记录，先从当前缓存/状态快照补齐回滚基线
      if (queue.confirmed[key] === undefined) {
        const baselineSource =
          vcpClientCache.get(targetDisplayId) ??
          (activeDisplayRef.current === targetDisplayId ? state : undefined);
        if (baselineSource && !baselineSource.loading && baselineSource[key].supported) {
          queue.confirmed[key] = baselineSource[key].value;
        }
      }
      if (activeDisplayRef.current === targetDisplayId) {
        readAbortRef.current?.abort();
      }
      queue.pending.set(key, nextValue);
      syncCacheAndView(targetDisplayId, capturedEpoch, (cur) => ({
        ...cur,
        [key]: { ...cur[key], value: nextValue, saving: true },
      }));
      drainWriteQueue(targetDisplayId);
    },
    [drainWriteQueue, state, syncCacheAndView],
  );

  const enqueueVcpWriteRef = useRef(enqueueVcpWrite);
  enqueueVcpWriteRef.current = enqueueVcpWrite;

  const flushTimers = useCallback((onlyDisplayId?: DisplayID) => {
    for (const [timerKey, entry] of Array.from(timersRef.current.entries())) {
      if (onlyDisplayId !== undefined && entry.displayId !== onlyDisplayId) {
        continue;
      }
      window.clearTimeout(entry.timer);
      timersRef.current.delete(timerKey);
      enqueueVcpWriteRef.current(entry.displayId, entry.key, entry.value);
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      flushTimers();
    };
  }, [flushTimers]);

  const readSerial = useCallback(async (targetDisplayId: DisplayID, force: boolean) => {
    if (force) {
      // 强制重读前取消当前显示器待发防抖定时器，避免到期写请求中止手动重读；并回退仅停留在乐观态的缓存值
      const q = getWriteQueue(targetDisplayId);
      for (const [timerKey, entry] of Array.from(timersRef.current.entries())) {
        if (entry.displayId !== targetDisplayId) continue;
        window.clearTimeout(entry.timer);
        timersRef.current.delete(timerKey);
        const cached = vcpClientCache.get(targetDisplayId);
        const rollbackVal = q.confirmed[entry.key];
        if (
          cached &&
          !cached.loading &&
          !q.pending.has(entry.key) &&
          typeof rollbackVal === 'number'
        ) {
          vcpClientCache.set(targetDisplayId, {
            ...cached,
            [entry.key]: { ...cached[entry.key], value: rollbackVal },
          });
        }
      }
    }
    // 自动与手动重读共用 readAbortRef 单飞取消
    readAbortRef.current?.abort();
    const controller = new AbortController();
    readAbortRef.current = controller;
    const signal = controller.signal;
    const capturedEpoch = vcpCacheEpoch;

    try {
      if (!force) {
        const cached = vcpClientCache.get(targetDisplayId);
        if (cached && !cached.loading) {
          const q = getWriteQueue(targetDisplayId);
          for (const spec of FEATURE_SPECS) {
            if (cached[spec.key].supported && q.confirmed[spec.key] === undefined) {
              q.confirmed[spec.key] = cached[spec.key].value;
            }
          }
          setState(cached);
          return;
        }
      }

      setState(initialDisplayVcpState());

      const next: DisplayVcpState = {
        loading: false,
        brightness: { ...emptyFeature(100), loading: false },
        contrast: { ...emptyFeature(100), loading: false },
        volume: { ...emptyFeature(100), loading: false },
        mute: { ...emptyFeature(2), loading: false },
      };

      const readConfirmed: Partial<Record<FeatureKey, number>> = {};

      // 严格串行逐项读取，避免同一显示器 DDC/CI I2C 总线并发冲突
      for (const spec of FEATURE_SPECS) {
        if (
          signal.aborted ||
          capturedEpoch !== vcpCacheEpoch ||
          !mountedRef.current ||
          activeDisplayRef.current !== targetDisplayId
        ) {
          return;
        }
        try {
          const resp = await api.getDisplayVCP(targetDisplayId, spec.code, undefined, signal);
          if (
            signal.aborted ||
            capturedEpoch !== vcpCacheEpoch ||
            !mountedRef.current ||
            activeDisplayRef.current !== targetDisplayId
          ) {
            return;
          }
          if (resp.result.error) {
            next[spec.key] = { ...emptyFeature(spec.defaultMax), loading: false, supported: false };
            continue;
          }
          const obs = resp.result.observation;
          const rawVal = obs !== undefined ? obs.value : resp.result.value;
          if (typeof rawVal !== 'number') {
            next[spec.key] = { ...emptyFeature(spec.defaultMax), loading: false, supported: false };
            continue;
          }
          const maxVal =
            obs && typeof obs.max_value === 'number' && obs.max_value > 0
              ? obs.max_value
              : spec.defaultMax;
          next[spec.key] = {
            supported: true,
            loading: false,
            value: rawVal,
            max: maxVal,
            saving: false,
          };
          readConfirmed[spec.key] = rawVal;
        } catch {
          if (
            signal.aborted ||
            capturedEpoch !== vcpCacheEpoch ||
            !mountedRef.current ||
            activeDisplayRef.current !== targetDisplayId
          ) {
            return;
          }
          next[spec.key] = { ...emptyFeature(spec.defaultMax), loading: false, supported: false };
        }
      }

      if (
        signal.aborted ||
        capturedEpoch !== vcpCacheEpoch ||
        !mountedRef.current ||
        activeDisplayRef.current !== targetDisplayId
      ) {
        return;
      }

      const queue = getWriteQueue(targetDisplayId);
      for (const spec of FEATURE_SPECS) {
        if (typeof readConfirmed[spec.key] === 'number') {
          queue.confirmed[spec.key] = readConfirmed[spec.key];
        }
      }
      vcpClientCache.set(targetDisplayId, next);
      setState(next);
    } finally {
      if (readAbortRef.current === controller) {
        readAbortRef.current = null;
        // 若活跃屏的强制重读被并发写入 abort（未被新读取接管），立即从缓存恢复视图避免卡死骨架屏
        if (
          signal.aborted &&
          mountedRef.current &&
          activeDisplayRef.current === targetDisplayId &&
          capturedEpoch === vcpCacheEpoch
        ) {
          const cached = vcpClientCache.get(targetDisplayId);
          if (cached && !cached.loading) {
            setState(cached);
          }
        }
      }
    }
  }, []);

  useEffect(() => {
    const originId = displayId;
    void readSerial(originId, false);
    return () => {
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      flushTimers(originId);
    };
  }, [displayId, flushTimers, readSerial]);

  const scheduleSliderWrite = useCallback(
    (key: FeatureKey, code: number, nextValue: number) => {
      const originId = displayId;
      const capturedEpoch = vcpCacheEpoch;
      const queue = getWriteQueue(originId);
      if (queue.confirmed[key] === undefined) {
        const baselineSource =
          vcpClientCache.get(originId) ??
          (activeDisplayRef.current === originId ? state : undefined);
        if (baselineSource && !baselineSource.loading && baselineSource[key].supported) {
          queue.confirmed[key] = baselineSource[key].value;
        }
      }
      // 开始拖动即中止在途读取，防止慢读回覆盖当前拖动值
      readAbortRef.current?.abort();
      // 立即更新本地滑块视觉值（严格支持 0 值）
      syncCacheAndView(originId, capturedEpoch, (cur) => ({
        ...cur,
        [key]: { ...cur[key], value: nextValue },
      }));

      const timerKey = `${originId}:${code}`;
      const existing = timersRef.current.get(timerKey);
      if (existing !== undefined) {
        window.clearTimeout(existing.timer);
      }
      const timer = window.setTimeout(() => {
        timersRef.current.delete(timerKey);
        enqueueVcpWriteRef.current(originId, key, nextValue);
      }, VCP_DEBOUNCE_MS);
      timersRef.current.set(timerKey, { timer, displayId: originId, key, value: nextValue });
    },
    [displayId, state, syncCacheAndView],
  );

  const commitSliderWrite = useCallback(
    (key: FeatureKey, code: number, nextValue: number) => {
      const originId = displayId;
      const timerKey = `${originId}:${code}`;
      const existing = timersRef.current.get(timerKey);
      // 仅当存在挂起的防抖定时器时提交，确保 onPointerUp 后紧随 onPointerCancel 幂等不重发
      if (existing !== undefined) {
        window.clearTimeout(existing.timer);
        timersRef.current.delete(timerKey);
        enqueueVcpWriteRef.current(originId, key, nextValue);
      }
    },
    [displayId],
  );

  const hasAnySlider =
    state.brightness.supported || state.contrast.supported || state.volume.supported;
  const hasAnyControl = hasAnySlider || state.mute.supported;
  const isMuted = state.mute.value === 1;

  return (
    <Card
      padding="md"
      data-vcp-display={displayId}
      data-testid="display-vcp-panel"
      className="space-y-4"
    >
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex items-center gap-2">
            <Monitor className="h-4 w-4 text-[var(--accent)]" aria-hidden="true" />
            <span>
              {t('displays.vcp_controlling', { name: displayName }, `正在调节：${displayName}`)}
            </span>
          </span>
        }
        description={t(
          'displays.vcp_hint',
          '仅在打开本标签页时逐项读取一次参数并缓存，避免频繁打扰显示器硬件菜单。',
        )}
        action={
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void readSerial(displayId, true)}
            disabled={state.loading}
            icon={
              <RefreshCw
                className={['h-3.5 w-3.5', state.loading ? 'animate-spin' : ''].join(' ')}
              />
            }
          >
            {t('displays.vcp_reread', '重新读取')}
          </Button>
        }
      />

      {state.loading ? (
        <div
          role="status"
          className="space-y-3"
          aria-label={t('workbench.vcp.loading', 'Reading display controls…')}
        >
          <Skeleton height={12} width="38%" />
          <Skeleton height={8} width="100%" />
          <Skeleton height={12} width="32%" />
          <Skeleton height={8} width="100%" />
        </div>
      ) : !hasAnyControl ? (
        <div className="rounded-[var(--radius-md)] border border-dashed border-[var(--border-default)] bg-[var(--bg-surface-subtle)] px-4 py-5 text-center space-y-1.5">
          <p className="text-[13px] font-medium text-[var(--text-primary)]">
            {t('workbench.vcp.read_failed', '此显示器暂不支持亮度 / 对比度 / 音量 DDC 读取')}
          </p>
          <p className="text-[12px] text-[var(--text-secondary)]">
            {t(
              'displays.vcp_unsupported_hint',
              '部分 HDMI 线缆、扩展坞或显示器固件会限制 VCP 读回，不影响在「输入端口与测试」中尝试切换输入口。',
            )}
          </p>
        </div>
      ) : (
        <div className="space-y-4">
          {state.brightness.supported && (
            <Slider
              label={t('workbench.vcp.brightness', 'Brightness')}
              icon={<Sun className="h-3.5 w-3.5" aria-hidden="true" />}
              min={0}
              max={state.brightness.max}
              value={state.brightness.value}
              valueLabel={`${state.brightness.value}`}
              onChange={(val) => scheduleSliderWrite('brightness', VCP_CODE.BRIGHTNESS, val)}
              onCommit={(val) => commitSliderWrite('brightness', VCP_CODE.BRIGHTNESS, val)}
            />
          )}

          {state.contrast.supported && (
            <Slider
              label={t('workbench.vcp.contrast', 'Contrast')}
              icon={<Contrast className="h-3.5 w-3.5" aria-hidden="true" />}
              min={0}
              max={state.contrast.max}
              value={state.contrast.value}
              valueLabel={`${state.contrast.value}`}
              onChange={(val) => scheduleSliderWrite('contrast', VCP_CODE.CONTRAST, val)}
              onCommit={(val) => commitSliderWrite('contrast', VCP_CODE.CONTRAST, val)}
            />
          )}

          {state.volume.supported && (
            <Slider
              label={t('workbench.vcp.volume', 'Volume')}
              icon={<Volume2 className="h-3.5 w-3.5" aria-hidden="true" />}
              min={0}
              max={state.volume.max}
              value={state.volume.value}
              valueLabel={`${state.volume.value}`}
              onChange={(val) => scheduleSliderWrite('volume', VCP_CODE.VOLUME, val)}
              onCommit={(val) => commitSliderWrite('volume', VCP_CODE.VOLUME, val)}
            />
          )}

          {state.mute.supported && (
            <div
              className={[hasAnySlider ? 'pt-3 border-t border-[var(--border-subtle)]' : '']
                .filter(Boolean)
                .join(' ')}
            >
              <Switch
                size="sm"
                checked={isMuted}
                disabled={state.mute.saving}
                label={
                  <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-[var(--text-secondary)]">
                    {isMuted ? (
                      <VolumeX className="h-3.5 w-3.5 text-[var(--warning)]" aria-hidden="true" />
                    ) : (
                      <Volume2
                        className="h-3.5 w-3.5 text-[var(--text-tertiary)]"
                        aria-hidden="true"
                      />
                    )}
                    <span>{t('workbench.vcp.mute', 'Mute')}</span>
                    {isMuted && (
                      <Badge tone="warning" size="sm">
                        {t('workbench.vcp.muted', 'Muted')}
                      </Badge>
                    )}
                  </span>
                }
                onChange={(checked) => {
                  // MCCS 0x8D 规范：1 表示静音，2 表示取消静音
                  const nextVal = checked ? 1 : 2;
                  enqueueVcpWrite(displayId, 'mute', nextVal);
                }}
              />
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
