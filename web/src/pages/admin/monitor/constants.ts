import type { MonitorTimeRangePreset } from './types';

export const DEFAULT_PAGE_SIZE = 20;

export const MONITOR_TIME_RANGE_PRESETS: Array<{ id: MonitorTimeRangePreset; minutes?: number; labelKey: string }> = [
  { id: 'all', labelKey: 'monitor.time_range_all' },
  { id: '5m', minutes: 5, labelKey: 'monitor.time_range_5m' },
  { id: '30m', minutes: 30, labelKey: 'monitor.time_range_30m' },
  { id: '1h', minutes: 60, labelKey: 'monitor.time_range_1h' },
  { id: '6h', minutes: 360, labelKey: 'monitor.time_range_6h' },
  { id: '24h', minutes: 1440, labelKey: 'monitor.time_range_24h' },
  { id: 'custom', labelKey: 'monitor.time_range_custom' },
];
