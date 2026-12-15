// 统一响应类型 —— 与后端 response.R 对应
export interface ApiResponse<T = unknown> {
  code: number;
  data: T;
  message: string;
}

// 分页响应
export interface PagedData<T> {
  list: T[];
  total: number;
  page: number;
  page_size: number;
  has_more?: boolean;
  next_cursor?: number;
  total_exact?: boolean;
}

// 分页请求参数
export interface PageReq {
  page: number;
  page_size: number;
  keyword?: string;
  platform?: string;
  service_tier?: 'fast' | 'flex';
}

// ==================== Auth ====================

export type UserRole = 'admin' | 'user';
export type SessionRole = UserRole | 'api_key';

export interface LoginReq {
  email: string;
  password: string;
}

export interface APIKeyLoginReq {
  key: string;
}

export interface LoginResp {
  token: string;
  user: UserResp;
  api_key_id?: number;
  api_key_name?: string;
}

export interface RegisterReq {
  email: string;
  password: string;
  username?: string;
  verify_code?: string;
}

export interface RefreshResp {
  token: string;
}

// ==================== User ====================

export interface UserResp {
  id: number;
  email: string;
  username: string;
  balance: number;
  role: SessionRole;
  max_concurrency: number;

  group_rates?: Record<number, number>;
  allowed_group_ids?: number[];
  balance_alert_threshold: number;
  status: string;
  api_key_id?: number;
  api_key_name?: string;
  api_key_quota_usd?: number;
  api_key_used_quota?: number;
  api_key_expires_at?: string;
  api_key_rate?: number;
  created_at: string;
  updated_at: string;
}

export interface UpdateProfileReq {
  username?: string;
}

export interface ChangePasswordReq {
  old_password: string;
  new_password: string;
}

export interface CreateUserReq {
  email: string;
  password: string;
  username?: string;
  role: UserRole;
  max_concurrency?: number;
  group_rates?: Record<number, number>;
}

export interface UpdateUserReq {
  username?: string;
  password?: string;
  role?: UserRole;
  max_concurrency?: number;
  group_rates?: Record<number, number>;
  allowed_group_ids?: number[];
  status?: 'active' | 'disabled';
}

export interface AdjustBalanceReq {
  action: 'set' | 'add' | 'subtract';
  amount: number;
  remark?: string;
}

export interface BalanceLogResp {
  id: number;
  action: string;
  amount: number;
  before_balance: number;
  after_balance: number;
  remark: string;
  created_at: string;
}

// ==================== Account ====================

/** 账号状态枚举（与后端 scheduler 状态机对应）。 */
export type AccountState = 'active' | 'rate_limited' | 'degraded' | 'disabled';

/**
 * 家族级限流冷却（Redis 侧）。account.state 仍可能是 active，
 * 但该家族在 until 之前会被调度器跳过；其它家族不受影响。
 */
export interface FamilyCooldownDTO {
  family: string;
  /** RFC3339 UTC */
  until: string;
  reason?: string;
  /**
   * 本次冷却窗口的总时长（毫秒）：固定 N 秒或指数退避档位。
   * 升级前写入的旧数据没有该值，缺省时前端退化为显示剩余时间。
   */
  duration_ms?: number;
}

/**
 * 账号当前 30 分钟桶内因成功率低于 model_downgrade_threshold 被降级的调度模型。
 * 调度器内存态，随新时间桶自动恢复。
 */
export interface AccountModelDemotion {
  model: string;
  success_rate: number;
  valid_requests: number;
}

export interface ModelPolicy {
  allow?: string[];
  deny?: string[];
}

export interface AccountResp {
  id: number;
  name: string;
  email: string | null;
  platform: string;
  type: string;
  credentials: Record<string, string>;
  model_policy: ModelPolicy;
  state: AccountState;
  /** 当前 state 的到期时间（rate_limited / degraded 有值；active / disabled 为空）。 */
  state_until?: string;
  group_pool?: string;
  group_priority?: number;
  max_concurrency: number;
  current_concurrency: number;
  proxy_id?: number;
  proxy_slot?: number;
  proxy_username?: string;
  rate_multiplier: number;
  /** 成功率低于该阈值时将对应模型候选放入降级池；0 表示关闭。 */
  model_downgrade_threshold?: number;
  error_msg?: string;
  upstream_is_pool: boolean;
  extra?: Record<string, unknown>;
  last_used_at?: string;
  last_probe_at?: string;
  usage_5h_growth_date?: string;
  /** Positive daily usage growth (increase in consumed percentage); the UI renders it with a plus sign. */
  usage_5h_daily_growth?: number;
  usage_5h_observed_at?: string;
  /** Estimated standard cost represented by 100% of the 5h usage window. */
  usage_5h_full_cost?: number;
  usage_7d_growth_date?: string;
  /** Positive daily usage growth (increase in consumed percentage); the UI renders it with a plus sign. */
  usage_7d_daily_growth?: number;
  usage_7d_observed_at?: string;
  /** Estimated standard cost represented by 100% of the 7d usage window. */
  usage_7d_full_cost?: number;
  deleted_at?: string;
  group_ids: number[];
  /** 当前在 Redis 上仍生效的家族级限流冷却列表；后端 omitempty，没有冷却时缺省。 */
  family_cooldowns?: FamilyCooldownDTO[];
  /** 当前 30 分钟桶内因成功率过低被降级的调度模型列表；后端 omitempty。 */
  model_demotions?: AccountModelDemotion[];
  /**
   * 仅 OpenAI 平台账号在列表接口下填充：今日 / 累计生图请求数（model 名前缀 "gpt-image"）。
   * 0 也会显式给出（`{today: 0, total: 0}`）；非 OpenAI 平台字段缺省。
   */
  today_image_count?: number;
  total_image_count?: number;
  created_at: string;
  updated_at: string;
}

export interface CreateAccountReq {
  name: string;
  email?: string | null;
  platform: string;
  type?: string;
  credentials: Record<string, string>;
  model_policy?: ModelPolicy;
  max_concurrency?: number;
  proxy_id?: number;
  rate_multiplier?: number | null;
  model_downgrade_threshold?: number | null;
  upstream_is_pool?: boolean;
  extra?: Record<string, unknown>;
  group_ids?: number[];
}

export interface UpdateAccountReq {
  name?: string;
  email?: string | null;
  type?: string;
  credentials?: Record<string, string>;
  model_policy?: ModelPolicy | null;
  /** 仅允许 "active" / "disabled"：运维手动恢复 / 禁用。 */
  state?: 'active' | 'disabled';
  max_concurrency?: number;
  proxy_id?: number | null;
  proxy_assignment?: 'random' | 'custom';
  proxy_slot?: number;
  rate_multiplier?: number | null;
  model_downgrade_threshold?: number | null;
  upstream_is_pool?: boolean;
  extra?: Record<string, unknown>;
  group_ids?: number[];
}

// 批量更新账号请求（只传需要修改的字段，缺失 = 不改）
export interface BulkUpdateAccountsReq {
  upstream_is_pool?: boolean;
  account_ids: number[];
  state?: 'active' | 'disabled';
  max_concurrency?: number;
  rate_multiplier?: number | null;
  model_downgrade_threshold?: number | null;
  model_policy?: ModelPolicy | null;
  group_ids?: number[];
  proxy_id?: number | null;
  proxy_assignment?: 'random' | 'custom';
  proxy_slot?: number;
  extra?: Record<string, unknown>;
}

// 批量操作单条结果
export interface BulkOpResultItem {
  id: number;
  success: boolean;
  error?: string;
}

// 批量操作汇总响应
export interface BulkOpResp {
  success: number;
  failed: number;
  success_ids: number[];
  failed_ids: number[];
  results: BulkOpResultItem[];
}

// 导出文件中的单条账号（精简字段，可被 import 还原）
export interface AccountExportItem {
  name: string;
  email?: string | null;
  platform: string;
  type?: string;
  credentials: Record<string, string>;
  model_policy?: ModelPolicy;
  max_concurrency: number;
  rate_multiplier?: number | null;
  model_downgrade_threshold?: number;
}

// 导出文件结构
export interface AccountExportFile {
  version: number;
  exported_at: string;
  count: number;
  accounts: AccountExportItem[];
}

// 导入响应
export interface ImportAccountsResp {
  imported: number;
  failed: number;
  errors?: { index: number; name: string; message: string }[];
}

export interface AccountImportConfigResp {
  dsl: string;
}

export interface CredentialField {
  key: string;
  label: string;
  type: 'text' | 'password' | 'textarea' | 'select';
  required: boolean;
  placeholder: string;
  edit_disabled?: boolean;
}

export interface AccountTypeResp {
  key: string;
  label: string;
  description: string;
  fields: CredentialField[];
}

export interface CredentialSchemaResp {
  fields: CredentialField[];
  account_types?: AccountTypeResp[];
}

// ==================== Group ====================

export interface GroupResp {
  id: number;
  name: string;
  rate_multiplier: number;
  is_exclusive: boolean;
  status_visible: boolean;
  subscription_type: 'standard' | 'subscription';
  quotas?: Record<string, unknown>;
  operation_policies?: Record<string, boolean>;
  plugin_settings?: Record<string, Record<string, string>>;
  service_tier?: 'fast' | 'flex';
  note?: string;
  priority: number;
  created_at: string;
  updated_at: string;
}

export interface GroupStatsResp {
  account_active: number;
  account_error: number;
  account_disabled: number;
  account_total: number;
  capacity_used: number;
  capacity_total: number;
  today_cost: number;
  total_cost: number;
}

export type GroupOverviewResp = GroupResp & GroupStatsResp & {
  routing_bundle_id: number;
  routing_bundle_title: string;
};

export interface CreateGroupReq {
  name: string;
  rate_multiplier?: number | null;
  is_exclusive?: boolean;
  status_visible?: boolean;
  subscription_type: 'standard' | 'subscription';
  quotas?: Record<string, unknown>;
  operation_policies?: Record<string, boolean>;
  plugin_settings?: Record<string, Record<string, string>>;
  service_tier?: 'fast' | 'flex';
  note?: string;
  priority?: number;
  copy_accounts_from_group_ids?: number[];
}

export interface GroupRateOverrideResp {
  user_id: number;
  email: string;
  username: string;
  rate: number;
}

export interface UpdateGroupReq {
  name?: string;
  rate_multiplier?: number | null;
  is_exclusive?: boolean;
  status_visible?: boolean;
  subscription_type?: 'standard' | 'subscription';
  quotas?: Record<string, unknown>;
  operation_policies?: Record<string, boolean>;
  plugin_settings?: Record<string, Record<string, string>>;
  service_tier?: 'fast' | 'flex';
  note?: string;
  priority?: number;
}

// ==================== API Key ====================

export interface APIKeyResp {
  id: number;
  name: string;
  key?: string;
  key_prefix: string;
  user_id: number;
  user_email?: string;
  username?: string;
  group_id: number | null;
  /** 所属分组对该用户生效的实际扣费倍率 */
  group_rate?: number;
  ip_whitelist?: string[];
  ip_blacklist?: string[];
  quota_usd: number;
  /** 账面已用（含 sell_rate markup）。end customer 通过 key 看到的就是这个数字 */
  used_quota: number;
  /** 真实成本已用（reseller 用于成本核算/利润计算，end customer 不可见） */
  used_quota_actual: number;
  /** 销售倍率：0 表示客户侧免费，1 表示不加价，按 actual_cost 叠加客户侧计费 */
  sell_rate: number;
  /** API Key 级并发上限：同一把 key 同时在途请求数。0 表示不限制 */
  max_concurrency: number;
  /** API Key 级总 RPM 上限。0 表示不限制 */
  max_rpm: number;
  /** API Key 级非 Responses 接口 RPM 上限。0 表示不限制 */
  max_non_responses_rpm: number;
  /** API Key 剩余额度邮件提醒开关 */
  balance_alert_enabled: boolean;
  /** API Key 剩余额度提醒接收邮箱 */
  balance_alert_email: string;
  /** API Key 剩余额度提醒阈值 */
  balance_alert_threshold: number;
  /** 今日销售金额（sum(billed_cost)，含 sell_rate） */
  today_cost: number;
  /** 今日消耗金额（sum(actual_cost)，不含 sell_rate） */
  today_actual_cost: number;
  /** 近 30 天销售金额（sum(billed_cost)，含 sell_rate） */
  thirty_day_cost: number;
  /** 近 30 天消耗金额（sum(actual_cost)，不含 sell_rate） */
  thirty_day_actual_cost: number;
  expires_at?: string;
  status: string;
  created_at: string;
  updated_at: string;
}

export interface CreateAPIKeyReq {
  name: string;
  group_id: number;
  ip_whitelist?: string[];
  ip_blacklist?: string[];
  quota_usd?: number;
  /** 销售倍率：对客户的售价倍率；0 表示客户侧免费，可空，默认 1 */
  sell_rate?: number;
  /** API Key 并发上限，0 或不传表示不限制 */
  max_concurrency?: number;
  /** API Key 总 RPM 上限，0 或不传表示不限制 */
  max_rpm?: number;
  /** API Key 非 Responses 接口 RPM 上限，0 或不传表示不限制 */
  max_non_responses_rpm?: number;
  balance_alert_enabled?: boolean;
  balance_alert_email?: string;
  balance_alert_threshold?: number;
  expires_at?: string;
}

export interface UpdateAPIKeyReq {
  name?: string;
  group_id?: number;
  ip_whitelist?: string[];
  ip_blacklist?: string[];
  quota_usd?: number;
  /** 销售倍率可随时动态调整，不影响历史 used_quota 累加值 */
  sell_rate?: number;
  /** API Key 并发上限，0 表示关闭限制；不传则不改动 */
  max_concurrency?: number;
  /** API Key 总 RPM 上限，0 表示关闭限制；不传则不改动 */
  max_rpm?: number;
  /** API Key 非 Responses 接口 RPM 上限，0 表示关闭限制；不传则不改动 */
  max_non_responses_rpm?: number;
  balance_alert_enabled?: boolean;
  balance_alert_email?: string;
  balance_alert_threshold?: number;
  expires_at?: string;
  status?: 'active' | 'disabled';
}

/** 管理员更新 API Key；key 仅管理员接口接受，用户接口不会修改密钥原文。 */
export interface AdminUpdateAPIKeyReq extends UpdateAPIKeyReq {
  key?: string;
}

// ==================== Subscription ====================

export interface SubscriptionResp {
  id: number;
  user_id: number;
  group_id: number;
  group_name: string;
  effective_at: string;
  expires_at: string;
  usage: Record<string, unknown>;
  status: 'active' | 'expired' | 'suspended';
  created_at: string;
  updated_at: string;
}


export interface AssignSubscriptionReq {
  user_id: number;
  group_id: number;
  expires_at: string;
}

export interface BulkAssignReq {
  user_ids: number[];
  group_id: number;
  expires_at: string;
}

export interface AdjustSubscriptionReq {
  expires_at?: string;
  status?: 'active' | 'suspended';
}

// ==================== Usage ====================

export interface UsageLogResp {
  id: number;
  user_id: number;
  user_email?: string;
  user_deleted?: boolean;
  api_key_id: number;
  api_key_name?: string;
  api_key_hint?: string;
  api_key_deleted: boolean;
  account_id: number;
  account_name?: string;
  account_email?: string;
  /** Upstream account type, independent of the caller's API key. */
  account_type?: string;
  account_deleted?: boolean;
  group_id: number;
  platform: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cached_input_tokens: number;
  /** 缓存创建总量；Claude 的 5m/1h 拆分在 usage_metadata 的 claude.* 中。 */
  cache_creation_tokens: number;
  reasoning_output_tokens: number;
  input_price: number;
  output_price: number;
  cached_input_price: number;
  cache_creation_price: number;
  input_cost: number;
  output_cost: number;
  cached_input_cost: number;
  cache_creation_cost: number;
  total_cost: number;
  /** 平台真实成本/用户扣费 = total × billing_rate */
  actual_cost: number;
  /** 密钥计费（actual_cost × sell_rate）；reseller 计算 actual_cost 与之差额即利润 */
  billed_cost: number;
  /** 上游计费 = total × account_rate；用于上游账号余额扣费统计 */
  account_cost: number;
  rate_multiplier: number;
  /** 快照：本次请求生效的 sell_rate；0 表示客户侧免费，1 表示不加价 */
  sell_rate: number;
  /** 客户最终倍率：rate_multiplier × sell_rate */
  effective_rate: number;
  /** 快照：本次请求生效的 account_rate */
  account_rate_multiplier: number;
  service_tier?: string;
  stream: boolean;
  duration_ms: number;
  first_event_ms: number;
  first_token_ms: number;
  ws_dial_ms: number;
  user_agent?: string;
  ip_address?: string;
  /** 请求端点 */
  endpoint?: string;
  /** 推理强度档位 */
  reasoning_effort?: string;
  usage_metadata?: Record<string, string>;
  created_at: string;
}

/**
 * CustomerUsageLogResp end customer 视角的使用记录响应。
 *
 * 当请求来自 API Key 登录拿到的 scoped JWT 时，后端返回此结构，
 * 保留普通用户页需要的基础单价与分项成本；不暴露平台扣费、账号成本和中间倍率。
 */
export interface CustomerUsageLogResp {
  id: number;
  api_key_id: number;
  platform: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cached_input_tokens: number;
  /** 缓存创建总量；Claude 的 5m/1h 拆分在 usage_metadata 的 claude.* 中。 */
  cache_creation_tokens: number;
  reasoning_output_tokens: number;
  input_price: number;
  output_price: number;
  cached_input_price: number;
  cache_creation_price: number;
  input_cost: number;
  output_cost: number;
  cached_input_cost: number;
  cache_creation_cost: number;
  total_cost: number;
  /** 客户视角："本次消耗 = X 美元" */
  cost: number;
  /** 客户最终倍率，不暴露组成倍率 */
  effective_rate: number;
  service_tier?: string;
  stream: boolean;
  duration_ms: number;
  first_event_ms: number;
  first_token_ms: number;
  ws_dial_ms: number;
  /** 客户端来源信息：该 Key 自身请求的 IP / User-Agent，与管理端共用“客户端”列。 */
  user_agent?: string;
  ip_address?: string;
  /** 请求端点 */
  endpoint?: string;
  /** 推理强度档位 */
  reasoning_effort?: string;
  usage_metadata?: Record<string, string>;
  created_at: string;
}

export interface UsageQuery extends PageReq {
  before_id?: number;
  snapshot?: string;
  user_id?: number;
  api_key_id?: number;
  account_id?: number;
  account?: string;
  group_id?: number;
  platform?: string;
  model?: string;
  start_date?: string;
  end_date?: string;
}

export interface UsagePaginationInfo {
  status: 'preparing' | 'ready' | 'failed';
  snapshot?: string;
  total: number;
  created_at?: string;
  expires_at?: string;
  refreshing?: boolean;
}

export interface UsageStatsResp {
  total_requests: number;
  total_tokens: number;
  total_cost: number;
  total_actual_cost: number;
  /** 客户视角 / reseller scope 的账面费用；admin scope omit */
  total_billed_cost?: number;
  by_model?: ModelStats[];
  by_user?: UserStats[];
  by_account?: AccountStats[];
  by_group?: GroupStats[];
}

export interface ModelStats {
  model: string;
  requests: number;
  tokens: number;
  total_cost: number;
  actual_cost: number;
  billed_cost?: number;
}

export interface UserStats {
  user_id: number;
  email: string;
  requests: number;
  tokens: number;
  total_cost: number;
  actual_cost: number;
  billed_cost?: number;
}

export interface AccountStats {
  account_id: number;
  name: string;
  requests: number;
  tokens: number;
  total_cost: number;
  actual_cost: number;
  billed_cost?: number;
}

export interface GroupStats {
  group_id: number;
  name: string;
  requests: number;
  tokens: number;
  total_cost: number;
  actual_cost: number;
  billed_cost?: number;
}

export interface UsageTrendBucket {
  time: string;
  input_tokens: number;
  output_tokens: number;
  cache_creation: number;
  cache_read: number;
  actual_cost: number;
  standard_cost: number;
  billed_cost?: number;
}

// ==================== Proxy ====================

export interface ProxyResp {
  id: number;
  name: string;
  mode: 'single' | 'group';
  protocol: 'http' | 'socks5';
  address: string;
  port: number;
  username?: string;
  slot_start?: number;
  slot_end?: number;
  assigned_slots: number;
  status: string;
  created_at: string;
  updated_at: string;
}

export interface CreateProxyReq {
  name: string;
  mode?: 'single' | 'group';
  protocol: 'http' | 'socks5';
  address: string;
  port: number;
  username?: string;
  password?: string;
  slot_start?: number;
  slot_end?: number;
}

export interface UpdateProxyReq {
  name?: string;
  mode?: 'single' | 'group';
  protocol?: 'http' | 'socks5';
  address?: string;
  port?: number;
  username?: string;
  password?: string;
  slot_start?: number;
  slot_end?: number;
  status?: 'active' | 'disabled';
}

export interface TestProxyResp {
  success: boolean;
  latency_ms: number;
  error_msg?: string;
  ip_address?: string;
  country?: string;
  country_code?: string;
  city?: string;
}

// ==================== Plugin ====================

export interface PluginResp {
  account_plans?: Array<{ key: string; label: string; credential_key: string; match: 'exact' | 'contains' | 'normalized_contains' | 'unknown'; matches?: string[] }>;
  generation: string;
  update_state: 'active' | 'preparing' | 'draining';
  draining_requests: number;
  name: string;
  display_name?: string;
  version?: string;
  author?: string;
  type?: string;
  platform: string;
  account_types?: Array<{
    key: string;
    label: string;
    description?: string;
  }>;
  frontend_pages?: Array<{
    path: string;
    title: string;
    icon?: string;
    description?: string;
    /** "admin" | "user" | "all"，空字符串视为 "admin"（向后兼容） */
    audience?: string;
  }>;
  config_schema?: Array<{
    key: string;
    label?: string;
    type: string;
    required?: boolean;
    default?: string;
    description?: string;
    placeholder?: string;
    options?: Array<{ value: string; label: string }>;
  }>;
  metadata?: Record<string, string>;
  has_web_assets?: boolean;
  is_dev?: boolean;
}

export interface MarketplacePluginResp {
  name: string;
  version: string;
  display_version?: string;
  description: string;
  author: string;
  type: string;
  github_repo?: string;
  installed: boolean;
  installed_version?: string;
  has_update?: boolean;
}

// ==================== Settings ====================

export interface SettingResp {
  key: string;
  value: string;
  group: string;
}

export interface UpdateSettingsReq {
  settings: SettingItem[];
}

export interface SettingItem {
  key: string;
  value: string;
  group?: string;
}

export interface TestSMTPReq {
  host: string;
  port: number;
  username: string;
  password: string;
  use_tls: boolean;
  from: string;
  to: string;
}

export interface TestNotificationReq {
  webhook_url: string;
  header_name: string;
  header_value: string;
  body: string;
}

// ==================== Dashboard ====================

export interface DashboardStatsResp {
  total_api_keys: number;
  enabled_api_keys: number;
  total_accounts: number;
  enabled_accounts: number;
  closed_accounts: number;
  error_accounts: number;
  today_requests: number;
  today_image_requests: number;
  alltime_requests: number;
  total_users: number;
  new_users_today: number;
  today_tokens: number;
  today_cost: number;
  today_standard_cost: number;
  alltime_tokens: number;
  alltime_cost: number;
  alltime_standard_cost: number;
  rpm_1m: number;
  tpm_1m: number;
  rpm_10m: number;
  tpm_10m: number;
  tpm_per_rpm_coefficient_1m: number;
  tpm_per_rpm_coefficient_10m: number;
  avg_first_event_ms: number;
  avg_first_token_ms: number;
  avg_duration_ms: number;
  avg_image_duration_ms: number;
  active_users: number;
  account_cost_per_minute_1m: number;
  account_cost_per_minute_10m: number;
  usage_estimate: DashboardUsageEstimate;
}

export interface DashboardUsageEstimate {
  /** Short-term total: 5h balances plus 7d balances of accounts without 5h. */
  total: DashboardUsageEstimateWindow;
  five_hour: DashboardUsageEstimateWindow;
}

export interface DashboardUsageEstimateWindow {
  account_count: number;
  status: 'ready' | 'insufficient';
  remaining_cost?: number;
  /** Omitted with ready status and a remaining cost when the available duration is unbounded. */
  remaining_minutes?: number;
}

export interface DashboardTrendReq {
  range: 'today' | '7d' | '30d' | '90d' | 'custom';
  granularity: 'hour' | 'day';
  start_date?: string;
  end_date?: string;
}

export interface DashboardTrendResp {
  model_distribution: DashboardModelStats[];
  user_ranking: DashboardUserRanking[];
  account_distribution?: DashboardDistributionStats[];
  group_distribution?: DashboardDistributionStats[];
  token_trend: DashboardTimeBucket[];
  top_users: DashboardUserTrend[];
  top_api_keys?: DashboardAPIKeyTrend[];
}

export interface DashboardDistributionStats {
  id: number;
  name: string;
  requests: number;
  tokens: number;
  actual_cost: number;
  standard_cost: number;
}

export interface DashboardModelStats {
  model: string;
  requests: number;
  tokens: number;
  actual_cost: number;
  standard_cost: number;
}

export interface DashboardUserRanking {
  user_id: number;
  email: string;
  requests: number;
  tokens: number;
  actual_cost: number;
  standard_cost: number;
}

export interface DashboardTimeBucket {
  time: string;
  input_tokens: number;
  output_tokens: number;
  cached_input: number;
  cache_creation: number;
  actual_cost: number;
  standard_cost: number;
}

export interface DashboardUserTrend {
  user_id: number;
  email: string;
  trend: DashboardUserTrendPoint[];
}

export interface DashboardUserTrendPoint {
  time: string;
  tokens: number;
}

export interface DashboardAPIKeyTrend {
  api_key_id: number;
  name: string;
  trend: DashboardAPIKeyTrendPoint[];
}

export interface DashboardAPIKeyTrendPoint {
  time: string;
  tokens: number;
  /** 该时间桶内该 Key 的计费金额（sum(billed_cost)，已含 sell_rate）。 */
  billed_cost: number;
}

// ==================== Monitor ====================

export type MonitorSeverity = 'info' | 'warning' | 'error' | 'critical';
export type MonitorStatus = 'active' | 'resolved';
export type MonitorRecoveryMode = 'none' | 'manual' | 'success' | 'external';

export interface MonitorEventResp {
  occurrences?: number;
  id: number;
  type: string;
  severity: MonitorSeverity;
  status: MonitorStatus;
  recovery_mode: MonitorRecoveryMode;
  source: string;
  subject_type: string;
  subject_id: string;
  hash: string;
  title: string;
  message: string;
  account_id?: number;
  account_name_snapshot?: string;
  platform?: string;
  plugin_id?: string;
  task_type?: string;
  error_code?: string;
  created_at: string;
  updated_at: string;
  resolved_at?: string;
  auto_resolve_at?: string;
  expires_at: string;
  detail?: Record<string, unknown>;
}

export interface MonitorTypeCountResp {
  type: string;
  count: number;
}

export interface MonitorSubjectCountResp {
  id: number;
  name: string;
  count: number;
}

export interface MonitorSummaryResp {
  checks_active?: number;
  service_active?: number;
  active_total: number;
  critical_total: number;
  critical_active_total: number;
  error_total: number;
  error_active_total: number;
  warning_total: number;
  warning_active_total: number;
  warning_5m_total: number;
  warning_1h_total: number;
  info_total: number;
  info_active_total: number;
  info_5m_total: number;
  info_1h_total: number;
  by_type: MonitorTypeCountResp[];
  top_accounts: MonitorSubjectCountResp[];
  recent: MonitorEventResp[];
}

export interface MonitorCursorResp {
  updated_at: string;
  id: number;
}

export interface MonitorListResp {
  list: MonitorEventResp[];
  has_more: boolean;
  next_cursor?: MonitorCursorResp;
}

export interface MonitorListQuery {
  q?: string;
  status?: string;
  severity?: string;
  type?: string;
  source?: string;
  subject_type?: string;
  account_id?: number;
  platform?: string;
  plugin_id?: string;
  task_type?: string;
  error_code?: string;
  from?: string;
  to?: string;
  limit?: number;
  cursor?: string;
  cursor_id?: number;
}

export interface MonitorRequestSummary {
  events: number;
  requests: number;
  succeeded: number;
  failed: number;
  rejected: number;
  canceled: number;
  attempts: number;
  completed: number;
  retries: number;
  repairs: number;
  blocked: number;
}

export interface MonitorAttempt {
  attempt_id: string;
  kind: 'initial' | 'retry' | 'repair';
  route_id: string;
  layer: number;
  platform: string;
  account_id: string;
  protocol: string;
  effective_model: string;
  execution_model: string;
  duration_ms: number;
  committed: boolean;
  completed: boolean;
  status: string;
  evidence: string;
  failure_class?: string;
  failure_scope?: string;
  upstream_status?: number;
  timing: { ws_dial_ms?: number; first_event_ms?: number; first_token_ms?: number };
  meter_state: string;
  meter_scheme?: string;
  usage?: Record<string, string>[];
}

export interface MonitorAttemptError {
  attempt: number;
  attempt_id: string;
  account_id: string;
  duration_ms: number;
  platform?: string;
  model?: string;
  class: string;
  status?: number;
  type?: string;
  code?: string;
  message?: string;
}

export const chainEventKinds = ['account_disabled', 'no_available_upstream', 'pending_reconciliation', 'trace_written'] as const;
export type ChainEventKind = typeof chainEventKinds[number];
export interface ChainEvent {
  kind: ChainEventKind;
  at: string;
  attempt?: number;
  account_id?: string;
}
export interface ChainStep {
  kind: MonitorAttempt['kind'];
  status: string;
  account_id: string;
  account_name?: string;
  duration_ms: number;
  upstream_status?: number;
}
export interface MonitorRequestEventResp {
  started_at?: string;
  finished_at?: string;
  updated_at?: string;
  events?: ChainEvent[];
  attempts?: MonitorAttempt[];
  settlement?: string;
  trace_hash?: string;
  id: number;
  type: string;
  severity: MonitorSeverity;
  source: string;
  hash: string;
  fingerprint?: string;
  title: string;
  message: string;
  request_id?: string;
  api_key_id?: number;
  api_key_name_snapshot?: string;
  user_id?: number;
  user_email_snapshot?: string;
  group_id?: number;
  account_id?: number;
  account_name_snapshot?: string;
  platform?: string;
  plugin_id?: string;
  method?: string;
  endpoint?: string;
  model?: string;
  http_status?: number;
  upstream_status?: number;
  error_code?: string;
  duration_ms?: number;
  created_at: string;
  expires_at: string;
  detail?: Record<string, unknown> & { errors?: MonitorAttemptError[] | null; steps?: ChainStep[] };
}

export interface MonitorRequestCursorResp {
  created_at: string;
  id: number;
}

export interface MonitorRequestListResp {
  list: MonitorRequestEventResp[];
  has_more: boolean;
  next_cursor?: MonitorRequestCursorResp;
}

export interface MonitorRequestListQuery {
  event?: ChainEventKind | 'none';
  sort?: 'started_at' | 'finished_at';
  execution?: 'retried' | 'not_retried' | 'no_upstream';
  retried?: boolean;
  q?: string;
  id?: number;
  compact?: boolean;
  request_id?: string;
  severity?: string;
  type?: string;
  source?: string;
  api_key_id?: number;
  user_id?: number;
  group_id?: number;
  account_id?: number;
  platform?: string;
  plugin_id?: string;
  method?: string;
  endpoint?: string;
  model?: string;
  http_status?: string;
  upstream_status?: number;
  error_code?: string;
  from?: string;
  to?: string;
  limit?: number;
  cursor?: string;
  cursor_id?: number;
}

export interface MonitorRequestClearResp {
  deleted: number;
}

export interface MonitorRuntimeFeatureStateResp {
  request_trace_enabled: boolean;
  text_hash_enabled: boolean;
  image_hash_enabled: boolean;
}

export interface MonitorRuntimeFeatureUpdateReq {
  request_trace_enabled?: boolean;
  text_hash_enabled?: boolean;
  image_hash_enabled?: boolean;
}

export interface MonitorRuntimeResp {
  sampled_at: string;
  window_seconds: number;
  latency: MonitorRuntimeLatencyResp;
  latency_1h?: MonitorRuntimeLatencyResp;
  capacity: MonitorRuntimeCapacityResp;
  dependencies: MonitorRuntimeDependenciesResp;
  runtime: MonitorRuntimeProcessResp;
}

export interface MonitorRuntimeLatencyResp {
  sample_count: number;
  text_sample_count: number;
  image_sample_count: number;
  frt_avg_ms: number;
  frt_p50_ms: number;
  frt_p95_ms: number;
  frt_p99_ms: number;
  image_duration_p50_ms: number;
  image_duration_p95_ms: number;
  image_duration_p99_ms: number;
  error_rate: number;
  error_count: number;
  text_error_rate: number;
  text_error_count: number;
  image_error_rate: number;
  image_error_count: number;
  stale: boolean;
  last_error?: string;
}

export interface MonitorRuntimeCapacityResp {
  account_in_use: number;
  account_capacity: number;
  working_accounts: number;
  message_waiters: number;
  max_account_waiters: number;
  waiting_accounts: number;
  concurrency_reject_delta: number;
  queue_full_delta: number;
}

export interface MonitorRuntimeDependenciesResp {
  postgres: MonitorRuntimePostgresResp;
  redis: MonitorRuntimeRedisResp;
}

export interface MonitorRuntimePostgresResp {
  healthy: boolean;
  ping_ms: number;
  open: number;
  active: number;
  idle: number;
  max_open: number;
  wait_count_delta: number;
  wait_duration_ms_delta: number;
  last_error?: string;
}

export interface MonitorRuntimeRedisResp {
  healthy: boolean;
  ping_ms: number;
  total: number;
  active: number;
  idle: number;
  timeout_delta: number;
  last_error?: string;
}

export interface MonitorRuntimeProcessResp {
  cpu_percent?: number;
  heap_alloc_bytes: number;
  sys_bytes: number;
  goroutines: number;
  billing_queue_len: number;
  billing_queue_cap: number;
  billing_retry_len: number;
  billing_retry_cap: number;
  billing_dead_letter_total: number;
  monitor_queue_len: number;
  monitor_queue_cap: number;
  monitor_dropped_total: number;
  monitor_queued_total: number;
  monitor_flushed_total: number;
  text_rejection_cache_len: number;
  text_rejection_cache_cap: number;
  text_rejection_cybersecurity_risk_len: number;
  text_rejection_invalid_prompt_len: number;
  cyber_rejection_cache_len: number;
  cyber_rejection_cache_cap: number;
  prompt_rejection_cache_len: number;
  prompt_rejection_cache_cap: number;
  image_rejection_cache_len: number;
  image_rejection_cache_cap: number;
  encrypted_content_cache_len: number;
  encrypted_content_cache_cap: number;
}

// ==================== Setup ====================

export interface SetupStatusResp {
  needs_setup: boolean;
  // 后端检测到 DB 环境变量已配置且可连通时返回提示，前端据此跳过数据库步骤
  env_db?: EnvDBHint;
  env_redis?: EnvRedisHint;
}

export interface EnvDBHint {
  host: string;
  port: number;
  user: string;
  dbname: string;
  sslmode: string;
}

export interface EnvRedisHint {
  host: string;
  port: number;
  db: number;
}

export interface TestDBReq {
  host: string;
  port: number;
  user: string;
  password?: string;
  dbname: string;
  sslmode?: string;
}

export interface TestRedisReq {
  host: string;
  port: number;
  password?: string;
  db?: number;
  tls?: boolean;
}

export interface InstallReq {
  database: TestDBReq;
  redis: TestRedisReq;
  admin: AdminSetup;
}

export interface AdminSetup {
  email: string;
  password: string;
}

export interface TestConnectionResp {
  success: boolean;
  error_msg?: string;
}

export interface ModelInfo {
  id: string;
  name: string;
}
