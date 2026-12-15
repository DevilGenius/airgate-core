import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useState, type ReactNode } from 'react';
import { isObservedToday, useAccountTableColumns } from './useAccountTableColumns';
import { AccountCapacityStore, AccountSelectionStore, type AccountTableSortDirection, type AccountUsageData } from './AccountPageSupport';
import { AccountsTableSection } from './AccountsTableSection';
import { parseAccountPoolAdjustmentPlans } from './accountPoolAdjustment';
import { ApiError } from '../../../shared/api/client';
import { queryKeys } from '../../../shared/queryKeys';
import type { AccountResp } from '../../../shared/types';

const mocks = vi.hoisted(() => ({
  groupMembers: vi.fn(),
  refreshToken: vi.fn(),
  saveGroupMembers: vi.fn(),
  toast: vi.fn(),
  update: vi.fn(),
  usageOne: vi.fn(),
}));

vi.mock('react-i18next', async (importOriginal) => ({
  ...(await importOriginal<typeof import('react-i18next')>()),
  useTranslation: () => ({
    t: (key: string, fallback?: string | Record<string, unknown>) => (
      typeof fallback === 'string' ? fallback : key
    ),
  }),
}));

vi.mock('../../../shared/ui', () => ({
  useToast: () => ({ toast: mocks.toast }),
}));

vi.mock('../../../shared/hooks/useMediaQuery', () => ({ useMediaQuery: () => false }));

vi.mock('../../../shared/api/accounts', () => ({
  accountsApi: {
    refreshToken: mocks.refreshToken,
    update: mocks.update,
    usageOne: mocks.usageOne,
  },
}));

vi.mock('../../../shared/api/routing', () => ({
  routingApi: { groupMembers: mocks.groupMembers, saveGroupMembers: mocks.saveGroupMembers },
}));

const account: AccountResp = {
  id: 1,
  name: 'oauth-account',
  email: null,
  platform: 'openai',
  type: 'oauth',
  credentials: { access_token: 'token', plan_type: 'free' },
  model_policy: {},
  state: 'active',
  max_concurrency: 4,
  current_concurrency: 0,
  rate_multiplier: 1,
  upstream_is_pool: false,
  group_ids: [],
  created_at: '',
  updated_at: '',
};

function Harness({ usageData, row = account, groupID = null, groupMap = new Map(), columnKey = 'usage_window' }: {
  usageData: AccountUsageData;
  row?: AccountResp;
  groupID?: number | null;
  groupMap?: Map<number, string>;
  columnKey?: string;
}) {
  const [sortDir, setSortDir] = useState<AccountTableSortDirection>();
  const { columns, rowMetaById } = useAccountTableColumns({
    accountPoolAdjustmentPlans: parseAccountPoolAdjustmentPlans(''),
    showAccountPoolAdjustedBaseFiveHour: false,
    capacityStore: new AccountCapacityStore(),
    groupMap,
    onClearRateLimitMarkers: vi.fn(),
    onDeleteAccount: vi.fn(),
    onEditAccount: vi.fn(),
    onRefreshToken: vi.fn(),
    onStatsAccount: vi.fn(),
    onTestAccount: vi.fn(),
    onToggleScheduling: vi.fn(),
    platformFilter: 'openai',
    platformName: (platform) => platform,
    platformsKey: 'openaiopenai',
    groupID,
    rows: [row],
    usageData,
  });
  if (columnKey === 'priority' || columnKey === 'group_pool') {
    const noop = () => {};
    const memberColumns = columns.filter(({ key }) => key === 'group_pool' || key === 'priority');
    return <AccountsTableSection columns={memberColumns} rows={[row]} rowMetaById={rowMetaById}
      expandedUsageRowIds={new Set()} selectionStore={new AccountSelectionStore()} visibleRowIds={[row.id]}
      isLoading={false} selectAllAriaLabel="Select all" selectRowAriaLabel="Select row"
      tableAriaLabel="Credentials" tableEmptyText="Empty" sortBy={sortDir ? 'priority' : undefined} sortDir={sortDir}
      onSortChange={() => setSortDir((previous) => previous === 'desc' ? 'asc' : 'desc')}
      onBulkEdit={noop} onBulkDelete={noop} onBulkTest={noop} onBulkEnable={noop} onBulkDisable={noop}
      onBulkRefresh={noop} onBulkClearRateLimitMarkers={noop} onRowSelected={noop} onVisibleRowsSelected={noop} />;
  }
  const column = columns.find((column) => column.key === columnKey);
  if (!column) throw new Error(`column ${columnKey} not found`);
  return column.render(row, rowMetaById.get(row.id));
}

function RecentUsageHarness({ row }: { row: AccountResp }) {
  const groupMap = new Map<number, string>();
  const { columns } = useAccountTableColumns({
    accountPoolAdjustmentPlans: parseAccountPoolAdjustmentPlans(''),
    showAccountPoolAdjustedBaseFiveHour: false,
    capacityStore: new AccountCapacityStore(),
    groupMap,
    onClearRateLimitMarkers: vi.fn(),
    onDeleteAccount: vi.fn(),
    onEditAccount: vi.fn(),
    onRefreshToken: vi.fn(),
    onStatsAccount: vi.fn(),
    onTestAccount: vi.fn(),
    onToggleScheduling: vi.fn(),
    platformFilter: 'openai',
    platformName: (platform) => platform,
    platformsKey: 'openaiopenai',
    groupID: null,
    rows: [row],
    usageData: { accounts: {} },
  });
  const recentUsageColumn = columns.find((column) => column.key === 'last_used_at');
  if (!recentUsageColumn) throw new Error('recent usage column not found');
  return recentUsageColumn.render(row) as ReactNode;
}

describe('inline group priority', () => {
  function setup(groupID: number | null, priority?: number) {
    const client = new QueryClient();
    const view = (id: number | null, value?: number) => (
      <QueryClientProvider client={client}>
        <Harness usageData={{ accounts: {} }} columnKey="priority" groupID={id}
          row={{ ...account, group_ids: [7, 8], group_priority: value }} />
      </QueryClientProvider>
    );
    const { rerender } = render(view(groupID, priority));
    return { client, change: (id: number | null, value?: number) => rerender(view(id, value)) };
  }

  beforeEach(() => { vi.clearAllMocks(); });

  it('only shows the pool and priority columns for a concrete group', () => {
    const { change } = setup(null);
    const headers = () => screen.queryAllByRole('columnheader', { name: /accounts\.group_(pool|priority)/ });
    expect(headers()).toHaveLength(0);
    change(7, 0);
    expect(headers()).toHaveLength(2);
    change(null);
    expect(headers()).toHaveLength(0);
    expect(screen.queryByRole('button', { name: /priority/ })).toBeNull();
  });

  it('uses the projected value, supports sorting and discards drafts on group change', () => {
    const { change } = setup(7, 0);
    const sort = screen.getByRole('button', { name: 'accounts.group_priority' });
    fireEvent.click(sort);
    expect(sort.closest('th')).toHaveAttribute('aria-sort', 'descending');
    fireEvent.click(screen.getByText('0'));
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '20' } });
    change(8, -3);
    expect(screen.queryByRole('spinbutton')).toBeNull();
    expect(screen.getByText('-3')).toBeInTheDocument();
    expect(mocks.groupMembers).not.toHaveBeenCalled();
    expect(mocks.saveGroupMembers).not.toHaveBeenCalled();
  });

  it('validates pool names and writes only the selected membership pool', async () => {
    const client = new QueryClient();
    render(<QueryClientProvider client={client}>
      <Harness usageData={{ accounts: {} }} columnKey="group_pool" groupID={7}
        row={{ ...account, group_ids: [7, 8], group_pool: 'default', group_priority: 1 }} />
    </QueryClientProvider>);
    mocks.saveGroupMembers.mockResolvedValueOnce({ snapshot_loaded: true });
    fireEvent.click(screen.getByText('default'));
    const input = screen.getByRole('textbox', { name: 'accounts.edit_group_pool' });
    for (const value of ['', '.bad', 'Bad', '*', 'too long', 'a'.repeat(65)]) {
      fireEvent.change(input, { target: { value } });
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(mocks.saveGroupMembers).not.toHaveBeenCalled();
    }
    fireEvent.change(input, { target: { value: 'upstream-2' } });
    fireEvent.blur(input);
    await waitFor(() => expect(input).not.toBeInTheDocument());
    expect(mocks.saveGroupMembers).toHaveBeenCalledExactlyOnceWith(7, [{ account_id: 1, pool: 'upstream-2' }]);
  });

  it('writes zero to the selected group only and invalidates its pages', async () => {
    const { client } = setup(7, -5);
    const key = (group_id: number) => queryKeys.accounts({ group_id, page: 2 });
    for (const id of [7, 8]) client.setQueryData(key(id), {});
    mocks.saveGroupMembers.mockResolvedValueOnce({ snapshot_loaded: true });
    fireEvent.click(screen.getByText('-5'));
    const input = screen.getByRole('spinbutton');
    for (const value of ['', '100000', '-99999.5']) {
      fireEvent.change(input, { target: { value } });
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(mocks.saveGroupMembers).not.toHaveBeenCalled();
    }
    fireEvent.change(input, { target: { value: '0' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(screen.queryByRole('spinbutton')).toBeNull());
    expect(mocks.saveGroupMembers).toHaveBeenCalledExactlyOnceWith(7, [{ account_id: 1, priority: 0 }]);
    expect(client.getQueryState(key(7))?.isInvalidated).toBe(true);
    expect(client.getQueryState(key(8))?.isInvalidated).toBe(false);
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it('keeps a failed edit for retry and cancels on Escape', async () => {
    setup(7, 50);
    mocks.saveGroupMembers.mockRejectedValueOnce(new Error('failed'));
    fireEvent.click(screen.getByText('50'));
    const input = screen.getByRole('spinbutton');
    fireEvent.change(input, { target: { value: '-5' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(mocks.toast).toHaveBeenCalledWith('error', 'failed'));
    expect(input).toHaveValue(-5);
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(screen.getByText('50')).toBeInTheDocument();
  });
});

describe('useAccountTableColumns usage refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.usageOne.mockResolvedValue({
      windows: [{ key: '5h', label: '5h', used_percent: 75, reset_after_seconds: 1800 }],
    });
  });

  it('keeps newer groups first in chips and the tooltip when refetches reorder group IDs', () => {
    const client = new QueryClient();
    const groupMap = new Map([[1, '第一组'], [2, '第二组'], [3, '第三组'], [4, '第四组']]);
    const row = { ...account, group_ids: [4, 2, 3, 1] };
    const view = (current: AccountResp) => (
      <QueryClientProvider client={client}>
        <Harness usageData={{ accounts: {} }} row={current} groupMap={groupMap} columnKey="groups" />
      </QueryClientProvider>
    );
    const { container, rerender } = render(view(row));
    const groupList = () => container.querySelector('.ag-account-group-list');
    const chips = () => Array.from(container.querySelectorAll('.ag-account-group-chip')).map((chip) => chip.textContent);
    expect(chips()).toEqual(['第四组', '第三组', '+2']);
    expect(groupList()).toHaveAttribute('title', '第四组\n第三组\n第二组\n第一组');
    for (const groupIds of [[1, 3, 2, 4], [3, 4, 1, 2]]) {
      rerender(view({ ...row, group_ids: groupIds }));
      expect(chips()).toEqual(['第四组', '第三组', '+2']);
      expect(groupList()).toHaveAttribute('title', '第四组\n第三组\n第二组\n第一组');
    }
    expect(row.group_ids).toEqual([4, 2, 3, 1]);
  });

  it('compares observed ISO timestamps in the browser local timezone', () => {
    const browserNow = new Date(2026, 7, 25, 0, 30);
    const observedToday = new Date(2026, 7, 25, 0, 30).toISOString();
    const observedYesterday = new Date(2026, 7, 24, 23, 30).toISOString();
    expect(isObservedToday(observedToday, browserNow)).toBe(true);
    expect(isObservedToday(observedYesterday, browserNow)).toBe(false);
  });

  it('refreshes usage without invoking the token refresh flow', async () => {
    const client = new QueryClient();
    const usageKey = queryKeys.accountUsage('openai', '1');
    client.setQueryData(usageKey, {
      accounts: {
        '1': { windows: [{ key: '5h', label: '5h', used_percent: 10 }] },
      },
    });

    render(
      <QueryClientProvider client={client}>
        <Harness
          usageData={{
            accounts: {
              '1': { windows: [{ key: '5h', label: '5h', used_percent: 10 }] },
            },
          }}
        />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByTitle('点击刷新用量'));

    await waitFor(() => expect(mocks.usageOne).toHaveBeenCalledWith(1, { refresh: true }));
    expect(mocks.refreshToken).not.toHaveBeenCalled();
    expect(mocks.toast).toHaveBeenCalledWith('success', '用量刷新成功');
    expect(client.getQueryData<AccountUsageData>(usageKey)?.accounts?.['1']?.windows?.[0]?.used_percent).toBe(75);
  });

  it.each([true, false])('warns on a confirmed rate limit and refreshes account state (fresh windows: %s)', async (fresh) => {
    const client = new QueryClient();
    const key = queryKeys.accountUsage('openai', '1');
    const previous = { accounts: { '1': { windows: [{ key: '5h', label: '5h', used_percent: 10 }] } } };
    client.setQueryData(key, previous);
    client.setQueryData(queryKeys.accounts(), []);
    mocks.usageOne.mockResolvedValueOnce({ rate_limited: true, ...(fresh ? { windows: [{ key: '5h', label: '5h', used_percent: 100 }] } : {}) });
    render(
      <QueryClientProvider client={client}>
        <Harness usageData={previous} />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByTitle('点击刷新用量'));
    await waitFor(() => expect(mocks.toast).toHaveBeenCalledWith('warning', '上游已限流'));
    expect(mocks.toast).toHaveBeenCalledTimes(1);
    expect(client.getQueryData<AccountUsageData>(key)?.accounts?.['1']?.windows?.[0]?.used_percent).toBe(fresh ? 100 : 10);
    expect(client.getQueryState(queryKeys.accounts())?.isInvalidated).toBe(true);
  });

  it.each([
    [409, '用量正在刷新，请稍后重试'],
    [50201, '上游服务过载，请稍后重试'],
  ] as const)('shows usage warning %s without replacing previous data', async (code, message) => {
    const client = new QueryClient();
    const key = queryKeys.accountUsage('openai', '1');
    const previous = { accounts: { '1': { windows: [{ key: '5h', label: '5h', used_percent: 10 }] } } };
    client.setQueryData(key, previous);
    mocks.usageOne.mockRejectedValueOnce(new ApiError(code, message, code === 409 ? 409 : 502));
    render(
      <QueryClientProvider client={client}>
        <Harness usageData={previous} />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByTitle('点击刷新用量'));
    await waitFor(() => expect(mocks.toast).toHaveBeenCalledWith('warning', message));
    expect(mocks.toast).toHaveBeenCalledTimes(1);
    expect(client.getQueryData(key)).toEqual(previous);
  });

  it.each([
    ['empty response', {}],
    ['today stats only', { today_stats: { requests: 7 } }],
    ['timestamp only', { updated_at: '2026-06-20T10:00:00Z', windows: [] }],
    ['error with stale data', { error: 'HTTP 503', credits: { balance: 99 } }],
    ['rejected request', new Error('用量刷新失败 (HTTP 503)')],
  ] as const)('keeps previous usage and reports failure on %s', async (_, result) => {
    const client = new QueryClient();
    const key = queryKeys.accountUsage('openai', '1');
    const previous = { accounts: { '1': { windows: [{ key: '5h', label: '5h', used_percent: 10 }] } } };
    client.setQueryData(key, previous);
    if (result instanceof Error) mocks.usageOne.mockRejectedValueOnce(result);
    else mocks.usageOne.mockResolvedValueOnce(result);
    render(
      <QueryClientProvider client={client}>
        <Harness usageData={previous} />
      </QueryClientProvider>,
    );
    const button = screen.getByTitle('点击刷新用量');
    fireEvent.click(button);
    await waitFor(() => expect(mocks.toast).toHaveBeenCalledWith('error', result instanceof Error ? result.message : '用量刷新失败'));
    expect(mocks.toast).toHaveBeenCalledTimes(1);
    expect(client.getQueryData(key)).toEqual(previous);
    expect(button.style.pointerEvents).toBe('');
  });

  it('shows daily 5h and 7d growth without the probe timestamp', () => {
    const now = new Date();
    const pad = (part: number) => String(part).padStart(2, '0');
    const today = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
    const row: AccountResp = {
      ...account,
      last_used_at: now.toISOString(),
      last_probe_at: new Date(now.getTime() - 60_000).toISOString(),
      usage_5h_growth_date: today,
      usage_5h_daily_growth: 65,
      usage_5h_observed_at: now.toISOString(),
      usage_5h_full_cost: 2000,
      usage_7d_growth_date: today,
      usage_7d_daily_growth: 16,
      usage_7d_observed_at: now.toISOString(),
      usage_7d_full_cost: 8000,
    };

    const { container } = render(
      <QueryClientProvider client={new QueryClient()}>
        <RecentUsageHarness row={row} />
      </QueryClientProvider>,
    );

    expect(screen.getByText('+65%')).toBeInTheDocument();
    expect(screen.getByText('+16%')).toBeInTheDocument();
    expect(Array.from(container.querySelectorAll('.ag-account-daily-usage-growth-item')).map((item) => item.textContent))
      .toEqual(['5h+65%/$2000', '7d+16%/$8000']);
    expect(container.querySelectorAll('.ag-account-usage-full-estimate-dollar')).toHaveLength(2);
    expect(container.querySelectorAll('time')).toHaveLength(1);
  });

  it('shows only the 7d full estimate when the account has no observed 5h window', () => {
    const now = new Date();
    const row: AccountResp = {
      ...account,
      last_used_at: now.toISOString(),
      usage_5h_full_cost: 2000,
      usage_7d_daily_growth: 16,
      usage_7d_observed_at: now.toISOString(),
      usage_7d_full_cost: 8000,
    };

    const { container } = render(
      <QueryClientProvider client={new QueryClient()}>
        <RecentUsageHarness row={row} />
      </QueryClientProvider>,
    );

    expect(screen.queryByText('5h')).not.toBeInTheDocument();
    expect(screen.getByText('7d')).toBeInTheDocument();
    expect(Array.from(container.querySelectorAll('.ag-account-daily-usage-growth-item')).map((item) => item.textContent))
      .toEqual(['7d+16%/$8000']);
    expect(container.querySelectorAll('.ag-account-usage-full-estimate-dollar')).toHaveLength(1);
  });
});
