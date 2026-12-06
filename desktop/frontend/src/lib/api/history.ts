import type {
  HistoryActionResponse,
  HistoryConfigPayload,
  HistoryConfigResponse,
  HistoryListResponse,
  HistoryRestorePayload,
  HistoryUndoPayload,
} from '../../types/api';
import { requestJSON } from './client';

export const historyApi = {
  getSettingsHistory(signal?: AbortSignal): Promise<HistoryListResponse> {
    return requestJSON<HistoryListResponse>('/api/v1/settings/history', { signal });
  },

  updateSettingsHistoryConfig(payload: HistoryConfigPayload): Promise<HistoryConfigResponse> {
    return requestJSON<HistoryConfigResponse>('/api/v1/settings/history/config', {
      method: 'PUT',
      body: payload,
    });
  },

  undoSettingsHistory(payload: HistoryUndoPayload = {}): Promise<HistoryActionResponse> {
    return requestJSON<HistoryActionResponse>('/api/v1/settings/history/undo', {
      method: 'POST',
      body: payload,
    });
  },

  restoreSettingsHistory(payload: HistoryRestorePayload): Promise<HistoryActionResponse> {
    return requestJSON<HistoryActionResponse>('/api/v1/settings/history/restore', {
      method: 'POST',
      body: payload,
    });
  },
};
