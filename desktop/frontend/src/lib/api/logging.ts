import type {
  LoggingCleanPayload,
  LoggingCleanResponse,
  LoggingOpenDirPayload,
  LoggingOpenDirResponse,
  LoggingPickDirPayload,
  LoggingPickDirResponse,
  LoggingResponse,
  LoggingUpdatePayload,
} from '../../types/api';
import { requestJSON } from './client';

export const loggingApi = {
  getLogging(signal?: AbortSignal): Promise<LoggingResponse> {
    return requestJSON<LoggingResponse>('/api/v1/logging', { signal });
  },

  updateLogging(payload: LoggingUpdatePayload): Promise<LoggingResponse> {
    return requestJSON<LoggingResponse>('/api/v1/logging', {
      method: 'PUT',
      body: payload,
    });
  },

  resetLogging(): Promise<LoggingResponse> {
    return requestJSON<LoggingResponse>('/api/v1/logging/reset', {
      method: 'POST',
      body: {},
    });
  },

  pickLoggingDir(payload: LoggingPickDirPayload = {}): Promise<LoggingPickDirResponse> {
    return requestJSON<LoggingPickDirResponse>('/api/v1/logging/pick-dir', {
      method: 'POST',
      body: payload,
    });
  },

  openLoggingDir(payload: LoggingOpenDirPayload = {}): Promise<LoggingOpenDirResponse> {
    return requestJSON<LoggingOpenDirResponse>('/api/v1/logging/open-dir', {
      method: 'POST',
      body: payload,
    });
  },

  cleanLogging(payload: LoggingCleanPayload = {}): Promise<LoggingCleanResponse> {
    return requestJSON<LoggingCleanResponse>('/api/v1/logging/clean', {
      method: 'POST',
      body: payload,
    });
  },
};
