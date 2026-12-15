import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import '../../../i18n';
import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';
import * as tableCells from './MonitorTableCells';
import { MonitorQueryBar } from './MonitorQueryBar';
import { MonitorTable } from './MonitorTable';
import type { UnifiedMonitorRow } from './types';

function makeRequestRow(id: number, httpStatus = 503): UnifiedMonitorRow {
  const row: MonitorRequestEventResp = {
    id,
    type: 'failed',
    severity: 'warning',
    source: 'http',
    hash: `h-${id}`,
    title: 'Request failed',
    message: 'upstream failed',
    request_id: `REQ-${id}`,
    method: 'POST',
    endpoint: '/v1/responses',
    model: 'gpt-6.2-sol',
    http_status: httpStatus,
    duration_ms: 120,
    started_at: '2026-12-16T00:00:00Z',
    finished_at: '2026-12-16T00:00:00Z',
    updated_at: '2026-12-16T00:00:00Z',
    created_at: '2026-12-16T00:00:00Z',
    expires_at: '2026-12-23T00:00:00Z',
    events: [],
    detail: { steps: [{ kind: 'initial', account_id: '1', duration_ms: 120, status: 'failed', upstream_status: httpStatus }] },
  };
  return {
    kind: 'request',
    rowKey: `req:${id}`,
    sortTime: row.finished_at!,
    sortMs: Date.parse(row.finished_at!),
    sourceBucket: 'requests',
    row,
  };
}

function makeIncidentRow(id: number, occurrences = 1): UnifiedMonitorRow {
  const row: MonitorEventResp = {
    id,
    occurrences,
    type: 'upstream_account_error',
    severity: 'error',
    status: 'active',
    recovery_mode: 'manual',
    source: 'account_checker',
    subject_type: 'account',
    subject_id: String(id),
    hash: `inc-${id}`,
    title: `Incident ${id}`,
    message: 'token expired',
    error_code: 'usage_probe_authentication',
    created_at: '2026-12-16T00:00:00Z',
    updated_at: '2026-12-16T00:00:00Z',
    expires_at: '2026-12-23T00:00:00Z',
  };
  return {
    kind: 'incident',
    rowKey: `inc:${id}`,
    sortTime: row.updated_at,
    sortMs: Date.parse(row.updated_at),
    sourceBucket: 'checks',
    row,
  };
}

describe('monitor rendering isolation', () => {
  it('skips MonitorTable and unchanged rows when parent updates or only one refreshed row changes', () => {
    const rows = Array.from({ length: 40 }, (_, i) => (i % 2 === 0 ? makeRequestRow(i + 1) : makeIncidentRow(i + 1)));
    const onOpenRequest = vi.fn();
    const onOpenIncident = vi.fn();
    const shortTimeSpy = vi.spyOn(tableCells, 'shortTime');

    const renderTable = (items: UnifiedMonitorRow[], tick: number) => (
      <div data-tick={tick}>
        <MonitorTable
          label="统一监控记录"
          rows={items}
          dataVersion={1}
          highlight={false}
          resetKey="k1"
          loading={false}
          placeholder={false}
          onOpenRequest={onOpenRequest}
          onOpenIncident={onOpenIncident}
        />
      </div>
    );

    const { rerender } = render(renderTable(rows, 1));
    expect(shortTimeSpy).toHaveBeenCalledTimes(40);
    shortTimeSpy.mockClear();

    // Unrelated parent re-render: memoized MonitorTable bails out completely (0 row renders).
    rerender(renderTable(rows, 2));
    expect(shortTimeSpy).not.toHaveBeenCalled();

    // Auto-refresh returns fresh row objects, only row #2 changed occurrences -> only 1 row re-renders!
    const refreshed = rows.map((_, i) => (i === 1 ? makeIncidentRow(2, 5) : i % 2 === 0 ? makeRequestRow(i + 1) : makeIncidentRow(i + 1)));
    rerender(renderTable(refreshed, 3));
    expect(shortTimeSpy).toHaveBeenCalledTimes(1);
    shortTimeSpy.mockRestore();
  });

  it('keeps keystrokes inside MonitorQueryBar without notifying parent immediately', () => {
    const onDraftChange = vi.fn();
    const onTermsChange = vi.fn();
    const onClear = vi.fn();

    render(
      <MonitorQueryBar
        terms={[]}
        draft=""
        onTermsChange={onTermsChange}
        onDraftChange={onDraftChange}
        onClear={onClear}
      />,
    );

    const input = screen.getByRole('searchbox');
    fireEvent.change(input, { target: { value: '503' } });
    expect(input).toHaveValue('503');
    // Debounced inside MonitorQueryBar so typing never re-renders the page synchronously.
    expect(onDraftChange).not.toHaveBeenCalled();
  });
});
