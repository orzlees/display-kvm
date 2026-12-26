import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { SettingsResponse } from '../../types/api';
import type { LoadSectionOptions, SettingsSyncContext } from './types';
import { extractErrorMessage, isAbortLike, normalizeSettingsResponse } from './validation';

export interface ProfileActionOptions {
  /** 档案打开/新建/重载等覆盖型动作成功后强制重置子域基线与草稿并清零 remoteUpdated */
  forceHydrateDrafts?: boolean;
}

export function useGeneralSettings(
  sync: SettingsSyncContext,
  onProfileReloaded: (opts: { forceHydrateDrafts: boolean }) => void,
) {
  const { mountedRef, latestRevisionRef, advanceRevision, recordSelfSavedRevision, t, toast } =
    sync;

  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [loadError, setLoadError] = useState<string>('');
  const [staleError, setStaleError] = useState<string>('');
  const [savingStartup, setSavingStartup] = useState<'service' | 'desktop' | null>(null);
  const [profileBusy, setProfileBusy] = useState(false);

  const settingsRef = useRef<SettingsResponse | null>(null);
  settingsRef.current = settings;
  const seqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const loadSettings = useCallback(
    async (opts?: LoadSectionOptions) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const seq = ++seqRef.current;

      if (!opts?.silent) {
        setLoadError('');
      }
      try {
        const raw = await api.getSettings(controller.signal);
        if (!mountedRef.current || seq !== seqRef.current) return;
        const resp = normalizeSettingsResponse(raw, t);
        setSettings(resp);
        setLoadError('');
        setStaleError('');
        advanceRevision(resp.revision);
      } catch (err) {
        if (isAbortLike(err, controller.signal) || !mountedRef.current || seq !== seqRef.current) {
          return;
        }
        const msg = extractErrorMessage(err);
        if (settingsRef.current) {
          setStaleError(msg);
        } else {
          setLoadError(msg);
        }
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [mountedRef, advanceRevision, t, toast],
  );

  const handleToggleAutostart = useCallback(
    async (kind: 'service' | 'desktop', nextEnabled: boolean) => {
      setSavingStartup(kind);
      try {
        // 普通设置保存严禁附带 tool_path / busctl_path / udevadm_path
        const revision = latestRevisionRef.current ?? settingsRef.current?.revision;
        const payload =
          kind === 'service'
            ? { revision, service_enabled: nextEnabled }
            : { revision, desktop_enabled: nextEnabled };
        const raw = await api.updateSettings(payload);
        if (!mountedRef.current) return;
        const resp = normalizeSettingsResponse(raw, t);
        setSettings(resp);
        recordSelfSavedRevision('settings', resp.revision);
        advanceRevision(resp.revision);

        const problems = resp.result?.problems ?? [];
        const failedOutcome =
          (kind === 'service' &&
            resp.result?.service?.attempted &&
            !resp.result.service.succeeded) ||
          (kind === 'desktop' && resp.result?.desktop?.attempted && !resp.result.desktop.succeeded);

        if (problems.length > 0 || failedOutcome) {
          toast({
            title: t(
              'settings.notice.partial_save',
              'Startup setting update did not fully complete.',
            ),
            description: problems[0]?.message,
            tone: 'warning',
          });
        } else {
          toast({
            title: t('settings.notice.saved_login', 'Login startup setting saved.'),
            tone: 'success',
          });
        }
      } catch (err) {
        if (!mountedRef.current) return;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) {
          setSavingStartup(null);
        }
      }
    },
    [latestRevisionRef, mountedRef, recordSelfSavedRevision, advanceRevision, t, toast],
  );

  const runProfileAction = useCallback(
    async (
      action: () => Promise<SettingsResponse>,
      successMsg: string,
      opts?: ProfileActionOptions,
    ) => {
      setProfileBusy(true);
      try {
        const raw = await action();
        if (!mountedRef.current) return;
        const resp = normalizeSettingsResponse(raw, t);
        setSettings(resp);
        recordSelfSavedRevision('settings', resp.revision);
        advanceRevision(resp.revision);
        if (resp.canceled) {
          toast({
            title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
            tone: 'info',
          });
        } else if (resp.overwrite_required || resp.pending_overwrite?.path) {
          toast({
            title: t(
              'settings.notice.overwrite',
              'Target file already exists. Please confirm overwrite.',
            ),
            tone: 'warning',
          });
        } else {
          toast({ title: successMsg, tone: 'success' });
          onProfileReloaded({ forceHydrateDrafts: Boolean(opts?.forceHydrateDrafts) });
        }
      } catch (err) {
        if (!mountedRef.current) return;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) {
          setProfileBusy(false);
        }
      }
    },
    [mountedRef, recordSelfSavedRevision, advanceRevision, onProfileReloaded, t, toast],
  );

  const handleConfirmOverwrite = useCallback(async () => {
    setProfileBusy(true);
    try {
      const raw = await api.confirmSettingsOverwrite();
      if (!mountedRef.current) return;
      const resp = normalizeSettingsResponse(raw, t);
      setSettings(resp);
      recordSelfSavedRevision('settings', resp.revision);
      advanceRevision(resp.revision);
      toast({
        title: t('settings.notice.file_saved', 'Configuration profile overwritten and saved.'),
        tone: 'success',
      });
      onProfileReloaded({ forceHydrateDrafts: true });
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setProfileBusy(false);
      }
    }
  }, [mountedRef, recordSelfSavedRevision, advanceRevision, onProfileReloaded, t, toast]);

  const handleCancelOverwrite = useCallback(async () => {
    setProfileBusy(true);
    try {
      const raw = await api.cancelSettingsOverwrite();
      if (!mountedRef.current) return;
      const resp = normalizeSettingsResponse(raw, t);
      setSettings(resp);
      recordSelfSavedRevision('settings', resp.revision);
      advanceRevision(resp.revision);
      toast({
        title: t('settings.notice.cancel_overwrite', 'Overwrite canceled.'),
        tone: 'info',
      });
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setProfileBusy(false);
      }
    }
  }, [mountedRef, recordSelfSavedRevision, advanceRevision, t, toast]);

  return {
    settings,
    setSettings,
    loadError,
    setLoadError,
    staleError,
    savingStartup,
    profileBusy,
    loadSettings,
    handleToggleAutostart,
    runProfileAction,
    handleConfirmOverwrite,
    handleCancelOverwrite,
  };
}
