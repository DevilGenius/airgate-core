import { useMemo } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { routingApi } from '../../../shared/api/routing';
import { queryKeys } from '../../../shared/queryKeys';
import { useToast } from '../../../shared/ui';
import { AccountMemberCell } from './AccountMemberCell';
import type { AccountTableColumn } from './accountTableSupport';

export function useAccountMemberColumns(groupID: number | null) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();
  return useMemo(() => {
    if (groupID === null) return [];
    function column(field: 'pool' | 'priority'): AccountTableColumn {
      const isPool = field === 'pool';
      return {
        key: isPool ? 'group_pool' : 'priority',
        title: t(isPool ? 'accounts.group_pool' : 'accounts.group_priority'),
        width: isPool ? '64px' : '72px',
        mobileWidth: isPool ? '64px' : '72px',
        align: 'center',
        sortKey: isPool ? undefined : 'priority',
        render: (row) => {
          const current = isPool ? row.group_pool : row.group_priority;
          if (groupID === null || current == null) return '—';
          return <AccountMemberCell key={`${field}:${groupID}:${row.id}`} name={row.name} field={field} current={current}
            onSave={async (patch) => {
              try {
                const { snapshot_loaded } = await routingApi.saveGroupMembers(groupID, [{ account_id: row.id, ...patch }]);
                if (isPool) void queryClient.invalidateQueries({ queryKey: queryKeys.accountPools() });
                await queryClient.invalidateQueries({ queryKey: isPool ? queryKeys.accounts() : queryKeys.accounts({ group_id: groupID }) });
                if (snapshot_loaded) toast('success', t('accounts.update_success'));
                else toast('warning', t('accounts.membership_saved_without_snapshot'));
                return true;
              } catch (reason) {
                toast('error', reason instanceof Error ? reason.message : t('common.error'));
                return false;
              }
            }} />;
        },
      };
    }
    return [column('pool'), column('priority')];
  }, [groupID, queryClient, t, toast]);
}
