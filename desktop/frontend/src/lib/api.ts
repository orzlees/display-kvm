import type {
  ApiErrorPayload,
  AutomationRule,
  BootstrapResponse,
  DaemonStopResponse,
  DiagnosticsRunResponse,
  DiagnosticsStateResponse,
  DisplayID,
  DisplayInspectResponse,
  DisplaysStateResponse,
  DisplayTestInputResponse,
  DisplayVCPResponse,
  ErrorCode,
  Group,
  GroupID,
  HardwareEvent,
  HotkeyBinding,
  HotkeysPauseResponse,
  HotkeysResponse,
  InputProtocol,
  InputScheme,
  LanguagePreference,
  ManagementCommitResponse,
  PresentationDiagnostic,
  RequestID,
  RuleMutationResponse,
  RulePreviewResponse,
  RuleRecordsResponse,
  RulesStateResponse,
  RuntimeGeneration,
  RuntimeSettingsResponse,
  ScheduleItem,
  ScheduleMutationResponse,
  SchedulePreviewResponse,
  SchedulesStateResponse,
  SchemeID,
  SettingsResponse,
  SwitchConfirmPayload,
  SwitchSelectionPayload,
  Target,
  TargetID,
  TargetInput,
  TargetItemCreatedResponse,
  TargetPreviewView,
  TargetsStateResponse,
  ThemePreference,
  WorkbenchResponse,
} from '../types/api';

export const TOKEN_HEADER = 'X-DisplayKVM-Token';

export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode;
  readonly field?: string;
  readonly retryable: boolean;
  readonly diagnostic?: PresentationDiagnostic;

  constructor(status: number, payload: Partial<ApiErrorPayload>, fallbackMessage?: string) {
    const message = payload.error || fallbackMessage || `Request failed (${status})`;
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = payload.code || 'internal';
    this.field = payload.field;
    this.retryable = Boolean(payload.retryable);
    this.diagnostic = payload.diagnostic;
  }
}

let sessionToken = '';
let pendingBootstrap: Promise<BootstrapResponse> | null = null;

export function getToken(): string {
  return sessionToken;
}

export function setToken(token: string): void {
  sessionToken = token;
}

function isMutating(method: string): boolean {
  const m = method.toUpperCase();
  return m === 'POST' || m === 'PUT' || m === 'PATCH' || m === 'DELETE';
}

async function ensureToken(): Promise<string> {
  if (sessionToken) {
    return sessionToken;
  }
  const boot = await api.bootstrap();
  return boot.token;
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  signal?: AbortSignal;
  skipTokenEnsure?: boolean;
  acceptConflictPayload?: boolean;
}

async function requestJSON<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = (opts.method || 'GET').toUpperCase();
  const headers: Record<string, string> = {
    Accept: 'application/json',
  };

  if (isMutating(method)) {
    const token = opts.skipTokenEnsure ? sessionToken : await ensureToken();
    if (token) {
      headers[TOKEN_HEADER] = token;
    }
    headers['Content-Type'] = 'application/json';
  }

  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers,
      cache: 'no-store',
      signal: opts.signal,
      body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
    });
  } catch (err) {
    throw new ApiError(
      0,
      {
        code: 'transport',
        retryable: true,
        error: err instanceof Error ? err.message : 'Network request failed',
      },
      'Network request failed',
    );
  }

  const contentType = response.headers.get('content-type') || '';
  const isJSON = contentType.includes('application/json');
  let parsed: unknown = null;

  if (isJSON) {
    try {
      parsed = await response.json();
    } catch {
      parsed = null;
    }
  } else {
    const text = await response.text().catch(() => '');
    parsed = text ? { error: text } : null;
  }

  if (!response.ok) {
    // settings.go 在部分自启保存失败时返回 HTTP 409 + 完整 SettingsResponse（含 result/file_result），
    // 非统一 ErrorResponse，调用方显式允许时透传该结构以保留分项证据。
    if (
      opts.acceptConflictPayload &&
      response.status === 409 &&
      parsed &&
      typeof parsed === 'object' &&
      !('error' in parsed)
    ) {
      return parsed as T;
    }

    const payload: Partial<ApiErrorPayload> =
      parsed && typeof parsed === 'object' ? (parsed as Partial<ApiErrorPayload>) : {};
    throw new ApiError(response.status, payload, response.statusText);
  }

  return parsed as T;
}

function encodeSegment(id: string): string {
  return encodeURIComponent(id);
}

export const api = {
  // ---- Bootstrap ----
  async bootstrap(signal?: AbortSignal): Promise<BootstrapResponse> {
    if (pendingBootstrap && !signal) {
      return pendingBootstrap;
    }
    const req = requestJSON<BootstrapResponse>('/api/v1/bootstrap', {
      method: 'GET',
      signal,
      skipTokenEnsure: true,
    }).then((data) => {
      if (data.token) {
        sessionToken = data.token;
      }
      return data;
    });

    if (!signal) {
      pendingBootstrap = req.finally(() => {
        pendingBootstrap = null;
      });
      return pendingBootstrap;
    }
    return req;
  },

  // ---- 1. Workbench ----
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

  // ---- 2. Displays, Calibration, Trial & VCP ----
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

  stopDisplayTrial(payload: {
    generation?: RuntimeGeneration;
    session_id?: string;
  } = {}): Promise<DisplaysStateResponse> {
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
    return requestJSON<DisplayVCPResponse>(
      `/api/v1/displays/${encodeSegment(displayId)}/vcp`,
      { method: 'PUT', body: payload },
    );
  },

  // ---- 3. Targets, Groups & 5s Preview ----
  getTargets(signal?: AbortSignal): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets', { signal });
  },

  reloadTargets(): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/reload', { method: 'POST' });
  },

  createGroup(payload: {
    revision?: number;
    name: string;
    display_ids: DisplayID[];
  }): Promise<TargetItemCreatedResponse> {
    return requestJSON<TargetItemCreatedResponse>('/api/v1/targets/groups', {
      method: 'POST',
      body: payload,
    });
  },

  updateGroup(
    groupId: GroupID,
    payload: { revision?: number; name: string; display_ids: DisplayID[] },
  ): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(
      `/api/v1/targets/groups/${encodeSegment(groupId)}`,
      { method: 'PUT', body: payload },
    );
  },

  deleteGroup(groupId: GroupID, revision?: number): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(
      `/api/v1/targets/groups/${encodeSegment(groupId)}`,
      { method: 'DELETE', body: revision !== undefined ? { revision } : {} },
    );
  },

  createTarget(payload: {
    revision?: number;
    name: string;
    inputs: TargetInput[];
  }): Promise<TargetItemCreatedResponse> {
    return requestJSON<TargetItemCreatedResponse>('/api/v1/targets/items', {
      method: 'POST',
      body: payload,
    });
  },

  updateTarget(
    targetId: TargetID,
    payload: { revision?: number; name: string; inputs: TargetInput[] },
  ): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(
      `/api/v1/targets/items/${encodeSegment(targetId)}`,
      { method: 'PUT', body: payload },
    );
  },

  deleteTarget(targetId: TargetID, revision?: number): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(
      `/api/v1/targets/items/${encodeSegment(targetId)}`,
      { method: 'DELETE', body: revision !== undefined ? { revision } : {} },
    );
  },

  validateTargets(): Promise<{ valid: boolean; state: TargetsStateResponse }> {
    return requestJSON<{ valid: boolean; state: TargetsStateResponse }>('/api/v1/targets/validate', {
      method: 'POST',
    });
  },

  discardTargets(): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/discard', { method: 'POST' });
  },

  prepareTargets(payload: {
    generation: RuntimeGeneration;
    revision?: number;
  }): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/prepare', {
      method: 'POST',
      body: payload,
    });
  },

  applyTargets(payload: {
    generation: RuntimeGeneration;
    commit_id: RequestID;
    confirmed: boolean;
  }): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/apply', {
      method: 'POST',
      body: payload,
    });
  },

  queryTargetsCommit(commitId: RequestID): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/commit/query', {
      method: 'POST',
      body: { commit_id: commitId },
    });
  },

  cancelTargetsCommit(): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/commit/cancel', {
      method: 'POST',
    });
  },

  saveTargets(payload: {
    generation?: RuntimeGeneration;
    targets: Target[];
    groups: Group[];
    auto_schemes?: InputScheme[];
  }): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/save', {
      method: 'POST',
      body: payload,
    });
  },

  startTargetPreview(targetId: TargetID): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>('/api/v1/targets/preview/start', {
      method: 'POST',
      body: { target_id: targetId },
    });
  },

  getTargetPreviewStatus(sessionId?: string, signal?: AbortSignal): Promise<TargetPreviewView> {
    const query = sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : '';
    return requestJSON<TargetPreviewView>(`/api/v1/targets/preview/status${query}`, { signal });
  },

  // ---- 4A. Automation Rules ----
  getRules(signal?: AbortSignal): Promise<RulesStateResponse> {
    return requestJSON<RulesStateResponse>('/api/v1/rules', { signal });
  },

  getRuleRecords(signal?: AbortSignal): Promise<RuleRecordsResponse> {
    return requestJSON<RuleRecordsResponse>('/api/v1/rules/records', { signal });
  },

  validateRules(payload: {
    generation: RuntimeGeneration;
    rules: AutomationRule[];
  }): Promise<{ valid: boolean }> {
    return requestJSON<{ valid: boolean }>('/api/v1/rules/validate', {
      method: 'POST',
      body: payload,
    });
  },

  previewRules(payload: {
    generation: RuntimeGeneration;
    event: HardwareEvent;
  }): Promise<RulePreviewResponse> {
    return requestJSON<RulePreviewResponse>('/api/v1/rules/preview', {
      method: 'POST',
      body: payload,
    });
  },

  saveRules(payload: {
    generation?: RuntimeGeneration;
    rules: AutomationRule[];
  }): Promise<RulesStateResponse> {
    return requestJSON<RulesStateResponse>('/api/v1/rules/save', {
      method: 'POST',
      body: payload,
    });
  },

  prepareRules(payload: {
    generation: RuntimeGeneration;
    commit_id?: RequestID;
    rules: AutomationRule[];
  }): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/rules/prepare', {
      method: 'POST',
      body: payload,
    });
  },

  applyRules(payload: {
    generation: RuntimeGeneration;
    commit_id: RequestID;
    confirmed: boolean;
  }): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/rules/apply', {
      method: 'POST',
      body: payload,
    });
  },

  queryRulesCommit(commitId: RequestID): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/rules/commit/query', {
      method: 'POST',
      body: { commit_id: commitId },
    });
  },

  toggleRule(
    ruleId: string,
    payload: { generation: RuntimeGeneration; enabled: boolean; commit_id?: RequestID },
  ): Promise<RuleMutationResponse> {
    return requestJSON<RuleMutationResponse>(`/api/v1/rules/${encodeSegment(ruleId)}/toggle`, {
      method: 'POST',
      body: payload,
    });
  },

  deleteRule(
    ruleId: string,
    payload: { generation?: RuntimeGeneration; commit_id?: RequestID } = {},
  ): Promise<RuleMutationResponse> {
    return requestJSON<RuleMutationResponse>(`/api/v1/rules/${encodeSegment(ruleId)}`, {
      method: 'DELETE',
      body: payload,
    });
  },

  // ---- 4B. Schedules ----
  getSchedules(signal?: AbortSignal): Promise<SchedulesStateResponse> {
    return requestJSON<SchedulesStateResponse>('/api/v1/schedules', { signal });
  },

  validateSchedules(payload: {
    generation: RuntimeGeneration;
    schedules: ScheduleItem[];
  }): Promise<{ valid: boolean }> {
    return requestJSON<{ valid: boolean }>('/api/v1/schedules/validate', {
      method: 'POST',
      body: payload,
    });
  },

  previewSchedule(payload: { time: string; timezone: string }): Promise<SchedulePreviewResponse> {
    return requestJSON<SchedulePreviewResponse>('/api/v1/schedules/preview', {
      method: 'POST',
      body: payload,
    });
  },

  saveSchedules(payload: {
    generation?: RuntimeGeneration;
    schedules: ScheduleItem[];
  }): Promise<SchedulesStateResponse> {
    return requestJSON<SchedulesStateResponse>('/api/v1/schedules/save', {
      method: 'POST',
      body: payload,
    });
  },

  prepareSchedules(payload: {
    generation: RuntimeGeneration;
    commit_id?: RequestID;
    schedules: ScheduleItem[];
  }): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/schedules/prepare', {
      method: 'POST',
      body: payload,
    });
  },

  applySchedules(payload: {
    generation: RuntimeGeneration;
    commit_id: RequestID;
    confirmed: boolean;
  }): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/schedules/apply', {
      method: 'POST',
      body: payload,
    });
  },

  querySchedulesCommit(commitId: RequestID): Promise<ManagementCommitResponse> {
    return requestJSON<ManagementCommitResponse>('/api/v1/schedules/commit/query', {
      method: 'POST',
      body: { commit_id: commitId },
    });
  },

  toggleSchedule(
    scheduleId: string,
    payload: { generation?: RuntimeGeneration; enabled: boolean; commit_id?: RequestID },
  ): Promise<ScheduleMutationResponse> {
    return requestJSON<ScheduleMutationResponse>(
      `/api/v1/schedules/${encodeSegment(scheduleId)}/toggle`,
      { method: 'POST', body: payload },
    );
  },

  deleteSchedule(
    scheduleId: string,
    payload: { generation?: RuntimeGeneration; commit_id?: RequestID } = {},
  ): Promise<ScheduleMutationResponse> {
    return requestJSON<ScheduleMutationResponse>(
      `/api/v1/schedules/${encodeSegment(scheduleId)}`,
      { method: 'DELETE', body: payload },
    );
  },

  // ---- 5. Hotkeys ----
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

  // ---- 6. Diagnostics ----
  getDiagnostics(signal?: AbortSignal): Promise<DiagnosticsStateResponse> {
    return requestJSON<DiagnosticsStateResponse>('/api/v1/diagnostics', { signal });
  },

  runDiagnostics(
    payload: {
      generation?: RuntimeGeneration;
      display_id?: DisplayID;
      scheme_id?: SchemeID;
    } = {},
  ): Promise<DiagnosticsRunResponse> {
    return requestJSON<DiagnosticsRunResponse>('/api/v1/diagnostics/run', {
      method: 'POST',
      body: payload,
    });
  },

  async exportDiagnostics(signal?: AbortSignal): Promise<{ filename: string; text: string }> {
    const response = await fetch('/api/v1/diagnostics/export', {
      method: 'GET',
      cache: 'no-store',
      signal,
    });
    if (!response.ok) {
      let payload: Partial<ApiErrorPayload> = {};
      try {
        payload = (await response.json()) as Partial<ApiErrorPayload>;
      } catch {
        // ignore
      }
      throw new ApiError(response.status, payload, response.statusText);
    }
    const disposition = response.headers.get('content-disposition') || '';
    const match = /filename="([^"]+)"/.exec(disposition);
    const filename = match?.[1] || 'displaykvm-diagnostics.json';
    const text = await response.text();
    return { filename, text };
  },

  // ---- 7. Settings & Runtime Tools ----
  getSettings(signal?: AbortSignal): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings', { signal });
  },

  updateSettings(payload: {
    revision?: number;
    language?: LanguagePreference;
    theme?: ThemePreference;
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
