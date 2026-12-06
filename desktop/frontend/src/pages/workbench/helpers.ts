import type { BadgeTone } from '../../components/ui';
import type { AppResultView } from '../../types/api';

export function resultTone(result: AppResultView): BadgeTone {
  if (result.manualConfirmed) return 'success';
  switch (result.state) {
    case 'confirmed':
      return 'success';
    case 'sent':
      return 'accent';
    case 'waiting':
    case 'accepted':
      return 'warning';
    case 'failed':
      return 'danger';
    case 'unknown':
      return 'warning';
    default:
      return result.tone === 'error' ? 'danger' : result.tone === 'success' ? 'success' : 'neutral';
  }
}

export function canConfirmResult(result: AppResultView, requestId: string): boolean {
  if (!requestId || result.manualConfirmed) return false;
  if (result.state === 'failed' || result.state === 'waiting') return false;
  return (
    result.state === 'sent' ||
    result.state === 'confirmed' ||
    result.state === 'unknown' ||
    Boolean(result.sentAt)
  );
}
