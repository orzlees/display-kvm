import type { HotkeyBinding, HotkeysPauseResponse, HotkeysResponse } from '../../types/api';
import { requestJSON } from './client';

export const hotkeysApi = {
  getHotkeys(signal?: AbortSignal): Promise<HotkeysResponse> {
    return requestJSON<HotkeysResponse>('/api/v1/hotkeys', { signal });
  },

  saveHotkeys(hotkeys: HotkeyBinding[]): Promise<HotkeysResponse> {
    return requestJSON<HotkeysResponse>('/api/v1/hotkeys', {
      method: 'PUT',
      body: { hotkeys },
    });
  },

  pauseHotkeys(): Promise<HotkeysPauseResponse> {
    return requestJSON<HotkeysPauseResponse>('/api/v1/hotkeys/pause', { method: 'POST' });
  },

  resumeHotkeys(): Promise<HotkeysPauseResponse> {
    return requestJSON<HotkeysPauseResponse>('/api/v1/hotkeys/resume', { method: 'POST' });
  },
};
