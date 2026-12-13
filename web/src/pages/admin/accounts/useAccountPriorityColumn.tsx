import { useMemo } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { routingApi } from '../../../shared/api/routing';
import { queryKeys } from '../../../shared/queryKeys';
import { useToast } from '../../../shared/ui';
import { AccountPriorityCell } from './AccountPriorityCell';
import type { AccountTableColumn } from './accountTableSupport';

export function useAccountPriorityColumn(groupID: number | null) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const priorityColumn = useMemo<AccountTableColumn>(() => ({
    key: 'priority',
    title: t('accounts.group_priority'),
    width: '124px',
    mobileWidth: '112px',
    align: 'center',
    sortKey: groupID === null ? undefined : 'priority',
    render: (row) => groupID === null || row.group_priority == null ? '—' : (
      <AccountPriorityCell key={`${groupID}:${row.id}`} name={row.name} priority={row.group_priority}
        onSave={async (priority) => {
          try {
            const { snapshot_loaded } = await routingApi.saveGroupMembers(groupID, [{ account_id: row.id, priority }]);
            await queryClient.invalidateQueries({ queryKey: queryKeys.accounts({ group_id: groupID }) });
            if (snapshot_loaded) toast('success', t('accounts.update_success'));
            else toast('warning', t('accounts.group_priority_saved_without_snapshot'));
            return true;
          } catch (reason) {
            toast('error', reason instanceof Error ? reason.message : t('common.error'));
            return false;
          }
        }} />
    ),
  }), [groupID, queryClient, t, toast]);
  return { priorityColumn };
}
