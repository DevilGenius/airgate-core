import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertDialog, Button, Input, Spinner, TextField as HeroTextField } from '@heroui/react';
import {
  Plus,
  Search,
  Download,
  Upload,
  FileJson2,
  Settings2,
  Server,
} from 'lucide-react';
import { getPluginPlatformIcon, getPlatformIconVersion, onPlatformIconChange } from '../../app/plugin-frontend-registry';
import { mapWithConcurrency } from '../../shared/utils/mapWithConcurrency';
import { compareAccountFilterPlatforms } from './accounts/accountFilterOrder';
import { useToast } from '../../shared/ui';
import { accountsApi, type AccountListFilter } from '../../shared/api/accounts';
import { isAccountMaintenanceWarning } from '../../shared/api/client';
import { pluginsApi } from '../../shared/api/plugins';
import { subscribeAdminEvents, type AdminServerEvent } from '../../shared/api/adminEvents';
import { routingApi } from '../../shared/api/routing';
import { groupsApi } from '../../shared/api/groups';
import { proxiesApi } from '../../shared/api/proxies';
import { AccountTestModal } from './AccountTestModal';
import { AccountStatsModal } from './AccountStatsModal';
import { usePlatforms } from '../../shared/hooks/usePlatforms';
import { useCrudMutation } from '../../shared/hooks/useCrudMutation';
import { useDebouncedValue } from '../../shared/hooks/useDebouncedValue';
import { AccountGroupFilter } from './accounts/AccountGroupFilter';
import { useAccountFilters } from './accounts/useAccountFilters';
import { accountFiltersToQuery, accountPlanFilterId, parseAccountPlanFilterIds, type AccountFilters } from './accounts/accountFilters';
import { usePagination } from '../../shared/hooks/usePagination';
import { usePersistentAutoRefresh } from '../../shared/hooks/usePersistentAutoRefresh';
import { queryKeys } from '../../shared/queryKeys';
import { PAGE_SIZE_OPTIONS, FETCH_ALL_PARAMS, REMOTE_SEARCH_DEBOUNCE_MS } from '../../shared/constants';
import { getTotalPages } from '../../shared/utils/pagination';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { DialogTriggerShim } from '../../shared/components/DialogTriggerShim';
import { accountChangeNeedsListRefresh, applyAccountChangeToRow, isAccountState } from './accounts/accountChangeEvents';
import { RefreshControl } from '../../shared/components/RefreshControl';
import refreshControlStyles from '../../shared/components/RefreshControl.module.css';
import { ToolbarMenu, ToolbarMenuItem } from '../../shared/components/ToolbarMenu';
import { SimpleMultiSelect } from '../../shared/components/SimpleMultiSelect';
import { AccountFilterIcons } from './accounts/AccountFilterIcons';
import type { SimpleSelectOption } from '../../shared/components/SimpleSelect';
import { MonitorMultiFilterSelect as MultiFilterSelect } from './monitor/MonitorFilterSelect';
import { TablePage } from '../../shared/components/TablePage';
import { STORAGE_KEYS } from '../../shared/storageKeys';
import { CreateAccountModal } from './accounts/CreateAccountModal';
import { EditAccountModal } from './accounts/EditAccountModal';
import { useAccountTableColumns } from './accounts/useAccountTableColumns';
import {
  ACCOUNT_POOL_ADJUSTMENT_CONFIG_KEY,
  ACCOUNT_POOL_ADJUSTMENT_SHOW_5H_CONFIG_KEY,
  LEGACY_ACCOUNT_POOL_ADJUSTMENT_CONFIG_KEY,
  OPENAI_PLUGIN_ID,
  accountPoolDisplayUsageWindows,
  parseAccountPoolAdjustmentPlans,
  shouldShowAccountPoolAdjustedBaseFiveHour,
} from './accounts/accountPoolAdjustment';
import { BulkEditAccountModal } from './accounts/BulkEditAccountModal';
import { BulkAccountTestModal } from './accounts/BulkAccountTestModal';
import { BulkRefreshProgressModal } from './accounts/BulkRefreshProgressModal';
import { ImportConfigModal } from './accounts/ImportConfigModal';
import {
  CompatImportModal,
  type CompatImportFormat,
  type CompatImportInput,
  type CompatImportProgress,
  type CompatImportRTResult,
} from './accounts/CompatImportModal';
import { AccountsTableSection } from './accounts/AccountsTableSection';
import {
  getBulkEditInitialValues,
  type BulkEditPatch,
  type BulkEditSelection,
} from './accounts/bulkEditSupport';
import { getPlatformPluginMap, parseAccountImportItems } from './accounts/accountUtils';
import type {
  AccountResp,
  CreateAccountReq,
  UpdateAccountReq,
  BulkOpResp,
  AccountExportFile,
  AccountExportItem,
  PagedData,
} from '../../shared/types';

import {
  AccountCapacityStore,
  AccountSelectionStore,
  mergeCachedUsageWindows,
  renderAccountTypeFilterOption,
  shouldExpandUsageWindows,
  runAfterInputFrame,
  useLatestRef,
  type AccountTableSortDirection,
  type AccountTypeFilterOption,
  type AccountUsageData,
  type AccountUsageInfo,
  type AccountUsageWindowCache,
} from './accounts/AccountPageSupport';
import {
  useAccountModalPerfMonitor,
  useAccountModalRootIsolation,
  useAccountSelectionPerfMonitor,
  useAccountToolbarMenuPerfMonitor,
  useMeasuredElementHeight,
  type AccountToolbarMenuPerfTarget,
} from './accounts/accountPagePerf';

const ACCOUNT_AUTO_REFRESH_STORAGE_KEY = STORAGE_KEYS.ui.adminAccountsAutoRefresh;

const ACCOUNT_USAGE_REFRESHING_POLL_MS = 1000;
const ACCOUNT_AUTO_REFRESH_OPTIONS = [0, 5, 15, 30] as const;
const ACCOUNT_PRIORITY_SORT_KEY = 'priority';
const ACCOUNT_MODAL_TABLE_PLACEHOLDER_MIN_HEIGHT = 320;
const RT_IMPORT_CONCURRENCY = 5;

type RefreshTokenExchangeResult = CompatImportRTResult & {
  accountType?: string;
  credentials?: Record<string, string>;
};

const ACCOUNT_WORKING_STATE_FILTER = 'working';
const ACCOUNT_FAMILY_LIMITED_STATE_FILTER = 'family_limited';
const ACCOUNT_WORKING_REFETCH_THROTTLE_MS = 750;
const ACCOUNT_STATUS_FILTER_REFETCH_THROTTLE_MS = 750;
const ACCOUNT_CHANGE_BATCH_FALLBACK_MS = 250;
const ACCOUNT_USAGE_SNAPSHOT_MAX_ACCOUNTS = 5000;
const EMPTY_ACCOUNT_ROWS: AccountResp[] = [];
// 多选筛选的标签拼接：未选择任何项时回退到"全部"文案（即不筛选）。
function joinAccountFilterLabels(
  selected: readonly string[],
  labelByKey: ReadonlyMap<string, string>,
  allLabel: string,
  missingLabel?: (key: string) => string,
): string {
  if (selected.length === 0) return allLabel;
  return selected.map((key) => labelByKey.get(key) ?? missingLabel?.(key) ?? key).join(', ');
}

function accountStateFilterIncludes(value: string, state: string): boolean {
  return value.split(',').some((item) => item.trim() === state);
}

function accountUsageInfoHasContent(usage: AccountUsageInfo | undefined) {
  if (!usage) return false;
  return Boolean(
    (Array.isArray(usage.windows) && usage.windows.length > 0)
    || usage.credits
    || usage.today_stats,
  );
}

export default function AccountsPageContent() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { platforms, platformName: resolvePlatformName, oauthPlanFilters, isLoading: platformsLoading } = usePlatforms();
  const platformNameRef = useLatestRef(resolvePlatformName);
  const platformName = useCallback((platform: string) => platformNameRef.current(platform), [platformNameRef]);
  // 平台显示名（插件 display_name）更新时，query 结构共享可能保持 platforms 数组身份不变；
  // key 中编入解析出的名称，确保依赖它的 memo（筛选选项、表格列）在名称变化时也会重算。
  const platformsKey = platforms.map((platform) => `${platform}${platformName(platform)}`).join('\u0000');
  const openAICompatImportEnabled = platforms.includes('openai');
  const { data: openAIPluginConfig } = useQuery({
    queryKey: queryKeys.pluginConfig(OPENAI_PLUGIN_ID),
    queryFn: () => pluginsApi.getConfig(OPENAI_PLUGIN_ID),
    enabled: openAICompatImportEnabled,
    meta: { globalLoading: false },
  });
  const accountPoolAdjustmentConfig = openAIPluginConfig?.config?.[ACCOUNT_POOL_ADJUSTMENT_CONFIG_KEY]
    ?? openAIPluginConfig?.config?.[LEGACY_ACCOUNT_POOL_ADJUSTMENT_CONFIG_KEY];
  const accountPoolAdjustmentPlans = useMemo(
    () => parseAccountPoolAdjustmentPlans(accountPoolAdjustmentConfig),
    [accountPoolAdjustmentConfig],
  );
  const showAccountPoolAdjustedBaseFiveHour = shouldShowAccountPoolAdjustedBaseFiveHour(
    openAIPluginConfig?.config?.[ACCOUNT_POOL_ADJUSTMENT_SHOW_5H_CONFIG_KEY],
  );
  const { toast } = useToast();

  const applyTokenRefreshResult = useCallback((
    id: number,
    result: Awaited<ReturnType<typeof accountsApi.refreshToken>>,
  ) => {
    queryClient.setQueriesData<PagedData<AccountResp>>(
      { queryKey: queryKeys.accounts() },
      (old) => {
        if (!old?.list?.length) return old;

        let matched = false;
        const list = old.list.map((account) => {
          if (account.id !== id) return account;
          matched = true;
          return {
            ...account,
            ...(result.email !== undefined ? { email: result.email } : {}),
            credentials: {
              ...account.credentials,
              ...(result.plan_type !== undefined ? { plan_type: result.plan_type } : {}),
              ...(result.email !== undefined ? { email: result.email } : {}),
              ...(result.subscription_active_until !== undefined
                ? { subscription_active_until: result.subscription_active_until }
                : {}),
            },
          };
        });

        return matched ? { ...old, list } : old;
      },
    );
  }, [queryClient]);

  const PLATFORM_ITEMS = useMemo<SimpleSelectOption[]>(() => platforms.map((p) => ({
    key: p,
    label: platformName(p),
    textValue: platformName(p),
  })), [platformName, platforms, platformsKey]);

  const STATE_OPTIONS = useMemo(() => [
    { id: ACCOUNT_WORKING_STATE_FILTER, label: t('status.working', '工作中') },
    { id: 'active', label: t('status.active') },
    { id: ACCOUNT_FAMILY_LIMITED_STATE_FILTER, label: t('accounts.family_limited_label', '家族限流中') },
    { id: 'rate_limited', label: t('status.rate_limited', '限流中') },
    { id: 'degraded', label: t('status.degraded', '降级中') },
    { id: 'disabled', label: t('status.disabled') },
  ], [t]);

  // 筛选状态
  const { page, setPage, pageSize, setPageSize } = usePagination(20, 'admin.accounts');
  const { filters, updateFilters } = useAccountFilters();
  const { keyword, platforms: selectedPlatformFilters, states: selectedStateFilters, accountTypes: selectedAuthFilters, prioritySort: prioritySortDir } = filters;
  const selectedPlanFilters = useMemo(() => filters.plans.map(accountPlanFilterId), [filters.plans]);
  const groupID = typeof filters.group === 'number' ? filters.group : null;
  const refreshPoolOptions = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: queryKeys.accountPools() });
  }, [queryClient]);
  const selectedProxyFilters = useMemo(() => filters.proxyIds.map(String), [filters.proxyIds]);
  const platformFilter = selectedPlatformFilters.join(',');
  const stateFilter = selectedStateFilters.join(',');
  const debouncedKeyword = useDebouncedValue(keyword.trim(), REMOTE_SEARCH_DEBOUNCE_MS);
  const { data: allGroups } = useQuery({
    queryKey: queryKeys.groups('account-options'),
    queryFn: groupsApi.listAll,
  });
  const groupMap = useMemo(
    () => new Map((allGroups ?? []).map((group) => [group.id, group.name])),
    [allGroups],
  );
  const filterQuery = useMemo(() => accountFiltersToQuery(filters), [filters]);
  const setKeyword = useCallback((value: string) => updateFilters({ keyword: value }), [updateFilters]);
  const sortBy = prioritySortDir ? ACCOUNT_PRIORITY_SORT_KEY : '';
  const sortDir: AccountTableSortDirection = prioritySortDir || 'desc';

  // 自动刷新
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(ACCOUNT_AUTO_REFRESH_STORAGE_KEY, 0, ACCOUNT_AUTO_REFRESH_OPTIONS); // 秒，0=关闭

  // 弹窗状态
  const [showCreateModal, setShowCreateModal] = useState(false);
  const [showImportConfigModal, setShowImportConfigModal] = useState(false);
  const [showCompatImportModal, setShowCompatImportModal] = useState(false);
  const [editingAccount, setEditingAccount] = useState<AccountResp | null>(null);
  const [deletingAccount, setDeletingAccount] = useState<AccountResp | null>(null);
  const [testSessions, setTestSessions] = useState<Array<{ id: number; bulk: boolean; accounts: AccountResp[] }>>([]);
  const [visibleTestSession, setVisibleTestSession] = useState<number | null>(null);
  const nextTestSessionId = useRef(0);
  const [statsAccountId, setStatsAccountId] = useState<number | null>(null);

  // 批量选择状态
  const selectionStoreRef = useRef<AccountSelectionStore | null>(null);
  if (selectionStoreRef.current === null) {
    selectionStoreRef.current = new AccountSelectionStore();
  }
  const selectionStore = selectionStoreRef.current;
  const capacityStoreRef = useRef<AccountCapacityStore | null>(null);
  if (capacityStoreRef.current === null) {
    capacityStoreRef.current = new AccountCapacityStore();
  }
  const capacityStore = capacityStoreRef.current;
  const [pendingToggleIds, setPendingToggleIds] = useState<Set<number>>(() => new Set());
  const pendingToggleIdsRef = useRef(pendingToggleIds);
  pendingToggleIdsRef.current = pendingToggleIds;
  const [bulkEditSelection, setBulkEditSelection] = useState<BulkEditSelection | null>(null);
  const [bulkDeleteIds, setBulkDeleteIds] = useState<number[] | null>(null);
  const [bulkRefreshTargets, setBulkRefreshTargets] = useState<{ id: number; name: string }[] | null>(null);
  const isAnyAccountModalOpen = showCreateModal
    || showImportConfigModal
    || showCompatImportModal
    || editingAccount !== null
    || deletingAccount !== null
    || bulkEditSelection !== null
    || bulkDeleteIds !== null
    || bulkRefreshTargets !== null
    || visibleTestSession !== null
    || statsAccountId !== null;
  useAccountModalRootIsolation(isAnyAccountModalOpen);
  const markModalOpenStart = useAccountModalPerfMonitor(isAnyAccountModalOpen);
  const runSelectionPerf = useAccountSelectionPerfMonitor();
  const markToolbarMenuOpenStart = useAccountToolbarMenuPerfMonitor();
  const [accountsTableFrameRef, accountsTableHeightRef] = useMeasuredElementHeight<HTMLDivElement>();
  const shouldRenderAccountsTable = !isAnyAccountModalOpen;
  const accountsTablePlaceholderHeight = Math.max(
    shouldRenderAccountsTable ? 0 : accountsTableHeightRef.current,
    ACCOUNT_MODAL_TABLE_PLACEHOLDER_MIN_HEIGHT,
  );
  const clearSelection = useCallback(() => {
    selectionStore.clear();
  }, [selectionStore]);

  // 切换筛选/分页时清空选择，避免不可见行仍被选中导致误操作
  useEffect(() => {
    selectionStore.clear();
  }, [filters, page, pageSize, selectionStore]);

  const accountListQueryKey = useMemo(
    () => queryKeys.accounts({ page, page_size: pageSize, keyword: debouncedKeyword, ...filterQuery }),
    [debouncedKeyword, filterQuery, page, pageSize],
  );

  // 查询账号列表
  const {
    data,
    isLoading,
    isFetching: isAccountsFetching,
    isPlaceholderData: isAccountsPlaceholderData,
    refetch: refetchAccounts,
  } = useQuery({
    queryKey: accountListQueryKey,
    queryFn: () =>
      accountsApi.list({
        page,
        page_size: pageSize,
        keyword: debouncedKeyword || undefined,
        ...filterQuery,
      }),
    // Keep pagination smooth, but never render another group's editable rows.
    placeholderData: (previous, query) => {
      const scope = query?.queryKey[1] as AccountListFilter | undefined;
      return scope?.group_id === filterQuery.group_id && scope?.ungrouped === filterQuery.ungrouped
        && scope?.pool === filterQuery.pool ? previous : undefined;
    },
    meta: { globalLoading: false },
  });
  const refreshAccounts = useCallback(() => {
    void refetchAccounts({ cancelRefetch: false });
  }, [refetchAccounts]);
  const stateFilterRef = useLatestRef(stateFilter);
  const workingRefetchTimerRef = useRef<number | null>(null);
  const statusFilterRefetchTimerRef = useRef<number | null>(null);
  const forcedAccountRefreshRef = useRef(false);
  const scheduleWorkingAccountsRefresh = useCallback(() => {
    if (typeof window === 'undefined') return;
    if (!accountStateFilterIncludes(stateFilterRef.current, ACCOUNT_WORKING_STATE_FILTER)) return;
    if (workingRefetchTimerRef.current != null) return;
    workingRefetchTimerRef.current = window.setTimeout(() => {
      workingRefetchTimerRef.current = null;
      if (!accountStateFilterIncludes(stateFilterRef.current, ACCOUNT_WORKING_STATE_FILTER)) return;
      void refetchAccounts({ cancelRefetch: false });
    }, ACCOUNT_WORKING_REFETCH_THROTTLE_MS);
  }, [refetchAccounts, stateFilterRef]);
  const scheduleFilteredAccountsRefresh = useCallback((force = false) => {
    if (typeof window === 'undefined') return;
    forcedAccountRefreshRef.current ||= force;
    if (!forcedAccountRefreshRef.current && !stateFilterRef.current) return;
    if (statusFilterRefetchTimerRef.current != null) return;
    statusFilterRefetchTimerRef.current = window.setTimeout(() => {
      statusFilterRefetchTimerRef.current = null;
      const forced = forcedAccountRefreshRef.current;
      forcedAccountRefreshRef.current = false;
      if (!forced && !stateFilterRef.current) return;
      void queryClient.invalidateQueries({
        queryKey: queryKeys.accounts(),
        refetchType: 'active',
      });
    }, ACCOUNT_STATUS_FILTER_REFETCH_THROTTLE_MS);
  }, [queryClient, stateFilterRef]);
  useEffect(() => () => {
    if (workingRefetchTimerRef.current != null) {
      window.clearTimeout(workingRefetchTimerRef.current);
      workingRefetchTimerRef.current = null;
    }
    if (statusFilterRefetchTimerRef.current != null) {
      window.clearTimeout(statusFilterRefetchTimerRef.current);
      statusFilterRefetchTimerRef.current = null;
    }
  }, []);
  const rows = data?.list ?? EMPTY_ACCOUNT_ROWS;
  const handleToolbarMenuOpenChange = useCallback((target: AccountToolbarMenuPerfTarget, isOpen: boolean) => {
    if (!isOpen) return;
    markToolbarMenuOpenStart(target, rows.length);
  }, [markToolbarMenuOpenStart, rows.length]);
  const accountSnapshotRef = useRef<Map<number, AccountResp>>(new Map());
  useEffect(() => {
    const selectedIds = new Set(selectionStore.getSelectedIds());
    const nextSnapshots = new Map<number, AccountResp>();
    for (const [id, row] of accountSnapshotRef.current) {
      if (selectedIds.has(id)) {
        nextSnapshots.set(id, row);
      }
    }
    for (const row of rows) {
      nextSnapshots.set(row.id, row);
    }
    accountSnapshotRef.current = nextSnapshots;
  }, [rows, selectionStore]);
  const visibleAccountIds = useMemo(() => rows.map((row) => row.id), [rows]);
  const visibleAccountIdsKey = useMemo(() => visibleAccountIds.join(','), [visibleAccountIds]);
  const visibleAccountIdsRef = useRef<number[]>(visibleAccountIds);
  const visibleAccountIdSetRef = useRef<Set<number>>(new Set(visibleAccountIds));
  useEffect(() => {
    visibleAccountIdsRef.current = visibleAccountIds;
    visibleAccountIdSetRef.current = new Set(visibleAccountIds);
  }, [visibleAccountIds, visibleAccountIdsKey]);
  const pendingCapacityUpdatesRef = useRef<Map<number, number>>(new Map());
  const capacityUpdateFrameRef = useRef<number | null>(null);
  const flushPendingCapacityUpdates = useCallback(() => {
    capacityUpdateFrameRef.current = null;
    const updates = pendingCapacityUpdatesRef.current;
    if (updates.size === 0) return;
    pendingCapacityUpdatesRef.current = new Map();
    capacityStore.setMany(updates);
  }, [capacityStore]);
  const queueCapacityUpdate = useCallback((accountId: number, currentConcurrency: number) => {
    pendingCapacityUpdatesRef.current.set(accountId, currentConcurrency);
    if (typeof window === 'undefined') {
      flushPendingCapacityUpdates();
      return;
    }
    if (capacityUpdateFrameRef.current != null) return;
    capacityUpdateFrameRef.current = window.requestAnimationFrame(flushPendingCapacityUpdates);
  }, [flushPendingCapacityUpdates]);
  useEffect(() => () => {
    if (capacityUpdateFrameRef.current != null) {
      window.cancelAnimationFrame(capacityUpdateFrameRef.current);
      capacityUpdateFrameRef.current = null;
    }
    pendingCapacityUpdatesRef.current.clear();
  }, []);
  const pendingAccountChangesRef = useRef<Map<number, AdminServerEvent[]>>(new Map());
  const accountChangeFrameRef = useRef<number | null>(null);
  const accountChangeFallbackTimerRef = useRef<number | null>(null);
  const cancelPendingAccountFlush = useCallback(() => {
    if (typeof window === 'undefined') return;
    if (accountChangeFrameRef.current != null) {
      window.cancelAnimationFrame(accountChangeFrameRef.current);
      accountChangeFrameRef.current = null;
    }
    if (accountChangeFallbackTimerRef.current != null) {
      window.clearTimeout(accountChangeFallbackTimerRef.current);
      accountChangeFallbackTimerRef.current = null;
    }
  }, []);
  const flushPendingAccountChanges = useCallback(() => {
    cancelPendingAccountFlush();
    const updates = pendingAccountChangesRef.current;
    if (updates.size === 0) return;
    pendingAccountChangesRef.current = new Map();
    queryClient.setQueriesData<PagedData<AccountResp>>(
      { queryKey: queryKeys.accounts() },
      (old) => {
        if (!old?.list?.length) return old;
        let matched = false;
        const list = old.list.map((account) => {
          const events = updates.get(account.id);
          if (!events?.length) return account;
          matched = true;
          return events.reduce(applyAccountChangeToRow, account);
        });
        return matched ? { ...old, list } : old;
      },
    );
  }, [cancelPendingAccountFlush, queryClient]);
  const queueAccountChange = useCallback((accountId: number, event: AdminServerEvent) => {
    const pending = pendingAccountChangesRef.current.get(accountId);
    if (pending) {
      pending.push(event);
    } else {
      pendingAccountChangesRef.current.set(accountId, [event]);
    }
    if (typeof window === 'undefined') {
      flushPendingAccountChanges();
      return;
    }
    if (accountChangeFrameRef.current != null) return;
    accountChangeFrameRef.current = window.requestAnimationFrame(flushPendingAccountChanges);
    accountChangeFallbackTimerRef.current = window.setTimeout(
      flushPendingAccountChanges,
      ACCOUNT_CHANGE_BATCH_FALLBACK_MS,
    );
  }, [flushPendingAccountChanges]);
  useEffect(() => () => {
    cancelPendingAccountFlush();
    pendingAccountChangesRef.current.clear();
  }, [cancelPendingAccountFlush]);

  const applyCapacityData = useCallback((nextData: { accounts: Record<string, number> }) => {
    capacityStore.setCounts(nextData.accounts);
  }, [capacityStore]);
  const refreshVisibleCapacity = useCallback(async () => {
    const ids = visibleAccountIdsRef.current;
    if (ids.length === 0) return;
    try {
      const nextData = await accountsApi.capacity(ids);
      runAfterInputFrame(() => applyCapacityData(nextData));
    } catch {
      // Ignore transient refresh errors; the next tick will retry.
    }
  }, [applyCapacityData]);
  useEffect(() => {
    void refreshVisibleCapacity();
  }, [refreshVisibleCapacity, visibleAccountIdsKey]);
  useEffect(() => {
    if (typeof window === 'undefined') {
      return undefined;
    }
    return subscribeAdminEvents((event) => {
      if (event.type === 'connected' || event.type === 'admin_events.reconnected' || event.type === 'admin_events.gap') {
        cancelPendingAccountFlush();
        pendingAccountChangesRef.current.clear();
        void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
        void refreshVisibleCapacity();
        return;
      }
      if (event.type === 'account.changed') {
        const accountId = Number(event.account_id);
        if (!Number.isFinite(accountId) || accountId <= 0) return;
        queueAccountChange(accountId, event);
        if (accountChangeNeedsListRefresh(event)) scheduleFilteredAccountsRefresh(true);
        const familyCooldownChangesFilteredState = (
          event.family_cooldown_action === 'upsert'
          || event.family_cooldown_action === 'clear'
        ) && (
          accountStateFilterIncludes(stateFilterRef.current, 'active')
          || accountStateFilterIncludes(stateFilterRef.current, ACCOUNT_FAMILY_LIMITED_STATE_FILTER)
        );
        if (isAccountState(event.state) || familyCooldownChangesFilteredState) {
          scheduleFilteredAccountsRefresh();
        }
        return;
      }
      if (event.type !== 'account_capacity.changed') return;
      const accountId = Number(event.account_id);
      const currentConcurrency = Number(event.current_concurrency);
      if (!Number.isFinite(accountId) || !Number.isFinite(currentConcurrency)) return;
      if (accountStateFilterIncludes(stateFilterRef.current, ACCOUNT_WORKING_STATE_FILTER)) {
        scheduleWorkingAccountsRefresh();
      }
      if (!visibleAccountIdSetRef.current.has(accountId)) return;
      queueCapacityUpdate(accountId, currentConcurrency);
    });
  }, [cancelPendingAccountFlush, queryClient, queueCapacityUpdate, queueAccountChange, refreshVisibleCapacity, scheduleFilteredAccountsRefresh, scheduleWorkingAccountsRefresh, stateFilterRef]);
  const importConfigQuery = useQuery({
    queryKey: queryKeys.accountImportConfig(),
    queryFn: accountsApi.getImportConfig,
    enabled: showImportConfigModal,
  });
  const importConfigMutation = useMutation({
    mutationFn: accountsApi.updateImportConfig,
    onSuccess: (result) => {
      queryClient.setQueryData(queryKeys.accountImportConfig(), result);
      toast('success', t('accounts.import_config_saved'));
      setShowImportConfigModal(false);
    },
    onError: (err: Error) => toast('error', err.message),
  });

  // 代理列表用于顶部筛选器和导入配置；之前的“代理”表格列已移除。
  const { data: allProxiesData } = useQuery({
    queryKey: queryKeys.proxiesAll(),
    queryFn: () => proxiesApi.list(FETCH_ALL_PARAMS),
  });

  // 查询用量窗口
  const usageWindowCacheRef = useRef<AccountUsageWindowCache>(new Map());
  const accountUsageQueryKey = useMemo(
    () => queryKeys.accountUsage(platformFilter, visibleAccountIdsKey),
    [platformFilter, visibleAccountIdsKey],
  );
  const forceUsageRefreshRef = useRef(false);
  const {
    data: rawUsageData,
    dataUpdatedAt: rawUsageDataUpdatedAt,
    isFetching: isUsageFetching,
    refetch: refetchAccountUsage,
  } = useQuery({
    queryKey: accountUsageQueryKey,
    queryFn: () => {
      const forceRefresh = forceUsageRefreshRef.current;
      forceUsageRefreshRef.current = false;
      return accountsApi.usage(platformFilter || '', visibleAccountIds, { refresh: forceRefresh });
    },
    enabled: visibleAccountIds.length > 0,
    meta: { globalLoading: false },
    refetchInterval: (query) => {
      if (query.state.status === 'error') return 5000;
      return query.state.data?.refreshing ? ACCOUNT_USAGE_REFRESHING_POLL_MS : false;
    },
    refetchIntervalInBackground: false,
  });
  const refreshAccountUsage = useCallback((options?: { refresh?: boolean }) => {
    if (visibleAccountIdsRef.current.length === 0) return;
    forceUsageRefreshRef.current = Boolean(options?.refresh);
    void refetchAccountUsage({ cancelRefetch: true }).finally(() => {
      if (options?.refresh) {
        forceUsageRefreshRef.current = false;
      }
    });
  }, [refetchAccountUsage]);
  const refreshAccountOverview = useCallback(() => {
    refreshAccounts();
    refreshAccountUsage({ refresh: true });
  }, [refreshAccountUsage, refreshAccounts]);
  const usageMerge = useMemo(
    () => mergeCachedUsageWindows(rawUsageData as AccountUsageData | undefined, usageWindowCacheRef.current, rawUsageDataUpdatedAt),
    [rawUsageData, rawUsageDataUpdatedAt],
  );
  const usageWasRefreshingRef = useRef(false);
  useEffect(() => {
    const refreshing = Boolean(usageMerge.data?.refreshing);
    if (usageWasRefreshingRef.current && !refreshing) {
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
    }
    usageWasRefreshingRef.current = refreshing;
  }, [queryClient, usageMerge.data?.refreshing]);
  useEffect(() => {
    usageWindowCacheRef.current = usageMerge.cache;
  }, [usageMerge.cache]);
  const usageAccountSnapshotRef = useRef<Map<string, AccountUsageInfo>>(new Map());
  useEffect(() => {
    const accounts = usageMerge.data?.accounts;
    if (!accounts) return;

    const snapshot = usageAccountSnapshotRef.current;
    const keepExistingOnEmpty = Boolean(usageMerge.data?.refreshing) || isUsageFetching;
    for (const [accountId, usage] of Object.entries(accounts)) {
      if (!accountUsageInfoHasContent(usage)) {
        if (!keepExistingOnEmpty) {
          snapshot.delete(accountId);
        }
        continue;
      }
      snapshot.delete(accountId);
      snapshot.set(accountId, usage);
    }

    if (snapshot.size <= ACCOUNT_USAGE_SNAPSHOT_MAX_ACCOUNTS) return;
    const visibleKeys = new Set(visibleAccountIdsRef.current.map(String));
    for (const accountId of snapshot.keys()) {
      if (snapshot.size <= ACCOUNT_USAGE_SNAPSHOT_MAX_ACCOUNTS) break;
      if (!visibleKeys.has(accountId)) {
        snapshot.delete(accountId);
      }
    }
  }, [isUsageFetching, usageMerge.data]);
  const usageData = useMemo(() => {
    const data = usageMerge.data;
    if (rows.length === 0) return data;

    const liveAccounts = data?.accounts;
    const snapshot = usageAccountSnapshotRef.current;
    const accounts: Record<string, AccountUsageInfo> = {};
    let hasAccounts = false;
    const keepSnapshot = isUsageFetching || Boolean(data?.refreshing) || !data;

    for (const row of rows) {
      const key = String(row.id);
      const liveUsage = liveAccounts?.[key];
      const snapshotUsage = snapshot.get(key);
      const usage = accountUsageInfoHasContent(liveUsage)
        ? liveUsage
        : keepSnapshot && snapshotUsage
          ? snapshotUsage
          : liveUsage;
      if (!usage) continue;
      accounts[key] = usage;
      hasAccounts = true;
    }

    if (!hasAccounts && !data) return undefined;
    return data ? { ...data, accounts } : { accounts };
  }, [isUsageFetching, rows, usageMerge.data]);
  const expandedUsageRowIds = useMemo(() => {
    const usageAccounts = usageData?.accounts;
    if (!usageAccounts) return new Set<number>();

    const nextExpandedIds = new Set<number>();
    for (const row of rows) {
      const windows = accountPoolDisplayUsageWindows(
        row,
        usageAccounts[String(row.id)]?.windows,
        accountPoolAdjustmentPlans,
        showAccountPoolAdjustedBaseFiveHour,
      );
      if (shouldExpandUsageWindows(windows)) {
        nextExpandedIds.add(row.id);
      }
    }
    return nextExpandedIds;
  }, [accountPoolAdjustmentPlans, rows, showAccountPoolAdjustedBaseFiveHour, usageData?.accounts]);

  // 创建账号
  const createMutation = useCrudMutation({
    mutationFn: (data: CreateAccountReq) => accountsApi.create(data),
    successMessage: t('accounts.create_success'),
    queryKey: queryKeys.accounts(),
    onSuccess: () => {
      setShowCreateModal(false);
      refreshPoolOptions();
      // 创建账号后立即刷新用量窗口
      queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
    },
  });

  // 导出账号：有选中项时仅导出选中账号；否则按当前筛选条件导出。
  const importInputRef = useRef<HTMLInputElement>(null);
  const [isCompatImportPending, setIsCompatImportPending] = useState(false);
  const exportMutation = useMutation({
    mutationFn: () => {
      const selectedAccountIds = selectionStore.getSelectedIds();
      if (selectedAccountIds.length > 0) {
        return accountsApi.export({ ids: selectedAccountIds });
      }
      return accountsApi.export({
        keyword: debouncedKeyword || undefined,
        ...accountFiltersToQuery(filters),
      });
    },
    onSuccess: (file: AccountExportFile) => {
      // 触发浏览器下载，文件名使用北京时间便于用户辨识。
      const blob = new Blob([JSON.stringify(file, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      const parts = new Intl.DateTimeFormat('en-GB', {
        timeZone: 'Asia/Shanghai',
        year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit',
        hour12: false,
      }).formatToParts(new Date());
      const pick = (type: string) => parts.find((p) => p.type === type)?.value ?? '';
      const ts = `${pick('year')}${pick('month')}${pick('day')}${pick('hour')}${pick('minute')}${pick('second')}`;
      a.href = url;
      a.download = `airgate-accounts-${ts}.json`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      toast('success', t('accounts.export_success', { count: file.count }));
    },
    onError: (err: Error) => toast('error', err.message),
  });

  // 导入账号
  const importMutation = useMutation({
    mutationFn: (accounts: AccountExportItem[]) => accountsApi.import(accounts),
    onSuccess: (res) => {
      refreshPoolOptions();
      queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
      if (res.failed > 0) {
        toast('warning', t('accounts.import_partial', { imported: res.imported, failed: res.failed }));
      } else {
        toast('success', t('accounts.import_success', { count: res.imported }));
      }
    },
    onError: (err: Error) => toast('error', err.message),
  });

  async function handleImportFile(event: React.ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    // 重置 input，允许重复选择同一文件
    if (importInputRef.current) importInputRef.current.value = '';
    if (!file) return;

    try {
      const parsed = JSON.parse(await file.text());
      const accounts = parseAccountImportItems(parsed);
      if (!accounts) {
        toast('error', t('accounts.import_invalid'));
        return;
      }
      importMutation.mutate(accounts);
    } catch {
      toast('error', t('accounts.import_invalid'));
    }
  }

  async function handleCompatImport(
    format: CompatImportFormat,
    inputs: CompatImportInput[],
    onProgress: (progress: CompatImportProgress) => void,
  ): Promise<boolean> {
    setIsCompatImportPending(true);
    try {
      const pluginMap = await getPlatformPluginMap();
      const openAIPluginID = pluginMap.get('openai');
      if (!openAIPluginID) {
        toast('error', t('accounts.import_invalid'));
        return false;
      }

      let compatFormat: CompatImportFormat = format;
      let compatInputs = inputs;
      let refreshFailedCount = 0;
      if (format === 'refresh_token') {
        const refreshTokens = inputs.flatMap((input, index) => {
          const token = input.content.trim();
          return token ? [{ index: index + 1, name: input.name, token }] : [];
        });
        let done = 0;
        let success = 0;
        let failed = 0;
        const progressResults: Array<CompatImportRTResult | undefined> = Array.from({ length: refreshTokens.length });
        const emitProgress = () => onProgress({
          done,
          failed,
          results: progressResults.filter((item): item is CompatImportRTResult => item != null),
          success,
          total: refreshTokens.length,
        });
        emitProgress();
        const refreshResults = await mapWithConcurrency<(typeof refreshTokens)[number], RefreshTokenExchangeResult>(
          refreshTokens,
          RT_IMPORT_CONCURRENCY,
          async (item, resultIndex) => {
            let result: RefreshTokenExchangeResult;
            try {
              const imported = await pluginsApi.rpc<{
                account_type?: string;
                account_name?: string;
                credentials?: Record<string, string>;
              }>(openAIPluginID, 'oauth/import-refresh', { refresh_token: item.token });
              if (!imported.credentials) {
                throw new Error(t('accounts.import_invalid'));
              }
              success += 1;
              result = {
                index: item.index,
                name: item.name,
                accountType: imported.account_type,
                accountName: imported.account_name || imported.credentials.email,
                credentials: imported.credentials,
                status: 'ok',
              };
            } catch (error) {
              failed += 1;
              const rawMessage = error instanceof Error ? error.message : t('accounts.import_invalid');
              result = {
                index: item.index,
                name: item.name,
                status: 'failed',
                error: item.token ? rawMessage.split(item.token).join('[redacted]') : rawMessage,
              };
            }
            done += 1;
            progressResults[resultIndex] = result;
            emitProgress();
            return result;
          },
        );
        compatInputs = refreshResults.flatMap((item, index) => {
          if (item.status !== 'ok' || !item.credentials) return [];
          return [{
            name: `refresh-token-${String(index + 1).padStart(3, '0')}.json`,
            content: JSON.stringify({
              type: item.accountType || 'oauth',
              credentials: item.credentials,
            }),
          }];
        });
        refreshFailedCount = refreshResults.length - compatInputs.length;
        if (!compatInputs.length) {
          toast('error', t('accounts.import_invalid'));
          return false;
        }
        if (refreshFailedCount > 0) {
          toast('warning', t('accounts.import_rt_issues', { count: refreshFailedCount }));
        }
        compatFormat = 'account_json';
      }

      const result = await accountsApi.importCompatible('openai', compatFormat, compatInputs);

      if (result.issues?.length) {
        toast('warning', t('accounts.import_compat_issues', {
          count: result.issues.length,
        }));
      }

      refreshPoolOptions();
      queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
      if (result.failed > 0) {
        toast('warning', t('accounts.import_partial', { imported: result.imported, failed: result.failed }));
      } else {
        toast('success', t('accounts.import_success', { count: result.imported }));
      }
      return result.imported > 0 && format !== 'refresh_token';
    } catch (error) {
      toast('error', error instanceof Error ? error.message : t('accounts.import_invalid'));
      return false;
    } finally {
      setIsCompatImportPending(false);
    }
  }

  // 更新账号
  const updateMutation = useCrudMutation({
    mutationFn: ({ id, data }: { id: number; data: UpdateAccountReq }) =>
      accountsApi.update(id, data),
    successMessage: t('accounts.update_success'),
    queryKey: queryKeys.accounts(),
    onSuccess: () => {
      refreshPoolOptions();
      setEditingAccount(null);
    },
  });

  // 删除账号
  const deleteMutation = useCrudMutation({
    mutationFn: (id: number) => accountsApi.delete(id),
    successMessage: t('accounts.delete_success'),
    queryKey: queryKeys.accounts(),
    onSuccess: (_data, id) => {
      refreshPoolOptions();
      selectionStore.setRow(id, false);
      setDeletingAccount(null);
    },
  });

  // 切换调度状态。这里做乐观更新，避免开关先跳回旧状态再等列表刷新。
  const toggleMutation = useMutation({
    mutationFn: (id: number) => accountsApi.toggleScheduling(id),
    onMutate: async (id) => {
      setPendingToggleIds((prev) => new Set(prev).add(id));
      await queryClient.cancelQueries({ queryKey: queryKeys.accounts() });
      const previous = queryClient.getQueriesData<PagedData<AccountResp>>({ queryKey: queryKeys.accounts() });

      queryClient.setQueriesData<PagedData<AccountResp>>({ queryKey: queryKeys.accounts() }, (old) => {
        if (!old?.list) return old;
        return {
          ...old,
          list: old.list.map((account) => (
            account.id === id
              ? {
                  ...account,
                  state: (account.state === 'disabled' ? 'active' : 'disabled') as AccountResp['state'],
                  state_until: undefined,
                }
              : account
          )),
        };
      });

      return { previous };
    },
    onSuccess: (res, id) => {
      queryClient.setQueriesData<PagedData<AccountResp>>({ queryKey: queryKeys.accounts() }, (old) => {
        if (!old?.list) return old;
        return {
          ...old,
          list: old.list.map((account) => (
            account.id === id
              ? { ...account, state: res.state as AccountResp['state'], state_until: undefined }
              : account
          )),
        };
      });
    },
    onError: (err: Error, _id, context) => {
      context?.previous.forEach(([queryKey, value]) => {
        queryClient.setQueryData(queryKey, value);
      });
      toast('error', err.message);
    },
    onSettled: (_data, _error, id) => {
      setPendingToggleIds((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
  });

  // 刷新令牌：后端在 refresh_token 已失效但能从 access_token JWT 解析到 plan_type
  // 时，会以 reauth_warning 形式回传降级提示；此时提示用户重新授权而不是弹 success。
  const refreshTokenMutation = useMutation({
    mutationFn: (id: number) => accountsApi.refreshToken(id),
    onSuccess: (res, id) => {
      applyTokenRefreshResult(id, res);
      queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
      queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
      if (res?.reauth_warning) {
        toast('warning', t('accounts.refresh_token_reauth_warning'));
      } else {
        toast('success', t('accounts.refresh_token_success'));
      }
    },
    onError: (err: Error) => toast(isAccountMaintenanceWarning(err) ? 'warning' : 'error', err.message),
  });

  const clearRateLimitMarkersMutation = useMutation({
    mutationFn: (id: number) => accountsApi.clearFamilyCooldowns(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
      queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
      toast('success', t('accounts.clear_family_cooldowns_success'));
    },
    onError: (err: Error) => toast('error', err.message),
  });

  const toggleSchedulingMutateRef = useLatestRef(toggleMutation.mutate);
  const refreshTokenMutateRef = useLatestRef(refreshTokenMutation.mutate);
  const clearRateLimitMarkersMutateRef = useLatestRef(clearRateLimitMarkersMutation.mutate);
  const handleCreateAccount = useCallback(() => {
    markModalOpenStart('create', rows.length);
    setShowCreateModal(true);
  }, [markModalOpenStart, rows.length]);
  const handleToggleScheduling = useCallback((id: number) => {
    if (pendingToggleIdsRef.current.has(id)) return;
    toggleSchedulingMutateRef.current(id);
  }, [toggleSchedulingMutateRef]);
  const handleEditAccount = useCallback((row: AccountResp) => {
    markModalOpenStart('edit', rows.length);
    setEditingAccount(row);
  }, [markModalOpenStart, rows.length]);
  const handleDeleteAccount = useCallback((row: AccountResp) => {
    markModalOpenStart('delete', rows.length);
    setDeletingAccount(row);
  }, [markModalOpenStart, rows.length]);
  const handleTestAccount = useCallback((row: AccountResp) => {
    markModalOpenStart('test', rows.length);
    const id = ++nextTestSessionId.current;
    setTestSessions((sessions) => [...sessions, { id, bulk: false, accounts: [row] }]);
    setVisibleTestSession(id);
  }, [markModalOpenStart, rows.length]);
  const handleStatsAccount = useCallback((id: number) => {
    markModalOpenStart('stats', rows.length);
    setStatsAccountId(id);
  }, [markModalOpenStart, rows.length]);
  const handleRefreshToken = useCallback((id: number) => {
    refreshTokenMutateRef.current(id);
  }, [refreshTokenMutateRef]);
  const handleClearRateLimitMarkers = useCallback((id: number) => {
    clearRateLimitMarkersMutateRef.current(id);
  }, [clearRateLimitMarkersMutateRef]);
  const handleSortChange = useCallback((nextSortBy: string) => {
    if (nextSortBy !== ACCOUNT_PRIORITY_SORT_KEY) return;
    updateFilters((current) => ({ prioritySort: current.prioritySort === '' ? 'desc' : current.prioritySort === 'desc' ? 'asc' : '' }));
    setPage(1);
  }, [setPage, updateFilters]);

  // 批量操作通用的结果处理：全部成功 → success toast；部分成功 → warning；全部失败 → error。
  const handleBulkResult = (res: BulkOpResp, okKey: string) => {
    queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
    const total = res.success + res.failed;
    if (res.failed === 0) {
      toast('success', t(okKey, { count: res.success }));
    } else if (res.success === 0) {
      toast('error', t('accounts.bulk_all_failed'));
    } else {
      toast('warning', t('accounts.bulk_partial', { success: res.success, failed: res.failed, total }));
    }
    clearSelection();
  };

  // 批量更新
  const bulkUpdateMutation = useMutation({
    retry: false,
    mutationFn: async ({ membership, account_ids, ...patch }: BulkEditPatch & { account_ids: number[] }) => {
      const saved = membership && (membership.operation
        ? await routingApi.applyMemberPriorities(membership.groupID, account_ids, { ...membership.operation, pool: membership.pool })
        : await routingApi.saveGroupMembers(membership.groupID, account_ids.map((account_id) => ({ account_id, pool: membership.pool }))));
      // A relative offset must not be resubmitted if the independent account edit fails.
      if (saved && Object.keys(patch).length === 0) return { saved };
      try {
        const accounts = await accountsApi.bulkUpdate({ account_ids, ...patch });
        return { saved, accounts };
      } catch (error) {
        if (!saved) throw error;
        return { saved, accountError: error };
      }
    },
    onSuccess: ({ accounts, saved, accountError }, { account_ids, membership, group_ids }) => {
      if (membership?.pool || group_ids) refreshPoolOptions();
      if (accounts) {
        handleBulkResult(accounts, 'accounts.bulk_update_success');
      } else {
        void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
        clearSelection();
        if (!accountError) toast('success', t('accounts.bulk_update_success', { count: account_ids.length }));
      }
      if (saved && (accountError || accounts?.failed)) toast('warning', t('accounts.membership_partial'));
      if (saved && !saved.snapshot_loaded) toast('warning', t('accounts.membership_saved_without_snapshot'));
      setBulkEditSelection(null);
    },
    onError: (err: Error) => toast('error', err.message),
  });

  // 批量删除
  const bulkDeleteMutation = useMutation({
    mutationFn: (ids: number[]) => accountsApi.bulkDelete(ids),
    onSuccess: (res) => {
      refreshPoolOptions();
      handleBulkResult(res, 'accounts.bulk_delete_success');
      setBulkDeleteIds(null);
    },
    onError: (err: Error) => toast('error', err.message),
  });

  const bulkClearRateLimitMarkersMutation = useMutation({
    mutationFn: (ids: number[]) => accountsApi.bulkClearFamilyCooldowns(ids),
    onSuccess: (res) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
      handleBulkResult(res, 'accounts.bulk_clear_family_cooldowns_success');
      queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
    },
    onError: (err: Error) => toast('error', err.message),
  });

  const bulkUpdateMutateRef = useLatestRef(bulkUpdateMutation.mutate);
  const bulkDeleteMutateRef = useLatestRef(bulkDeleteMutation.mutate);
  const bulkClearRateLimitMarkersMutateRef = useLatestRef(bulkClearRateLimitMarkersMutation.mutate);
  const handleBulkEnable = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    bulkUpdateMutateRef.current({ account_ids: selectedAccountIds, state: 'active' });
  }, [bulkUpdateMutateRef, selectionStore]);
  const handleBulkDisable = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    bulkUpdateMutateRef.current({ account_ids: selectedAccountIds, state: 'disabled' });
  }, [bulkUpdateMutateRef, selectionStore]);
  const handleBulkEdit = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    const selectedRows = selectedAccountIds
      .map((id) => accountSnapshotRef.current.get(id))
      .filter((row): row is AccountResp => row != null);
    if (selectedRows.length < selectedAccountIds.length) {
      void refetchAccounts({ cancelRefetch: false });
    }
    markModalOpenStart('bulk-edit', rows.length);
    setBulkEditSelection({
      ids: selectedAccountIds,
      initialValues: getBulkEditInitialValues(selectedRows.length > 0 ? selectedRows : rows, selectedAccountIds, groupID),
    });
  }, [groupID, markModalOpenStart, refetchAccounts, rows, selectionStore]);
  const handleBulkDelete = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    markModalOpenStart('bulk-delete', rows.length);
    setBulkDeleteIds(selectedAccountIds);
  }, [markModalOpenStart, rows.length, selectionStore]);
  const handleBulkDeleteConfirm = useCallback(() => {
    if (!bulkDeleteIds?.length) return;
    bulkDeleteMutateRef.current(bulkDeleteIds);
  }, [bulkDeleteIds, bulkDeleteMutateRef]);
  const handleBulkClearRateLimitMarkers = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    bulkClearRateLimitMarkersMutateRef.current(selectedAccountIds);
  }, [bulkClearRateLimitMarkersMutateRef, selectionStore]);

  const handleBulkTest = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    if (selectedAccountIds.length === 0) return;
    const selectedAccounts = selectedAccountIds
      .map((id) => accountSnapshotRef.current.get(id))
      .filter((account): account is AccountResp => account != null);
    if (selectedAccounts.length === 0) return;
    markModalOpenStart('bulk-test', rows.length);
    const id = ++nextTestSessionId.current;
    setTestSessions((sessions) => [...sessions, { id, bulk: true, accounts: selectedAccounts }]);
    setVisibleTestSession(id);
  }, [markModalOpenStart, rows.length, selectionStore]);

  const handleCloseTestSession = useCallback((id: number, bulk: boolean) => {
    setTestSessions((sessions) => sessions.filter((session) => session.id !== id));
    setVisibleTestSession((visible) => visible === id ? null : visible);
    if (bulk) clearSelection();
    void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
  }, [clearSelection, queryClient]);

  const handleAccountTestComplete = useCallback(() => {
    // Refresh remaining test metadata; live state and cognition arrive through account.changed.
    void queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
  }, [queryClient]);

  // 批量刷新令牌：只有 OAuth 类型账号支持，预先过滤后开进度弹窗
  const handleBulkRefresh = useCallback(() => {
    const selectedAccountIds = selectionStore.getSelectedIds();
    const selectedIdSet = new Set(selectedAccountIds);
    const selectedRows = (data?.list ?? []).filter((a) => selectedIdSet.has(a.id));
    const oauthRows = selectedRows
      .filter((a) => a.type === 'oauth')
      .map((a) => ({ id: a.id, name: a.name }));
    if (oauthRows.length === 0) {
      toast('warning', t('accounts.bulk_refresh_no_oauth'));
      return;
    }
    if (oauthRows.length < selectedAccountIds.length) {
      toast('info', t('accounts.bulk_refresh_filtered', {
        count: oauthRows.length,
        skipped: selectedAccountIds.length - oauthRows.length,
      }));
    }
    markModalOpenStart('bulk-refresh', rows.length);
    setBulkRefreshTargets(oauthRows);
  }, [data?.list, markModalOpenStart, rows.length, selectionStore, t, toast]);

  const { columns, rowMetaById } = useAccountTableColumns({
    accountPoolAdjustmentPlans,
    showAccountPoolAdjustedBaseFiveHour,
    capacityStore,
    groupMap,
    onClearRateLimitMarkers: handleClearRateLimitMarkers,
    onDeleteAccount: handleDeleteAccount,
    onEditAccount: handleEditAccount,
    onRefreshToken: handleRefreshToken,
    onStatsAccount: handleStatsAccount,
    onTestAccount: handleTestAccount,
    onToggleScheduling: handleToggleScheduling,
    platformFilter,
    platformName,
    platformsKey,
    groupID,
    rows,
    usageData,
  });
  const total = data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);
  const visibleRowIds = visibleAccountIds;
  const selectAllAriaLabel = t('common.select_all', 'Select all');
  const selectRowAriaLabel = t('common.select', 'Select');
  const setVisibleRowsSelected = useCallback((isSelected: boolean) => {
    runSelectionPerf('select-visible', visibleRowIds.length, isSelected, () => (
      selectionStore.setRows(visibleRowIds, isSelected)
    ));
  }, [runSelectionPerf, selectionStore, visibleRowIds]);
  const selectionAnchorRef = useRef<number | null>(null);
  const setRowSelected = useCallback((id: number, isSelected: boolean, shiftKey = false) => {
    // Shift+点击：以最近一次勾选行为锚点，批量选中锚点到当前行的连续区间
    const anchor = selectionAnchorRef.current;
    selectionAnchorRef.current = id;
    if (shiftKey && anchor != null && anchor !== id) {
      const anchorIndex = visibleRowIds.indexOf(anchor);
      const targetIndex = visibleRowIds.indexOf(id);
      if (anchorIndex !== -1 && targetIndex !== -1) {
        const from = Math.min(anchorIndex, targetIndex);
        const to = Math.max(anchorIndex, targetIndex);
        const rangeIds = visibleRowIds.slice(from, to + 1);
        runSelectionPerf('select-range', rangeIds.length, isSelected, () => (
          selectionStore.setRows(rangeIds, isSelected)
        ));
        return;
      }
    }
    runSelectionPerf('select-row', visibleRowIds.length, isSelected, () => (
      selectionStore.setRow(id, isSelected)
    ));
  }, [runSelectionPerf, selectionStore, visibleRowIds]);
  const platformIconVersion = useSyncExternalStore(onPlatformIconChange, getPlatformIconVersion, getPlatformIconVersion);
  const oauthPlanOptions = useMemo<AccountTypeFilterOption[]>(() => {
    const selectedPlatforms = new Set(selectedPlatformFilters);
    const singlePlatform = selectedPlatformFilters.length === 1 ? selectedPlatformFilters[0] : '';
    const knownPlans = new Set(oauthPlanFilters.map((item) => item.id));
    const savedPlans = filters.plans.filter((plan) => !knownPlans.has(accountPlanFilterId(plan))).map((plan) => ({
      id: accountPlanFilterId(plan), platform: plan.platform, platformLabel: platformName(plan.platform), planLabel: plan.key,
    }));
    return [...oauthPlanFilters, ...savedPlans]
      .filter((item) => selectedPlatforms.size === 0 || selectedPlatforms.has(item.platform) || selectedPlanFilters.includes(item.id))
      .sort((a, b) => {
        const platformCompare = compareAccountFilterPlatforms(a.platform, b.platform);
        if (platformCompare !== 0) return platformCompare;
        return a.planLabel.localeCompare(b.planLabel, 'en', { sensitivity: 'base' }) || a.id.localeCompare(b.id, 'en');
      })
      .map((item) => ({
        id: item.id,
        label: singlePlatform === item.platform ? item.planLabel : `${item.platformLabel} ${item.planLabel}`,
        platform: item.platform,
        platformLabel: item.platformLabel,
        planLabel: item.planLabel,
      }));
  }, [filters.plans, oauthPlanFilters, platformName, selectedPlatformFilters, selectedPlanFilters]);
  const groupOptions = useMemo(() => [
    { key: 'all', label: t('accounts.all_groups') },
    { key: 'ungrouped', label: t('accounts.ungrouped') },
    ...(allGroups ?? [])
      .slice()
      .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }) || a.id - b.id)
      .map((g) => ({ key: String(g.id), label: g.name })),
  ], [allGroups, t]);
  const proxyOptions = useMemo(() => [
    ...(allProxiesData?.list ?? []).map((p) => ({ id: String(p.id), label: p.name })),
  ], [allProxiesData?.list]);
  const typeLabelByKey = useMemo(() => new Map([
    ...oauthPlanOptions.map((option) => [option.id, option.label] as const),
  ]), [oauthPlanOptions]);
  const selectedPlanLabel = joinAccountFilterLabels(selectedPlanFilters, typeLabelByKey, t('accounts.plan_filter', '账号计划'));
  const updatePlatformFilters = useCallback((platforms: string[]) => {
    updateFilters({ platforms });
    setPage(1);
  }, [setPage, updateFilters]);
  const selectedGroupID = typeof filters.group === 'number' ? filters.group : undefined;
  const { data: groupPoolsData, isLoading: groupPoolsLoading, isError: groupPoolsError } = useQuery({
    queryKey: [...queryKeys.accountPools(), selectedGroupID],
    queryFn: () => routingApi.pools(selectedGroupID),
    enabled: selectedGroupID !== undefined,
    meta: { globalLoading: false },
  });
  const poolOptions = useMemo(() => {
    if (selectedGroupID === undefined) return [];
    return [...new Set((groupPoolsData?.items ?? []).map((item) => item.pool))]
      .sort()
      .map((pool) => ({ id: pool, label: pool }));
  }, [groupPoolsData?.items, selectedGroupID]);
  const combinedFilterGroups = useMemo(() => [
    { id: 'state', label: t('common.status'), options: STATE_OPTIONS, selectedValues: selectedStateFilters },
    ...(selectedGroupID !== undefined
      ? [{
          id: 'pool',
          label: t('accounts.group_pool'),
          options: poolOptions,
          selectedValues: filters.pools,
          emptyLabel: groupPoolsLoading
            ? t('common.loading')
            : groupPoolsError
              ? t('accounts.pool_load_failed')
              : t('common.no_data'),
        }]
      : []),
    { id: 'proxy', label: t('accounts.proxy'), options: proxyOptions, selectedValues: selectedProxyFilters },
  ], [
    filters.pools, groupPoolsError, groupPoolsLoading, poolOptions,
    proxyOptions, selectedGroupID, selectedProxyFilters, selectedStateFilters, STATE_OPTIONS, t,
  ]);
  const clearCombinedFilters = useCallback(() => {
    updateFilters({ pools: [], states: [], proxyIds: [] });
    setPage(1);
  }, [setPage, updateFilters]);
  const toggleCombinedFilter = useCallback((key: string, value: string) => {
    updateFilters((current) => {
      const toggle = <T,>(items: T[], item: T) => items.includes(item) ? items.filter((v) => v !== item) : [...items, item];
      if (key === 'pool') return { pools: toggle(current.pools, value) };
      if (key === 'state') return { states: toggle(current.states, value) };
      return { proxyIds: toggle(current.proxyIds, Number(value)) };
    });
    setPage(1);
  }, [setPage, updateFilters]);
  const handleGroupChange = useCallback((group: AccountFilters['group']) => {
    updateFilters({ group });
    setPage(1);
  }, [setPage, updateFilters]);
  const updatePlanFilters = useCallback((keys: string[]) => {
    updateFilters({ plans: parseAccountPlanFilterIds(keys) });
    setPage(1);
  }, [setPage, updateFilters]);
  const updateAuthFilters = useCallback((accountTypes: string[]) => {
    updateFilters({ accountTypes });
    setPage(1);
  }, [setPage, updateFilters]);
  const platformIconOptions = useMemo(() => PLATFORM_ITEMS.map((item) => ({ key: item.key, label: item.textValue ?? item.key })), [PLATFORM_ITEMS]);
  const typeFilterItems = useMemo<SimpleSelectOption[]>(() => {
    const items: SimpleSelectOption[] = [
      ...oauthPlanOptions.map((option) => ({
        key: option.id,
        label: renderAccountTypeFilterOption(option, getPluginPlatformIcon(option.platform ?? '') ?? Server),
        textValue: option.label,
      })),
    ];
    if (oauthPlanOptions.length === 0 && platformsLoading) {
      items.push({ key: '__loading__', label: t('common.loading'), isDisabled: true });
    }
    return items;
  }, [oauthPlanOptions, platformIconVersion, platformsLoading, t]);
  // toolbar/actions/footer 整体记忆化：用量轮询（refreshing 时 1s 一次）和 fetch 状态
  // 切换会频繁重渲染页面，保持这些子树的元素身份稳定可让 memoized SimpleSelect 等整体跳过。
  // useMutation 每次渲染都返回新展开的结果对象，只解构稳定的 mutate/isPending 作为依赖。
  const { isPending: isExportPending, mutate: runExportMutation } = exportMutation;
  const isImportPending = importMutation.isPending;
  const isAnyImportPending = isImportPending || isCompatImportPending;
  const toolbarNode = useMemo(() => (
    <div className="ag-page-toolbar-filter-row">
      <div className="ag-toolbar-control">
        <HeroTextField fullWidth aria-label={t('accounts.search_placeholder', '搜索账号名称...')}>
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
            <Input
              className="pl-9"
              value={keyword}
              onChange={(e) => { setKeyword(e.target.value); setPage(1); }}
              placeholder={t('accounts.search_placeholder', '搜索账号名称...')}
            />
          </div>
        </HeroTextField>
      </div>

      <div className="ag-toolbar-control">
        <AccountGroupFilter
          options={groupOptions}
          group={filters.group}
          onChange={handleGroupChange}
          onOpenChange={(isOpen) => handleToolbarMenuOpenChange('group', isOpen)}
        />
      </div>
      <MultiFilterSelect
        allLabel={t('accounts.combined_filters')}
        ariaLabel={t('accounts.combined_filters')}
        className="ag-toolbar-control ag-account-combined-filters"
        collapsePlaceholder
        label={t('accounts.combined_filters')}
        groups={combinedFilterGroups}
        onClear={clearCombinedFilters}
        onToggle={toggleCombinedFilter}
      />
      <div className="ag-toolbar-control ag-account-plan-filter">
        <SimpleMultiSelect
          allLabel={t('accounts.plan_filter', '账号计划')}
          ariaLabel={t('accounts.plan_filter', '账号计划')}
          fullWidth
          items={typeFilterItems}
          selectedKeys={selectedPlanFilters}
          selectedLabel={selectedPlanLabel}
          onOpenChange={(isOpen) => handleToolbarMenuOpenChange('type', isOpen)}
          onSelectionChange={updatePlanFilters}
        />
      </div>
      <AccountFilterIcons
        platforms={platformIconOptions}
        selectedPlatforms={selectedPlatformFilters}
        selectedTypes={selectedAuthFilters}
        platformLabel={t('accounts.platform')}
        typeLabel={t('common.type')}
        onPlatformsChange={updatePlatformFilters}
        onTypesChange={updateAuthFilters}
      />
    </div>
  ), [
    clearCombinedFilters, combinedFilterGroups, filters.group, groupOptions, handleGroupChange, handleToolbarMenuOpenChange, keyword,
    platformIconOptions, selectedAuthFilters, selectedPlanFilters, selectedPlanLabel,
    selectedPlatformFilters, setKeyword, setPage, t, toggleCombinedFilter,
    typeFilterItems, updateAuthFilters, updatePlanFilters, updatePlatformFilters,
  ]);

  const importControlRef = useRef<HTMLDivElement | null>(null);
  const actionsNode = useMemo(() => (
    <>
      <div className="inline-grid gap-2 md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)]">
        <RefreshControl
          value={autoRefresh}
          options={ACCOUNT_AUTO_REFRESH_OPTIONS}
          ariaLabel={t('accounts.auto_refresh')}
          refreshAriaLabel={t('common.refresh')}
          onChange={setAutoRefresh}
          onAutoRefresh={refreshAccountOverview}
          onMenuOpenChange={(isOpen) => handleToolbarMenuOpenChange('auto-refresh', isOpen)}
          onRefresh={refreshAccountOverview}
          isRefreshing={isAccountsFetching}
          isAutoRefreshing={isAccountsFetching || isUsageFetching}
        />
        <Button
          className="ag-page-toolbar-button hidden md:inline-flex"
          variant="secondary"
          onPress={() => setShowImportConfigModal(true)}
        >
          <Settings2 className="h-4 w-4" />
          {t('accounts.import_config')}
        </Button>
        <div className="hidden min-w-0 md:grid">
          <div ref={importControlRef} className={refreshControlStyles.control} role="group" aria-label={`${t('accounts.import')} / ${t('accounts.export')}`}>
            <button
              type="button"
              className={`${refreshControlStyles.refresh} ${refreshControlStyles.centered}`}
              onClick={() => openAICompatImportEnabled ? setShowCompatImportModal(true) : importInputRef.current?.click()}
              disabled={isAnyImportPending}
              aria-busy={openAICompatImportEnabled ? isCompatImportPending : isImportPending}
            >
              {openAICompatImportEnabled ? <FileJson2 className="h-4 w-4 shrink-0" /> : <Download className="h-4 w-4 shrink-0" />}
              <span className={refreshControlStyles.label}>
                {t(openAICompatImportEnabled ? 'accounts.compat_import' : 'accounts.import')}
              </span>
            </button>
            <ToolbarMenu
              anchorRef={importControlRef}
              ariaLabel={`${t('accounts.import')} / ${t('accounts.export')}`}
              rootClassName={refreshControlStyles.menu}
              label={null}
              className={refreshControlStyles.arrow}
            >
              {(close) => (
                <>
                  <ToolbarMenuItem
                    isDisabled={isAnyImportPending}
                    onSelect={() => {
                      importInputRef.current?.click();
                      close();
                    }}
                  >
                    <span className="flex items-center gap-2"><Download className="h-4 w-4" />{t('accounts.import')}</span>
                  </ToolbarMenuItem>
                  <ToolbarMenuItem
                    isDisabled={isExportPending}
                    onSelect={() => {
                      runExportMutation();
                      close();
                    }}
                  >
                    <span className="flex items-center gap-2"><Upload className="h-4 w-4" />{t('accounts.export')}</span>
                  </ToolbarMenuItem>
                </>
              )}
            </ToolbarMenu>
          </div>
        </div>
      </div>
      <Button className="ag-page-toolbar-button" variant="primary" onPress={handleCreateAccount}>
        <Plus className="h-4 w-4" />
        {t('accounts.create')}
      </Button>
    </>
  ), [
    autoRefresh,
    handleCreateAccount,
    handleToolbarMenuOpenChange,
    isAccountsFetching,
    isAnyImportPending,
    isCompatImportPending,
    isExportPending,
    isImportPending,
    isUsageFetching,
    openAICompatImportEnabled,
    refreshAccountOverview,
    runExportMutation,
    setAutoRefresh,
    setShowImportConfigModal,
    t,
  ]);

  const footerNode = useMemo(() => (
    <TablePaginationFooter
      page={page}
      pageSize={pageSize}
      pageSizeOptions={PAGE_SIZE_OPTIONS}
      setPage={setPage}
      setPageSize={setPageSize}
      total={total}
      totalPages={totalPages}
    />
  ), [page, pageSize, setPage, setPageSize, total, totalPages]);

  return (
    <TablePage
      className="ag-accounts-page ag-toolbar-standard-page"
      toolbar={toolbarNode}
      actions={actionsNode}
      footer={footerNode}
      isFetching={isAccountsPlaceholderData && isAccountsFetching && !isLoading}
    >
      {/* 隐藏的文件选择器（供导入按钮触发） */}
      <input
        ref={importInputRef}
        type="file"
        accept="application/json,.json"
        className="hidden"
        onChange={handleImportFile}
      />

      {/* 表格 */}
      {shouldRenderAccountsTable ? (
        <div
          ref={accountsTableFrameRef}
          className="ag-accounts-table-frame"
        >
          <AccountsTableSection
            columns={columns}
            expandedUsageRowIds={expandedUsageRowIds}
            isLoading={isLoading}
            onBulkClearRateLimitMarkers={handleBulkClearRateLimitMarkers}
            onBulkDelete={handleBulkDelete}
            onBulkDisable={handleBulkDisable}
            onBulkEdit={handleBulkEdit}
            onBulkEnable={handleBulkEnable}
            onBulkRefresh={handleBulkRefresh}
            onBulkTest={handleBulkTest}
            onRowSelected={setRowSelected}
            onSortChange={handleSortChange}
            onVisibleRowsSelected={setVisibleRowsSelected}
            rows={rows}
            rowMetaById={rowMetaById}
            selectAllAriaLabel={selectAllAriaLabel}
            selectionStore={selectionStore}
            selectRowAriaLabel={selectRowAriaLabel}
            sortBy={sortBy}
            sortDir={sortDir}
            tableAriaLabel={t('accounts.title', 'Accounts')}
            tableEmptyText={t('common.no_data')}
            visibleRowIds={visibleRowIds}
          />
        </div>
      ) : (
        <div
          aria-hidden="true"
          className="ag-resource-table ag-accounts-table"
          style={{ minHeight: accountsTablePlaceholderHeight }}
        />
      )}

      {/* 创建弹窗 */}
      {showCreateModal ? (
        <CreateAccountModal
          open
          onClose={() => setShowCreateModal(false)}
          onSubmit={(data) => createMutation.mutate(data)}
          onBatchImport={async (accounts) => {
            const res = await accountsApi.import(accounts);
            refreshPoolOptions();
            queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
            queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
            if (res.failed > 0) {
              toast('warning', t('accounts.import_partial', { imported: res.imported, failed: res.failed }));
            } else {
              toast('success', t('accounts.import_success', { count: res.imported }));
            }
            setShowCreateModal(false);
            return { imported: res.imported, failed: res.failed };
          }}
          loading={createMutation.isPending}
          platforms={platforms}
        />
      ) : null}

      {showCompatImportModal ? (
        <CompatImportModal
          open
          loading={isCompatImportPending || importMutation.isPending}
          onClose={() => setShowCompatImportModal(false)}
          onSubmit={handleCompatImport}
        />
      ) : null}

      {showImportConfigModal ? (
        <ImportConfigModal
          open
          dsl={importConfigQuery.data?.dsl ?? ''}
          groups={allGroups ?? []}
          proxies={allProxiesData?.list ?? []}
          loading={importConfigQuery.isLoading || importConfigMutation.isPending}
          onClose={() => setShowImportConfigModal(false)}
          onSubmit={(dsl) => importConfigMutation.mutate(dsl)}
        />
      ) : null}

      {/* 编辑弹窗 */}
      {editingAccount && (
        <EditAccountModal
          open
          account={editingAccount}
          onClose={() => setEditingAccount(null)}
          onSubmit={(data) =>
            updateMutation.mutate({ id: editingAccount.id, data })
          }
          loading={updateMutation.isPending}
        />
      )}

      {/* 删除确认 */}
      {deletingAccount ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open) setDeletingAccount(null);
          }}
        >
          <DialogTriggerShim />
          <AlertDialog.Backdrop>
            <AlertDialog.Container placement="center" size="sm">
              <AlertDialog.Dialog className="ag-elevation-modal ag-account-page-modal">
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>{t('accounts.delete_title')}</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body>{t('accounts.delete_confirm', { name: deletingAccount.name })}</AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="secondary" onPress={() => setDeletingAccount(null)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    aria-busy={deleteMutation.isPending}
                    isDisabled={deleteMutation.isPending}
                    variant="danger"
                    onPress={() => deleteMutation.mutate(deletingAccount.id)}
                  >
                    {deleteMutation.isPending ? <Spinner size="sm" /> : null}
                    {t('common.confirm')}
                  </Button>
                </AlertDialog.Footer>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      ) : null}

      {/* 批量编辑弹窗 */}
      {bulkEditSelection ? (
        <BulkEditAccountModal
          open
          count={bulkEditSelection.ids.length}
          initialGroupIds={bulkEditSelection.initialValues.groupIds}
          priorityScope={bulkEditSelection.initialValues.priorityScope}
          initialMaxConcurrency={bulkEditSelection.initialValues.maxConcurrency}
          initialPoolMode={bulkEditSelection.initialValues.poolMode}
          initialMessageLockEnabled={bulkEditSelection.initialValues.messageLockEnabled}
          initialDispatchEnabled={bulkEditSelection.initialValues.dispatchEnabled}
          initialModelDowngradeThreshold={bulkEditSelection.initialValues.modelDowngradeThreshold}
          onClose={() => setBulkEditSelection(null)}
          onSubmit={(patch) =>
            bulkUpdateMutation.mutate({ account_ids: bulkEditSelection.ids, ...patch })
          }
          loading={bulkUpdateMutation.isPending}
        />
      ) : null}

      {/* 批量删除确认 */}
      {bulkDeleteIds ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open) setBulkDeleteIds(null);
          }}
        >
          <DialogTriggerShim />
          <AlertDialog.Backdrop>
            <AlertDialog.Container placement="center" size="sm">
              <AlertDialog.Dialog className="ag-elevation-modal ag-account-page-modal">
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>{t('accounts.bulk_delete_title')}</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body>{t('accounts.bulk_delete_confirm', { count: bulkDeleteIds.length })}</AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="secondary" onPress={() => setBulkDeleteIds(null)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    aria-busy={bulkDeleteMutation.isPending}
                    isDisabled={bulkDeleteMutation.isPending}
                    variant="danger"
                    onPress={handleBulkDeleteConfirm}
                  >
                    {bulkDeleteMutation.isPending ? <Spinner size="sm" /> : null}
                    {t('common.confirm')}
                  </Button>
                </AlertDialog.Footer>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      ) : null}

      {/* 批量刷新令牌进度弹窗 */}
      {bulkRefreshTargets && (
        <BulkRefreshProgressModal
          open
          accounts={bulkRefreshTargets}
          onClose={() => setBulkRefreshTargets(null)}
          onFinished={() => {
            queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
            queryClient.invalidateQueries({ queryKey: queryKeys.accountUsage(platformFilter) });
            clearSelection();
          }}
        />
      )}

      {/* Keep background sessions mounted so streams and results survive dismissal. */}
      {testSessions.map((session) => session.bulk ? (
        <BulkAccountTestModal
          key={session.id}
          open={visibleTestSession === session.id}
          accounts={session.accounts}
          onBackground={() => setVisibleTestSession(null)}
          onRestore={() => setVisibleTestSession(session.id)}
          onClose={() => handleCloseTestSession(session.id, true)}
        />
      ) : (
        <AccountTestModal
          key={session.id}
          open={visibleTestSession === session.id}
          account={session.accounts[0] ?? null}
          onBackground={() => setVisibleTestSession(null)}
          onRestore={() => setVisibleTestSession(session.id)}
          onClose={() => handleCloseTestSession(session.id, false)}
          onTestComplete={handleAccountTestComplete}
        />
      ))}

      {/* 账号统计 */}
      {statsAccountId !== null && (
        <AccountStatsModal
          accountId={statsAccountId}
          // 累计生图数从列表行直接传：BatchImageStats 一次查到，避免再让 stats endpoint 多跑一次。
          // 仅 OpenAI 平台账号有该字段；非 openai 时 modal 内部会跳过显示。
          lifetimeImageCount={data?.list.find((a) => a.id === statsAccountId)?.total_image_count}
          modelDowngradeThreshold={data?.list.find((a) => a.id === statsAccountId)?.model_downgrade_threshold}
          onClose={() => setStatsAccountId(null)}
        />
      )}
    </TablePage>
  );
}
