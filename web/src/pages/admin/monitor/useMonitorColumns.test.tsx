import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import '../../../i18n';
import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';
import { useMonitorRequestColumns } from './useMonitorColumns';
import { MonitorTable } from './MonitorTable';
import { IncidentDetailModal } from './IncidentDetailModal';

function RenderRequestRow({ row }: { row: MonitorRequestEventResp }) {
  const columns = useMonitorRequestColumns(vi.fn());
  return (
    <div>
      {columns.map((col) => (
        <div key={col.key} data-testid={`col-${col.key}`}>
          {col.render(row)}
        </div>
      ))}
    </div>
  );
}

describe('monitor table columns', () => {
  it('renders incident rows inside the unified seven-column table and opens details', () => {
    const row: MonitorEventResp = {
      id: 1,
      occurrences: 3,
      type: 'upstream_account_error',
      severity: 'warning',
      status: 'active',
      recovery_mode: 'manual',
      source: 'account_checker',
      subject_type: 'account',
      subject_id: '7',
      hash: 'h1',
      title: 'Upstream account rate_limited',
      message: 'The usage limit has been reached',
      error_code: 'usage_probe_authentication',
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
      expires_at: '2026-01-02T00:00:00Z',
    };
    const openIncident = vi.fn();
    const resolve = vi.fn();
    const { container } = render(
      <>
        <MonitorTable
          label="统一监控记录"
          rows={[{
            kind: 'incident',
            rowKey: 'inc:1',
            sortTime: row.updated_at,
            sortMs: Date.parse(row.updated_at),
            sourceBucket: 'checks',
            row,
          }]}
          dataVersion={1}
          highlight={false}
          resetKey=""
          loading={false}
          placeholder={false}
          onOpenRequest={vi.fn()}
          onOpenIncident={openIncident}
        />
        <IncidentDetailModal row={row} onClose={vi.fn()} onResolve={resolve} resolvePending={false} />
      </>,
    );
    expect(container.querySelectorAll('thead th')).toHaveLength(7);
    const errorCodeCell = within(container).getByText('usage_probe_authentication');
    expect(errorCodeCell).toBeInTheDocument();
    fireEvent.click(errorCodeCell);
    expect(openIncident).toHaveBeenCalledWith(row);
    fireEvent.click(screen.getByRole('button', { name: '标记恢复' }));
    expect(resolve).toHaveBeenCalledWith(row.id);
  });

  it.each([
    ['model-a', 'model-b', 'model-a -> model-b'],
    ['model-a', 'model-a', 'model-a'],
    ['model-a', undefined, 'model-a'],
    [undefined, 'model-b', 'model-b'],
  ])('shows the model first and endpoint second for %s and %s', (model, actual, expected) => {
    const row: MonitorRequestEventResp = {
      id: 3, type: 'succeeded', severity: 'info', source: 'http', hash: 'h3', title: '', message: '',
      method: 'POST', endpoint: '/v1/responses', plugin_id: 'openai', model,
      detail: { execution_model: actual }, created_at: '2026-01-01T00:00:00Z', expires_at: '2026-01-02T00:00:00Z',
    };
    render(<RenderRequestRow row={row} />);
    const endpoint = screen.getByTestId('col-locator');
    expect(endpoint).toHaveTextContent('POST /v1/responses');
    expect(endpoint.firstChild).toHaveTextContent(expected);
    expect(endpoint.lastChild).toHaveTextContent('POST /v1/responses');
  });

  it('renders request event title, error message, detail entries, and subject snapshots', () => {
    const row: MonitorRequestEventResp = {
      id: 2,
      type: 'failed',
      severity: 'warning',
      source: 'http',
      hash: 'h2',
      fingerprint: 'fp_123',
      title: 'Request failed',
      message: 'The usage limit has been reached',
      request_id: 'req_1',
      api_key_id: 11,
      api_key_name_snapshot: 'prod-key',
      user_id: 12,
      user_email_snapshot: 'user@example.com',
      group_id: 13,
      account_id: 7,
      account_name_snapshot: 'acct-main',
      platform: 'openai',
      method: 'POST',
      endpoint: '/v1/responses',
      model: 'gpt-5',
      http_status: 502,
      upstream_status: 429,
      error_code: 'rate_limited',
      duration_ms: 420,
      created_at: '2026-01-01T00:00:00Z',
      expires_at: '2026-01-02T00:00:00Z',
      started_at: '2026-01-01T00:00:00.100Z', finished_at: '2026-01-01T00:00:00.520Z',
      events: [{ kind: 'account_disabled', attempt: 1, account_id: '12', at: '2026-01-01T00:00:00Z' }],
      detail: {
        steps: [
          { kind: 'initial', account_id: '12', duration_ms: 100, status: 'failed', upstream_status: 401 },
          { kind: 'retry', account_id: '7', duration_ms: 320, status: 'failed', upstream_status: 429 },
        ],
        total_attempts: 2,
        total_retries: 1,
        stage: 'execution',
        outcome_kind: 'rate_limited',
        reason: 'HTTP 429: usage_limit_reached: The usage limit has been reached',
        group_name: 'default-group',
      },
    };
    render(<RenderRequestRow row={row} />);
    expect(screen.getByTestId('col-event')).toHaveTextContent('1# 401');
    expect(screen.getByTestId('col-event')).toHaveTextContent('2# 429');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('账号禁用');
    expect(screen.getByTestId('col-time').firstChild).toHaveAttribute('title', expect.stringContaining('.520'));
    const owner = screen.getByTestId('col-subject');
    expect(owner.firstChild).toHaveTextContent(/^prod-key #11$/);
    expect(owner.firstChild).toHaveAttribute('title', 'prod-key #11 › user@example.com');
    expect(owner.lastChild).toHaveTextContent(/^default-group #13$/);
    expect(owner.lastChild).toHaveAttribute('title', 'acct-main #7 › default-group #13 › openai');
    expect(screen.getByTestId('col-status_error_code')).toHaveTextContent('失败 502');
    expect(screen.getByTestId('col-status_error_code')).toHaveTextContent('420ms');
  });
});
