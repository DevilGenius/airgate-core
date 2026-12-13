import type { AccountResp } from '../../../shared/types';
import { getAccountMessageLockEnabled } from './accountDefaults';

export type BulkEditInitialValues = {
  groupIds: number[];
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

export function getBulkEditInitialValues(rows: AccountResp[], selectedIds: number[]): BulkEditInitialValues {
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
  return {
    groupIds,
    maxConcurrency: getCommonNumber((account) => account.max_concurrency),
    poolMode: getCommonValue((account) => account.upstream_is_pool),
    messageLockEnabled: getCommonValue((account) => getAccountMessageLockEnabled(account.extra)),
    dispatchEnabled: getCommonValue((account) => account.state !== 'disabled'),
    modelDowngradeThreshold: getCommonNumber((account) => account.model_downgrade_threshold),
  };
}
