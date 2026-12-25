import type {
  DisplayID,
  DisplayInspectResponse,
  DisplaysBindBatchPayload,
  DisplaysStateResponse,
  DisplayTestInputResponse,
  DisplayVCPResponse,
  InputProtocol,
  RequestID,
  RuntimeGeneration,
  SchemeID,
  TargetID,
} from '../../types/api';
import { encodeSegment, requestJSON } from './client';

export const displaysApi = {
  getDisplays(signal?: AbortSignal): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays', { signal });
  },

  probeAllDisplays(force = false): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/probe-all', {
      method: 'POST',
      body: { force },
    });
  },

  quickBindDisplay(payload: {
    display_id?: DisplayID;
    backend_id: string;
    name: string;
    generation?: RuntimeGeneration;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/quick-bind', {
      method: 'POST',
      body: payload,
    });
  },

  upsertDisplayScheme(
    displayId: DisplayID,
    payload: {
      scheme_id?: SchemeID;
      name?: string;
      protocol?: InputProtocol;
      vcp_code?: number;
      value: number;
    },
  ): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/schemes`,
      { method: 'POST', body: payload },
    );
  },

  deleteDisplayScheme(displayId: DisplayID, schemeId: SchemeID): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/schemes/${encodeSegment(schemeId)}`,
      { method: 'DELETE', body: {} },
    );
  },

  testDisplayInput(
    displayId: DisplayID,
    payload: {
      scheme_id?: SchemeID;
      protocol?: InputProtocol;
      vcp_code?: number;
      value?: number;
    },
  ): Promise<DisplayTestInputResponse> {
    return requestJSON<DisplayTestInputResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/test-input`,
      { method: 'POST', body: payload },
    );
  },

  scanDisplays(generation?: RuntimeGeneration): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/scan', {
      method: 'POST',
      body: generation ? { generation } : {},
    });
  },

  bindDisplay(payload: {
    generation: RuntimeGeneration;
    display_id?: DisplayID;
    name: string;
    backend_id: string;
    confirmed: boolean;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/bind', {
      method: 'POST',
      body: payload,
    });
  },

  bindDisplaysBatch(payload: DisplaysBindBatchPayload): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/bind-batch', {
      method: 'POST',
      body: payload,
    });
  },

  inspectDisplay(
    displayId: DisplayID,
    payload: { generation?: RuntimeGeneration; scheme_id?: SchemeID } = {},
  ): Promise<DisplayInspectResponse> {
    return requestJSON<DisplayInspectResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/inspect`,
      { method: 'POST', body: payload },
    );
  },

  beginCalibration(
    displayId: DisplayID,
    payload: {
      generation: RuntimeGeneration;
      target_id?: TargetID;
      port_name: string;
      protocol: InputProtocol;
      vcp_code?: number;
      value: number;
    },
  ): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/calibration/begin`,
      { method: 'POST', body: payload },
    );
  },

  cancelCalibration(): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/calibration/cancel', {
      method: 'POST',
    });
  },

  prepareCalibration(payload: {
    generation: RuntimeGeneration;
    session_id: string;
    confirmed: boolean;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/calibration/prepare', {
      method: 'POST',
      body: payload,
    });
  },

  applyDisplaysCommit(payload: {
    generation: RuntimeGeneration;
    commit_id: RequestID;
    confirmed: boolean;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/commit/apply', {
      method: 'POST',
      body: payload,
    });
  },

  queryDisplaysCommit(commitId: RequestID): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/commit/query', {
      method: 'POST',
      body: { commit_id: commitId },
    });
  },

  startDisplayTrial(
    displayId: DisplayID,
    payload: { generation: RuntimeGeneration; target_id: TargetID; confirmed: boolean },
  ): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/trial/start`,
      { method: 'POST', body: payload },
    );
  },

  stepDisplayTrial(payload: {
    generation?: RuntimeGeneration;
    session_id?: string;
    confirmed: boolean;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/trial/step', {
      method: 'POST',
      body: payload,
    });
  },

  stopDisplayTrial(
    payload: { generation?: RuntimeGeneration; session_id?: string } = {},
  ): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/trial/stop', {
      method: 'POST',
      body: payload,
    });
  },

  confirmDisplayTrial(payload: {
    request_id: RequestID;
    display_id: DisplayID;
    confirmed: boolean;
  }): Promise<DisplaysStateResponse> {
    return requestJSON<DisplaysStateResponse>('/api/v1/displays/trial/confirm', {
      method: 'POST',
      body: payload,
    });
  },

  getDisplayVCP(
    displayId: DisplayID,
    code: number,
    generation?: RuntimeGeneration,
    signal?: AbortSignal,
  ): Promise<DisplayVCPResponse> {
    const params = new URLSearchParams({ code: String(code) });
    if (generation) {
      params.set('generation', generation);
    }
    return requestJSON<DisplayVCPResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/vcp?${params.toString()}`,
      { signal },
    );
  },

  setDisplayVCP(
    displayId: DisplayID,
    payload: { code: number; value: number; generation?: RuntimeGeneration },
  ): Promise<DisplayVCPResponse> {
    return requestJSON<DisplayVCPResponse>(`/api/v1/displays/${encodeSegment(displayId)}/vcp`, {
      method: 'PUT',
      body: payload,
    });
  },
};
