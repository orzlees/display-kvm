import type {
  ApiErrorPayload,
  DiagnosticsExportSavePayload,
  DiagnosticsExportSaveResponse,
  DiagnosticsRunResponse,
  DiagnosticsStateResponse,
  DisplayID,
  RuntimeGeneration,
  SchemeID,
} from '../../types/api';
import { ApiError, requestJSON, toApiError } from './client';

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
    let response: Response;
    try {
      response = await fetch('/api/v1/diagnostics/export', {
        method: 'GET',
        cache: 'no-store',
        signal,
      });
    } catch (err) {
      const normalized = toApiError(err, 'transport');
      if (normalized.code === 'canceled') {
        throw normalized;
      }
      throw new ApiError(
        0,
        {
          code: 'transport',
          retryable: true,
          error: normalized.message || 'Network request failed',
        },
        'Network request failed',
      );
    }
    if (!response.ok) {
      let payload: Partial<ApiErrorPayload> = {};
      const contentType = response.headers.get('content-type') || '';
      if (contentType.includes('application/json')) {
        try {
          payload = (await response.json()) as Partial<ApiErrorPayload>;
        } catch {
          // 保留 HTTP 状态码语义，避免非 ok 响应被解析错误覆盖
        }
      } else {
        const text = await response.text().catch(() => '');
        if (text) {
          payload = { error: text };
        }
      }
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
