import { validPool } from '../../../shared/utils/credentialPool';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN } from './accountDefaults';

export type ImportGroupPriority =
  | { group_id: number; mode: 'fixed'; value: number }
  | { group_id: number; mode: 'sequence'; initial: number; step: number; group_size: number; min?: number; max?: number };

export type ImportConditionOp = 'eq' | 'in' | 'contains' | 'prefix' | 'suffix' | 'empty' | 'not_empty';

export interface ImportCondition {
  field: string;
  op: ImportConditionOp;
  value?: string;
  values?: string[];
}

export interface ImportAssignment {
  max_concurrency?: number;
  group_ids?: number[];
  group_pools?: { group_id: number; pool: string }[];
  group_priorities?: ImportGroupPriority[];
  proxy_id?: number;
  proxy_slot?: number | 'random';
  /** 模型降级阈值（0～1）：0 表示关闭，其它值表示开启。 */
  model_downgrade_threshold: number;
}

export interface ImportRule {
  name: string;
  enabled?: boolean;
  when: ImportCondition[];
  set: ImportAssignment;
}

export interface ImportConfigDSL {
  version: 1;
  rules: ImportRule[];
}

export const EMPTY_IMPORT_CONFIG: ImportConfigDSL = { version: 1, rules: [] };

const IMPORT_ASSIGNMENT_FIELDS = new Set([
  'max_concurrency',
  'group_ids',
  'group_pools',
  'group_priorities',
  'proxy_id',
  'proxy_slot',
  'model_downgrade_threshold',
]);

export function createImportRule(index: number): ImportRule {
  return {
    name: `Rule ${index}`,
    enabled: true,
    when: [{ field: 'type', op: 'eq', value: 'oauth' }],
    set: {
      max_concurrency: 10,
      group_ids: [],
      model_downgrade_threshold: 0,
    },
  };
}

export function cloneImportConfig(config: ImportConfigDSL): ImportConfigDSL {
  return JSON.parse(JSON.stringify(config)) as ImportConfigDSL;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value != null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function parseCondition(value: unknown, ruleIndex: number, conditionIndex: number): ImportCondition {
  const source = asRecord(value);
  if (!source) throw new Error(`rules[${ruleIndex}].when[${conditionIndex}] must be an object`);
  const field = typeof source.field === 'string' ? source.field.trim() : '';
  const op = typeof source.op === 'string' ? source.op.trim() as ImportConditionOp : 'eq';
  if (!field) throw new Error(`rules[${ruleIndex}].when[${conditionIndex}].field is required`);
  if (!['eq', 'in', 'contains', 'prefix', 'suffix', 'empty', 'not_empty'].includes(op)) {
    throw new Error(`rules[${ruleIndex}].when[${conditionIndex}].op is invalid`);
  }
  if (op === 'in') {
    const values = Array.isArray(source.values)
      ? source.values.filter((item): item is string => typeof item === 'string').map((item) => item.trim()).filter(Boolean)
      : [];
    if (!values.length) throw new Error(`rules[${ruleIndex}].when[${conditionIndex}].values is required`);
    return { field, op, values };
  }
  if (op === 'empty' || op === 'not_empty') return { field, op };
  const conditionValue = typeof source.value === 'string' ? source.value.trim() : '';
  if (!conditionValue) throw new Error(`rules[${ruleIndex}].when[${conditionIndex}].value is required`);
  return { field, op, value: conditionValue };
}

export function setImportGroupPool(set: ImportAssignment, id: number, pool: string) {
  const next = (set.group_pools ?? []).filter((entry) => entry.group_id !== id);
  if (pool && set.group_ids?.includes(id)) next.push({ group_id: id, pool });
  if (next.length) set.group_pools = next.sort((a, b) => a.group_id - b.group_id);
  else delete set.group_pools;
}

export function setImportGroupPriority(set: ImportAssignment, id: number, priority?: ImportGroupPriority) {
  const next = (set.group_priorities ?? []).filter((entry) => entry.group_id !== id);
  if (priority && set.group_ids?.includes(id)) next.push(priority);
  if (next.length) set.group_priorities = next.sort((a, b) => a.group_id - b.group_id);
  else delete set.group_priorities;
}

function parseGroupPriorities(value: unknown, ids: number[], path: string): ImportGroupPriority[] {
  if (!Array.isArray(value)) throw new Error(`${path} must be an array`);
  const remaining = new Set(ids);
  return value.map((raw, index) => {
    const entry = asRecord(raw);
    const id = entry?.group_id;
    const key = `${path}[${index}]`;
    if (!entry || typeof id !== 'number' || !remaining.delete(id)) {
      throw new Error(`${key}.group_id must be selected and unique`);
    }
    const integer = (name: string, fallback?: number) => {
      const n = entry[name] === undefined ? fallback : entry[name];
      if (typeof n !== 'number' || !Number.isSafeInteger(n)) throw new Error(`${key}.${name} must be an integer`);
      return n;
    };
    if (entry.mode === 'fixed') {
      const value = integer('value');
      if (value < ACCOUNT_PRIORITY_MIN || value > ACCOUNT_PRIORITY_MAX || Object.keys(entry).some((k) => !['group_id', 'mode', 'value'].includes(k))) {
        throw new Error(`${key} invalid fixed priority`);
      }
      return { group_id: id, mode: 'fixed', value };
    }
    if (entry.mode !== 'sequence' || Object.keys(entry).some((k) => !['group_id', 'mode', 'initial', 'step', 'group_size', 'min', 'max'].includes(k))) {
      throw new Error(`${key} invalid priority mode or fields`);
    }
    const initial = integer('initial');
    const step = integer('step');
    const group_size = integer('group_size');
    const min = integer('min', ACCOUNT_PRIORITY_MIN);
    const max = integer('max', ACCOUNT_PRIORITY_MAX);
    if (min < ACCOUNT_PRIORITY_MIN || max > ACCOUNT_PRIORITY_MAX || initial < min || initial > max || !step || group_size < 1) {
      throw new Error(`${key} invalid sequence bounds, step or group_size`);
    }
    return { group_id: id, mode: 'sequence', initial, step, group_size,
      ...(entry.min === undefined ? {} : { min }), ...(entry.max === undefined ? {} : { max }) };
  });
}

function parseRule(value: unknown, ruleIndex: number): ImportRule {
  const source = asRecord(value);
  if (!source) throw new Error(`rules[${ruleIndex}] must be an object`);
  const name = typeof source.name === 'string' ? source.name.trim() : '';
  if (!name) throw new Error(`rules[${ruleIndex}].name is required`);
  if (!Array.isArray(source.when)) throw new Error(`rules[${ruleIndex}].when must be an array`);
  const set = asRecord(source.set);
  if (!set) throw new Error(`rules[${ruleIndex}].set must be an object`);
  for (const field of Object.keys(set)) {
    if (!IMPORT_ASSIGNMENT_FIELDS.has(field)) {
      throw new Error(`rules[${ruleIndex}].set.${field} is unknown`);
    }
  }
  const assignment = {} as ImportAssignment;
  if (set.max_concurrency != null) {
    if (!Number.isSafeInteger(set.max_concurrency) || Number(set.max_concurrency) < 0) {
      throw new Error(`rules[${ruleIndex}].set.max_concurrency is invalid`);
    }
    assignment.max_concurrency = Number(set.max_concurrency);
  }
  if (set.group_ids != null) {
    if (!Array.isArray(set.group_ids)
      || set.group_ids.some((id) => !Number.isSafeInteger(id) || Number(id) <= 0)) {
      throw new Error(`rules[${ruleIndex}].set.group_ids is invalid`);
    }
    const groupIDs = set.group_ids.map(Number);
    if (new Set(groupIDs).size !== groupIDs.length) {
      throw new Error(`rules[${ruleIndex}].set.group_ids contains duplicates`);
    }
    assignment.group_ids = groupIDs;
  }
  if (set.group_pools !== undefined) {
    const path = `rules[${ruleIndex}].set.group_pools`;
    if (!Array.isArray(set.group_pools)) throw new Error(`${path} must be an array`);
    const remaining = new Set(assignment.group_ids);
    assignment.group_pools = set.group_pools.map((item, i) => {
      const entry = asRecord(item);
      if (!entry || typeof entry.group_id !== 'number' || !remaining.delete(entry.group_id)
        || typeof entry.pool !== 'string' || !validPool(entry.pool) || Object.keys(entry).length !== 2) {
        throw new Error(`${path}[${i}] invalid pool or unselected/duplicate group_id`);
      }
      return { group_id: entry.group_id, pool: entry.pool };
    });
  }
  if (set.group_priorities !== undefined) {
    assignment.group_priorities = parseGroupPriorities(set.group_priorities, assignment.group_ids ?? [], `rules[${ruleIndex}].set.group_priorities`);
  }
  const hasProxyID = Object.prototype.hasOwnProperty.call(set, 'proxy_id');
  const hasProxySlot = Object.prototype.hasOwnProperty.call(set, 'proxy_slot');
  if (!hasProxyID && hasProxySlot) {
    throw new Error(`rules[${ruleIndex}].set.proxy_slot requires proxy_id`);
  }
  if (hasProxyID) {
    if (!Number.isSafeInteger(set.proxy_id) || Number(set.proxy_id) <= 0) {
      throw new Error(`rules[${ruleIndex}].set.proxy_id is invalid`);
    }
    assignment.proxy_id = Number(set.proxy_id);
  }
  if (hasProxySlot) {
    if (set.proxy_slot !== 'random'
      && (!Number.isSafeInteger(set.proxy_slot) || Number(set.proxy_slot) < 0 || Number(set.proxy_slot) > 0xffff)) {
      throw new Error(`rules[${ruleIndex}].set.proxy_slot is invalid`);
    }
    assignment.proxy_slot = set.proxy_slot === 'random' ? 'random' : Number(set.proxy_slot);
  }
  const hasModelDowngradeThreshold = Object.prototype.hasOwnProperty.call(set, 'model_downgrade_threshold');
  const threshold = set.model_downgrade_threshold;
  if (!hasModelDowngradeThreshold
    || typeof threshold !== 'number'
    || !Number.isFinite(threshold)
    || threshold < 0
    || threshold > 1) {
    throw new Error(`rules[${ruleIndex}].set.model_downgrade_threshold is invalid`);
  }
  assignment.model_downgrade_threshold = threshold;
  return {
    name,
    ...(typeof source.enabled === 'boolean' ? { enabled: source.enabled } : {}),
    when: source.when.map((condition, conditionIndex) => parseCondition(condition, ruleIndex, conditionIndex)),
    set: assignment,
  };
}

export function parseImportConfigDSL(raw: string): ImportConfigDSL {
  const source = asRecord(JSON.parse(raw));
  if (!source || source.version !== 1 || !Array.isArray(source.rules)) {
    throw new Error('version=1 and rules are required');
  }
  return { version: 1, rules: source.rules.map(parseRule) };
}

export function serializeImportConfigDSL(config: ImportConfigDSL): string {
  return JSON.stringify(config, null, 2);
}
