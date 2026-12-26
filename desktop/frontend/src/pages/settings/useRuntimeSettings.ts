import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { RuntimeSettingsResponse, RuntimeToolField } from '../../types/api';
import type { RuntimeValidationErrors } from './RuntimePathsCard';
import type {
  LoadSectionOptions,
  RuntimePathsDraft,
  SaveSectionOptions,
  SettingsSyncContext,
} from './types';
import {
  extractErrorMessage,
  isAbortLike,
  isRuntimePathsEqual,
  normalizeRuntimeResponse,
  runtimeResponseToDraft,
  validateOptionalAbsolutePath,
} from './validation';

const EMPTY_RUNTIME_DRAFT: RuntimePathsDraft = {
  toolPath: '',
  busctlPath: '',
  udevadmPath: '',
};

export function useRuntimeSettings(sync: SettingsSyncContext, platform: string) {
  const {
    mountedRef,
    latestRevisionRef,
    selfSavedRuntimeRevRef,
    advanceRevision,
    recordSelfSavedRevision,
    refreshHistoryCoalesced,
    t,
    toast,
  } = sync;

  const [runtimeOpen, setRuntimeOpen] = useState(false);
  const [runtimeLoading, setRuntimeLoading] = useState(false);
  const [runtimeError, setRuntimeError] = useState('');
  const [runtimeStaleError, setRuntimeStaleError] = useState('');
  const [runtimeSaving, setRuntimeSaving] = useState(false);
  const [pickingRuntimeField, setPickingRuntimeField] = useState<RuntimeToolField | null>(null);
  const [runtimeState, setRuntimeState] = useState<RuntimeSettingsResponse | null>(null);
  const [toolPath, setToolPath] = useState('');
  const [busctlPath, setBusctlPath] = useState('');
  const [udevadmPath, setUdevadmPath] = useState('');
  const [runtimeBaseDraft, setRuntimeBaseDraft] = useState<RuntimePathsDraft>(EMPTY_RUNTIME_DRAFT);
  const [runtimeRemoteUpdated, setRuntimeRemoteUpdated] = useState(false);

  const runtimeStateRef = useRef<RuntimeSettingsResponse | null>(null);
  runtimeStateRef.current = runtimeState;
  const runtimeOpenRef = useRef(runtimeOpen);
  runtimeOpenRef.current = runtimeOpen;
  const runtimeLoadingRef = useRef(runtimeLoading);
  runtimeLoadingRef.current = runtimeLoading;
  const draftRef = useRef<RuntimePathsDraft>({ toolPath, busctlPath, udevadmPath });
  draftRef.current = { toolPath, busctlPath, udevadmPath };
  const baseDraftRef = useRef<RuntimePathsDraft>(runtimeBaseDraft);
  baseDraftRef.current = runtimeBaseDraft;

  const seqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const effectivePlatform = runtimeState?.platform || platform;
  const isLinux = effectivePlatform === 'linux';

  const applyHydratedRuntime = useCallback(
    (resp: RuntimeSettingsResponse) => {
      const nextDraft = runtimeResponseToDraft(resp);
      setRuntimeState(resp);
      setToolPath(nextDraft.toolPath);
      setBusctlPath(nextDraft.busctlPath);
      setUdevadmPath(nextDraft.udevadmPath);
      setRuntimeBaseDraft(nextDraft);
      baseDraftRef.current = nextDraft;
      setRuntimeRemoteUpdated(false);
      setRuntimeError('');
      setRuntimeStaleError('');
      advanceRevision(resp.revision);
    },
    [advanceRevision],
  );

  const loadRuntimeSettings = useCallback(
    async (opts?: LoadSectionOptions) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const seq = ++seqRef.current;

      if (!opts?.silent && !runtimeStateRef.current) {
        setRuntimeLoading(true);
      }
      if (!opts?.silent) {
        setRuntimeError('');
      }
      try {
        const raw = await api.getRuntimeSettings(controller.signal);
        if (!mountedRef.current || seq !== seqRef.current) return;
        const resp = normalizeRuntimeResponse(raw, t);
        const remoteDraft = runtimeResponseToDraft(resp);
        const prevState = runtimeStateRef.current;
        const respIsLinux = (resp.platform || platform) === 'linux';
        const currentlyDirty =
          prevState !== null &&
          !isRuntimePathsEqual(draftRef.current, baseDraftRef.current, respIsLinux);

        setRuntimeStaleError('');
        setRuntimeError('');
        advanceRevision(resp.revision);

        if (opts?.forceHydrateDrafts || !prevState || !currentlyDirty) {
          applyHydratedRuntime(resp);
          return;
        }

        // 双层基线语义比对：他域自写仅推进 revision，不误触 RemoteUpdateBanner
        setRuntimeState(resp);
        if (
          isRuntimePathsEqual(remoteDraft, baseDraftRef.current, respIsLinux) ||
          selfSavedRuntimeRevRef.current === resp.revision
        ) {
          setRuntimeRemoteUpdated(false);
          if (selfSavedRuntimeRevRef.current === resp.revision) {
            setRuntimeBaseDraft(remoteDraft);
            baseDraftRef.current = remoteDraft;
          }
        } else {
          setRuntimeRemoteUpdated(true);
        }
      } catch (err) {
        if (isAbortLike(err, controller.signal) || !mountedRef.current || seq !== seqRef.current) {
          return;
        }
        const msg = extractErrorMessage(err);
        if (runtimeStateRef.current) {
          setRuntimeStaleError(msg);
        } else {
          setRuntimeError(msg);
        }
        if (opts?.notifyOnError !== false) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        if (mountedRef.current && seq === seqRef.current) {
          setRuntimeLoading(false);
        }
      }
    },
    [mountedRef, platform, advanceRevision, applyHydratedRuntime, selfSavedRuntimeRevRef, t, toast],
  );

  const handleToggleRuntimeSection = useCallback(() => {
    setRuntimeOpen((prev) => {
      const nextOpen = !prev;
      if (nextOpen && !runtimeStateRef.current && !runtimeLoadingRef.current) {
        void loadRuntimeSettings();
      }
      return nextOpen;
    });
  }, [loadRuntimeSettings]);

  const runtimeValidationErrors = useMemo<RuntimeValidationErrors>(() => {
    const errors: RuntimeValidationErrors = {};
    const toolErr = validateOptionalAbsolutePath(toolPath, {
      platform: effectivePlatform,
      kind: 'exe',
      t,
    });
    if (toolErr) {
      errors.toolPath = toolErr;
    }
    if (isLinux) {
      const busctlErr = validateOptionalAbsolutePath(busctlPath, {
        platform: effectivePlatform,
        kind: 'exe',
        t,
      });
      if (busctlErr) {
        errors.busctlPath = busctlErr;
      }
      const udevadmErr = validateOptionalAbsolutePath(udevadmPath, {
        platform: effectivePlatform,
        kind: 'exe',
        t,
      });
      if (udevadmErr) {
        errors.udevadmPath = udevadmErr;
      }
    }
    return errors;
  }, [toolPath, busctlPath, udevadmPath, effectivePlatform, isLinux, t]);

  const hasRuntimeErrors = useMemo(
    () => Object.values(runtimeValidationErrors).some(Boolean),
    [runtimeValidationErrors],
  );

  const runtimeDirty = useMemo(() => {
    if (!runtimeState) return false;
    return !isRuntimePathsEqual({ toolPath, busctlPath, udevadmPath }, runtimeBaseDraft, isLinux);
  }, [runtimeState, toolPath, busctlPath, udevadmPath, runtimeBaseDraft, isLinux]);

  const handleDiscardRuntime = useCallback(() => {
    if (!runtimeState) return;
    applyHydratedRuntime(runtimeState);
  }, [runtimeState, applyHydratedRuntime]);

  const handleReloadLatestRuntime = useCallback(() => {
    if (!runtimeStateRef.current) return;
    applyHydratedRuntime(runtimeStateRef.current);
  }, [applyHydratedRuntime]);

  const handleKeepDraftRuntime = useCallback(() => {
    if (!runtimeStateRef.current) return;
    const nextBase = runtimeResponseToDraft(runtimeStateRef.current);
    setRuntimeBaseDraft(nextBase);
    baseDraftRef.current = nextBase;
    setRuntimeRemoteUpdated(false);
  }, []);

  const handlePickRuntimeTool = useCallback(
    async (field: RuntimeToolField) => {
      setPickingRuntimeField(field);
      try {
        const resp = await api.pickRuntimeTool(field);
        if (!mountedRef.current) return;
        if (resp.canceled || !resp.path) {
          toast({
            title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
            tone: 'info',
          });
          return;
        }
        if (field === 'tool_path') {
          setToolPath(resp.path);
        } else if (field === 'busctl_path') {
          setBusctlPath(resp.path);
        } else if (field === 'udevadm_path') {
          setUdevadmPath(resp.path);
        }
      } catch (err) {
        if (!mountedRef.current) return;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) {
          setPickingRuntimeField(null);
        }
      }
    },
    [mountedRef, t, toast],
  );

  const handleSaveRuntime = useCallback(
    async (opts?: SaveSectionOptions): Promise<boolean> => {
      if (hasRuntimeErrors) {
        toast({
          title: t('settings.error.absolute_path', 'Use an absolute file path.'),
          tone: 'danger',
        });
        return false;
      }
      setRuntimeSaving(true);
      try {
        const revision = latestRevisionRef.current ?? runtimeStateRef.current?.revision;
        const raw = await api.updateRuntimeSettings({
          revision,
          tool_path: toolPath.trim(),
          busctl_path: isLinux
            ? busctlPath.trim()
            : (runtimeStateRef.current?.runtime?.busctl_path ?? ''),
          udevadm_path: isLinux
            ? udevadmPath.trim()
            : (runtimeStateRef.current?.runtime?.udevadm_path ?? ''),
        });
        if (!mountedRef.current) return false;
        const resp = normalizeRuntimeResponse(raw, t);
        recordSelfSavedRevision('runtime', resp.revision);
        applyHydratedRuntime(resp);
        toast({
          title: t('settings.ui.runtime_saved', 'Runtime tool paths saved.'),
          tone: 'success',
        });
        // 仅去重回拉 1 次历史列表，消除冗余 loadSettings()
        if (!opts?.skipHistoryRefresh) {
          refreshHistoryCoalesced();
        }
        return true;
      } catch (err) {
        if (!mountedRef.current) return false;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
        return false;
      } finally {
        if (mountedRef.current) {
          setRuntimeSaving(false);
        }
      }
    },
    [
      hasRuntimeErrors,
      latestRevisionRef,
      toolPath,
      busctlPath,
      udevadmPath,
      isLinux,
      mountedRef,
      recordSelfSavedRevision,
      applyHydratedRuntime,
      refreshHistoryCoalesced,
      t,
      toast,
    ],
  );

  return {
    runtimeOpen,
    setRuntimeOpen,
    runtimeOpenRef,
    runtimeLoading,
    runtimeError,
    runtimeStaleError,
    runtimeSaving,
    pickingRuntimeField,
    runtimeState,
    runtimeStateRef,
    toolPath,
    setToolPath,
    busctlPath,
    setBusctlPath,
    udevadmPath,
    setUdevadmPath,
    runtimeValidationErrors,
    hasRuntimeErrors,
    runtimeDirty,
    runtimeRemoteUpdated,
    loadRuntimeSettings,
    handleToggleRuntimeSection,
    handlePickRuntimeTool,
    handleDiscardRuntime,
    handleReloadLatestRuntime,
    handleKeepDraftRuntime,
    handleSaveRuntime,
  };
}
