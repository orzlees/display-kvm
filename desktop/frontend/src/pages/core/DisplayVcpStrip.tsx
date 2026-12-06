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

// 客户端进程内缓存：按 display_id 保留已读取的 VCP 状态，切回标签页或重访显示器页时不重复轮询 DDC 总线。
const vcpClientCache = new Map<DisplayID, DisplayVcpState>();

export function clearDisplayVcpCache(): void {
  vcpClientCache.clear();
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
  const timersRef = useRef<Map<string, number>>(new Map());
  const mountedRef = useRef(true);
  const activeDisplayRef = useRef<DisplayID>(displayId);
  activeDisplayRef.current = displayId;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      for (const timer of timersRef.current.values()) {
        window.clearTimeout(timer);
      }
      timersRef.current.clear();
    };
  }, []);

  const readSerial = useCallback(
    async (targetDisplayId: DisplayID, force: boolean, signal?: AbortSignal) => {
      if (!force) {
        const cached = vcpClientCache.get(targetDisplayId);
        if (cached && !cached.loading) {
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

      // 严格串行逐项读取，避免同一显示器 DDC/CI I2C 总线并发冲突
      for (const spec of FEATURE_SPECS) {
        if (
          signal?.aborted ||
          !mountedRef.current ||
          activeDisplayRef.current !== targetDisplayId
        ) {
          return;
        }
        try {
          const resp = await api.getDisplayVCP(targetDisplayId, spec.code, undefined, signal);
          if (
            signal?.aborted ||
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
        } catch {
          if (
            signal?.aborted ||
            !mountedRef.current ||
            activeDisplayRef.current !== targetDisplayId
          ) {
            return;
          }
          next[spec.key] = { ...emptyFeature(spec.defaultMax), loading: false, supported: false };
        }
      }

      if (signal?.aborted || !mountedRef.current || activeDisplayRef.current !== targetDisplayId) {
        return;
      }

      vcpClientCache.set(targetDisplayId, next);
      setState(next);
    },
    [],
  );

  useEffect(() => {
    const controller = new AbortController();
    void readSerial(displayId, false, controller.signal);
    return () => {
      controller.abort();
    };
  }, [displayId, readSerial]);

  const updateStateAndCache = useCallback(
    (targetDisplayId: DisplayID, updater: (prev: DisplayVcpState) => DisplayVcpState) => {
      setState((prev) => {
        const updated = updater(prev);
        if (activeDisplayRef.current === targetDisplayId && !updated.loading) {
          vcpClientCache.set(targetDisplayId, updated);
        }
        return updated;
      });
    },
    [],
  );

  const sendVcpWrite = useCallback(
    async (targetDisplayId: DisplayID, key: FeatureKey, code: number, value: number) => {
      updateStateAndCache(targetDisplayId, (cur) => ({
        ...cur,
        [key]: { ...cur[key], saving: true },
      }));

      try {
        const resp = await api.setDisplayVCP(targetDisplayId, { code, value });
        if (!mountedRef.current || activeDisplayRef.current !== targetDisplayId) return;

        if (resp.result.error) {
          if (resp.result.error.code === 'unsupported_operation') {
            updateStateAndCache(targetDisplayId, (cur) => ({
              ...cur,
              [key]: { ...cur[key], supported: false, saving: false },
            }));
            return;
          }
          toast({ title: resp.result.error.message, tone: 'danger' });
        }

        const confirmedVal =
          resp.result.observation !== undefined
            ? resp.result.observation.value
            : typeof resp.result.value === 'number'
              ? resp.result.value
              : value;

        updateStateAndCache(targetDisplayId, (cur) => ({
          ...cur,
          [key]: { ...cur[key], value: confirmedVal, saving: false },
        }));
      } catch (err) {
        if (!mountedRef.current || activeDisplayRef.current !== targetDisplayId) return;
        if (err instanceof ApiError && err.code === 'unsupported_operation') {
          updateStateAndCache(targetDisplayId, (cur) => ({
            ...cur,
            [key]: { ...cur[key], supported: false, saving: false },
          }));
          return;
        }
        toast({ title: extractErrorMessage(err), tone: 'danger' });
        updateStateAndCache(targetDisplayId, (cur) => ({
          ...cur,
          [key]: { ...cur[key], saving: false },
        }));
      }
    },
    [toast, updateStateAndCache],
  );

  const scheduleSliderWrite = useCallback(
    (key: FeatureKey, code: number, nextValue: number) => {
      // 立即更新本地滑块视觉值（严格支持 0 值）
      updateStateAndCache(displayId, (cur) => ({
        ...cur,
        [key]: { ...cur[key], value: nextValue },
      }));

      const timerKey = `${displayId}:${code}`;
      const existing = timersRef.current.get(timerKey);
      if (existing !== undefined) {
        window.clearTimeout(existing);
      }
      const timer = window.setTimeout(() => {
        timersRef.current.delete(timerKey);
        void sendVcpWrite(displayId, key, code, nextValue);
      }, VCP_DEBOUNCE_MS);
      timersRef.current.set(timerKey, timer);
    },
    [displayId, sendVcpWrite, updateStateAndCache],
  );

  const commitSliderWrite = useCallback(
    (key: FeatureKey, code: number, nextValue: number) => {
      const timerKey = `${displayId}:${code}`;
      const existing = timersRef.current.get(timerKey);
      if (existing !== undefined) {
        window.clearTimeout(existing);
        timersRef.current.delete(timerKey);
        void sendVcpWrite(displayId, key, code, nextValue);
      }
    },
    [displayId, sendVcpWrite],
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
                        {t('workbench.vcp.mute', 'Muted')}
                      </Badge>
                    )}
                  </span>
                }
                onChange={(checked) => {
                  // MCCS 0x8D 规范：1 表示静音，2 表示取消静音
                  const nextVal = checked ? 1 : 2;
                  updateStateAndCache(displayId, (cur) => ({
                    ...cur,
                    mute: { ...cur.mute, value: nextVal },
                  }));
                  void sendVcpWrite(displayId, 'mute', VCP_CODE.MUTE, nextVal);
                }}
              />
            </div>
          )}
        </div>
      )}
    </Card>
  );
}
