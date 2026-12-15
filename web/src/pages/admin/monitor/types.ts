import type { ReactNode } from 'react';
import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';

export type SelectOption = {
  id: string;
  label: string;
};

export type MonitorRequestColumnConfig = {
  key: string;
  title: ReactNode;
  render: (row: MonitorRequestEventResp) => ReactNode;
};

export type MonitorTableKey = 'all' | 'events' | 'service' | 'requests';
export type MonitorSourceBucket = 'requests' | 'checks' | 'service';
export type MonitorTimeRangePreset = 'all' | '5m' | '30m' | '1h' | '6h' | '24h' | 'custom';

export type UnifiedMonitorRow =
  | {
      kind: 'request';
      rowKey: string;
      sortTime: string;
      sortMs: number;
      sourceBucket: 'requests';
      row: MonitorRequestEventResp;
    }
  | {
      kind: 'incident';
      rowKey: string;
      sortTime: string;
      sortMs: number;
      sourceBucket: 'checks' | 'service';
      row: MonitorEventResp;
    };

export function incidentSourceBucket(source: string): 'checks' | 'service' {
  return source === 'monitor_worker' ? 'service' : 'checks';
}
