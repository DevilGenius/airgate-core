import { useCallback, type MouseEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { accountsApi } from '../../../shared/api/accounts';
import { ApiError, isAccountMaintenanceWarning } from '../../../shared/api/client';
import { queryKeys } from '../../../shared/queryKeys';
import { useToast } from '../../../shared/ui';
import type { AccountUsageData, AccountUsageInfo } from './accountUsageSupport';

type UsageRefreshResult = AccountUsageInfo & { rate_limited?: boolean; error?: unknown };

export function useAccountUsageRefresh(platform: string) {
  const client = useQueryClient();
  const { toast } = useToast();
  const { t } = useTranslation();

  return useCallback(async (event: MouseEvent<HTMLElement>, id: number) => {
    event.stopPropagation();
    const target = event.currentTarget;
    target.style.opacity = '0.5';
    target.style.pointerEvents = 'none';
    try {
      const usage: UsageRefreshResult = await accountsApi.usageOne(id, { refresh: true });
      const limited = usage?.rate_limited === true;
      if (usage?.error || (!limited && !usage?.windows?.length && !usage?.credits)) {
        throw new Error(t('accounts.refresh_usage_failed', '用量刷新失败'));
      }
      // A confirmed limit may carry only a subset of the previous windows and credits.
      client.setQueriesData<AccountUsageData>({ queryKey: queryKeys.accountUsage(platform) }, (current) => {
        const accounts = current?.accounts;
        const next = limited ? { ...accounts?.[id], ...usage } : usage;
        return { ...current, accounts: { ...accounts, [id]: next } };
      });
      await client.invalidateQueries({ queryKey: queryKeys.accounts() });
      if (limited) toast('warning', t('accounts.refresh_usage_limited', '上游已限流'));
      else toast('success', t('accounts.refresh_usage_success', '用量刷新成功'));
    } catch (err) {
      const refreshing = err instanceof ApiError && err.code === 409;
      const message = err instanceof Error && err.message ? err.message : t('accounts.refresh_usage_failed', '用量刷新失败');
      toast(refreshing || isAccountMaintenanceWarning(err) ? 'warning' : 'error', message);
    } finally {
      target.style.opacity = '1';
      target.style.pointerEvents = '';
    }
  }, [client, platform, t, toast]);
}
