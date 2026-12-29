import { automationApi } from './automation';
import { diagnosticsApi } from './diagnostics';
import { displaysApi } from './displays';
import { historyApi } from './history';
import { hotkeysApi } from './hotkeys';
import { loggingApi } from './logging';
import { settingsApi } from './settings';
import { targetsApi } from './targets';
import { updateApi } from './update';
import { workbenchApi } from './workbench';

export { automationApi } from './automation';
export {
  ApiError,
  type BootstrapRequestOptions,
  bootstrapRequest,
  getToken,
  isConflictError,
  isRetryableBusyError,
  setToken,
  TOKEN_HEADER,
  toApiError,
} from './client';
export { diagnosticsApi } from './diagnostics';
export { displaysApi } from './displays';
export { historyApi } from './history';
export { hotkeysApi } from './hotkeys';
export { loggingApi } from './logging';
export { settingsApi } from './settings';
export { targetsApi } from './targets';
export { getUpdateBusyReason, UpdateApiError, updateApi } from './update';
export { workbenchApi } from './workbench';

export const api = {
  ...workbenchApi,
  ...displaysApi,
  ...targetsApi,
  ...automationApi,
  ...hotkeysApi,
  ...diagnosticsApi,
  ...settingsApi,
  ...loggingApi,
  ...historyApi,
  ...updateApi,
};
