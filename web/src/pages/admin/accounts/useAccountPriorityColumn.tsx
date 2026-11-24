import { useCallback, useMemo, useState } from 'react';
import { skipToken, useQuery, useQueryClient } from '@tanstack/react-query';
import { Dropdown, Header } from '@heroui/react';
import { ChevronDown, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { accountsApi } from '../../../shared/api/accounts';
import { routingApi, type GroupCredentialPriority } from '../../../shared/api/routing';
import { queryKeys } from '../../../shared/queryKeys';
import type { AccountResp, PagedData } from '../../../shared/types';
import { useToast } from '../../../shared/ui';
import { AccountPriorityCell } from './AccountPriorityCell';
import type { AccountTableColumn } from './accountTableSupport';
import styles from './AccountPriorityCell.module.css';

export function useAccountPriorityColumn(groupMap: ReadonlyMap<number, string>, onScopeChange?: () => void) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const defaultLabel = t('accounts.default_priority');
  const groupLabel = t('accounts.group_priority');
  const queryClient = useQueryClient();
  const [selection, setSelection] = useState<number | null>(null);
  const groupID = selection !== null && groupMap.has(selection) ? selection : null;
  const groupKey = useMemo(() => ['routing-group-credential-priorities', groupID] as const, [groupID]);
  const { data, isError, error, refetch, isFetching } = useQuery({
    queryKey: groupKey,
    queryFn: groupID === null ? skipToken : async () => (await routingApi.groupPriorities(groupID)).items,
    staleTime: 0,
  });

  const overrides = useMemo(() => new Map(data?.map(({ id, override }) => [id, override])), [data]);
  const options = useMemo(() => {
    const counts = new Map<string, number>();
    for (const name of groupMap.values()) counts.set(name, (counts.get(name) ?? 0) + 1);
    return [...groupMap].sort(([leftID, left], [rightID, right]) => left.localeCompare(right) || leftID - rightID)
      .map(([id, name]) => ({ id, label: counts.get(name) === 1 ? name : `${name} (#${id})` }));
  }, [groupMap]);
  const scopeKey = groupID === null ? 'default' : String(groupID);
  const scopeLabel = options.find((option) => option.id === groupID)?.label ?? defaultLabel;

  const savePriority = useCallback(async (id: number, priority: number | null) => {
    try {
      if (groupID !== null) {
        const { snapshot_loaded } = await routingApi.saveGroupPriority(groupID, id, priority);
        queryClient.setQueryData<GroupCredentialPriority[]>(groupKey, (items) => items?.map((item) => (
          item.id === id ? { ...item, override: priority } : item
        )));
        void queryClient.invalidateQueries({ queryKey: groupKey });
        void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
        if (!snapshot_loaded) {
          toast('warning', t('accounts.group_priority_saved_without_snapshot'));
          return true;
        }
      } else {
        if (priority === null) return false;
        await accountsApi.update(id, { priority });
        const queryKey = queryKeys.accounts();
        queryClient.setQueriesData<PagedData<AccountResp>>({ queryKey }, (current) => {
          if (!current?.list.some((item) => item.id === id)) return current;
          return { ...current, list: current.list.map((item) => item.id === id ? { ...item, priority } : item) };
        });
        void queryClient.invalidateQueries({ queryKey });
      }
      toast('success', t('accounts.update_success'));
      return true;
    } catch (reason) {
      toast('error', reason instanceof Error ? reason.message : t('common.error'));
      return false;
    }
  }, [groupID, groupKey, queryClient, t, toast]);

  const priorityColumn = useMemo<AccountTableColumn>(() => ({
    key: 'priority',
    title: t(groupID === null ? 'accounts.default_priority' : 'accounts.group_priority'),
    headerControl: (
      <div className={styles.scope} title={scopeLabel}>
        <Dropdown>
          <Dropdown.Trigger className={styles.scopeTrigger} aria-label={`${t('accounts.priority_scope')}: ${scopeLabel}`}>
            <span className={styles.scopeValue}>{scopeLabel}</span>
            <ChevronDown className={styles.scopeChevron} aria-hidden="true" size={12} />
          </Dropdown.Trigger>
          <Dropdown.Popover placement="bottom start" style={{ minWidth: 'min(13rem, calc(100vw - 24px))' }}>
            <Dropdown.Menu selectionMode="single" disallowEmptySelection selectedKeys={[scopeKey]}
              onSelectionChange={(keys) => {
                if (keys === 'all') return;
                const [key] = keys;
                if (key === undefined || key === scopeKey) return;
                setSelection(key === 'default' ? null : Number(key));
                onScopeChange?.();
              }}>
              <Dropdown.Item id="default" textValue={defaultLabel}>
                {defaultLabel}<Dropdown.ItemIndicator />
              </Dropdown.Item>
              {options.length > 0 && (
                <Dropdown.Section>
                  <Header>{groupLabel}</Header>
                  {options.map(({ id, label }) => (
                    <Dropdown.Item id={String(id)} key={id} textValue={label}>
                      {label}<Dropdown.ItemIndicator />
                    </Dropdown.Item>
                  ))}
                </Dropdown.Section>
              )}
            </Dropdown.Menu>
          </Dropdown.Popover>
        </Dropdown>
        {isError && (
          <button type="button" className={styles.action} aria-label={t('accounts.priority_reload')}
            title={error.message} disabled={isFetching} onClick={() => void refetch()}>
            <RefreshCw aria-hidden="true" size={13} />
          </button>
        )}
      </div>
    ),
    width: '124px',
    mobileWidth: '112px',
    align: 'center',
    sortKey: 'priority',
    render: (row: AccountResp) => {
      const override = overrides.get(row.id);
      const unavailable = groupID !== null && override === undefined
        ? data ? t('accounts.priority_not_in_group') : isError ? error.message : t('common.loading')
        : undefined;
      return (
        <AccountPriorityCell key={unavailable === undefined ? groupID ?? 'default' : 'unavailable'} name={row.name}
          priority={groupID === null ? row.priority : override ?? null}
          defaultPriority={groupID === null ? undefined : row.priority}
          weight={row.scheduling_weight} unavailable={unavailable}
          onSave={(priority) => savePriority(row.id, priority)} />
      );
    },
  }), [data, defaultLabel, error, groupID, groupLabel, isError, isFetching, onScopeChange, options, overrides, refetch, savePriority, scopeKey, scopeLabel, t]);

  return { priorityColumn, priorityGroupID: groupID };
}
