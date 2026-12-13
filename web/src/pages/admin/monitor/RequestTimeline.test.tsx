import type { ReactNode } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { MonitorAttempt, MonitorRequestEventResp } from '../../../shared/types';
import '../../../i18n';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { monitorApi } from '../../../shared/api/monitor';
import { RequestTimeline } from './RequestTimeline';

vi.mock('../../../shared/api/monitor', () => ({ monitorApi: { requestList: vi.fn() } }));

function renderSummary(event: MonitorRequestEventResp) {
  vi.mocked(monitorApi.requestList).mockReset().mockResolvedValue({ list: [event], has_more: false });
  render(<QueryClientProvider client={new QueryClient()}>
    <RequestTimeline row={{ ...row, detail: { attempt_count: event.attempts?.length ?? 0 } }} />
  </QueryClientProvider>);
  expect(monitorApi.requestList).not.toHaveBeenCalled();
}

vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

const row: MonitorRequestEventResp = {
  id: 1, request_id: 'root', type: 'succeeded', severity: 'info', source: 'http',
  hash: '', title: '', message: '', created_at: '', expires_at: '', model: 'alias',
};
const first: MonitorAttempt = {
  attempt_id: 'first', kind: 'initial', route_id: 'main', layer: 0, platform: 'openai',
  account_id: '7', protocol: 'responses', effective_model: 'primary', execution_model: 'wire',
  status: 'failed', failure_class: 'context_exceeded', evidence: 'rejected_before_execution',
  duration_ms: 50, committed: false, completed: false, timing: {}, meter_state: 'not_executed',
};

describe('request execution timeline', () => {
  it('keeps failed attempts visible in dispatch order on a successful root', async () => {
    const retry: MonitorAttempt = {
      ...first, kind: 'retry', attempt_id: 'second', layer: 1, route_id: 'backup', account_id: '8',
      execution_model: 'alternate', completed: true, committed: true, failure_class: undefined,
      status: 'completed', evidence: 'executed', meter_state: 'priced', timing: { first_token_ms: 39 },
    };
    renderSummary({ ...row, attempts: [first, retry], settlement: 'settled' });
    expect(screen.getByRole('button')).toHaveTextContent('2 次执行');
    fireEvent.click(screen.getByRole('button'));
    const attempts = await screen.findAllByRole('listitem');
    expect(monitorApi.requestList).toHaveBeenCalledWith({ id: row.id, limit: 1 }, expect.anything());
    expect(attempts).toHaveLength(2);
    expect(attempts[0]).toHaveTextContent('context_exceeded');
    expect(attempts[0]).toHaveTextContent('顺位 1 / main');
    expect(attempts[1]).toHaveTextContent('顺位 2 / backup');
    expect(attempts[1]).toHaveTextContent('alternate');
    expect(attempts[1]).toHaveTextContent('TTFT: 39 ms');
  });

  it('does not report zero attempts if the event was cleared before opening', async () => {
    renderSummary(row);
    vi.mocked(monitorApi.requestList).mockResolvedValue({ list: [], has_more: false });
    fireEvent.click(screen.getByRole('button'));
    expect(await screen.findByRole('alert')).toHaveTextContent('已清理');
    expect(screen.queryByText('未调用上游执行接口')).not.toBeInTheDocument();
  });

  it('shows admission rejection without inventing a dispatch', async () => {
    renderSummary({ ...row, type: 'rejected', detail: { stage: 'rpm' }, http_status: 429 });
    fireEvent.click(screen.getByRole('button'));
    expect(await screen.findByText(/429.*rpm/)).toBeInTheDocument();
    expect(screen.queryAllByRole('listitem')).toHaveLength(0);
  });
});
