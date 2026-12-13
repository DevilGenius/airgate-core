import type { MemberPriorityOperation } from '../../../shared/api/routing';
import type { AccountResp, BulkUpdateAccountsReq } from '../../../shared/types';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN, getAccountMessageLockEnabled } from './accountDefaults';

export type BulkEditPatch = Omit<BulkUpdateAccountsReq, 'account_ids'> & {
  membership?: { groupID: number; operation?: MemberPriorityOperation; pool?: string };
};

export type PriorityScope = { groupID: number; min: number; max: number; pool?: string };

export type PriorityDraft = {
  mode: 'priority' | 'priority_offset' | 'priority_sequence' | null;
  priority: string;
  offset: string;
  initial: string;
  step: string;
  groupSize: string;
};

export function priorityOperation(scope: PriorityScope, draft: PriorityDraft, count: number): MemberPriorityOperation | null {
  const integer = (raw: string) => raw.trim() && Number.isSafeInteger(Number(raw)) ? Number(raw) : NaN;
  const valid = (value: number) => value >= ACCOUNT_PRIORITY_MIN && value <= ACCOUNT_PRIORITY_MAX;
  if (draft.mode === 'priority') {
    const priority = integer(draft.priority);
    return valid(priority) ? { priority } : null;
  }
  if (draft.mode === 'priority_offset') {
    const offset = integer(draft.offset);
    return offset !== 0 && valid(scope.min + offset) && valid(scope.max + offset) ? { priority_offset: offset } : null;
  }
  if (draft.mode === 'priority_sequence') {
    const initial = integer(draft.initial);
    const step = integer(draft.step);
    const groupSize = integer(draft.groupSize);
    const last = initial + (Math.ceil(count / groupSize) - 1) * step;
    if (valid(initial) && step !== 0 && groupSize > 0 && valid(last)) {
      return { priority_sequence: { initial, step, group_size: groupSize } };
    }
  }
  return null;
}

export type BulkEditInitialValues = {
  groupIds: number[];
  priorityScope?: PriorityScope;
  maxConcurrency?: number;
  poolMode?: boolean;
  messageLockEnabled?: boolean;
  dispatchEnabled?: boolean;
  modelDowngradeThreshold?: number;
};

export type BulkEditSelection = {
  ids: number[];
  initialValues: BulkEditInitialValues;
};

export function normalizeAccountGroupIds(value: unknown): number[] {
  if (!Array.isArray(value)) return [];
  return value
    .map((item) => Number(item))
    .filter((item) => Number.isInteger(item) && item > 0);
}

export function getBulkEditInitialValues(rows: AccountResp[], selectedIds: number[], groupID: number | null = null): BulkEditInitialValues {
  if (selectedIds.length === 0) {
    return { groupIds: [] };
  }

  const selectedIdSet = new Set(selectedIds);
  const selectedRows = rows.filter((row) => selectedIdSet.has(row.id));
  const firstSelectedRow = selectedRows[0];
  if (!firstSelectedRow) {
    return { groupIds: [] };
  }

  const firstGroupIds = normalizeAccountGroupIds(firstSelectedRow.group_ids);
  const commonGroupIds = new Set(firstGroupIds);
  for (const row of selectedRows.slice(1)) {
    const rowGroupIds = new Set(normalizeAccountGroupIds(row.group_ids));
    for (const groupId of Array.from(commonGroupIds)) {
      if (!rowGroupIds.has(groupId)) {
        commonGroupIds.delete(groupId);
      }
    }
  }

  const getCommonNumber = (selectValue: (account: AccountResp) => unknown) => {
    const firstValue = selectValue(firstSelectedRow);
    if (typeof firstValue !== 'number' || !Number.isFinite(firstValue)) {
      return undefined;
    }
    return selectedRows.every((row) => selectValue(row) === firstValue) ? firstValue : undefined;
  };

  const groupIds = firstGroupIds.filter((groupId) => commonGroupIds.has(groupId));
  const getCommonValue = <T,>(selectValue: (account: AccountResp) => T): T | undefined => {
    const value = selectValue(firstSelectedRow);
    return selectedRows.length === selectedIds.length && selectedRows.every((row) => selectValue(row) === value)
      ? value : undefined;
  };
  // Only a concrete list filter identifies the group behind group_priority.
  const priorities = selectedRows.map((row) => row.group_priority).filter((n): n is number => n != null);
  const priorityScope = groupID != null && groupID > 0 && commonGroupIds.has(groupID) && priorities.length === selectedIds.length
    ? { groupID, min: Math.min(...priorities), max: Math.max(...priorities), pool: getCommonValue((row) => row.group_pool) } : undefined;
  return {
    groupIds,
    priorityScope,
    maxConcurrency: getCommonNumber((account) => account.max_concurrency),
    poolMode: getCommonValue((account) => account.upstream_is_pool),
    messageLockEnabled: getCommonValue((account) => getAccountMessageLockEnabled(account.extra)),
    dispatchEnabled: getCommonValue((account) => account.state !== 'disabled'),
    modelDowngradeThreshold: getCommonNumber((account) => account.model_downgrade_threshold),
  };
}
