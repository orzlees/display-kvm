import type {
  AutomationRule,
  HardwareEvent,
  ManagementCommitResponse,
  RequestID,
  RuleMutationResponse,
  RulePreviewResponse,
  RuleRecordsResponse,
  RulesStateResponse,
  RuntimeGeneration,
  ScheduleItem,
  ScheduleMutationResponse,
  SchedulePreviewResponse,
  SchedulesStateResponse,
} from '../../types/api';
import { encodeSegment, requestJSON } from './client';

export const automationApi = {
  // ---- Automation Rules ----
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

  // ---- Schedules ----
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
    return requestJSON<ScheduleMutationResponse>(`/api/v1/schedules/${encodeSegment(scheduleId)}`, {
      method: 'DELETE',
      body: payload,
    });
  },
};
