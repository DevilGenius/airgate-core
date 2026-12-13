import { get, post, put, del, patch, upload } from './client';
import type {
  AccountResp, CreateAccountReq, UpdateAccountReq,
  AccountExportFile, ImportAccountsResp, AccountExportItem,
  AccountImportConfigResp,
  BulkUpdateAccountsReq, BulkOpResp,
  CredentialSchemaResp, ModelInfo, PageReq, PagedData,
} from '../types';

export type AccountListFilter = {
  /** Comma-separated union of platforms. */
  platform?: string;
  /** Comma-separated union of persisted and runtime account states. */
  state?: string;
  /** Comma-separated union of account types and oauth_plan virtual filters. */
  account_type?: string;
  /** Authentication types, intersected with plan and other filters. */
  auth_type?: string;
  /** Limit membership projection and pool matches to this group. */
  group_id?: number;
  pool?: string;
  ungrouped?: boolean;
  /** Comma-separated union of proxy ids. */
  proxy_id?: number | string;
  sort_by?: 'priority';
  sort_dir?: 'asc' | 'desc';
};

export interface CompatibleImportResult {
  imported: number;
  failed: number;
  parsed: number;
  issues?: Array<{ stage: string; file?: string; index?: number; level: string; message: string }>;
}

export const accountsApi = {
  list: (params: PageReq & AccountListFilter) =>
    get<PagedData<AccountResp>>('/api/v1/admin/accounts', params),
  // 按当前筛选条件导出全部账号（不分页）；传入 ids 时仅导出指定账号。
  export: (params: { keyword?: string; ids?: number[] } & AccountListFilter) => {
    const { ids, ...rest } = params;
    return get<AccountExportFile>('/api/v1/admin/accounts/export', {
      ...rest,
      ids: ids && ids.length > 0 ? ids.join(',') : undefined,
    });
  },
  // 批量导入账号
  import: (accounts: AccountExportItem[]) =>
    post<ImportAccountsResp>('/api/v1/admin/accounts/import', { version: 2, accounts }),
  // Compatible UI import shares the credential API's server naming pipeline.
  importCompatible: (platform: string, format: string, files: Array<{ name: string; content: string }>) => {
    const body = new FormData();
    body.append('platform', platform);
    body.append('format', format);
    for (const file of files) {
      body.append('files', new Blob([file.content], { type: 'application/json' }), file.name);
    }
    return upload<CompatibleImportResult>('/api/v1/admin/accounts/import/compat', body);
  },
  getImportConfig: () =>
    get<AccountImportConfigResp>('/api/v1/admin/accounts/import-config'),
  updateImportConfig: (dsl: string) =>
    put<AccountImportConfigResp>('/api/v1/admin/accounts/import-config', { dsl }),
  create: (data: CreateAccountReq) => post<AccountResp>('/api/v1/admin/accounts', data),
  update: (id: number, data: UpdateAccountReq) => put<void>(`/api/v1/admin/accounts/${id}`, data),
  delete: (id: number) => del<void>(`/api/v1/admin/accounts/${id}`),
  // 切换调度状态（active ↔ disabled）
  toggleScheduling: (id: number) => patch<{ id: number; state: string }>(`/api/v1/admin/accounts/${id}/toggle`),
  clearFamilyCooldowns: (id: number) => del<{ cleared: number }>(`/api/v1/admin/accounts/${id}/family-cooldowns`),
  bulkClearFamilyCooldowns: (ids: number[]) =>
    post<BulkOpResp>('/api/v1/admin/accounts/bulk-clear-family-cooldowns', { account_ids: ids }),
  // 获取账号所属平台的模型列表
  models: (id: number, signal?: AbortSignal) => get<ModelInfo[]>(`/api/v1/admin/accounts/${id}/models`, undefined, { signal }),
  // 测试连接 URL（SSE 流式，前端用 fetch 消费）
  testUrl: (id: number) => `/api/v1/admin/accounts/${id}/test`,
  // 获取当前页账号的用量窗口（core 规范化插件返回契约后输出）
  usage: (platform: string, ids: number[], options?: { refresh?: boolean }) =>
    get<{ accounts: Record<string, any>; refreshing?: boolean }>('/api/v1/admin/accounts/usage', {
      platform: platform || undefined,
      ids: ids.join(','),
      refresh: options?.refresh ? 'true' : undefined,
    }),
  // 获取当前页账号并发容量。只返回 Redis 运行态 current_concurrency。
  capacity: (ids: number[]) =>
    get<{ accounts: Record<string, number> }>('/api/v1/admin/accounts/capacity', {
      ids: ids.join(','),
    }),
  // 获取单个账号用量窗口。refresh=true 时强制探测上游；账号页自动刷新走批量 ids 接口。
  usageOne: (id: number, options?: { refresh?: boolean; signal?: AbortSignal }) =>
    get<Record<string, any>>(
      `/api/v1/admin/accounts/${id}/usage`,
      options?.refresh ? { refresh: 'true' } : undefined,
      { signal: options?.signal },
    ),
  credentialsSchema: (platform: string) =>
    get<CredentialSchemaResp>(`/api/v1/admin/accounts/credentials-schema/${platform}`),
  // 手动刷新账号令牌及订阅元数据。
  // reauth_warning 非空表示 refresh_token 已失效、本次是从存量 access_token 降级解析得到，
  // 前端需提示用户尽快重新授权。
  refreshToken: (id: number) =>
    post<{
      plan_type?: string;
      email?: string;
      subscription_active_until?: string;
      reauth_warning?: string;
    }>(`/api/v1/admin/accounts/${id}/refresh-token`),
  // 批量更新账号字段（group_ids 为整体替换模式）
  bulkUpdate: (data: BulkUpdateAccountsReq) =>
    post<BulkOpResp>('/api/v1/admin/accounts/bulk-update', data),
  // 批量删除账号
  bulkDelete: (ids: number[]) =>
    post<BulkOpResp>('/api/v1/admin/accounts/bulk-delete', { account_ids: ids }),
  // 批量刷新账号令牌 —— SSE 流式接口，前端 URL，由调用方用 fetch 消费
  bulkRefreshTokenUrl: () => '/api/v1/admin/accounts/bulk-refresh-token',
  // 获取账号使用统计（可选时间范围）
  stats: (id: number, params?: { start_date?: string; end_date?: string }) =>
    get<AccountStatsResp>(`/api/v1/admin/accounts/${id}/stats`, params),
};

/**
 * 三个 cost 字段语义：
 *   - total_cost   原始上游定价（base，不含任何倍率）
 *   - account_cost 上游计费 = total × account_rate（上游账号余额扣费统计）
 *   - actual_cost  用户扣费     = total × billing_rate
 *
 * image_count / image_cost 是 model 名 "gpt-image*" 的子集再聚一次，
 * 不影响 count / *_cost（它们仍然是全部请求总和）。
 */
export interface AccountPeriodStats {
  count: number;
  input_tokens: number;
  output_tokens: number;
  total_cost: number;
  account_cost: number;
  actual_cost: number;
  image_count: number;
  image_cost: number;
}

export interface AccountDailyStats {
  date: string;
  count: number;
  total_cost: number;
  account_cost: number;
  actual_cost: number;
}

export interface AccountModelStats {
  model: string;
  count: number;
  input_tokens: number;
  output_tokens: number;
  total_cost: number;
  account_cost: number;
  actual_cost: number;
}

export interface AccountPeakDay {
  date: string;
  count: number;
  total_cost: number;
  account_cost: number;
  actual_cost: number;
}

export interface AccountStatsResp {
  account_id: number;
  name: string;
  platform: string;
  state: string;
  start_date: string;
  end_date: string;
  total_days: number;
  today: AccountPeriodStats;
  range: AccountPeriodStats;
  daily_trend: AccountDailyStats[];
  models: AccountModelStats[];
  active_days: number;
  avg_duration_ms: number;
  peak_cost_day: AccountPeakDay;
  peak_request_day: AccountPeakDay;
  /** 调度器内存中近 24 小时、固定 30 分钟桶的账号 × 调度模型统计，与日期区间口径无关。 */
  model_success_rates?: AccountModelSuccessRate[] | null;
  model_success_rate_window?: AccountModelSuccessRateWindow | null;
}

export interface AccountModelSuccessRateWindow {
  window_start: string;
  window_end: string;
  bucket_seconds: number;
  bucket_count: number;
}

export interface AccountModelSuccessRateBucket {
  index: number;
  requests: number;
  valid_requests: number;
  invalid_requests: number;
  successes: number;
  failures: number;
  success_rate: number;
}

export interface AccountModelSuccessRate {
  account_id: number;
  model: string;
  requests: number;
  valid_requests: number;
  invalid_requests: number;
  successes: number;
  failures: number;
  success_rate: number;
  window_start: string;
  window_end: string;
  last_updated: string;
  buckets?: AccountModelSuccessRateBucket[];
}
