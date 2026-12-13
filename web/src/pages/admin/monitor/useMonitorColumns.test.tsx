import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import '../../../i18n';
import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';
import { useMonitorColumns, useMonitorRequestColumns } from './useMonitorColumns';

function RenderSystemEvent({ row }: { row: MonitorEventResp }) {
  const columns = useMonitorColumns({ onResolve: vi.fn(), resolvePending: false });
  const eventColumn = columns.find((col) => col.key === 'event');
  return <div>{eventColumn?.render(row)}</div>;
}

function RenderRequestRow({ row }: { row: MonitorRequestEventResp }) {
  const columns = useMonitorRequestColumns();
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

describe('monitor table columns (v0.2.123 layout)', () => {
  it('renders system event title and error message in StackCell', () => {
    const row: MonitorEventResp = {
      id: 1,
      type: 'upstream_account_error',
      severity: 'warning',
      status: 'active',
      recovery_mode: 'manual',
      source: 'scheduler',
      subject_type: 'account',
      subject_id: '7',
      hash: 'h1',
      title: 'Upstream account rate_limited',
      message: 'The usage limit has been reached',
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
      expires_at: '2026-01-02T00:00:00Z',
    };
    render(<RenderSystemEvent row={row} />);
    expect(screen.getByText('Upstream account rate_limited')).toBeInTheDocument();
    expect(screen.getByText('The usage limit has been reached')).toHaveAttribute(
      'title',
      'The usage limit has been reached',
    );
  });

  it.each([
    ['model-a', 'model-b', 'model-a -> model-b'],
    ['model-a', 'model-a', 'model-a'],
    ['model-a', undefined, 'model-a'],
    [undefined, 'model-b', 'model-b'],
  ])('shows the endpoint model mapping for %s and %s without a tooltip', (model, actual, expected) => {
    const row: MonitorRequestEventResp = {
      id: 3, type: 'succeeded', severity: 'info', source: 'http', hash: 'h3', title: '', message: '',
      method: 'POST', endpoint: '/v1/responses', plugin_id: 'openai', model,
      detail: { execution_model: actual }, created_at: '2026-01-01T00:00:00Z', expires_at: '2026-01-02T00:00:00Z',
    };
    render(<RenderRequestRow row={row} />);
    const endpoint = screen.getByTestId('col-locator');
    expect(endpoint).toHaveTextContent('POST /v1/responses');
    expect(endpoint).toContainElement(screen.getByText(expected));
    expect(screen.getByText(expected)).not.toHaveAttribute('title');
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
      detail: {
        total_attempts: 2,
        total_retries: 1,
        stage: 'execution',
        outcome_kind: 'rate_limited',
        reason: 'HTTP 429: usage_limit_reached: The usage limit has been reached',
        group_name: 'default-group',
      },
    };
    render(<RenderRequestRow row={row} />);
    expect(screen.getByTestId('col-event')).toHaveTextContent('Request failed');
    expect(screen.getByTestId('col-event')).toHaveTextContent('The usage limit has been reached');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('attempt=#2 › retry=#1');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('fingerprint=fp_123');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('upstream_status=429');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('stage=execution');
    expect(screen.getByTestId('col-detail')).toHaveTextContent('outcome_kind=rate_limited');
    expect(screen.getByTestId('col-detail')).toHaveTextContent(
      'reason=HTTP 429: usage_limit_reached: The usage limit has been reached',
    );
    expect(screen.getByTestId('col-subject')).toHaveTextContent('prod-key #11 › user@example.com');
    expect(screen.getByTestId('col-subject')).toHaveTextContent(
      'acct-main #7 › default-group #13 › openai',
    );
    expect(screen.getByTestId('col-status_error_code')).toHaveTextContent('502 / 429');
    expect(screen.getByTestId('col-status_error_code')).toHaveTextContent('rate_limited');
    expect(screen.getByTestId('col-duration_ms')).toHaveTextContent('420ms');
  });
});
