import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useState, type ReactNode } from 'react';
import { isObservedToday, useAccountTableColumns } from './useAccountTableColumns';
import { AccountCapacityStore, AccountSelectionStore, type AccountTableSortDirection, type AccountUsageData } from './AccountPageSupport';
import { AccountsTableSection } from './AccountsTableSection';
import { useAccountPriorityColumn } from './useAccountPriorityColumn';
import { parseAccountPoolAdjustmentPlans } from './accountPoolAdjustment';
import { queryKeys } from '../../../shared/queryKeys';
import type { AccountResp } from '../../../shared/types';

const mocks = vi.hoisted(() => ({
  groupPriorities: vi.fn(),
  refreshToken: vi.fn(),
  saveGroupPriority: vi.fn(),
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
  routingApi: { groupPriorities: mocks.groupPriorities, saveGroupPriority: mocks.saveGroupPriority },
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
  priority: 0,
  max_concurrency: 4,
  scheduling_weight: 100, current_concurrency: 0,
  rate_multiplier: 1,
  upstream_is_pool: false,
  group_ids: [],
  created_at: '',
  updated_at: '',
};

function Harness({ usageData, row = account, groupMap = new Map(), columnKey = 'usage_window' }: {
  usageData: AccountUsageData;
  row?: AccountResp;
  groupMap?: Map<number, string>;
  columnKey?: string;
}) {
  const { priorityColumn } = useAccountPriorityColumn(groupMap);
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
    priorityColumn,
    rows: [row],
    usageData,
  });
  const column = columns.find((column) => column.key === columnKey);
  if (!column) throw new Error(`column ${columnKey} not found`);
  if (columnKey === 'priority') {
    const noop = () => {};
    return <AccountsTableSection columns={[column]} rows={[row]} rowMetaById={rowMetaById}
      expandedUsageRowIds={new Set()} selectionStore={new AccountSelectionStore()} visibleRowIds={[row.id]}
      isLoading={false} selectAllAriaLabel="Select all" selectRowAriaLabel="Select row"
      tableAriaLabel="Credentials" tableEmptyText="Empty" sortBy={sortDir ? 'priority' : undefined} sortDir={sortDir}
      onSortChange={() => setSortDir((previous) => previous === 'desc' ? 'asc' : 'desc')}
      onBulkEdit={noop} onBulkDelete={noop} onBulkTest={noop} onBulkEnable={noop} onBulkDisable={noop}
      onBulkRefresh={noop} onBulkClearRateLimitMarkers={noop} onRowSelected={noop} onVisibleRowsSelected={noop} />;
  }
  return column.render(row, rowMetaById.get(row.id));
}

function RecentUsageHarness({ row }: { row: AccountResp }) {
  const groupMap = new Map<number, string>();
  const { priorityColumn } = useAccountPriorityColumn(groupMap);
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
    priorityColumn,
    rows: [row],
    usageData: { accounts: {} },
  });
  const recentUsageColumn = columns.find((column) => column.key === 'last_used_at');
  if (!recentUsageColumn) throw new Error('recent usage column not found');
  return recentUsageColumn.render(row) as ReactNode;
}

describe('inline default priority', () => {
  beforeEach(() => {
    mocks.update.mockReset().mockResolvedValue(undefined);
    mocks.toast.mockClear();
  });

  function mountPriority() {
    const client = new QueryClient();
    const queryKey = queryKeys.accounts({ page: 1 });
    const row = { ...account, priority: 12, group_ids: [7, 8] };
    const page = { list: [row], total: 1, page: 1, page_size: 20 };
    client.setQueryData(queryKey, page);
    render(
      <QueryClientProvider client={client}>
        <Harness usageData={{ accounts: {} }} columnKey="priority" row={row} />
      </QueryClientProvider>,
    );
    const trigger = screen.getByRole('button', { name: 'accounts.edit_default_priority' });
    const slot = trigger.parentElement;
    fireEvent.click(within(trigger).getByText('accounts.scheduling_weight_value'));
    return { client, queryKey, page, slot, input: screen.getByRole('spinbutton') };
  }

  it('writes just the priority, including zero, and refreshes the cached value', async () => {
    const { client, queryKey, page, input, slot } = mountPriority();
    expect(input).toHaveFocus();
    expect(slot).toContainElement(input);
    expect(slot).toContainElement(screen.getByText('accounts.scheduling_weight_value'));
    expect(screen.queryByRole('button', { name: 'common.save' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'common.cancel' })).not.toBeInTheDocument();
    fireEvent.change(input, { target: { value: '0' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    fireEvent.blur(input);
    expect((await screen.findByRole('button', { name: 'accounts.edit_default_priority' })).parentElement).toBe(slot);
    expect(mocks.update).toHaveBeenCalledExactlyOnceWith(1, { priority: 0 });
    expect(client.getQueryData(queryKey)).toEqual({ ...page, list: [{ ...page.list[0], priority: 0 }] });
  });

  it('blocks invalid values and cancels on Escape without updating', () => {
    const { input } = mountPriority();
    for (const value of ['', '1.5', '100000']) {
      fireEvent.change(input, { target: { value } });
      expect(input).toHaveAttribute('aria-invalid', 'true');
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(input).toBeInTheDocument();
    }
    fireEvent.change(input, { target: { value: '-5' } });
    expect(input).toHaveAttribute('aria-invalid', 'false');
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(screen.getByRole('button', { name: 'accounts.edit_default_priority' })).toHaveFocus();
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it('retains the draft for retry without changing the cached value on failure', async () => {
    mocks.update.mockRejectedValueOnce(new Error('Update failed'));
    const { client, queryKey, page, input } = mountPriority();
    fireEvent.change(input, { target: { value: '-5' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(input).toHaveAttribute('aria-busy', 'false'));
    expect(mocks.toast).toHaveBeenCalledWith('error', 'Update failed');
    expect(input).toHaveValue(-5);
    expect(client.getQueryData(queryKey)).toEqual(page);
  });
});

describe('inline group priority', () => {
  const groups = new Map([[7, 'Production'], [8, 'Staging'], [9, 'Other']]);

  beforeEach(() => {
    mocks.update.mockReset();
    mocks.groupPriorities.mockReset();
    mocks.saveGroupPriority.mockReset();
    mocks.toast.mockClear();
  });

  function mountPriorityScope() {
    const user = userEvent.setup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const row = { ...account, priority: 12, group_ids: [7, 8] };
    render(
      <QueryClientProvider client={client}>
        <Harness usageData={{ accounts: {} }} columnKey="priority" row={row} groupMap={groups} />
      </QueryClientProvider>,
    );
    const scope = screen.getByRole('button', { name: /accounts.priority_scope/ });
    const selectScope = async (name: string) => {
      await user.click(scope);
      await user.click(await screen.findByRole('menuitemradio', { name }));
    };
    return { scope, selectScope };
  }

  it('switches scopes without carrying drafts or enabling edits for nonmembers', async () => {
    mocks.groupPriorities.mockImplementation(async (id: number) => ({
      items: id === 9 ? [] : [{ id: 1, override: id === 7 ? 0 : null }],
    }));
    const { scope, selectScope } = mountPriorityScope();
    expect(scope).toHaveTextContent('accounts.default_priority');
    expect(mocks.groupPriorities).not.toHaveBeenCalled();
    await selectScope('Production');
    expect(scope).toHaveTextContent('Production');
    const sort = screen.getByRole('button', { name: 'accounts.group_priority' });
    fireEvent.click(sort);
    expect(sort.closest('th')).toHaveAttribute('aria-sort', 'descending');
    const override = await screen.findByRole('button', { name: 'accounts.edit_group_priority' });
    expect(within(override).getByText('0')).toBeInTheDocument();
    fireEvent.click(override);
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '-9' } });
    fireEvent.keyDown(screen.getByRole('spinbutton'), { key: 'Escape' });

    await selectScope('Staging');
    const stagingSort = screen.getByRole('button', { name: 'accounts.group_priority' });
    fireEvent.click(stagingSort);
    expect(stagingSort.closest('th')).toHaveAttribute('aria-sort', 'ascending');
    expect(await screen.findByText('accounts.priority_inherited')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'accounts.edit_group_priority' })).toHaveTextContent(/12/);
    expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument();
    expect(mocks.saveGroupPriority).not.toHaveBeenCalled();

    await selectScope('Other');
    expect(await screen.findByTitle('accounts.priority_not_in_group')).toHaveTextContent('—');
    expect(screen.queryByRole('button', { name: 'accounts.edit_group_priority' })).not.toBeInTheDocument();
    await selectScope('accounts.default_priority');
    const defaultPriority = screen.getByRole('button', { name: 'accounts.edit_default_priority' });
    expect(within(defaultPriority).getByText('12')).toBeInTheDocument();
  });

  it('saves only the selected group override and clears it back to inheritance', async () => {
    let override: number | null = null;
    mocks.groupPriorities.mockImplementation(async () => ({ items: [{ id: 1, override }] }));
    mocks.saveGroupPriority.mockImplementation(async (_groupID, _accountID, priority: number | null) => {
      override = priority;
      return { snapshot_loaded: true };
    });
    const { selectScope } = mountPriorityScope();
    await selectScope('Production');
    fireEvent.click(await screen.findByRole('button', { name: 'accounts.edit_group_priority' }));
    expect(screen.getByRole('spinbutton')).toHaveValue(null);
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '-5' } });
    fireEvent.blur(screen.getByRole('spinbutton'));

    const saved = await screen.findByRole('button', { name: 'accounts.edit_group_priority' });
    expect(within(saved).getByText('-5')).toBeInTheDocument();
    expect(mocks.saveGroupPriority).toHaveBeenNthCalledWith(1, 7, 1, -5);
    fireEvent.click(saved);
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '' } });
    fireEvent.keyDown(screen.getByRole('spinbutton'), { key: 'Enter' });
    expect(await screen.findByText('accounts.priority_inherited')).toBeInTheDocument();
    expect(mocks.saveGroupPriority).toHaveBeenNthCalledWith(2, 7, 1, null);
    expect(mocks.update).not.toHaveBeenCalled();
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
