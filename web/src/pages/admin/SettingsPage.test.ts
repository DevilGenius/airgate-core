import { describe, expect, it } from 'vitest';
import { normalizePluginRoutingValue } from './SettingsPage';

describe('normalizePluginRoutingValue', () => {
  it('matches backend normalization and fallback defaults for dirty stored values', () => {
    expect(normalizePluginRoutingValue('plugin_route_failover', ' true ')).toBe('true');
    expect(normalizePluginRoutingValue('plugin_route_failover', ' false ')).toBe('false');
    expect(normalizePluginRoutingValue('plugin_route_failover', 'invalid')).toBe('true');
    expect(normalizePluginRoutingValue('plugin_route_failover', undefined)).toBe('true');

    expect(normalizePluginRoutingValue('plugin_route_timeout_seconds', ' 600 ')).toBe('600');
    expect(normalizePluginRoutingValue('plugin_route_timeout_seconds', '+17')).toBe('600');
    expect(normalizePluginRoutingValue('plugin_route_max_attempts', ' +2 ')).toBe('6');
    expect(normalizePluginRoutingValue('plugin_route_timeout_seconds', '0')).toBe('600');
    expect(normalizePluginRoutingValue('plugin_route_timeout_seconds', '3601')).toBe('600');
    expect(normalizePluginRoutingValue('plugin_route_timeout_seconds', 'abc')).toBe('600');

    expect(normalizePluginRoutingValue('plugin_route_max_attempts', ' 12 ')).toBe('12');
    expect(normalizePluginRoutingValue('plugin_route_max_attempts', '999')).toBe('6');
    expect(normalizePluginRoutingValue('plugin_route_max_attempts', '-1')).toBe('6');
    expect(normalizePluginRoutingValue('plugin_route_max_attempts', '')).toBe('6');
  });
});
