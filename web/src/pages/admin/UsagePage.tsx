import { PageToolbarFrame } from '../../shared/components/PageToolbar';
import { memo, startTransition, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { Card } from '../../shared/components/Card';
import { Skeleton } from '@heroui/react';
import { usageApi } from '../../shared/api/usage';
import { useCursorPagination } from '../../shared/hooks/useCursorPagination';
import { isUsagePaginationExpired, useUsagePageIndex } from '../../shared/hooks/useUsagePageIndex';
import { usePlatforms } from '../../shared/hooks/usePlatforms';
import { Activity, Columns3, DollarSign, Sigma } from 'lucide-react';
import { UsageRichTooltipProvider, fmtNum } from '../../shared/columns/usageColumns';
import type { UsageLogResp, UsageQuery } from '../../shared/types';
import { RecordsTable } from '../../shared/components/RecordsTable';
import { TablePage } from '../../shared/components/TablePage';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { CommonDatePicker } from '../../shared/components/CommonDatePicker';
import { UsageSearchFilter, type UsageSearchField } from '../../shared/components/UsageSearchFilter';
import { PAGE_SIZE_OPTIONS } from '../../shared/constants';
import { CostValue } from '../../shared/components/CostValue';
import { RefreshControl } from '../../shared/components/RefreshControl';
import { ToolbarMenu, ToolbarMenuItem } from '../../shared/components/ToolbarMenu';
import { SimpleSelect } from '../../shared/components/SimpleSelect';
import { ADMIN_AUTO_REFRESH_OPTIONS, usePersistentAutoRefresh } from '../../shared/hooks/usePersistentAutoRefresh';
import { STORAGE_KEYS } from '../../shared/storageKeys';
import { getTotalPages } from '../../shared/utils/pagination';
import { createPagedRowsStructuralSharing } from '../../shared/utils/structuralSharing';
import { type MetricTone, METRIC_TONE_CLASSES, METRIC_TONE_STYLES } from '../../shared/ui/metricTones';
import { combineUsageTimingColumns, readUsageColumnSelection } from '../../shared/columns/usageTimingColumns';
import { ADMIN_USAGE_DEFAULT_COLUMN_KEYS, useUsageTableColumns } from '../../shared/columns/usageTableColumns';

const EMPTY_USAGE_ROWS: UsageLogResp[] = [];
const ADMIN_USAGE_SEARCH_FIELDS: readonly UsageSearchField[] = ['model', 'account', 'user', 'api_key'];
const shareAdminUsageRows = createPagedRowsStructuralSharing<UsageLogResp>();

function resolveInitialAdminSearchField(filters: Partial<UsageQuery>): UsageSearchField {
  if (filters.user_id != null) return 'user';
  if (filters.api_key_id != null) return 'api_key';
  if (filters.account) return 'account';
  return 'model';
}

interface ColumnVisibilityOption {
  key: string;
  label: string;
}

const StatCard = memo(function StatCard({
  icon,
  tone,
  title,
  value,
}: {
  icon: ReactNode;
  tone: MetricTone;
  title: string;
  value: ReactNode;
}) {
  return (
    <Card density="compact" className="ag-dashboard-metric ag-overview-metric-card min-h-[72px]">
      <Card.Content className="ag-dashboard-metric-content ag-overview-metric-content p-3">
        <div className="ag-dashboard-metric-copy">
          <div className="truncate text-sm font-semibold tracking-normal text-text-tertiary">{title}</div>
          <div className="mt-1 flex min-w-0 items-baseline gap-2">
            <div className="ag-overview-metric-value min-w-0 truncate font-mono text-[22px] font-semibold leading-none text-text">{value}</div>
          </div>
        </div>
        <span
          className={`ag-overview-metric-badge h-11 w-11 shrink-0 items-center justify-center rounded-[var(--field-radius)] ring-1 shadow-sm ${METRIC_TONE_CLASSES[tone]}`}
          style={METRIC_TONE_STYLES[tone]}
        >
          {icon}
        </span>
      </Card.Content>
    </Card>
  );
});

function StatsSkeleton() {
  return (
    <div className="ag-overview-metrics-grid grid gap-3">
      {Array.from({ length: 4 }).map((_, index) => (
        <Card density="compact" className="ag-dashboard-metric ag-overview-metric-card min-h-[72px]" key={index}>
          <Card.Content className="ag-dashboard-metric-content ag-overview-metric-content p-3">
            <div className="ag-dashboard-metric-copy space-y-2">
              <Skeleton className="h-3 w-24" />
              <Skeleton className="h-6 w-24" />
            </div>
            <Skeleton className="ag-overview-metric-badge ag-overview-metric-badge-skeleton h-11 w-11 shrink-0 rounded-[var(--field-radius)]" />
          </Card.Content>
        </Card>
      ))}
    </div>
  );
}

const ColumnVisibilityMenu = memo(function ColumnVisibilityMenu({
  label,
  onToggle,
  options,
  selectedCount,
  selectedKeys,
}: {
  label: string;
  onToggle: (key: string) => void;
  options: ColumnVisibilityOption[];
  selectedCount: number;
  selectedKeys: Set<string>;
}) {
  return (
    <ToolbarMenu
      ariaLabel={label}
      className="ag-page-toolbar-button button button--sm button--secondary inline-flex min-w-0 items-center justify-start gap-2 whitespace-nowrap px-3"
      icon={<Columns3 className="h-4 w-4 shrink-0" aria-hidden="true" />}
      label={(
        <>
          <span className="ag-column-visibility-label">{label}</span>
          <span className="ag-column-visibility-count">{selectedCount}/{options.length}</span>
        </>
      )}
      rootClassName="ag-column-visibility-menu"
    >
      {() => (
        <>
          {options.map((option) => (
            <ToolbarMenuItem
              key={option.key}
              isSelected={selectedKeys.has(option.key)}
              role="menuitemcheckbox"
              onSelect={() => onToggle(option.key)}
            >
              {option.label}
            </ToolbarMenuItem>
          ))}
        </>
      )}
    </ToolbarMenu>
  );
});

const ADMIN_USAGE_AUTO_UPDATE_STORAGE_KEY = STORAGE_KEYS.ui.adminUsageAutoRefresh;
const ADMIN_USAGE_COLUMN_STORAGE_KEY = STORAGE_KEYS.ui.adminUsageColumns;
const ADMIN_USAGE_FILTER_STORAGE_KEY = STORAGE_KEYS.ui.adminUsageFilters;

type StoredAdminUsageFilters = {
  account?: string;
  api_key_id?: number;
  api_key_label?: string;
  model?: string;
  platform?: string;
  search_field?: UsageSearchField;
  user_id?: number;
  user_label?: string;
};

type AdminUsageFilterState = {
  apiKeyLabel: string;
  filters: Partial<UsageQuery>;
  searchField: UsageSearchField;
  userLabel: string;
};

function readStoredPositiveID(value: unknown) {
  const parsed = typeof value === 'number' ? value : Number(value);
  return Number.isFinite(parsed) && parsed > 0 ? Math.floor(parsed) : undefined;
}

function isStoredFilterRecord(value: unknown): value is Record<string, unknown> {
  return value != null && typeof value === 'object' && !Array.isArray(value);
}

function readAdminUsageFilterState(): AdminUsageFilterState {
  const fallback: AdminUsageFilterState = { apiKeyLabel: '', filters: {}, searchField: 'model', userLabel: '' };
  if (typeof window === 'undefined') return fallback;

  try {
    const raw = window.localStorage.getItem(ADMIN_USAGE_FILTER_STORAGE_KEY);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    if (!isStoredFilterRecord(parsed)) return fallback;

    const filters: Partial<UsageQuery> = {};
    const account = typeof parsed.account === 'string' ? parsed.account.trim() : '';
    const model = typeof parsed.model === 'string' ? parsed.model.trim() : '';
    const platform = typeof parsed.platform === 'string' ? parsed.platform.trim() : '';
    const userID = readStoredPositiveID(parsed.user_id);
    const apiKeyID = readStoredPositiveID(parsed.api_key_id);

    if (account) filters.account = account;
    if (model) filters.model = model;
    if (platform) filters.platform = platform;
    if (userID != null) filters.user_id = userID;
    if (apiKeyID != null) filters.api_key_id = apiKeyID;

    const storedField = typeof parsed.search_field === 'string' && ADMIN_USAGE_SEARCH_FIELDS.includes(parsed.search_field as UsageSearchField)
      ? (parsed.search_field as UsageSearchField)
      : resolveInitialAdminSearchField(filters);

    return {
      apiKeyLabel: apiKeyID != null ? (typeof parsed.api_key_label === 'string' && parsed.api_key_label ? parsed.api_key_label : `#${apiKeyID}`) : '',
      filters,
      searchField: storedField,
      userLabel: userID != null ? (typeof parsed.user_label === 'string' && parsed.user_label ? parsed.user_label : `#${userID}`) : '',
    };
  } catch {
    return fallback;
  }
}

function writeAdminUsageFilterState(
  filters: Partial<UsageQuery>,
  userLabel: string,
  apiKeyLabel: string,
  searchField: UsageSearchField,
) {
  if (typeof window === 'undefined') return;

  const stored: StoredAdminUsageFilters = {};
  const account = filters.account?.trim();
  const model = filters.model?.trim();
  if (account) stored.account = account;
  if (model) stored.model = model;
  if (filters.platform) stored.platform = filters.platform;
  if (filters.user_id != null && filters.user_id > 0) {
    stored.user_id = filters.user_id;
    if (userLabel) stored.user_label = userLabel;
  }
  if (filters.api_key_id != null && filters.api_key_id > 0) {
    stored.api_key_id = filters.api_key_id;
    if (apiKeyLabel) stored.api_key_label = apiKeyLabel;
  }
  if (searchField !== 'model') {
    stored.search_field = searchField;
  }

  try {
    if (Object.keys(stored).length > 0) {
      window.localStorage.setItem(ADMIN_USAGE_FILTER_STORAGE_KEY, JSON.stringify(stored));
    } else {
      window.localStorage.removeItem(ADMIN_USAGE_FILTER_STORAGE_KEY);
    }
  } catch {
    // localStorage may be unavailable in restricted browser modes.
  }
}

function readAdminUsageColumnKeys() {
  if (typeof window === 'undefined') return new Set<string>(ADMIN_USAGE_DEFAULT_COLUMN_KEYS);
  try {
    const raw = window.localStorage.getItem(ADMIN_USAGE_COLUMN_STORAGE_KEY);
    if (!raw) return new Set<string>(ADMIN_USAGE_DEFAULT_COLUMN_KEYS);
    const parsed = JSON.parse(raw);
    const keys = readUsageColumnSelection(parsed, ADMIN_USAGE_DEFAULT_COLUMN_KEYS);
    // Migrate the former separate IP and User-Agent preferences to the
    // compact client column without resetting the rest of the user's layout.
    if (keys.has('ip_address') || keys.has('user_agent')) {
      keys.delete('ip_address');
      keys.delete('user_agent');
      keys.add('client');
    }
    if (keys.has('first_token_ms') || keys.has('duration_ms')) {
      keys.delete('first_token_ms');
      keys.delete('duration_ms');
      keys.add('latency');
    }
    return keys;
  } catch {
    return new Set<string>(ADMIN_USAGE_DEFAULT_COLUMN_KEYS);
  }
}

function writeAdminUsageColumnKeys(keys: Set<string>) {
  try {
    window.localStorage.setItem(ADMIN_USAGE_COLUMN_STORAGE_KEY, JSON.stringify({ version: 2, keys: Array.from(keys) }));
  } catch {
    // localStorage may be unavailable in restricted browser modes.
  }
}

// ==================== 主页面 ====================

export default function UsagePage() {
  const { t } = useTranslation();
  const { activeSnapshot, beforeId, page, setPage, pageSize, setPageSize, resetCursorPagination } = useCursorPagination(20, 'admin.usage');
  const [initialFilterState] = useState<AdminUsageFilterState>(readAdminUsageFilterState);
  const [filters, setFilters] = useState<Partial<UsageQuery>>(() => initialFilterState.filters);
  const { info: pageInfo, error: pageIndexError, refresh: refreshPageIndex } = useUsagePageIndex('admin', filters, page === 1 || !activeSnapshot);
  const paginationView = activeSnapshot ?? (pageInfo?.status === 'ready' ? pageInfo : undefined);
  const [selectedUserLabel, setSelectedUserLabel] = useState(initialFilterState.userLabel);
  const [selectedAPIKeyLabel, setSelectedAPIKeyLabel] = useState(initialFilterState.apiKeyLabel);
  const [searchField, setSearchField] = useState<UsageSearchField>(() => initialFilterState.searchField);
  const [selectedColumnKeys, setSelectedColumnKeys] = useState<Set<string>>(
    readAdminUsageColumnKeys,
  );
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(ADMIN_USAGE_AUTO_UPDATE_STORAGE_KEY, 0, ADMIN_AUTO_REFRESH_OPTIONS);
  const { platforms, platformName } = usePlatforms();
  const autoRefreshEnabled = autoRefresh > 0;

  const handleModelChange = useCallback((model: string) => {
    const nextModel = model || undefined;
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => (prev.model === nextModel ? prev : { ...prev, model: nextModel }));
    });
  }, [resetCursorPagination]);

  const handleAccountChange = useCallback((account: string) => {
    const nextAccount = account.trim() || undefined;
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => (prev.account === nextAccount ? prev : { ...prev, account: nextAccount }));
    });
  }, [resetCursorPagination]);

  const handleStartDateChange = useCallback((startDate: string) => {
    const nextStart = startDate || undefined;
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => {
        const nextEnd = nextStart && prev.end_date && nextStart > prev.end_date ? nextStart : prev.end_date;
        if (prev.start_date === nextStart && prev.end_date === nextEnd) return prev;
        return { ...prev, start_date: nextStart, end_date: nextEnd };
      });
    });
  }, [resetCursorPagination]);

  const handleEndDateChange = useCallback((endDate: string) => {
    const nextEnd = endDate || undefined;
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => {
        const nextStart = nextEnd && prev.start_date && nextEnd < prev.start_date ? nextEnd : prev.start_date;
        if (prev.start_date === nextStart && prev.end_date === nextEnd) return prev;
        return { ...prev, start_date: nextStart, end_date: nextEnd };
      });
    });
  }, [resetCursorPagination]);

  const handleSearchFieldChange = useCallback((nextField: UsageSearchField) => {
    setSearchField(nextField);
    setSelectedUserLabel('');
    setSelectedAPIKeyLabel('');
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => {
        if (prev.model == null && prev.account == null && prev.user_id == null && prev.api_key_id == null) {
          return prev;
        }
        return {
          ...prev,
          account: undefined,
          api_key_id: undefined,
          model: undefined,
          user_id: undefined,
        };
      });
    });
  }, [resetCursorPagination]);

  // 构建查询参数
  const queryParams = useMemo<UsageQuery>(() => ({
    page,
    page_size: pageSize,
    before_id: beforeId,
    snapshot: activeSnapshot?.snapshot,
    ...filters,
  }), [activeSnapshot?.snapshot, beforeId, filters, page, pageSize]);

  // 使用记录列表
  const {
    data,
    dataUpdatedAt,
    isFetching: isUsageFetching,
    isLoading,
    isPlaceholderData,
    refetch: refetchUsage,
    error: usageError,
  } = useQuery({
    queryKey: ['admin-usage', queryParams],
    queryFn: ({ signal }) => usageApi.adminList(queryParams, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: autoRefreshEnabled,
    refetchOnWindowFocus: autoRefreshEnabled,
    placeholderData: keepPreviousData,
    structuralSharing: shareAdminUsageRows,
    retry: (count, error) => !isUsagePaginationExpired(error) && count < 2,
  });

  useEffect(() => {
    if (!isUsagePaginationExpired(usageError)) return;
    resetCursorPagination();
    refreshPageIndex();
  }, [usageError, resetCursorPagination, refreshPageIndex]);

  const refreshPagination = useCallback(() => {
    resetCursorPagination();
    refreshPageIndex();
    if (page === 1) void refetchUsage({ cancelRefetch: false });
  }, [page, refetchUsage, refreshPageIndex, resetCursorPagination]);

  const statsFilters = useMemo(() => ({
    account: filters.account,
    start_date: filters.start_date,
    end_date: filters.end_date,
    platform: filters.platform,
    model: filters.model,
    user_id: filters.user_id ? Number(filters.user_id) : undefined,
    api_key_id: filters.api_key_id ? Number(filters.api_key_id) : undefined,
  }), [filters.account, filters.api_key_id, filters.end_date, filters.model, filters.platform, filters.start_date, filters.user_id]);

  const {
    data: summaryStats,
    isFetching: isSummaryStatsFetching,
    refetch: refetchSummaryStats,
  } = useQuery({
    queryKey: ['admin-usage-stats', 'summary', statsFilters],
    queryFn: ({ signal }) =>
      usageApi.stats(statsFilters, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
  });

  const isRefreshing = isUsageFetching || isSummaryStatsFetching;
  const isUsageTableRefreshing = isUsageFetching;

  const handleManualRefresh = useCallback(() => {
    refreshPagination();
    void refetchSummaryStats({ cancelRefetch: false });
  }, [refetchSummaryStats, refreshPagination]);

  const handleAutoRefresh = useCallback(() => {
    void refetchUsage({ cancelRefetch: false });
  }, [refetchUsage]);

  const updateFilter = useCallback((key: keyof UsageQuery, value: string) => {
    const nextValue = (key === 'user_id' || key === 'api_key_id')
      ? (value ? Number(value) : undefined)
      : value || undefined;
    startTransition(() => {
      setFilters((prev) => ({ ...prev, [key]: nextValue }));
      resetCursorPagination();
    });
  }, [resetCursorPagination]);

  const handleUserSelectionChange = useCallback((id: string, label: string) => {
    setSelectedUserLabel(id ? label : '');
    setSelectedAPIKeyLabel('');
    startTransition(() => {
      setFilters((prev) => ({
        ...prev,
        api_key_id: undefined,
        user_id: id ? Number(id) : undefined,
      }));
      resetCursorPagination();
    });
  }, [resetCursorPagination]);

  const handleAPIKeySelectionChange = useCallback((id: string, label: string) => {
    setSelectedAPIKeyLabel(id ? label : '');
    setSelectedUserLabel('');
    startTransition(() => {
      setFilters((prev) => ({
        ...prev,
        api_key_id: id ? Number(id) : undefined,
        user_id: undefined,
      }));
      resetCursorPagination();
    });
  }, [resetCursorPagination]);

  const selectedUserKey = filters.user_id != null ? String(filters.user_id) : null;
  const selectedAPIKey = filters.api_key_id != null ? String(filters.api_key_id) : null;

  useEffect(() => {
    writeAdminUsageFilterState(filters, selectedUserLabel, selectedAPIKeyLabel, searchField);
  }, [filters.account, filters.api_key_id, filters.model, filters.platform, filters.user_id, searchField, selectedAPIKeyLabel, selectedUserLabel]);

  const activeStats = summaryStats;

  const { allColumns } = useUsageTableColumns('admin');

  const handlePlatformChange = useCallback((key: string) => {
    updateFilter('platform', key);
  }, [updateFilter]);

  const platformSelectItems = useMemo(() => [
    { key: '', label: t('common.all') },
    ...platforms.map((p) => ({ key: p, label: platformName(p) })),
  ], [platformName, platforms, t]);

  const selectedPlatformLabel = useMemo(() => {
    if (!filters.platform) {
      return <span className="text-text-tertiary">{t('usage.platform')}</span>;
    }
    return platformSelectItems.find((item) => item.key === filters.platform)?.label ?? platformName(filters.platform);
  }, [filters.platform, platformName, platformSelectItems, t]);

  const columnOptions = useMemo(() => {
    return allColumns
      .flatMap((column) => {
        if (column.key === 'duration_ms') return [];
        if (column.key === 'first_token_ms') {
          return [{ key: 'latency', label: `${t('usage.first_token')}/${t('usage.duration')}` }];
        }
        return [{
          key: column.key,
          label: typeof column.title === 'string' ? column.title : column.key,
        }];
      });
  }, [allColumns, t]);

  const selectedVisibleColumnKeys = useMemo(
    () => new Set(columnOptions.map((option) => option.key).filter((key) => selectedColumnKeys.has(key))),
    [columnOptions, selectedColumnKeys],
  );

  useEffect(() => {
    const validKeys = new Set(columnOptions.map((option) => option.key));
    setSelectedColumnKeys((current) => {
      const next = new Set(Array.from(current).filter((key) => validKeys.has(key)));
      if (next.size === 0) {
        for (const key of ADMIN_USAGE_DEFAULT_COLUMN_KEYS) {
          if (validKeys.has(key)) next.add(key);
        }
      }
      if (next.size === current.size && Array.from(next).every((key) => current.has(key))) {
        return current;
      }
      return next;
    });
  }, [columnOptions]);

  useEffect(() => {
    writeAdminUsageColumnKeys(selectedColumnKeys);
  }, [selectedColumnKeys]);

  const columns = useMemo(() => {
    const selectedActualKeys = new Set(selectedVisibleColumnKeys);
    if (selectedVisibleColumnKeys.has('latency')) {
      selectedActualKeys.add('first_token_ms');
      selectedActualKeys.add('duration_ms');
    }
    const visible = allColumns.filter((column) => selectedActualKeys.has(column.key));
    return combineUsageTimingColumns(visible.length > 0 ? visible : allColumns.slice(0, 1));
  }, [allColumns, selectedVisibleColumnKeys]);

  const selectedColumnCount = selectedVisibleColumnKeys.size;
  const handleColumnToggle = useCallback((key: string) => {
    startTransition(() => {
      setSelectedColumnKeys((current) => {
        const next = new Set(current);
        if (next.has(key)) {
          if (next.size <= 1) return current;
          next.delete(key);
        } else {
          next.add(key);
        }
        return next;
      });
    });
  }, []);

  const total = paginationView?.total ?? data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);
  const canUseCursor = !isPlaceholderData;
  const summaryTotal = paginationView?.total;
  const totalExact = Boolean(paginationView || (canUseCursor && data?.total_exact));
  const paginationStatus = paginationView ? 'ready' : pageIndexError ? 'failed' : pageInfo?.status ?? 'preparing';
  const highlightResetKey = useMemo(
    () => JSON.stringify({ ...filters, page, pageSize }),
    [filters, page, pageSize],
  );
  const handleSetPage = useCallback((nextPage: number) => {
    setPage(nextPage, canUseCursor ? data?.next_cursor : undefined, pageInfo);
  }, [canUseCursor, data?.next_cursor, pageInfo, setPage]);

  return (
    <div>
      {/* 聚合统计 */}
      <div className="mb-6 space-y-4">
        {activeStats ? (
          <div className="ag-overview-metrics-grid grid gap-3">
            <StatCard
              title={t('usage.total_requests')}
              value={activeStats.total_requests.toLocaleString()}
              icon={<Activity className="w-5 h-5" />}
              tone="violet"
            />
            <StatCard
              title={t('usage.total_tokens')}
              value={fmtNum(activeStats.total_tokens)}
              icon={<Sigma className="w-5 h-5" />}
              tone="stream"
            />
            <StatCard
              title={t('usage.actual_cost')}
              value={<CostValue value={activeStats.total_actual_cost} decimals={4} tone="actual" />}
              icon={<DollarSign className="w-5 h-5" />}
              tone="amber"
            />
            <StatCard
              title={t('usage.total_cost')}
              value={<CostValue value={activeStats.total_cost} decimals={4} tone="standard" />}
              icon={<DollarSign className="w-5 h-5" />}
              tone="emerald"
            />
          </div>
        ) : (
          <StatsSkeleton />
        )}

      </div>

      <TablePage
        className="ag-usage-page ag-toolbar-standard-page"
        footer={(
          <TablePaginationFooter
            page={page}
            pageSize={pageSize}
            pageSizeOptions={PAGE_SIZE_OPTIONS}
            setPage={handleSetPage}
            setPageSize={setPageSize}
            summaryTotal={summaryTotal}
            summaryTotalExact={summaryTotal != null ? true : undefined}
            total={total}
            hasMore={canUseCursor ? data?.has_more : false}
            totalExact={totalExact}
            totalPages={totalPages}
            enablePageJump={Boolean(paginationView)}
            paginationStatus={paginationStatus}
            isPaginationRefreshing={!activeSnapshot && pageInfo?.refreshing}
            snapshotAt={paginationView?.created_at}
            onRefreshPagination={refreshPagination}
          />
        )}
        isFetching={isPlaceholderData && isUsageFetching && !isLoading}
      >
      {/* 筛选栏 */}
      <PageToolbarFrame>
        <div className="ag-page-toolbar-filters">
          <div className="ag-page-toolbar-filter-row">
            <div className="ag-toolbar-search">
              <UsageSearchFilter
                accountValue={filters.account ?? ''}
                activeField={searchField}
                apiKeyScope="admin"
                fields={ADMIN_USAGE_SEARCH_FIELDS}
                modelValue={filters.model ?? ''}
                selectedAPIKey={selectedAPIKey}
                selectedAPIKeyLabel={selectedAPIKeyLabel}
                selectedUserKey={selectedUserKey}
                selectedUserLabel={selectedUserLabel}
                onAccountChange={handleAccountChange}
                onAPIKeyChange={handleAPIKeySelectionChange}
                onFieldChange={handleSearchFieldChange}
                onModelChange={handleModelChange}
                onUserChange={handleUserSelectionChange}
              />
            </div>
            <div className="ag-toolbar-control">
              <SimpleSelect
                ariaLabel={t('usage.platform')}
                fullWidth
                items={platformSelectItems}
                selectedKey={filters.platform || ''}
                selectedLabel={selectedPlatformLabel}
                onSelectionChange={handlePlatformChange}
              />
            </div>
            <div className="ag-toolbar-date">
              <CommonDatePicker
                allowClear
                clearLabel={t('common.clear')}
                hideLabel
                label={t('usage.start_date')}
                maxValue={filters.end_date || undefined}
                name="startDate"
                prefix={t('usage.start_date_short', '起始')}
                value={filters.start_date}
                onChange={handleStartDateChange}
              />
            </div>
            <div className="ag-toolbar-date">
              <CommonDatePicker
                allowClear
                clearLabel={t('common.clear')}
                hideLabel
                label={t('usage.end_date')}
                minValue={filters.start_date || undefined}
                name="endDate"
                prefix={t('usage.end_date_short', '结束')}
                value={filters.end_date}
                onChange={handleEndDateChange}
              />
            </div>
          </div>
        </div>
        <div className="ag-page-toolbar-actions ag-usage-toolbar-actions">
          <RefreshControl
            value={autoRefresh}
            options={ADMIN_AUTO_REFRESH_OPTIONS}
            ariaLabel={t('usage.auto_update')}
            refreshAriaLabel={t('common.refresh', 'Refresh')}
            onChange={setAutoRefresh}
            onAutoRefresh={handleAutoRefresh}
            onRefresh={handleManualRefresh}
            isAutoRefreshing={isUsageTableRefreshing}
            isRefreshing={isRefreshing}
          />
          <ColumnVisibilityMenu
            label={t('usage.column_visibility', '列显示')}
            options={columnOptions}
            selectedCount={selectedColumnCount}
            selectedKeys={selectedVisibleColumnKeys}
            onToggle={handleColumnToggle}
          />
        </div>
      </PageToolbarFrame>

      {/* 使用记录表格 */}
      <UsageRichTooltipProvider>
        <RecordsTable
          ariaLabel={t('usage.title', 'Usage')}
          columns={columns}
          dataVersion={dataUpdatedAt}
          emptyDescription={t('usage.empty_description', '调整筛选条件后重试')}
          emptyTitle={t('common.no_data')}
          footer={false}
          highlightNewRows={autoRefreshEnabled && page === 1}
          highlightResetKey={highlightResetKey}
          hasMore={canUseCursor ? data?.has_more : false}
          isLoading={isLoading}
          mobileLayout="usageGridWithUser"
          page={page}
          pageSize={pageSize}
          rows={data?.list ?? EMPTY_USAGE_ROWS}
          setPage={handleSetPage}
          setPageSize={setPageSize}
          summaryTotal={summaryTotal}
          summaryTotalExact={summaryTotal != null ? true : undefined}
          suppressHighlight={isPlaceholderData}
          total={total}
          totalExact={totalExact}
        />
      </UsageRichTooltipProvider>
      </TablePage>
    </div>
  );
}
