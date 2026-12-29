import { type MutableRefObject, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { type TranslateFn, useDaemon, useI18n } from '../context/AppContext';
import { api, toApiError } from '../lib/api';
import type { UpdateConfigPutRequest, UpdateViewResponse } from '../types/update';
import { isUpdateActiveStatus, isUpdateViewResponse } from '../types/update';
import {
  buildCheckNotice,
  classifyRestartError,
  classifyUpdateError,
  errNotice,
  type UpdateInlineNotice,
} from './updateNotice';

export type { UpdateInlineNotice } from './updateNotice';

interface UpdateSyncRefs {
  mounted: MutableRefObject<boolean>;
  view: MutableRefObject<UpdateViewResponse | null>;
  applyingRestart: MutableRefObject<boolean>;
  epoch: MutableRefObject<number>;
  loadAbort: MutableRefObject<AbortController | null>;
}

function useUpdateRefresh(
  refs: UpdateSyncRefs,
  setUpdateView: (next: UpdateViewResponse | null) => void,
) {
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const loadSeqRef = useRef(0);

  useEffect(() => () => refs.loadAbort.current?.abort(), [refs]);

  const refreshUpdate = useCallback(
    async (opts?: { silent?: boolean }) => {
      if (refs.applyingRestart.current) return;
      refs.loadAbort.current?.abort();
      const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
      refs.loadAbort.current = controller;
      const seq = ++loadSeqRef.current;
      const epoch = refs.epoch.current;
      const isStale = () =>
        !refs.mounted.current ||
        Boolean(controller?.signal.aborted) ||
        seq !== loadSeqRef.current ||
        epoch !== refs.epoch.current ||
        refs.applyingRestart.current;
      if (!opts?.silent) setLoading(true);
      try {
        const next = await api.getUpdate(controller?.signal);
        if (isStale()) return;
        if (isUpdateViewResponse(next)) {
          setUpdateView(next);
          setLoadError(null);
        }
      } catch (err) {
        const apiErr = toApiError(err, 'transport');
        if (isStale() || apiErr.code === 'canceled') return;
        // 仅已有缓存视图时的静默刷新保留旧视图；首屏无视图失败必须暴露内联告警与重试入口
        if (!opts?.silent || refs.view.current === null) {
          setLoadError(apiErr.message);
        }
      } finally {
        if (refs.loadAbort.current === controller) refs.loadAbort.current = null;
        if (refs.mounted.current && !opts?.silent && seq === loadSeqRef.current) setLoading(false);
      }
    },
    [refs, setUpdateView],
  );

  return { loading, loadError, setLoadError, refreshUpdate };
}

interface ActionDeps {
  refs: UpdateSyncRefs;
  invalidateLoads: () => void;
  setUpdateView: (next: UpdateViewResponse | null) => void;
  setApplyingUpdateRestart: (v: boolean) => void;
  setLoadError: (err: string | null) => void;
  setNotice: (notice: UpdateInlineNotice | null) => void;
  refreshUpdate: (opts?: { silent?: boolean }) => Promise<void>;
  t: TranslateFn;
}

function useUpdateMutationActions(deps: ActionDeps) {
  const { refs, invalidateLoads, setUpdateView, setLoadError, setNotice, t } = deps;
  const [savingConfig, setSavingConfig] = useState(false);
  const [checking, setChecking] = useState(false);
  const [staging, setStaging] = useState(false);

  const runViewOp = useCallback(
    async (
      setBusy: (v: boolean) => void,
      request: () => Promise<UpdateViewResponse>,
      onSuccess: (next: UpdateViewResponse) => UpdateInlineNotice | null,
      onError: (err: unknown) => UpdateInlineNotice,
    ): Promise<boolean> => {
      setBusy(true);
      setNotice(null);
      invalidateLoads();
      try {
        const next = await request();
        if (!refs.mounted.current) return true;
        if (refs.applyingRestart.current && next.state?.status !== 'applied_relaunching') {
          return true;
        }
        if (isUpdateViewResponse(next)) {
          invalidateLoads();
          setUpdateView(next);
          setLoadError(null);
          const msg = onSuccess(next);
          if (msg) setNotice(msg);
        }
        return true;
      } catch (err) {
        if (refs.mounted.current) setNotice(onError(err));
        return false;
      } finally {
        if (refs.mounted.current) setBusy(false);
      }
    },
    [invalidateLoads, refs, setLoadError, setNotice, setUpdateView],
  );

  const saveConfig = useCallback(
    (patch: UpdateConfigPutRequest) =>
      runViewOp(
        setSavingConfig,
        () => api.updateUpdateConfig(patch),
        () => ({ tone: 'success', message: t('settings.update.notice.config_saved', 'Saved.') }),
        (err) => classifyUpdateError('config', err, t),
      ),
    [runViewOp, t],
  );

  const checkNow = useCallback(
    (force = false) =>
      runViewOp(
        setChecking,
        () => api.checkForUpdate({ force }),
        (next) => buildCheckNotice(next, t),
        (err) => classifyUpdateError('trigger', err, t),
      ),
    [runViewOp, t],
  );

  const stageNow = useCallback(
    (force = false) =>
      runViewOp(
        setStaging,
        () => api.stageUpdate({ force }),
        (next) =>
          isUpdateActiveStatus(next.state.status)
            ? {
                tone: 'info',
                message: t('settings.update.notice.stage_started', 'Staging.'),
                transientForActive: true,
              }
            : null,
        (err) => classifyUpdateError('trigger', err, t),
      ),
    [runViewOp, t],
  );

  return { savingConfig, checking, staging, saveConfig, checkNow, stageNow };
}

function useApplyRestartAction(deps: ActionDeps) {
  const {
    refs,
    invalidateLoads,
    setUpdateView,
    setApplyingUpdateRestart,
    setNotice,
    refreshUpdate,
    t,
  } = deps;
  const [applyingRestart, setApplyingRestart] = useState(false);
  const [restartTargetVersion, setRestartTargetVersion] = useState<string | null>(null);

  const applyRestart = useCallback(async (): Promise<boolean> => {
    setApplyingRestart(true);
    setNotice(null);
    // 发起前进入重启抑制态并作废在途 GET，防止后端 StopDaemon 瞬间触发离线红灯闪烁或旧快照回写
    refs.applyingRestart.current = true;
    invalidateLoads();
    setApplyingUpdateRestart(true);
    try {
      const res = await api.applyUpdateRestart();
      if (!refs.mounted.current) return true;
      const targetVersion = res.target_version || refs.view.current?.state?.target_version || '';
      invalidateLoads();
      setRestartTargetVersion(targetVersion || null);
      if (refs.view.current) {
        setUpdateView({
          ...refs.view.current,
          can_apply_restart: false,
          state: {
            ...refs.view.current.state,
            status: 'applied_relaunching',
            target_version: targetVersion || refs.view.current.state.target_version,
          },
        });
      }
      setNotice({
        tone: 'info',
        message: t('settings.update.notice.restarting', { version: targetVersion }),
      });
      return true;
    } catch (err) {
      // 仅请求失败时立即复位抑制态，确保 409 自动刷新与后续重试不被阻塞
      refs.applyingRestart.current = false;
      setApplyingUpdateRestart(false);
      if (refs.mounted.current) {
        const { notice: errMsg, shouldRefresh } = classifyRestartError(err, t);
        setNotice(errMsg);
        if (shouldRefresh) void refreshUpdate({ silent: true });
      }
      return false;
    } finally {
      if (refs.mounted.current) setApplyingRestart(false);
    }
  }, [invalidateLoads, refs, refreshUpdate, setApplyingUpdateRestart, setNotice, setUpdateView, t]);

  return { applyingRestart, restartTargetVersion, applyRestart };
}

function useOpenReleaseAction(deps: ActionDeps) {
  const { refs, setNotice, t } = deps;
  const [openingRelease, setOpeningRelease] = useState(false);

  const openRelease = useCallback(
    async (explicitUrl?: string): Promise<boolean> => {
      const targetUrl = (explicitUrl ?? refs.view.current?.state?.release_url ?? '').trim();
      if (!targetUrl) {
        setNotice({
          tone: 'warning',
          message: t('settings.update.error.no_release_url', 'No URL.'),
        });
        return false;
      }
      setOpeningRelease(true);
      setNotice(null);
      try {
        await api.openUpdateRelease(targetUrl);
        if (refs.mounted.current) {
          setNotice({
            tone: 'info',
            message: t('settings.update.notice.release_opened', 'Opened.'),
          });
        }
        return true;
      } catch (err) {
        if (refs.mounted.current) {
          setNotice(
            errNotice(
              'danger',
              t('settings.update.error.open_release_failed', 'Open failed'),
              toApiError(err, 'internal'),
              false,
            ),
          );
        }
        return false;
      } finally {
        if (refs.mounted.current) setOpeningRelease(false);
      }
    },
    [refs, setNotice, t],
  );

  return { openingRelease, openRelease };
}

function useUpdateEventSync(params: {
  appLoading: boolean;
  refs: UpdateSyncRefs;
  invalidateLoads: () => void;
  setLoadError: (err: string | null) => void;
  refreshUpdate: (opts?: { silent?: boolean }) => Promise<void>;
  subscribeUpdate: (cb: (view: UpdateViewResponse) => void) => () => void;
}) {
  const { appLoading, refs, invalidateLoads, setLoadError, refreshUpdate, subscribeUpdate } =
    params;
  const initialLoadedRef = useRef(false);

  useEffect(() => {
    if (appLoading || initialLoadedRef.current) return;
    initialLoadedRef.current = true;
    void refreshUpdate({ silent: true });
  }, [appLoading, refreshUpdate]);

  useEffect(
    () =>
      subscribeUpdate(() => {
        invalidateLoads();
        if (refs.mounted.current) setLoadError(null);
      }),
    [invalidateLoads, refs, subscribeUpdate, setLoadError],
  );
}

/**
 * 统一管理软件更新视图、配置保存、检查/下载暂存/重启应用与安全打开发布页；
 * 全局活跃态轮询、daemon 重连与聚焦补拉已统一由 DaemonProvider 托管，
 * 此处仅管理设置页局部交互与内联瞬态提示（全程零弹窗零 Toast）。
 */
export function useUpdateState() {
  const daemonCtx = useDaemon();
  const { t } = useI18n();
  const [notice, setNotice] = useState<UpdateInlineNotice | null>(null);
  const mountedRef = useRef(true);
  const viewRef = useRef<UpdateViewResponse | null>(daemonCtx.updateView);
  viewRef.current = daemonCtx.updateView;
  const applyingRestartRef = useRef(daemonCtx.applyingUpdateRestart);
  applyingRestartRef.current = daemonCtx.applyingUpdateRestart;
  const epochRef = useRef(0);
  const loadAbortRef = useRef<AbortController | null>(null);
  const refs = useMemo<UpdateSyncRefs>(
    () => ({
      mounted: mountedRef,
      view: viewRef,
      applyingRestart: applyingRestartRef,
      epoch: epochRef,
      loadAbort: loadAbortRef,
    }),
    [],
  );

  const invalidateLoads = useCallback(() => {
    refs.epoch.current += 1;
    refs.loadAbort.current?.abort();
    refs.loadAbort.current = null;
  }, [refs]);

  useEffect(() => {
    refs.mounted.current = true;
    return () => {
      refs.mounted.current = false;
    };
  }, [refs]);

  const currentStatus = daemonCtx.updateView?.state?.status;
  const isCurrentActive = isUpdateActiveStatus(currentStatus);

  // 视图脱离活跃态时自动清除异步暂存/检查的瞬态进度提示，防止与终态或错误告警矛盾并存
  useEffect(() => {
    if (!isCurrentActive) {
      setNotice((prev) => (prev?.transientForActive ? null : prev));
    }
  }, [isCurrentActive]);

  const { loading, loadError, setLoadError, refreshUpdate } = useUpdateRefresh(
    refs,
    daemonCtx.setUpdateView,
  );

  useUpdateEventSync({
    appLoading: daemonCtx.loading,
    refs,
    invalidateLoads,
    setLoadError,
    refreshUpdate,
    subscribeUpdate: daemonCtx.subscribeUpdate,
  });

  const effectiveNotice = notice?.transientForActive && !isCurrentActive ? null : notice;

  const deps: ActionDeps = {
    refs,
    invalidateLoads,
    setUpdateView: daemonCtx.setUpdateView,
    setApplyingUpdateRestart: daemonCtx.setApplyingUpdateRestart,
    setLoadError,
    setNotice,
    refreshUpdate,
    t,
  };
  return {
    view: daemonCtx.updateView,
    loading,
    loadError,
    applyingUpdateRestart: daemonCtx.applyingUpdateRestart,
    notice: effectiveNotice,
    clearNotice: useCallback(() => setNotice(null), []),
    refreshUpdate,
    ...useUpdateMutationActions(deps),
    ...useApplyRestartAction(deps),
    ...useOpenReleaseAction(deps),
  };
}
