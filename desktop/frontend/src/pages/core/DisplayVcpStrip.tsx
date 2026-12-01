import { useCallback, useEffect, useRef, useState } from 'react';
import { Contrast, Monitor, RefreshCw, Sun, Volume2, VolumeX } from 'lucide-react';
import { Badge, Button, Card, CardHeader, Skeleton, Slider, Switch } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { api, ApiError } from '../../lib/api';
import { VCP_CODE, type DisplayID, type WorkbenchDisplay } from '../../types/api';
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

export interface DisplayVcpStripProps {
  displays: WorkbenchDisplay[];
}

export function DisplayVcpStrip({ displays }: DisplayVcpStripProps) {
  const { t, toast } = useApp();
  const availableDisplays = displays.filter((d) => d.available);
  const displayKey = availableDisplays.map((d) => d.id).join(',');

  const [vcpMap, setVcpMap] = useState<Record<DisplayID, DisplayVcpState>>({});
  const timersRef = useRef<Map<string, number>>(new Map());
  const mountedRef = useRef(true);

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

  const probeDisplay = useCallback(async (displayId: DisplayID, signal?: AbortSignal) => {
    setVcpMap((prev) => ({
      ...prev,
      [displayId]: initialDisplayVcpState(),
    }));

    const results = await Promise.all(
      FEATURE_SPECS.map(async (spec) => {
        try {
          const resp = await api.getDisplayVCP(displayId, spec.code, undefined, signal);
          if (resp.result.error) {
            return { key: spec.key, feature: { ...emptyFeature(spec.defaultMax), loading: false, supported: false } };
          }
          const obs = resp.result.observation;
          const rawVal = obs !== undefined ? obs.value : resp.result.value;
          if (typeof rawVal !== 'number') {
            return { key: spec.key, feature: { ...emptyFeature(spec.defaultMax), loading: false, supported: false } };
          }
          const maxVal =
            obs && typeof obs.max_value === 'number' && obs.max_value > 0
              ? obs.max_value
              : spec.defaultMax;
          return {
            key: spec.key,
            feature: {
              supported: true,
              loading: false,
              value: rawVal,
              max: maxVal,
              saving: false,
            },
          };
        } catch (err) {
          // 硬件/驱动返回不支持或不可达时优雅降级隐藏该控制项，不弹出干扰性报错。
          if (signal?.aborted) {
            return { key: spec.key, feature: { ...emptyFeature(spec.defaultMax), loading: false, supported: false } };
          }
          return { key: spec.key, feature: { ...emptyFeature(spec.defaultMax), loading: false, supported: false } };
        }
      }),
    );

    if (signal?.aborted || !mountedRef.current) return;

    const next: DisplayVcpState = {
      loading: false,
      brightness: emptyFeature(100),
      contrast: emptyFeature(100),
      volume: emptyFeature(100),
      mute: emptyFeature(2),
    };
    for (const item of results) {
      next[item.key] = item.feature;
    }
    setVcpMap((prev) => ({ ...prev, [displayId]: next }));
  }, []);

  useEffect(() => {
    if (!displayKey) {
      setVcpMap({});
      return;
    }
    const controller = new AbortController();
    const ids = displayKey.split(',').filter(Boolean);
    for (const id of ids) {
      void probeDisplay(id, controller.signal);
    }
    return () => {
      controller.abort();
    };
  }, [displayKey, probeDisplay]);

  const sendVcpWrite = useCallback(
    async (displayId: DisplayID, key: FeatureKey, code: number, value: number) => {
      setVcpMap((prev) => {
        const cur = prev[displayId];
        if (!cur) return prev;
        return {
          ...prev,
          [displayId]: {
            ...cur,
            [key]: { ...cur[key], saving: true },
          },
        };
      });

      try {
        const resp = await api.setDisplayVCP(displayId, { code, value });
        if (!mountedRef.current) return;

        if (resp.result.error) {
          if (resp.result.error.code === 'unsupported_operation') {
            setVcpMap((prev) => {
              const cur = prev[displayId];
              if (!cur) return prev;
              return {
                ...prev,
                [displayId]: {
                  ...cur,
                  [key]: { ...cur[key], supported: false, saving: false },
                },
              };
            });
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

        setVcpMap((prev) => {
          const cur = prev[displayId];
          if (!cur) return prev;
          return {
            ...prev,
            [displayId]: {
              ...cur,
              [key]: { ...cur[key], value: confirmedVal, saving: false },
            },
          };
        });
      } catch (err) {
        if (!mountedRef.current) return;
        if (err instanceof ApiError && err.code === 'unsupported_operation') {
          setVcpMap((prev) => {
            const cur = prev[displayId];
            if (!cur) return prev;
            return {
              ...prev,
              [displayId]: {
                ...cur,
                [key]: { ...cur[key], supported: false, saving: false },
              },
            };
          });
          return;
        }
        toast({ title: extractErrorMessage(err), tone: 'danger' });
        setVcpMap((prev) => {
          const cur = prev[displayId];
          if (!cur) return prev;
          return {
            ...prev,
            [displayId]: {
              ...cur,
              [key]: { ...cur[key], saving: false },
            },
          };
        });
      }
    },
    [toast],
  );

  const scheduleSliderWrite = useCallback(
    (displayId: DisplayID, key: FeatureKey, code: number, nextValue: number) => {
      // 立即更新本地滑块视觉值（严格支持 0 值）
      setVcpMap((prev) => {
        const cur = prev[displayId];
        if (!cur) return prev;
        return {
          ...prev,
          [displayId]: {
            ...cur,
            [key]: { ...cur[key], value: nextValue },
          },
        };
      });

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
    [sendVcpWrite],
  );

  const commitSliderWrite = useCallback(
    (displayId: DisplayID, key: FeatureKey, code: number, nextValue: number) => {
      const timerKey = `${displayId}:${code}`;
      const existing = timersRef.current.get(timerKey);
      if (existing !== undefined) {
        window.clearTimeout(existing);
        timersRef.current.delete(timerKey);
        void sendVcpWrite(displayId, key, code, nextValue);
      }
    },
    [sendVcpWrite],
  );

  if (availableDisplays.length === 0) {
    return null;
  }

  // 检查是否至少有一台显示器处于加载中或支持任一 VCP 特性；全不支持时自动折叠隐藏控制面板
  const anyLoading = availableDisplays.some((d) => (vcpMap[d.id]?.loading ?? true));
  const supportedDisplays = availableDisplays.filter((d) => {
    const st = vcpMap[d.id];
    if (!st) return false;
    return st.loading || st.brightness.supported || st.contrast.supported || st.volume.supported || st.mute.supported;
  });

  if (!anyLoading && supportedDisplays.length === 0) {
    return null;
  }

  return (
    <section aria-label={t('workbench.live_controls', 'Live Display Controls')} className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-[13px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
          {t('workbench.live_controls', 'Live Display Controls')}
        </h2>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
        {supportedDisplays.map((display) => {
          const st = vcpMap[display.id] ?? initialDisplayVcpState();
          const hasAnySlider = st.brightness.supported || st.contrast.supported || st.volume.supported;
          const isMuted = st.mute.value === 1;

          return (
            <Card key={display.id} padding="md" data-vcp-display={display.id}>
              <CardHeader
                className="mb-3"
                title={
                  <span className="inline-flex items-center gap-2">
                    <Monitor className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
                    <span className="truncate">{display.name}</span>
                  </span>
                }
                action={
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => void probeDisplay(display.id)}
                    disabled={st.loading}
                    aria-label={`${t('common.refresh', 'Refresh')} ${display.name}`}
                    icon={<RefreshCw className={['h-3.5 w-3.5', st.loading ? 'animate-spin' : ''].join(' ')} />}
                  />
                }
              />

              {st.loading ? (
                <div className="space-y-3" aria-label={t('workbench.vcp.loading', 'Reading display controls…')}>
                  <Skeleton height={12} width="40%" />
                  <Skeleton height={8} width="100%" />
                  <Skeleton height={12} width="35%" />
                  <Skeleton height={8} width="100%" />
                </div>
              ) : (
                <div className="space-y-3.5">
                  {st.brightness.supported && (
                    <Slider
                      label={t('workbench.vcp.brightness', 'Brightness')}
                      icon={<Sun className="h-3.5 w-3.5" aria-hidden="true" />}
                      min={0}
                      max={st.brightness.max}
                      value={st.brightness.value}
                      valueLabel={`${st.brightness.value}`}
                      onChange={(val) =>
                        scheduleSliderWrite(display.id, 'brightness', VCP_CODE.BRIGHTNESS, val)
                      }
                      onCommit={(val) =>
                        commitSliderWrite(display.id, 'brightness', VCP_CODE.BRIGHTNESS, val)
                      }
                    />
                  )}

                  {st.contrast.supported && (
                    <Slider
                      label={t('workbench.vcp.contrast', 'Contrast')}
                      icon={<Contrast className="h-3.5 w-3.5" aria-hidden="true" />}
                      min={0}
                      max={st.contrast.max}
                      value={st.contrast.value}
                      valueLabel={`${st.contrast.value}`}
                      onChange={(val) =>
                        scheduleSliderWrite(display.id, 'contrast', VCP_CODE.CONTRAST, val)
                      }
                      onCommit={(val) =>
                        commitSliderWrite(display.id, 'contrast', VCP_CODE.CONTRAST, val)
                      }
                    />
                  )}

                  {st.volume.supported && (
                    <Slider
                      label={t('workbench.vcp.volume', 'Volume')}
                      icon={<Volume2 className="h-3.5 w-3.5" aria-hidden="true" />}
                      min={0}
                      max={st.volume.max}
                      value={st.volume.value}
                      valueLabel={`${st.volume.value}`}
                      onChange={(val) =>
                        scheduleSliderWrite(display.id, 'volume', VCP_CODE.VOLUME, val)
                      }
                      onCommit={(val) =>
                        commitSliderWrite(display.id, 'volume', VCP_CODE.VOLUME, val)
                      }
                    />
                  )}

                  {st.mute.supported && (
                    <div
                      className={[
                        hasAnySlider ? 'pt-2.5 border-t border-[var(--border-subtle)]' : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                    >
                      <Switch
                        size="sm"
                        checked={isMuted}
                        disabled={st.mute.saving}
                        label={
                          <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-[var(--text-secondary)]">
                            {isMuted ? (
                              <VolumeX className="h-3.5 w-3.5 text-[var(--warning)]" aria-hidden="true" />
                            ) : (
                              <Volume2 className="h-3.5 w-3.5 text-[var(--text-tertiary)]" aria-hidden="true" />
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
                          setVcpMap((prev) => {
                            const cur = prev[display.id];
                            if (!cur) return prev;
                            return {
                              ...prev,
                              [display.id]: {
                                ...cur,
                                mute: { ...cur.mute, value: nextVal },
                              },
                            };
                          });
                          void sendVcpWrite(display.id, 'mute', VCP_CODE.MUTE, nextVal);
                        }}
                      />
                    </div>
                  )}
                </div>
              )}
            </Card>
          );
        })}
      </div>
    </section>
  );
}
