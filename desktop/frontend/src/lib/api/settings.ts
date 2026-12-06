import type {
  LanguagePreference,
  RuntimePickToolResponse,
  RuntimeSettingsResponse,
  RuntimeToolField,
  SettingsResponse,
  ThemePreference,
} from '../../types/api';
import { requestJSON } from './client';

export const settingsApi = {
  getSettings(signal?: AbortSignal): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings', { signal });
  },

  updateSettings(payload: {
    revision?: number;
    language?: LanguagePreference;
    theme?: ThemePreference;
    history_max_steps?: number;
    service_enabled?: boolean;
    desktop_enabled?: boolean;
  }): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings', {
      method: 'PUT',
      body: payload,
      acceptConflictPayload: true,
    });
  },

  getRuntimeSettings(signal?: AbortSignal): Promise<RuntimeSettingsResponse> {
    return requestJSON<RuntimeSettingsResponse>('/api/v1/settings/runtime', { signal });
  },

  updateRuntimeSettings(payload: {
    revision?: number;
    tool_path?: string;
    busctl_path?: string;
    udevadm_path?: string;
  }): Promise<RuntimeSettingsResponse> {
    return requestJSON<RuntimeSettingsResponse>('/api/v1/settings/runtime', {
      method: 'PUT',
      body: payload,
    });
  },

  pickRuntimeTool(field?: RuntimeToolField): Promise<RuntimePickToolResponse> {
    return requestJSON<RuntimePickToolResponse>('/api/v1/settings/runtime/pick-tool', {
      method: 'POST',
      body: field ? { field } : {},
    });
  },

  newSettingsProfile(path?: string): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/new', {
      method: 'POST',
      body: path ? { path } : {},
    });
  },

  openSettingsProfile(path?: string): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/open', {
      method: 'POST',
      body: path ? { path } : {},
    });
  },

  saveAsSettingsProfile(path?: string): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/save-as', {
      method: 'POST',
      body: path ? { path } : {},
    });
  },

  confirmSettingsOverwrite(): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/confirm-overwrite', {
      method: 'POST',
      body: { confirmed: true },
    });
  },

  cancelSettingsOverwrite(): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/cancel-overwrite', {
      method: 'POST',
    });
  },

  reloadSettingsProfile(): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/profile/reload', {
      method: 'POST',
    });
  },
};
