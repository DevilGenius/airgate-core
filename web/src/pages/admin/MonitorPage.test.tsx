import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import '../../i18n';
import { monitorApi } from '../../shared/api/monitor';
import MonitorPage from './MonitorPage';

vi.mock('../../shared/api/adminEvents', () => ({ subscribeAdminEvents: () => () => {} }));
vi.mock('../../shared/api/monitor', () => ({
  monitorApi: {
    runtime: vi.fn().mockResolvedValue({}),
    runtimeFeatures: vi.fn().mockResolvedValue({ text_hash_enabled: true, image_hash_enabled: true, request_trace_enabled: false }),
    updateRuntimeFeatures: vi.fn().mockResolvedValue({ text_hash_enabled: true, image_hash_enabled: true, request_trace_enabled: true }),
    summary: vi.fn().mockResolvedValue({ active_total: 1, checks_active: 1, service_active: 0 }),
    requestSummary: vi.fn().mockResolvedValue({
      requests: 1, attempts: 2, events: 1, succeeded: 0, completed: 0, failed: 1,
      rejected: 0, canceled: 0, retries: 1, repairs: 0, blocked: 0,
    }),
    requestList: vi.fn().mockResolvedValue({
      list: [{
        id: 11,
        type: 'failed',
        severity: 'warning',
        source: 'http',
        hash: 'h-req',
        title: 'Request failed',
        message: 'no eligible upstream',
        request_id: 'REQ-11',
        api_key_id: 19,
        api_key_name_snapshot: 'Admin-Codex',
        group_id: 18,
        method: 'POST',
        endpoint: '/v1/chat/completions',
        model: 'gpt-6.2-sol',
        http_status: 503,
        duration_ms: 14,
        started_at: '2026-12-15T23:58:41Z',
        finished_at: '2026-12-15T23:58:41Z',
        created_at: '2026-12-15T23:58:41Z',
        expires_at: '2026-12-22T23:58:41Z',
        events: [{ kind: 'no_available_upstream', at: '2026-12-15T23:58:41Z' }],
        detail: { group_name: 'Max', steps: [] },
      }],
      has_more: false,
    }),
    list: vi.fn().mockResolvedValue({
      list: [{
        id: 33,
        occurrences: 4,
        type: 'upstream_account_error',
        severity: 'error',
        status: 'active',
        recovery_mode: 'manual',
        source: 'account_checker',
        subject_type: 'account',
        subject_id: '8684',
        hash: 'h-inc',
        title: 'Account usage_probe failed',
        message: 'HTTP 401: Provided authentication token is expired.',
        account_id: 8684,
        account_name_snapshot: '1126-Plus-1',
        platform: 'openai',
        error_code: 'usage_probe_authentication',
        created_at: '2026-12-16T00:42:15Z',
        updated_at: '2026-12-16T01:02:18Z',
        expires_at: '2026-12-23T01:02:18Z',
      }],
      has_more: false,
    }),
    resolve: vi.fn().mockResolvedValue(undefined),
    clearEvents: vi.fn().mockResolvedValue({ deleted: 2 }),
    clearRequests: vi.fn().mockResolvedValue({ deleted: 3 }),
    clearRequestTraces: vi.fn().mockResolvedValue({ deleted: 5 }),
  },
}));

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
});

it('shows both requests and incidents in one unified table and supports the V6 search selector', async () => {
  const client = new QueryClient();
  const { container } = render(<QueryClientProvider client={client}><MonitorPage /></QueryClientProvider>);

  const input = screen.getByRole('searchbox');
  expect(container.querySelectorAll('.ag-page-toolbar-filters input')).toHaveLength(1);
  expect(container.querySelector('.input-group.mc-query-group')).toBeInTheDocument();
  expect(screen.getByRole('table', { name: '统一监控记录' })).toBeInTheDocument();

  const requests = { compact: true, limit: 20 };
  await waitFor(() => {
    expect(monitorApi.requestList).toHaveBeenCalledWith(requests, expect.anything());
    expect(monitorApi.list).toHaveBeenCalledWith({ limit: 20 }, expect.anything());
  });

  // Both the newer incident row and the request row are rendered together in the unified table.
  expect(await screen.findByText('Account usage_probe failed')).toBeInTheDocument();
  expect(screen.getByText('gpt-6.2-sol')).toBeInTheDocument();
  const rows = container.querySelectorAll('tbody tr');
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveAttribute('data-source', 'checks');
  expect(rows[1]).toHaveAttribute('data-source', 'requests');

  // Focus opens the V6 suggestion popover; clicking conditions creates chips and filters server-side.
  fireEvent.focus(input);
  expect(screen.getByText('添加筛选条件')).toBeInTheDocument();
  expect(screen.queryByText('示例')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: '后台巡检' }));
  fireEvent.click(screen.getByRole('button', { name: '未恢复' }));
  await waitFor(() => expect(monitorApi.list).toHaveBeenCalledWith(
    { limit: 20, source: 'account_checker token_refresh', status: 'active' },
    expect.anything(),
  ));

  // Clear button resets all chips and restores the unified view.
  fireEvent.click(screen.getByRole('button', { name: '清空筛选' }));
  fireEvent.change(input, { target: { value: '重试 503' } });
  await waitFor(() => expect(monitorApi.requestList).toHaveBeenCalledWith(
    { ...requests, retried: true, http_status: '503' },
    expect.anything(),
  ));

  // Clicking an incident row opens the detail modal with resolve action.
  fireEvent.click(screen.getByRole('button', { name: '清空筛选' }));
  fireEvent.click(await screen.findByText('usage_probe_authentication'));
  fireEvent.click(await screen.findByRole('button', { name: '标记恢复' }));
  await waitFor(() => expect(monitorApi.resolve).toHaveBeenCalledWith(33, expect.anything()));
});

it('groups the three runtime switches and three clear actions into dropdown menus', async () => {
  const client = new QueryClient();
  render(<QueryClientProvider client={client}><MonitorPage /></QueryClientProvider>);

  const toggleButton = screen.getByRole('button', { name: '监控开关' });
  expect(toggleButton).toHaveTextContent('监控开关');
  expect(toggleButton).toHaveTextContent('2/3');

  fireEvent.pointerDown(toggleButton, { button: 0 });
  const traceItem = screen.getByRole('menuitemcheckbox', { name: 'Trace', hidden: true });
  await waitFor(() => expect(traceItem).not.toBeDisabled());
  expect(screen.getByRole('menuitemcheckbox', { name: '文本 Hash', hidden: true })).toHaveAttribute('aria-checked', 'true');
  expect(screen.getByRole('menuitemcheckbox', { name: '图片 Hash', hidden: true })).toHaveAttribute('aria-checked', 'true');
  expect(traceItem).toHaveAttribute('aria-checked', 'false');

  fireEvent.click(traceItem);
  await waitFor(() => expect(monitorApi.updateRuntimeFeatures).toHaveBeenCalledWith({ request_trace_enabled: true }, expect.anything()));

  const clearButton = screen.getByRole('button', { name: '清理数据' });
  expect(clearButton).toHaveTextContent('清理数据');
  expect(clearButton.querySelector('svg')).toBeInTheDocument();

  const confirmSpy = vi.spyOn(window, 'confirm');

  // 1. Clear monitor_request_traces
  fireEvent.pointerDown(clearButton, { button: 0 });
  expect(screen.getByRole('menuitem', { name: '请求记录', hidden: true })).toBeInTheDocument();
  expect(screen.getByRole('menuitem', { name: '系统事件', hidden: true })).toBeInTheDocument();
  fireEvent.click(screen.getByRole('menuitem', { name: 'Trace 数据', hidden: true }));
  expect(confirmSpy).not.toHaveBeenCalled();
  let dialog = await screen.findByRole('alertdialog');
  expect(dialog).toHaveTextContent('清空 Trace 数据');
  fireEvent.click(screen.getByRole('button', { name: '确认' }));
  await waitFor(() => expect(monitorApi.clearRequestTraces).toHaveBeenCalledOnce());

  // 2. Clear monitor_events
  fireEvent.pointerDown(clearButton, { button: 0 });
  fireEvent.click(screen.getByRole('menuitem', { name: '系统事件', hidden: true }));
  dialog = await screen.findByRole('alertdialog');
  expect(dialog).toHaveTextContent('清空系统事件（巡检与调度器）');
  fireEvent.click(screen.getByRole('button', { name: '确认' }));
  await waitFor(() => expect(monitorApi.clearEvents).toHaveBeenCalledOnce());

  // 3. Clear monitor_request_events
  fireEvent.pointerDown(clearButton, { button: 0 });
  fireEvent.click(screen.getByRole('menuitem', { name: '请求记录', hidden: true }));
  dialog = await screen.findByRole('alertdialog');
  expect(dialog).toHaveTextContent('清空请求监控与 Trace');
  fireEvent.click(screen.getByRole('button', { name: '确认' }));
  await waitFor(() => expect(monitorApi.clearRequests).toHaveBeenCalledOnce());

  confirmSpy.mockRestore();
});

it('persists selected search chips across remounts', async () => {
  const client1 = new QueryClient();
  const { unmount } = render(<QueryClientProvider client={client1}><MonitorPage /></QueryClientProvider>);

  const input = screen.getByRole('searchbox');
  fireEvent.focus(input);
  fireEvent.click(screen.getByRole('button', { name: '后台巡检' }));
  fireEvent.click(screen.getByRole('button', { name: '未恢复' }));
  await waitFor(() => expect(monitorApi.list).toHaveBeenCalledWith(
    { limit: 20, source: 'account_checker token_refresh', status: 'active' },
    expect.anything(),
  ));
  unmount();

  vi.clearAllMocks();
  const client2 = new QueryClient();
  render(<QueryClientProvider client={client2}><MonitorPage /></QueryClientProvider>);
  await waitFor(() => expect(monitorApi.list).toHaveBeenCalledWith(
    { limit: 20, source: 'account_checker token_refresh', status: 'active' },
    expect.anything(),
  ));
});
