export const DEFAULT_ACCOUNT_MAX_CONCURRENCY = 10;
export const DEFAULT_MODEL_DOWNGRADE_THRESHOLD = 0;
export const ACCOUNT_PRIORITY_MIN = -99999;
export const ACCOUNT_PRIORITY_MAX = 99999;
export const ACCOUNT_MSG_LOCK_EXTRA_KEY = 'msg_lock_enabled';

export function isEmptyModelDowngradeThresholdInput(value: string) {
  return value.trim() === '';
}

export function parseModelDowngradeThresholdInput(value: string): number | null {
  if (isEmptyModelDowngradeThresholdInput(value)) return null;
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed < 0 || parsed > 1) return null;
  return parsed;
}

export function isValidModelDowngradeThresholdInput(value: string) {
  return isEmptyModelDowngradeThresholdInput(value) || parseModelDowngradeThresholdInput(value) != null;
}

export function getAccountMessageLockEnabled(extra?: Record<string, unknown>) {
  const value = extra?.[ACCOUNT_MSG_LOCK_EXTRA_KEY];
  if (typeof value === 'string') {
    const normalized = value.trim().toLowerCase();
    return normalized === '1' || normalized === 'true';
  }
  return value === true || value === 1;
}

export function setAccountMessageLockEnabled(
  extra: Record<string, unknown> | undefined,
  enabled: boolean,
) {
  return {
    ...(extra ?? {}),
    [ACCOUNT_MSG_LOCK_EXTRA_KEY]: enabled,
  };
}
