import { act, cleanup, render, renderHook, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { STORAGE_KEYS } from '../../../shared/storageKeys';
import { accountsApi } from '../../../shared/api/accounts';
import { routingApi } from '../../../shared/api/routing';
import { AccountGroupFilter } from './AccountGroupFilter';
import { MonitorMultiFilterSelect as MultiFilterSelect } from '../monitor/MonitorFilterSelect';
import { accountFiltersToQuery, normalizeAccountFilters } from './accountFilters';
import { useAccountFilters } from './useAccountFilters';
import { AccountFilterIcons } from './AccountFilterIcons';
import { NO_ACCOUNT_FILTER } from './accountFilterConstants';

const api = vi.hoisted(() => ({ get: vi.fn(async () => ({ list: [], total: 0 })) }));
vi.mock('../../../shared/api/client', () => ({ get: api.get, post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() }));
const storageKey = STORAGE_KEYS.ui.adminAccountsFilters;
beforeEach(() => { window.history.replaceState(null, '', '/admin/accounts'); api.get.mockClear(); });
afterEach(() => { cleanup(); window.localStorage.clear(); window.history.replaceState(null, '', '/'); vi.restoreAllMocks(); });

it('selects one group in AccountGroupFilter and multiple pools in MultiFilterSelect, clearing them on group changes', async () => {
  const user = userEvent.setup();
  const load = vi.spyOn(routingApi, 'pools').mockImplementation(async (groupID) => ({
    items: (groupID === 1 ? ['alpha', 'beta', 'alpha'] : ['other']).map((pool) => ({ pool, platform: 'test', type: 'apikey' })),
  }));
  function Harness() {
    const { filters, updateFilters } = useAccountFilters();
    const groupID = typeof filters.group === 'number' ? filters.group : undefined;
    const { data } = useQuery({
      queryKey: ['account-pools', groupID],
      queryFn: () => routingApi.pools(groupID),
      enabled: groupID !== undefined,
    });
    const poolOptions = groupID !== undefined
      ? [...new Set((data?.items ?? []).map((item) => item.pool))].sort().map((pool) => ({ id: pool, label: pool }))
      : [];
    return (
      <>
        <AccountGroupFilter
          group={filters.group}
          onChange={(group) => updateFilters({ group })}
          options={[{ key: 'all', label: 'All' }, { key: '1', label: 'First' }, { key: '2', label: 'Second' }, { key: 'ungrouped', label: 'None' }]}
        />
        <MultiFilterSelect
          allLabel="All Filters"
          ariaLabel="Combined Filters"
          label="Filters"
          groups={[
            ...(groupID !== undefined ? [{ id: 'pool', label: 'Pool', options: poolOptions, selectedValues: filters.pools }] : []),
            { id: 'state', label: 'Status', options: [{ id: 'active', label: 'Active' }], selectedValues: filters.states },
          ]}
          onClear={() => updateFilters({ pools: [], states: [] })}
          onToggle={(key, value) => updateFilters((cur) => {
            const toggle = (items: string[], item: string) => items.includes(item) ? items.filter((v) => v !== item) : [...items, item];
            return key === 'pool' ? { pools: toggle(cur.pools, value) } : { states: toggle(cur.states, value) };
          })}
        />
      </>
    );
  }
  const client = new QueryClient();
  render(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);

  const openMenu = async (label: string) => {
    await user.click(screen.getByRole('button', { name: label }));
    for (const menu of screen.getAllByRole('menu', { hidden: true })) {
      menu.parentElement?.removeAttribute('popover');
    }
  };

  // Before choosing a concrete group, Pool section is hidden in Combined Filters.
  await openMenu('Combined Filters');
  expect(load).not.toHaveBeenCalled();
  expect(screen.queryByRole('group', { name: 'Pool' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Combined Filters' }));

  // Selecting group 1 closes group menu cleanly and enables Pool section in Combined Filters.
  await openMenu('accounts.group');
  await user.click(screen.getByRole('menuitemradio', { name: 'First' }));
  await openMenu('Combined Filters');
  await user.click(await screen.findByRole('menuitemcheckbox', { name: 'alpha' }));
  await user.click(screen.getByRole('menuitemcheckbox', { name: 'beta' }));
  const query = () => accountFiltersToQuery(JSON.parse(window.localStorage.getItem(storageKey)!));
  expect(query()).toMatchObject({ group_id: 1, pool: 'alpha,beta' });
  await user.click(screen.getByRole('button', { name: 'Combined Filters' }));

  // Switching to group 2 clears group 1 pools and loads group 2 pools.
  await openMenu('accounts.group');
  await user.click(screen.getByRole('menuitemradio', { name: 'Second' }));
  expect(query()).toMatchObject({ group_id: 2, pool: undefined });
  await openMenu('Combined Filters');
  expect(screen.queryByRole('menuitemcheckbox', { name: 'alpha' })).toBeNull();
  await user.click(await screen.findByRole('menuitemcheckbox', { name: 'other' }));
  expect(query().pool).toBe('other');
  await user.click(screen.getByRole('button', { name: 'Combined Filters' }));

  // Selecting ungrouped clears group and pool and hides Pool section.
  await openMenu('accounts.group');
  await user.click(screen.getByRole('menuitemradio', { name: 'None' }));
  expect(query()).toMatchObject({ ungrouped: true, group_id: undefined, pool: undefined });
  expect(load.mock.calls).toEqual([[1], [2]]);
});

it('persists all structured filter dimensions and restores them without a URL', () => {
  const expected = normalizeAccountFilters({ keyword: 'alice', platforms: ['kiro', 'openai'], accountTypes: ['apikey'],
    plans: [{ platform: 'openai', key: 'plus' }], group: 2,
    pools: ['main', 'api-2'], states: ['disabled', 'working'], proxyIds: [8, 3], prioritySort: 'asc' });
  const first = renderHook(useAccountFilters);
  act(() => first.result.current.updateFilters(expected));
  expect(JSON.parse(window.localStorage.getItem(storageKey)!)).toEqual(expected);
  expect(window.location.pathname + window.location.search + window.location.hash).toBe('/admin/accounts');
  first.unmount();
  window.history.replaceState(null, '', '/admin/accounts');
  const second = renderHook(useAccountFilters);
  expect(second.result.current.filters).toEqual(expected);
});

it('atomically merges rapid independent changes and persists explicit clearing', () => {
  const { result, unmount } = renderHook(useAccountFilters);
  act(() => {
    result.current.updateFilters({ accountTypes: ['oauth'] });
    result.current.updateFilters({ platforms: ['openai'], group: 2 });
    result.current.updateFilters({ plans: [{ platform: 'openai', key: 'plus' }] });
  });
  expect(result.current.filters).toMatchObject({ accountTypes: ['oauth'], platforms: ['openai'], group: 2, plans: [{ platform: 'openai', key: 'plus' }] });
  act(() => result.current.updateFilters({ accountTypes: [NO_ACCOUNT_FILTER], platforms: [NO_ACCOUNT_FILTER], plans: [], group: null, states: [], proxyIds: [] }));
  unmount();
  window.history.replaceState(null, '', '/admin/accounts');
  const restored = renderHook(useAccountFilters);
  expect(restored.result.current.filters).toMatchObject({ accountTypes: [NO_ACCOUNT_FILTER], plans: [], group: null, platforms: [NO_ACCOUNT_FILTER] });
  expect(accountFiltersToQuery(restored.result.current.filters)).toMatchObject({ account_type: NO_ACCOUNT_FILTER, platform: NO_ACCOUNT_FILTER });
});

it('ignores URL filters and per-field storage', () => {
  window.localStorage.setItem(`${storageKey}:type`, 'oauth_plan:openai:plus,apikey');
  window.localStorage.setItem(`${storageKey}:group`, '3,__ungrouped__');
  window.history.replaceState(null, '', '/admin/accounts?q=alice&platform=openai&state=active&proxy=7');
  const { result } = renderHook(useAccountFilters);
  expect(result.current.filters).toEqual(normalizeAccountFilters({}));
});

it('keeps local filters unchanged by browser history', () => {
  const { result } = renderHook(useAccountFilters);
  act(() => result.current.updateFilters({ keyword: 'local' }));
  const saved = normalizeAccountFilters({ accountTypes: ['apikey'], platforms: ['kiro'], proxyIds: [3] });
  act(() => {
    window.history.replaceState(null, '', `/admin/accounts?filters=${encodeURIComponent(JSON.stringify(saved))}`);
    window.dispatchEvent(new PopStateEvent('popstate'));
  });
  const expected = normalizeAccountFilters({ keyword: 'local' });
  expect(result.current.filters).toEqual(expected);
  expect(JSON.parse(window.localStorage.getItem(storageKey)!)).toEqual(expected);
});

it('keeps filters operational if browser storage is unavailable', () => {
  vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked'); });
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked'); });
  const { result } = renderHook(useAccountFilters);
  act(() => result.current.updateFilters({ accountTypes: ['oauth'] }));
  expect(accountFiltersToQuery(result.current.filters)).toMatchObject({ account_type: 'oauth', auth_type: undefined });
});

it('issues new list requests for OAuth, API Key, both, and clearing the actual icon controls', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  function Harness() {
    const { filters, updateFilters } = useAccountFilters();
    const query = accountFiltersToQuery(filters);
    useQuery({ queryKey: ['accounts', query], queryFn: () => accountsApi.list({ page: 1, page_size: 20, ...query }) });
    return <AccountFilterIcons platforms={[{ key: 'openai', label: 'OpenAI' }]} selectedPlatforms={filters.platforms}
      selectedTypes={filters.accountTypes} platformLabel="平台" typeLabel="账号类型"
      onPlatformsChange={(platforms) => updateFilters({ platforms })} onTypesChange={(accountTypes) => updateFilters({ accountTypes })} />;
  }
  const user = userEvent.setup();
  render(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  await waitFor(() => expect(api.get).toHaveBeenCalledTimes(1));
  expect(screen.getAllByRole('button', { pressed: true })).toHaveLength(3);
  for (const [name, expected] of [['OAuth', 'apikey'], ['API Key', NO_ACCOUNT_FILTER], ['OAuth', 'oauth'], ['API Key', undefined]] as const) {
    const calls = api.get.mock.calls.length;
    await user.click(screen.getByRole('button', { name }));
    await waitFor(() => expect(api.get.mock.calls.length).toBeGreaterThan(calls));
    expect(api.get).toHaveBeenLastCalledWith('/api/v1/admin/accounts', expect.objectContaining({ account_type: expected, auth_type: undefined }));
  }
  expect(screen.getAllByRole('button', { pressed: true })).toHaveLength(3);
  expect(JSON.parse(window.localStorage.getItem(storageKey)!).accountTypes).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'OpenAI' }));
  await waitFor(() => expect(api.get).toHaveBeenLastCalledWith('/api/v1/admin/accounts', expect.objectContaining({ platform: NO_ACCOUNT_FILTER })));
  expect(screen.getByRole('button', { name: 'OpenAI' })).toHaveAttribute('aria-pressed', 'false');
  await user.click(screen.getByRole('button', { name: 'OpenAI' }));
  await waitFor(() => expect(api.get).toHaveBeenLastCalledWith('/api/v1/admin/accounts', expect.objectContaining({ platform: undefined })));
  client.clear();
});
