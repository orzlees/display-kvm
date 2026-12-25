import type {
  BootstrapResponse,
  DaemonStopResponse,
  SwitchConfirmPayload,
  SwitchSelectionPayload,
  WorkbenchResponse,
} from '../../types/api';
import { type BootstrapRequestOptions, bootstrapRequest, requestJSON } from './client';

export const workbenchApi = {
  bootstrap(opts?: BootstrapRequestOptions): Promise<BootstrapResponse> {
    return bootstrapRequest(opts);
  },

  getWorkbench(signal?: AbortSignal): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/workbench', { signal });
  },

  setSelection(payload: SwitchSelectionPayload): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/selection', {
      method: 'POST',
      body: payload,
    });
  },

  switchInput(payload: SwitchSelectionPayload): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/switch', {
      method: 'POST',
      body: payload,
    });
  },

  confirmSwitch(payload: SwitchConfirmPayload): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/switch/confirm', {
      method: 'POST',
      body: payload,
    });
  },

  reconnect(): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/reconnect', { method: 'POST' });
  },

  startDaemon(): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/daemon/start', {
      method: 'POST',
      body: {},
    });
  },

  stopDaemon(): Promise<DaemonStopResponse> {
    return requestJSON<DaemonStopResponse>('/api/v1/daemon/stop', {
      method: 'POST',
      body: {},
    });
  },

  refresh(): Promise<WorkbenchResponse> {
    return requestJSON<WorkbenchResponse>('/api/v1/refresh', { method: 'POST' });
  },
};
