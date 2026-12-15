import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';

function detailString(detail: Record<string, unknown> | undefined, key: string): string {
  const value = detail?.[key];
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  return '';
}

function namedIDLabel(name?: string, id?: number | string): string {
  return [name?.trim(), id && `#${id}`].filter(Boolean).join(' ');
}

export function shortTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(+date) ? '—' : date.toTimeString().slice(0, 8);
}

export function monitorGroupLabel(event: MonitorEventResp | MonitorRequestEventResp): string {
  const detail = event.detail;
  const groupName = detailString(detail, 'group_name') || detailString(detail, 'group_name_snapshot');
  const groupID = 'group_id' in event && event.group_id !== undefined
    ? event.group_id
    : detailString(detail, 'group_id') || ('subject_type' in event && event.subject_type === 'scheduler' ? event.subject_id : undefined);
  return namedIDLabel(groupName, groupID);
}

function monitorAccountLabel(event: MonitorEventResp | MonitorRequestEventResp): string {
  return namedIDLabel(event.account_name_snapshot, event.account_id);
}

export function monitorSubject(event: MonitorEventResp): string {
  return monitorAccountLabel(event) || monitorGroupLabel(event) || namedIDLabel(event.plugin_id, event.subject_id) || '—';
}

export function monitorKeyLabel(event: MonitorRequestEventResp) {
  return namedIDLabel(event.api_key_name_snapshot, event.api_key_id);
}

export function monitorRequestSubject(event: MonitorRequestEventResp): string {
  const userLabel = event.user_email_snapshot || namedIDLabel(undefined, event.user_id);
  return [monitorKeyLabel(event), userLabel].filter(Boolean).join(' › ');
}

export function monitorRequestSubjectContext(event: MonitorRequestEventResp): string {
  return [monitorAccountLabel(event), monitorGroupLabel(event), event.platform].filter(Boolean).join(' › ');
}

export function requestEndpointLabel(event: MonitorRequestEventResp): string {
  return [event.method, event.endpoint].filter(Boolean).join(' ') || event.source || '—';
}

export function requestEndpointContext(event: MonitorRequestEventResp): string {
  const requested = event.model?.trim();
  const actual = detailString(event.detail, 'execution_model');
  if (requested && actual && requested !== actual) return `${requested} -> ${actual}`;
  return requested || actual || event.plugin_id || '';
}

export function requestStatusLabel(event: MonitorRequestEventResp): string {
  if (event.http_status && event.upstream_status && event.upstream_status !== event.http_status) {
    return `${event.http_status} / ${event.upstream_status}`;
  }
  return String(event.http_status || event.upstream_status || '-');
}

export function requestDurationLabel(event: MonitorRequestEventResp): string {
  return durationMsLabel(event.duration_ms ?? detailString(event.detail, 'duration_ms')) || '—';
}

export function durationMsLabel(value?: number | string): string {
  if (value === undefined || value === '') return '';
  const duration = Number(value);
  if (!Number.isFinite(duration) || duration < 0) return '';
  if (duration >= 10_000) return `${(duration / 1000).toFixed(1)}s`;
  if (duration >= 1000) return `${(duration / 1000).toFixed(2)}s`;
  return `${duration}ms`;
}

export function monitorDetailEntries(event: MonitorEventResp): string {
  return ['total_attempts', 'total_retries', 'model', 'client_model', 'http_status', 'request_id', 'request_path', 'stage', 'duration_ms']
    .map(key => [key, detailString(event.detail, key)])
    .filter(([, value]) => value)
    .map(([key, value]) => `${key}=${value}`).join(' · ');
}

export function requestAttemptErrors(event: MonitorRequestEventResp) {
  const errors = event.detail?.errors;
  return Array.isArray(errors) ? errors : [];
}
