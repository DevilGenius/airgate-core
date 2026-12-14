import { beforeEach, describe, expect, it, vi } from 'vitest';
import { accountsApi } from './accounts';
import { apikeysApi } from './apikeys';
import { authApi } from './auth';
import { groupsApi } from './groups';
import { routingApi } from './routing';
import { del, get, patch, post, put, upload } from './client';

vi.mock('./client', () => ({
  del: vi.fn(),
  get: vi.fn(),
  patch: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  upload: vi.fn(),
}));

it('loads group choices past the first API page', async () => {
  vi.clearAllMocks();
  const first = Array.from({ length: 100 }, (_, index) => ({ id: index + 1 }));
  vi.mocked(get).mockResolvedValueOnce({ list: first, total: 101, page_size: 100 })
    .mockResolvedValueOnce({ list: [{ id: 101 }], total: 101, page_size: 100 });
  await expect(groupsApi.listAll()).resolves.toEqual([...first, { id: 101 }]);
  expect(get).toHaveBeenNthCalledWith(1, '/api/v1/admin/groups', { page: 1, page_size: 100 });
  expect(get).toHaveBeenNthCalledWith(2, '/api/v1/admin/groups', { page: 2, page_size: 100 });
});

it('creates a named draft with its entire catalog in one request', () => {
  vi.clearAllMocks();
  const payload = { bundle_id: 9, models: [], requests: [], contracts: [] };
  routingApi.create(9, 'Copy', payload);
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/v1/admin/routing/drafts', {
    base_bundle_id: 9, title: 'Copy', payload: { ...payload, bundle_id: 0 },
  });
  expect(put).not.toHaveBeenCalled();
});

it('keeps draft edit versions separate from published revision checks', () => {
  vi.clearAllMocks();
  const payload = { bundle_id: 0, models: [], requests: [], contracts: [] };
  const draft = { id: 8, state: 'draft', title: 'Test', draft_version: 5, revision: 0 };
  routingApi.save(draft, payload);
  routingApi.publish(draft, 'op');
  routingApi.replace({ id: 8, state: 'published', title: 'Test', revision: 1 }, payload);
  expect(put).toHaveBeenNthCalledWith(1, '/api/v1/admin/routing/drafts/8', { draft_version: 5, title: 'Test', payload });
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/v1/admin/routing/drafts/8/publish', { draft_version: 5, operation_id: 'op' });
  expect(put).toHaveBeenNthCalledWith(2, '/api/v1/admin/routing/bundles/8', { revision: 1, title: 'Test', payload });
});

it('updates only the specified group member attributes', () => {
  vi.clearAllMocks();
  routingApi.groupMembers(7);
  routingApi.saveGroupMembers(7, [{ account_id: 1, priority: 0, pool: 'api-1' }]);
  expect(get).toHaveBeenCalledExactlyOnceWith('/api/v1/admin/routing/groups/7/members');
  expect(put).toHaveBeenCalledExactlyOnceWith('/api/v1/admin/routing/groups/7/members', {
    changes: [{ account_id: 1, priority: 0, pool: 'api-1' }],
  });
});

it('sends a single priority command for the selected group in selection order', () => {
  vi.clearAllMocks();
  const sequence = { initial: 1000, step: -1, group_size: 5 };
  routingApi.applyMemberPriorities(7, [12, 5], { priority_sequence: sequence });
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/v1/admin/routing/groups/7/members/priority', {
    account_ids: [12, 5], priority_sequence: sequence,
  });
});

describe('authApi', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('maps auth methods to backend endpoints', () => {
    authApi.login({ email: 'a@example.com', password: 'pw' });
    authApi.loginByAPIKey({ key: 'sk-test' });
    authApi.register({ email: 'b@example.com', password: 'secret', username: 'bee' });
    authApi.refresh();
    authApi.sendVerifyCode('c@example.com');
    authApi.verifyCode('c@example.com', '123456');

    expect(post).toHaveBeenNthCalledWith(1, '/api/v1/auth/login', { email: 'a@example.com', password: 'pw' });
    expect(post).toHaveBeenNthCalledWith(2, '/api/v1/auth/login-apikey', { key: 'sk-test' });
    expect(post).toHaveBeenNthCalledWith(3, '/api/v1/auth/register', { email: 'b@example.com', password: 'secret', username: 'bee' });
    expect(post).toHaveBeenNthCalledWith(4, '/api/v1/auth/refresh');
    expect(post).toHaveBeenNthCalledWith(5, '/api/v1/auth/send-verify-code', { email: 'c@example.com' });
    expect(post).toHaveBeenNthCalledWith(6, '/api/v1/auth/verify-code', { email: 'c@example.com', code: '123456' });
  });
});

describe('apikeysApi', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('maps user and admin API key operations', () => {
    const signal = new AbortController().signal;
    apikeysApi.list({ page: 1, page_size: 20, include_usage: true }, { signal });
    apikeysApi.create({ group_id: 3, name: 'key', quota_usd: 10 });
    apikeysApi.update(4, { name: 'renamed' });
    apikeysApi.delete(5);
    apikeysApi.reveal(6);
    apikeysApi.adminList({ page: 2, page_size: 50, search_scope: 'api_key' }, { signal });
    apikeysApi.adminUpdate(7, { status: 'disabled' });
    apikeysApi.adminResetUsage(8);

    expect(get).toHaveBeenNthCalledWith(1, '/api/v1/api-keys', { page: 1, page_size: 20, include_usage: true }, { signal });
    expect(post).toHaveBeenNthCalledWith(1, '/api/v1/api-keys', { group_id: 3, name: 'key', quota_usd: 10 });
    expect(put).toHaveBeenNthCalledWith(1, '/api/v1/api-keys/4', { name: 'renamed' });
    expect(del).toHaveBeenNthCalledWith(1, '/api/v1/api-keys/5');
    expect(get).toHaveBeenNthCalledWith(2, '/api/v1/api-keys/6/reveal');
    expect(get).toHaveBeenNthCalledWith(3, '/api/v1/admin/api-keys', { page: 2, page_size: 50, search_scope: 'api_key' }, { signal });
    expect(put).toHaveBeenNthCalledWith(2, '/api/v1/admin/api-keys/7', { status: 'disabled' });
    expect(post).toHaveBeenNthCalledWith(2, '/api/v1/admin/api-keys/8/reset-usage');
  });
});

describe('accountsApi', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('keeps compatible automatic imports separate from ordinary file import', () => {
    accountsApi.importCompatible('openai', 'refresh_token', [{ name: 'tokens.txt', content: 'rt-input' }]);
    expect(upload).toHaveBeenCalledWith('/api/v1/admin/accounts/import/compat', expect.any(FormData));
    const form = vi.mocked(upload).mock.calls[0]![1];
    expect(form.get('platform')).toBe('openai');
    expect(form.get('format')).toBe('refresh_token');
    expect((form.get('files') as File).name).toBe('tokens.txt');
    expect(post).not.toHaveBeenCalled();
  });

  it('maps account list, export, mutation and runtime endpoints', () => {
    accountsApi.list({ page: 1, page_size: 10, platform: 'openai', group_id: 7, sort_by: 'priority', sort_dir: 'desc' });
    accountsApi.export({ ids: [3, 4], keyword: 'prod', platform: 'claude' });
    accountsApi.import([{ credentials: { api_key: 'sk' }, max_concurrency: 10, name: 'one', platform: 'openai' }]);
    accountsApi.create({ credentials: {}, name: 'new', platform: 'openai' });
    accountsApi.update(2, { name: 'updated' });
    accountsApi.delete(3);
    accountsApi.toggleScheduling(4);
    accountsApi.clearFamilyCooldowns(5);
    accountsApi.bulkClearFamilyCooldowns([6, 7]);
    const modelSignal = new AbortController().signal;
    accountsApi.models(8, modelSignal);
    accountsApi.usage('openai', [9, 10], { refresh: true });
    accountsApi.capacity([11, 12]);
    accountsApi.usageOne(13, { refresh: true, signal: new AbortController().signal });
    accountsApi.credentialsSchema('claude');
    accountsApi.refreshToken(14);
    accountsApi.bulkUpdate({ account_ids: [15], max_concurrency: 20 });
    accountsApi.bulkDelete([16]);
    accountsApi.stats(17, { end_date: '2026-06-20', start_date: '2026-06-01' });

    expect(get).toHaveBeenNthCalledWith(1, '/api/v1/admin/accounts', { page: 1, page_size: 10, platform: 'openai', group_id: 7, sort_by: 'priority', sort_dir: 'desc' });
    expect(get).toHaveBeenNthCalledWith(2, '/api/v1/admin/accounts/export', { ids: '3,4', keyword: 'prod', platform: 'claude' });
    expect(post).toHaveBeenNthCalledWith(1, '/api/v1/admin/accounts/import', { version: 2, accounts: [{ credentials: { api_key: 'sk' }, max_concurrency: 10, name: 'one', platform: 'openai' }] });
    expect(post).toHaveBeenNthCalledWith(2, '/api/v1/admin/accounts', { credentials: {}, name: 'new', platform: 'openai' });
    expect(put).toHaveBeenNthCalledWith(1, '/api/v1/admin/accounts/2', { name: 'updated' });
    expect(del).toHaveBeenNthCalledWith(1, '/api/v1/admin/accounts/3');
    expect(patch).toHaveBeenNthCalledWith(1, '/api/v1/admin/accounts/4/toggle');
    expect(del).toHaveBeenNthCalledWith(2, '/api/v1/admin/accounts/5/family-cooldowns');
    expect(post).toHaveBeenNthCalledWith(3, '/api/v1/admin/accounts/bulk-clear-family-cooldowns', { account_ids: [6, 7] });
    expect(get).toHaveBeenNthCalledWith(3, '/api/v1/admin/accounts/8/models', undefined, { signal: modelSignal });
    expect(get).toHaveBeenNthCalledWith(4, '/api/v1/admin/accounts/usage', { ids: '9,10', platform: 'openai', refresh: 'true' });
    expect(get).toHaveBeenNthCalledWith(5, '/api/v1/admin/accounts/capacity', { ids: '11,12' });
    expect(get).toHaveBeenNthCalledWith(6, '/api/v1/admin/accounts/13/usage', { refresh: 'true' }, expect.any(Object));
    expect(get).toHaveBeenNthCalledWith(7, '/api/v1/admin/accounts/credentials-schema/claude');
    expect(post).toHaveBeenNthCalledWith(4, '/api/v1/admin/accounts/14/refresh-token');
    expect(post).toHaveBeenNthCalledWith(5, '/api/v1/admin/accounts/bulk-update', { account_ids: [15], max_concurrency: 20 });
    expect(post).toHaveBeenNthCalledWith(6, '/api/v1/admin/accounts/bulk-delete', { account_ids: [16] });
    expect(get).toHaveBeenNthCalledWith(8, '/api/v1/admin/accounts/17/stats', { end_date: '2026-06-20', start_date: '2026-06-01' });
    expect(accountsApi.testUrl(18)).toBe('/api/v1/admin/accounts/18/test');
    expect(accountsApi.bulkRefreshTokenUrl()).toBe('/api/v1/admin/accounts/bulk-refresh-token');
  });
});
