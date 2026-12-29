import type {
  DiagnosticsExportSavePayload,
  DiagnosticsExportSaveResponse,
  DiagnosticsRunResponse,
  DiagnosticsStateResponse,
  DisplayID,
  RuntimeGeneration,
  SchemeID,
} from '../../types/api';
import {
  ApiError,
  fetchWithApiError,
  readApiErrorPayload,
  requestJSON,
  toApiError,
} from './client';

export const diagnosticsApi = {
  getDiagnostics(signal?: AbortSignal): Promise<DiagnosticsStateResponse> {
    return requestJSON<DiagnosticsStateResponse>('/api/v1/diagnostics', { signal });
  },

  runDiagnostics(
    payload: { generation?: RuntimeGeneration; display_id?: DisplayID; scheme_id?: SchemeID } = {},
  ): Promise<DiagnosticsRunResponse> {
    return requestJSON<DiagnosticsRunResponse>('/api/v1/diagnostics/run', {
      method: 'POST',
      body: payload,
    });
  },

  exportDiagnosticsSaveAs(
    payload: DiagnosticsExportSavePayload = {},
  ): Promise<DiagnosticsExportSaveResponse> {
    return requestJSON<DiagnosticsExportSaveResponse>('/api/v1/diagnostics/export', {
      method: 'POST',
      body: payload,
    });
  },

  async exportDiagnostics(signal?: AbortSignal): Promise<{ filename: string; text: string }> {
    const response = await fetchWithApiError('/api/v1/diagnostics/export', {
      method: 'GET',
      cache: 'no-store',
      signal,
    });
    if (!response.ok) {
      const payload = await readApiErrorPayload(response);
      throw new ApiError(response.status, payload, response.statusText);
    }
    const disposition = response.headers.get('content-disposition') || '';
    const match = /filename="([^"]+)"/.exec(disposition);
    const filename = match?.[1] || 'displaykvm-diagnostics.json';
    try {
      const text = await response.text();
      return { filename, text };
    } catch (err) {
      throw toApiError(err, 'transport');
    }
  },
};
