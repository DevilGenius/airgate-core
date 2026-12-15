import type { ChainEventKind, MonitorListQuery, MonitorRequestListQuery } from '../../../shared/types';

export interface MonitorSearchTerm {
  field: string;
  value: string;
}

export interface MonitorSuggestGroup {
  kind: 'condition' | 'field' | 'example';
  name: string;
  items: readonly string[];
}

export const MONITOR_SUGGEST_GROUPS: readonly MonitorSuggestGroup[] = [
  { kind: 'condition', name: '来源', items: ['请求链', '后台巡检', '监控服务'] },
  { kind: 'condition', name: '状态', items: ['成功', '失败', '未恢复', '已恢复'] },
  { kind: 'condition', name: '事件', items: ['账号禁用', '无可用上游', '待对账', 'Trace 已写入', '无事件'] },
  { kind: 'condition', name: '执行', items: ['重试', '未重试', '未调用上游'] },
  { kind: 'condition', name: '时间', items: ['5分钟', '15分钟', '1小时'] },
  { kind: 'field', name: '字段', items: ['密钥', '分组', '模型', '凭证', '错误码', 'HTTP', '任务', '接口', 'ID'] },
  { kind: 'example', name: '示例', items: ['Max 重试 503', '后台巡检 未恢复', '分组:Dev 事件:待对账'] },
] as const;

const EXCLUSIVE_FIELDS = new Set(['来源', '时间', '状态', '执行', 'HTTP']);

const FIELD_ALIASES: Record<string, string> = {
  来源: '来源', source: '来源',
  状态: '状态', status: '状态',
  事件: '事件', event: '事件',
  执行: '执行', execution: '执行',
  时间: '时间', time: '时间',
  密钥: '密钥', key: '密钥',
  分组: '分组', group: '分组',
  模型: '模型', model: '模型',
  凭证: '凭证', account: '凭证',
  用户: '用户', user: '用户',
  错误码: '错误码', error_code: '错误码',
  http: 'HTTP',
  任务: '任务', task: '任务',
  接口: '接口', endpoint: '接口',
  id: 'ID',
};

const SOURCE_VALUES: Record<string, string> = {
  请求链: '请求链', requests: '请求链',
  后台巡检: '后台巡检', checks: '后台巡检',
  监控服务: '监控服务', service: '监控服务',
};

const STATUS_VALUES: Record<string, string> = {
  成功: '成功', 请求成功: '成功', succeeded: '成功',
  失败: '失败', 请求失败: '失败', failed: '失败',
  拒绝: '拒绝', rejected: '拒绝',
  取消: '取消', canceled: '取消',
  未恢复: '未恢复', active: '未恢复',
  已恢复: '已恢复', resolved: '已恢复',
};

const EVENT_VALUES: Record<string, { label: string; api: ChainEventKind | 'none' }> = {
  账号禁用: { label: '账号禁用', api: 'account_disabled' },
  account_disabled: { label: '账号禁用', api: 'account_disabled' },
  无可用上游: { label: '无可用上游', api: 'no_available_upstream' },
  no_available_upstream: { label: '无可用上游', api: 'no_available_upstream' },
  待对账: { label: '待对账', api: 'pending_reconciliation' },
  pending_reconciliation: { label: '待对账', api: 'pending_reconciliation' },
  trace已写入: { label: 'Trace 已写入', api: 'trace_written' },
  'trace 已写入': { label: 'Trace 已写入', api: 'trace_written' },
  trace_written: { label: 'Trace 已写入', api: 'trace_written' },
  无事件: { label: '无事件', api: 'none' },
  none: { label: '无事件', api: 'none' },
};

const EXECUTION_VALUES: Record<string, { label: string; api: 'retried' | 'not_retried' | 'no_upstream' }> = {
  重试: { label: '重试', api: 'retried' },
  仅看重试: { label: '重试', api: 'retried' },
  retry: { label: '重试', api: 'retried' },
  retried: { label: '重试', api: 'retried' },
  未重试: { label: '未重试', api: 'not_retried' },
  not_retried: { label: '未重试', api: 'not_retried' },
  未调用上游: { label: '未调用上游', api: 'no_upstream' },
  no_upstream: { label: '未调用上游', api: 'no_upstream' },
};

const TIME_PATTERN = /^(?:最近)?(\d+)(分钟|分|m|小时|h)$/i;
const HTTP_STATUS_PATTERN = /^!?[1-5][0-9?*]{1,2}$/;

export function formatTermLabel(term: MonitorSearchTerm): string {
  return term.field ? `${term.field}:${term.value}` : term.value;
}

export function addSearchTerm(list: readonly MonitorSearchTerm[], term: MonitorSearchTerm): MonitorSearchTerm[] {
  const next = [...list];
  if (EXCLUSIVE_FIELDS.has(term.field)) {
    const idx = next.findIndex(item => item.field === term.field);
    if (idx >= 0) next.splice(idx, 1);
  }
  const target = formatTermLabel(term).toLowerCase();
  if (!next.some(item => formatTermLabel(item).toLowerCase() === target)) {
    next.push(term);
  }
  return next;
}

export function toggleSearchTerm(list: readonly MonitorSearchTerm[], term: MonitorSearchTerm): MonitorSearchTerm[] {
  const target = formatTermLabel(term).toLowerCase();
  const existing = list.findIndex(item => formatTermLabel(item).toLowerCase() === target);
  if (existing >= 0) {
    return list.filter((_, idx) => idx !== existing);
  }
  return addSearchTerm(list, term);
}

export function parseQueryTerms(text: string): MonitorSearchTerm[] {
  const normalized = text.replace(/trace\s+已写入/gi, 'Trace已写入');
  const tokens = normalized.match(/(?:[^\s,，"“”]+|["“][^"”]*["”]?)+/gu) ?? [];
  const result: MonitorSearchTerm[] = [];

  for (const token of tokens) {
    const raw = token.replace(/["“”]/g, '').trim();
    if (!raw) continue;

    const sep = raw.search(/[:：]/);
    if (sep > 0) {
      const prefix = raw.slice(0, sep).toLowerCase();
      const canonicalField = FIELD_ALIASES[prefix];
      const rawValue = raw.slice(sep + 1).trim();
      if (canonicalField && rawValue) {
        result.push(normalizeScopedTerm(canonicalField, rawValue));
        continue;
      }
    }

    const lower = raw.toLowerCase();
    if (SOURCE_VALUES[lower]) {
      result.push({ field: '来源', value: SOURCE_VALUES[lower] });
    } else if (STATUS_VALUES[lower]) {
      result.push({ field: '状态', value: STATUS_VALUES[lower] });
    } else if (EVENT_VALUES[lower]) {
      result.push({ field: '事件', value: EVENT_VALUES[lower].label });
    } else if (EXECUTION_VALUES[lower]) {
      result.push({ field: '执行', value: EXECUTION_VALUES[lower].label });
    } else if (TIME_PATTERN.test(raw)) {
      result.push({ field: '时间', value: raw.replace(/^最近/, '') });
    } else if (HTTP_STATUS_PATTERN.test(lower)) {
      result.push({ field: 'HTTP', value: raw });
    } else {
      result.push({ field: '', value: raw });
    }
  }
  return result;
}

function normalizeScopedTerm(field: string, value: string): MonitorSearchTerm {
  const lower = value.toLowerCase();
  switch (field) {
    case '来源':
      return { field, value: SOURCE_VALUES[lower] ?? value };
    case '状态':
      return { field, value: STATUS_VALUES[lower] ?? value.replace(/^请求/, '') };
    case '事件':
      return { field, value: EVENT_VALUES[lower]?.label ?? value };
    case '执行':
      return { field, value: EXECUTION_VALUES[lower]?.label ?? value };
    case '时间':
      return { field, value: value.replace(/^最近/, '') };
    default:
      return { field, value };
  }
}

export function parseTimeWindowMinutes(value: string): number | undefined {
  const match = TIME_PATTERN.exec(value.trim());
  if (!match?.[1] || !match[2]) return undefined;
  const amount = Number(match[1]);
  if (!Number.isFinite(amount) || amount <= 0) return undefined;
  return /小时|h/i.test(match[2]) ? amount * 60 : amount;
}

function parsePositiveID(value: string): number | undefined {
  const match = /^#?([1-9]\d*)$/.exec(value.trim());
  if (!match) return undefined;
  const parsed = Number(match[1]);
  return Number.isSafeInteger(parsed) ? parsed : undefined;
}

export interface ParsedMonitorQuery {
  terms: MonitorSearchTerm[];
  showRequests: boolean;
  showIncidents: boolean;
  sourceScope: 'all' | 'requests' | 'checks' | 'service';
  requestFilters: MonitorRequestListQuery;
  incidentFilters: MonitorListQuery;
  windowMinutes?: number;
}

// Use the existing list endpoints: never filter just the visible cursor page.
export function buildMonitorQuery(
  committed: readonly MonitorSearchTerm[],
  draft: string,
  anchorTimeMs?: number,
): ParsedMonitorQuery {
  let effective = [...committed];
  for (const term of parseQueryTerms(draft)) {
    effective = addSearchTerm(effective, term);
  }

  let showRequests = true;
  let showIncidents = true;
  let sourceScope: ParsedMonitorQuery['sourceScope'] = 'all';
  let windowMinutes: number | undefined;

  const requestFilters: MonitorRequestListQuery = {};
  const incidentFilters: MonitorListQuery = {};
  const requestText: string[] = [];
  const incidentText: string[] = [];

  for (const term of effective) {
    const lower = term.value.toLowerCase();
    switch (term.field) {
      case '来源':
        if (term.value === '请求链') {
          showIncidents = false;
          sourceScope = 'requests';
        } else if (term.value === '后台巡检') {
          showRequests = false;
          sourceScope = 'checks';
          incidentFilters.source = 'account_checker token_refresh';
        } else if (term.value === '监控服务') {
          showRequests = false;
          sourceScope = 'service';
          incidentFilters.source = 'monitor_worker';
        } else {
          showRequests = false;
          incidentFilters.source = term.value;
        }
        break;

      case '状态':
        if (term.value === '成功') {
          showIncidents = false;
          requestFilters.type = 'succeeded';
        } else if (term.value === '失败') {
          showIncidents = false;
          requestFilters.type = 'failed';
        } else if (term.value === '拒绝') {
          showIncidents = false;
          requestFilters.type = 'rejected';
        } else if (term.value === '取消') {
          showIncidents = false;
          requestFilters.type = 'canceled';
        } else if (term.value === '未恢复') {
          showRequests = false;
          incidentFilters.status = 'active';
        } else if (term.value === '已恢复') {
          showRequests = false;
          incidentFilters.status = 'resolved';
        }
        break;

      case '事件': {
        showIncidents = false;
        const mapped = EVENT_VALUES[lower];
        if (mapped) requestFilters.event = mapped.api;
        break;
      }

      case '执行': {
        showIncidents = false;
        const mapped = EXECUTION_VALUES[lower];
        if (mapped) {
          if (mapped.api === 'retried') {
            requestFilters.retried = true;
          } else {
            requestFilters.execution = mapped.api;
          }
        }
        break;
      }

      case '时间': {
        const minutes = parseTimeWindowMinutes(term.value);
        if (minutes) windowMinutes = minutes;
        break;
      }

      case '密钥': {
        showIncidents = false;
        const id = parsePositiveID(term.value);
        if (id) requestFilters.api_key_id = id;
        else requestText.push(term.value);
        break;
      }

      case '分组': {
        showIncidents = false;
        const id = parsePositiveID(term.value);
        if (id) requestFilters.group_id = id;
        else requestText.push(term.value);
        break;
      }

      case '用户': {
        showIncidents = false;
        const id = parsePositiveID(term.value);
        if (id) requestFilters.user_id = id;
        else requestText.push(term.value);
        break;
      }

      case '模型':
        showIncidents = false;
        requestFilters.model = term.value;
        break;

      case '接口':
        showIncidents = false;
        requestFilters.endpoint = term.value;
        break;

      case 'HTTP':
        showIncidents = false;
        requestFilters.http_status = term.value;
        break;

      case '任务':
        showRequests = false;
        incidentText.push(term.value);
        break;

      case '凭证': {
        const id = parsePositiveID(term.value);
        if (id) {
          requestFilters.account_id = id;
          incidentFilters.account_id = id;
        } else {
          requestText.push(term.value);
          incidentText.push(term.value);
        }
        break;
      }

      case '错误码':
        requestFilters.error_code = term.value;
        incidentFilters.error_code = term.value;
        break;

      case 'ID':
        requestFilters.request_id = term.value;
        incidentText.push(term.value);
        break;

      default:
        if (lower === '开始时间' || lower === 'started_at') {
          requestFilters.sort = 'started_at';
        } else {
          requestText.push(term.value);
          incidentText.push(term.value);
        }
        break;
    }
  }

  if (windowMinutes && anchorTimeMs !== undefined) {
    const from = new Date(anchorTimeMs - windowMinutes * 60_000).toISOString();
    requestFilters.from = from;
    incidentFilters.from = from;
  }
  if (requestText.length) requestFilters.q = requestText.join(' ');
  if (incidentText.length) incidentFilters.q = incidentText.join(' ');

  return {
    terms: effective,
    showRequests,
    showIncidents,
    sourceScope,
    requestFilters,
    incidentFilters,
    windowMinutes,
  };
}
