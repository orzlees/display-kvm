import type {
  DisplayID,
  Group,
  GroupID,
  InputScheme,
  RequestID,
  RuntimeGeneration,
  Target,
  TargetID,
  TargetInput,
  TargetItemCreatedResponse,
  TargetPreviewView,
  TargetsStateResponse,
} from '../../types/api';
import { encodeSegment, requestJSON } from './client';

export const targetsApi = {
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
    return requestJSON<TargetsStateResponse>(`/api/v1/targets/groups/${encodeSegment(groupId)}`, {
      method: 'PUT',
      body: payload,
    });
  },

  deleteGroup(groupId: GroupID, revision?: number): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(`/api/v1/targets/groups/${encodeSegment(groupId)}`, {
      method: 'DELETE',
      body: revision !== undefined ? { revision } : {},
    });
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
    return requestJSON<TargetsStateResponse>(`/api/v1/targets/items/${encodeSegment(targetId)}`, {
      method: 'PUT',
      body: payload,
    });
  },

  deleteTarget(targetId: TargetID, revision?: number): Promise<TargetsStateResponse> {
    return requestJSON<TargetsStateResponse>(`/api/v1/targets/items/${encodeSegment(targetId)}`, {
      method: 'DELETE',
      body: revision !== undefined ? { revision } : {},
    });
  },

  validateTargets(): Promise<{ valid: boolean; state: TargetsStateResponse }> {
    return requestJSON<{ valid: boolean; state: TargetsStateResponse }>(
      '/api/v1/targets/validate',
      {
        method: 'POST',
      },
    );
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
};
