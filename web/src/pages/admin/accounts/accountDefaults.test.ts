import { describe, expect, it } from 'vitest';
import {
  getAccountMessageLockEnabled,
  isEmptyModelDowngradeThresholdInput,
  isValidModelDowngradeThresholdInput,
  parseModelDowngradeThresholdInput,
  setAccountMessageLockEnabled,
} from './accountDefaults';

describe('account default helpers', () => {
  it('reads and writes message lock flags in account extra data', () => {
    expect(getAccountMessageLockEnabled({ msg_lock_enabled: ' true ' })).toBe(true);
    expect(getAccountMessageLockEnabled({ msg_lock_enabled: '1' })).toBe(true);
    expect(getAccountMessageLockEnabled({ msg_lock_enabled: 1 })).toBe(true);
    expect(getAccountMessageLockEnabled({ msg_lock_enabled: true })).toBe(true);
    expect(getAccountMessageLockEnabled({ msg_lock_enabled: 'false' })).toBe(false);
    expect(setAccountMessageLockEnabled({ existing: 'value' }, true)).toEqual({
      existing: 'value',
      msg_lock_enabled: true,
    });
  });

  it('validates model downgrade threshold input without coercing invalid values to zero', () => {
    expect(isEmptyModelDowngradeThresholdInput('  ')).toBe(true);
    expect(parseModelDowngradeThresholdInput('')).toBeNull();
    expect(parseModelDowngradeThresholdInput('0.85')).toBe(0.85);
    expect(parseModelDowngradeThresholdInput('abc')).toBeNull();
    expect(parseModelDowngradeThresholdInput('1.01')).toBeNull();
    expect(isValidModelDowngradeThresholdInput('')).toBe(true);
    expect(isValidModelDowngradeThresholdInput('abc')).toBe(false);
  });
});
