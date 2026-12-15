import { useState, type ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import '../../../i18n';
import { monitorApi } from '../../../shared/api/monitor';
import type { MonitorAttempt, MonitorRequestEventResp } from '../../../shared/types';
import { RequestTimeline } from './RequestTimeline';
import { useMonitorRequestColumns } from './useMonitorColumns';

vi.mock('../../../shared/api/monitor', () => ({ monitorApi: { requestList: vi.fn() } }));
vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

const problem = {
  attempt: 1, attempt_id: 'first', account_id: '8689', duration_ms: 1912,
  class: 'transient', type: 'service_unavailable_error', message: 'Servers overloaded',
};
const summary: MonitorRequestEventResp = {
  id: 42, request_id: 'root', type: 'succeeded', severity: 'info', source: 'http', hash: '',
  title: 'Request succeeded', message: problem.message, created_at: '', expires_at: '',
  account_id: 8688, http_status: 200, duration_ms: 110189,
  detail: { total_attempts: 2, total_retries: 1, errors: [problem], outcome_kind: problem.class, steps: [
    { kind: 'initial', account_id: '8689', duration_ms: 1912, status: 'failed' },
    { kind: 'retry', account_id: '8688', duration_ms: 108205, status: 'succeeded' },
  ] },
};
const first: MonitorAttempt = {
  attempt_id: 'first', kind: 'initial', route_id: 'main', layer: 0, platform: 'openai',
  account_id: '8689', protocol: 'chat', effective_model: 'alias', execution_model: 'wire',
  status: 'failed', failure_class: 'transient', evidence: 'possibly_executed',
  duration_ms: 1912, committed: false, completed: false, timing: {}, meter_state: 'pending',
};
const retry: MonitorAttempt = {
  ...first, kind: 'retry', attempt_id: 'second', account_id: '8688', duration_ms: 108205,
  completed: true, committed: true, failure_class: undefined, status: 'completed', evidence: 'executed',
};

function RequestRow({ row }: { row: MonitorRequestEventResp }) {
  const [selected, setSelected] = useState<MonitorRequestEventResp>();
  const columns = useMonitorRequestColumns(setSelected);
  return <>
    {columns.find((column) => column.key === 'event')?.render(row)}
    {columns.find((column) => column.key === 'detail')?.render(row)}
    {selected && <RequestTimeline summary={selected} onClose={() => setSelected(undefined)} />}
  </>;
}

function renderRow(row: MonitorRequestEventResp, attempts?: MonitorAttempt[]) {
  vi.mocked(monitorApi.requestList).mockReset().mockResolvedValue({
    list: attempts ? [{ ...row, attempts }] : [], has_more: false,
  });
  render(<QueryClientProvider client={new QueryClient()}><RequestRow row={row} /></QueryClientProvider>);
  expect(monitorApi.requestList).not.toHaveBeenCalled();
}

describe('request retries', () => {
  it('attributes overload to the first attempt and loads the ordered timeline by event ID only on click', async () => {
    renderRow(summary, [first, retry]);
    const button = screen.getByRole('button');
    expect(button).toHaveTextContent('1# transient');
    expect(button).toHaveTextContent('2# succeeded');
    fireEvent.mouseEnter(button);
    expect(screen.getByRole('tooltip')).toHaveTextContent('凭证 #8689');
    expect(screen.getByRole('tooltip')).toHaveTextContent('Servers overloaded');
    expect(monitorApi.requestList).not.toHaveBeenCalled();
    fireEvent.click(button);
    await screen.findByText(/#1 · 首次执行 · 凭证 #8689/);
    const items = screen.getAllByRole('listitem');
    expect(monitorApi.requestList).toHaveBeenCalledWith({ id: 42, limit: 1 }, expect.anything());
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent('#1 · 首次执行 · 凭证 #8689');
    expect(items[0]).toHaveTextContent('service_unavailable_error: Servers overloaded');
    expect(items[0]).not.toHaveTextContent('HTTP 200');
    expect(items[1]).toHaveTextContent('#2 · 重试 · 凭证 #8688');
    expect(items[1]).toHaveTextContent('108205 ms');
    expect(items[1]).not.toHaveTextContent('overloaded');
  });

  it('prefers the upstream code and never borrows the root 503 for a handshake failure', () => {
    renderRow({ ...summary, type: 'failed', http_status: 503, detail: {
      steps: [
        { kind: 'initial', account_id: '8689', duration_ms: 10943, status: 'failed' },
        { kind: 'retry', account_id: '8688', duration_ms: 1948, status: 'failed' },
      ],
      errors: [
        { ...problem, code: 'server_is_overloaded' },
        { attempt: 2, attempt_id: 'second', account_id: '8688', duration_ms: 1948, class: 'transient', message: 'OAuth handshake failed' },
      ],
    } });
    const chain = screen.getByRole('button');
    expect(chain).toHaveTextContent('1# server_is_overloaded');
    expect(chain).toHaveTextContent('2# transient');
    expect(chain).not.toHaveTextContent('503');
    fireEvent.mouseEnter(chain);
    expect(screen.getByRole('tooltip')).toHaveTextContent('OAuth handshake failed');
  });

  it('keeps the upstream HTTP status in the preview when a code is available', () => {
    renderRow({ ...summary, detail: { ...summary.detail, errors: [{ ...problem, code: 'server_is_overloaded', status: 503 }] } });
    const chain = screen.getByRole('button');
    expect(chain).toHaveTextContent('1# server_is_overloaded');
    expect(chain.querySelector('.mc-node')).toHaveAttribute('data-tone', 'bad');
    fireEvent.mouseEnter(chain);
    expect(screen.getByRole('tooltip')).toHaveTextContent('HTTP 503');
    expect(screen.getByRole('tooltip')).toHaveTextContent('server_is_overloaded: Servers overloaded');
  });

  it('shows every execution in sequence and keeps success green even if a 200 is reported', () => {
    renderRow({ ...summary, detail: { steps: [
      ...[503, 403, 502, 429].map((status, i) => ({ kind: 'retry' as const, account_id: `${i}`, status: 'failed', upstream_status: status, duration_ms: 15 })),
      { kind: 'retry', account_id: '4', status: 'succeeded', upstream_status: 200, duration_ms: 20 },
    ] } });
    const chain = screen.getByRole('button');
    expect([...chain.querySelectorAll('[data-tone]')].map(node => [node.textContent, node.getAttribute('data-tone')])).toEqual([
      ['1# 503', 'bad'], ['2# 403', 'warn'], ['3# 502', 'bad'], ['4# 429', 'warn'], ['5# succeeded', 'ok'],
    ]);
    expect(screen.getByLabelText('无事件')).toBeInTheDocument();
  });

  it('shows a pre-dispatch outage and a trace on the same request without inventing a dispatch', () => {
    renderRow({ ...summary, type: 'failed', http_status: 503, message: 'No available upstream', trace_hash: 'hash1',
      detail: { steps: [], total_attempts: 0 }, events: [
        { kind: 'no_available_upstream', at: '2026-12-15T19:26:01Z' },
        { kind: 'trace_written', at: '2026-12-15T19:26:02Z' },
      ] });
    expect(screen.getByText('No available upstream')).toBeInTheDocument();
    expect(screen.queryByText(/1#/)).not.toBeInTheDocument();
    fireEvent.mouseEnter(screen.getByText('Trace 已写入'));
    expect(screen.getByRole('tooltip')).toHaveTextContent('hash1');
    expect(screen.getByRole('tooltip')).toHaveTextContent('无可用上游');
  });

  it('matches sparse diagnostics by attempt ID and distinguishes repair from retry', async () => {
    const error = { ...problem, attempt: 2, attempt_id: 'second', status: 503 };
    renderRow({ ...summary, type: 'failed', detail: { total_attempts: 2, total_retries: 0, errors: [error] } }, [
      { ...first, status: 'repair_required' }, { ...first, attempt_id: 'second', kind: 'repair' },
    ]);
    fireEvent.click(screen.getByRole('button'));
    const items = await screen.findAllByRole('listitem');
    expect(items[0]).not.toHaveTextContent('overloaded');
    expect(items[1]).toHaveTextContent('#2 · 协议修复');
    expect(items[1]).toHaveTextContent('HTTP 503');
    expect(items[1]).toHaveTextContent('Servers overloaded');
  });

  it('keeps both failed attempts visible when no settlement is required', async () => {
    renderRow({ ...summary, type: 'failed', http_status: 503, settlement: 'not_executed', events: [] }, [
      first, { ...first, attempt_id: 'second', kind: 'retry', evidence: 'not_sent' },
    ]);
    fireEvent.click(screen.getByRole('button'));
    expect(await screen.findByText('当前结算状态: 无需结算')).toHaveAttribute('title', 'not_executed');
    expect(screen.getAllByRole('listitem')).toHaveLength(2);
    expect(screen.queryByText(/待对账/)).not.toBeInTheDocument();
  });

  it('keeps compact diagnostics if the full record has been cleared', async () => {
    renderRow(summary);
    fireEvent.click(screen.getByRole('button'));
    expect(await screen.findByRole('alert')).toHaveTextContent('已清理');
    expect(screen.getByText(/service_unavailable_error: Servers overloaded/)).toBeInTheDocument();
  });
});
