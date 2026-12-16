import { PageToolbarFrame } from '../../shared/components/PageToolbar';
import { startTransition, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { Card } from '../../shared/components/Card';
import { Button, Meter } from '@heroui/react';
import { usageApi } from '../../shared/api/usage';
import { queryKeys } from '../../shared/queryKeys';
import { useCursorPagination } from '../../shared/hooks/useCursorPagination';
import { isUsagePaginationExpired, useUsagePageIndex } from '../../shared/hooks/useUsagePageIndex';
import { usePlatforms } from '../../shared/hooks/usePlatforms';
import { useAuth } from '../../app/providers/AuthProvider';
import { useToast } from '../../shared/ui';
import { Activity, DollarSign, Clock, Gauge, Percent, Sigma, Upload } from 'lucide-react';
import type { UsageQuery } from '../../shared/types';
import { UsageRichTooltipProvider, fmtNum, type UsageRow } from '../../shared/columns/usageColumns';
import { getSessionAPIKey, getTokenAPIKeyID } from '../../shared/api/client';
import { CcsImportModal } from './userkeys/CcsImportModal';
import { RecordsTable } from '../../shared/components/RecordsTable';
import { TablePage } from '../../shared/components/TablePage';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { CommonDatePicker } from '../../shared/components/CommonDatePicker';
import { UsageSearchFilter, type UsageSearchField } from '../../shared/components/UsageSearchFilter';
import { CostValue } from '../../shared/components/CostValue';
import { RefreshControl } from '../../shared/components/RefreshControl';
import { SimpleSelect } from '../../shared/components/SimpleSelect';
import { PAGE_SIZE_OPTIONS } from '../../shared/constants';
import { USER_AUTO_REFRESH_OPTIONS, usePersistentAutoRefresh } from '../../shared/hooks/usePersistentAutoRefresh';
import { STORAGE_KEYS } from '../../shared/storageKeys';
import { getTotalPages } from '../../shared/utils/pagination';
import { createPagedRowsStructuralSharing } from '../../shared/utils/structuralSharing';
import { formatRateMultiplier } from '../../shared/utils/rateMultiplier';
import { type MetricTone, METRIC_TONE_CLASSES, METRIC_TONE_STYLES } from '../../shared/ui/metricTones';
import { useUsageTableColumns } from '../../shared/columns/usageTableColumns';

const USER_USAGE_AUTO_UPDATE_STORAGE_KEY = STORAGE_KEYS.ui.userUsageAutoRefresh;
const USER_USAGE_FILTER_STORAGE_KEY = STORAGE_KEYS.ui.userUsageFilters;
const USER_USAGE_SEARCH_FIELDS: readonly UsageSearchField[] = ['model', 'api_key'];
const CUSTOMER_USAGE_SEARCH_FIELDS: readonly UsageSearchField[] = ['model'];
const EMPTY_USAGE_ROWS: UsageRow[] = [];
const shareUserUsageRows = createPagedRowsStructuralSharing<UsageRow>();

function resolveInitialUserSearchField(filters: Partial<UsageQuery>, customerScope: boolean): UsageSearchField {
  if (!customerScope && filters.api_key_id != null) return 'api_key';
  return 'model';
}

type StoredUserUsageFilters = {
  api_key_id?: number;
  api_key_label?: string;
  model?: string;
  platform?: string;
  search_field?: UsageSearchField;
};

type UserUsageFilterState = {
  apiKeyLabel: string;
  filters: Partial<UsageQuery>;
  searchField: UsageSearchField;
};

function readStoredPositiveID(value: unknown) {
  const parsed = typeof value === 'number' ? value : Number(value);
  return Number.isFinite(parsed) && parsed > 0 ? Math.floor(parsed) : undefined;
}

function isStoredFilterRecord(value: unknown): value is Record<string, unknown> {
  return value != null && typeof value === 'object' && !Array.isArray(value);
}

function userUsageFilterStorageKey(customerScope: boolean) {
  return customerScope ? STORAGE_KEYS.ui.apiKeyUsageFilters : USER_USAGE_FILTER_STORAGE_KEY;
}

function readUserUsageFilterState(customerScope: boolean): UserUsageFilterState {
  const fallback: UserUsageFilterState = { apiKeyLabel: '', filters: {}, searchField: 'model' };
  if (typeof window === 'undefined') return fallback;

  try {
    const raw = window.localStorage.getItem(userUsageFilterStorageKey(customerScope));
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    if (!isStoredFilterRecord(parsed)) return fallback;

    const filters: Partial<UsageQuery> = {};
    const model = typeof parsed.model === 'string' ? parsed.model.trim() : '';
    const platform = customerScope ? '' : (typeof parsed.platform === 'string' ? parsed.platform.trim() : '');
    const apiKeyID = customerScope ? undefined : readStoredPositiveID(parsed.api_key_id);

    if (model) filters.model = model;
    if (platform) filters.platform = platform;
    if (apiKeyID != null) filters.api_key_id = apiKeyID;

    const allowedFields = customerScope ? CUSTOMER_USAGE_SEARCH_FIELDS : USER_USAGE_SEARCH_FIELDS;
    const storedField = typeof parsed.search_field === 'string' && allowedFields.includes(parsed.search_field as UsageSearchField)
      ? (parsed.search_field as UsageSearchField)
      : resolveInitialUserSearchField(filters, customerScope);

    return {
      apiKeyLabel: apiKeyID != null ? (typeof parsed.api_key_label === 'string' && parsed.api_key_label ? parsed.api_key_label : `#${apiKeyID}`) : '',
      filters,
      searchField: storedField,
    };
  } catch {
    return fallback;
  }
}

function writeUserUsageFilterState(
  filters: Partial<UsageQuery>,
  apiKeyLabel: string,
  searchField: UsageSearchField,
  customerScope: boolean,
) {
  if (typeof window === 'undefined') return;

  const stored: StoredUserUsageFilters = {};
  const model = filters.model?.trim();
  if (model) stored.model = model;
  if (!customerScope && filters.platform) stored.platform = filters.platform;
  if (!customerScope && filters.api_key_id != null && filters.api_key_id > 0) {
    stored.api_key_id = filters.api_key_id;
    if (apiKeyLabel) stored.api_key_label = apiKeyLabel;
  }
  if (!customerScope && searchField !== 'model') {
    stored.search_field = searchField;
  }

  try {
    const storageKey = userUsageFilterStorageKey(customerScope);
    if (Object.keys(stored).length > 0) {
      window.localStorage.setItem(storageKey, JSON.stringify(stored));
    } else {
      window.localStorage.removeItem(storageKey);
    }
  } catch {
    // localStorage may be unavailable in restricted browser modes.
  }
}

function StatCard({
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
}

function APIKeyInfoBar() {
  const { t } = useTranslation();
  const { user } = useAuth();
  const { toast } = useToast();
  const [ccsOpen, setCcsOpen] = useState(false);
  if (!user?.api_key_id) return null;

  const quota = user.api_key_quota_usd ?? 0;
  const used = user.api_key_used_quota ?? 0;
  const expiresAt = user.api_key_expires_at;
  const pct = quota > 0 ? Math.min((used / quota) * 100, 100) : 0;

  // 原文 Key 仅在 API Key 登录当次会话内通过 sessionStorage 暂存；刷新页面后丢失，
  // 此时按钮会提示用户重新登录。
  const sessionKey = getSessionAPIKey();
  const canImportCcs = !!sessionKey;

  function handleImportCcs() {
    if (!sessionKey) {
      toast('error', t('user_keys.ccs_session_expired'));
      return;
    }
    setCcsOpen(true);
  }

  // 后端已经把"实际扣费倍率 × 销售倍率"折算成单一字段 api_key_rate，
  // 前端拿不到原始来源，避免通过 DevTools 推断 reseller 定价模型。
  const effectiveRate = user.api_key_rate;

  // 到期时间格式化
  let expiresLabel = '';
  let expiresWarning = false;
  if (expiresAt) {
    const d = new Date(expiresAt);
    const now = new Date();
    const diffDays = Math.ceil((d.getTime() - now.getTime()) / 86400000);
    expiresLabel = d.toLocaleDateString();
    expiresWarning = diffDays <= 7;
  }

  return (
    <Card className="mb-5">
      <Card.Content className="flex items-center gap-4 px-4 py-3 text-sm flex-wrap">
        {quota > 0 && (
          <div className="flex items-center gap-2">
            <Gauge className="w-3.5 h-3.5 text-text-tertiary" />
            <span className="text-text-tertiary">{t('auth.apikey_quota')}:</span>
            <span className={pct >= 90 ? 'text-danger font-medium' : 'text-text-secondary'}>
              ${used.toFixed(4)} / ${quota.toFixed(2)}
            </span>
            <Meter
              aria-label={t('auth.apikey_quota')}
              className="w-20"
              color={pct >= 90 ? 'danger' : pct >= 70 ? 'warning' : 'accent'}
              maxValue={100}
              minValue={0}
              size="sm"
              value={pct}
            >
              <Meter.Track>
                <Meter.Fill />
              </Meter.Track>
            </Meter>
          </div>
        )}

        {quota === 0 && (
          <div className="flex items-center gap-2 text-text-tertiary">
            <Gauge className="w-3.5 h-3.5" />
            <span>{t('auth.apikey_quota')}: {t('auth.apikey_unlimited')}</span>
          </div>
        )}

        {expiresAt && (
          <div className="flex items-center gap-2">
            <Clock className="w-3.5 h-3.5 text-text-tertiary" />
            <span className="text-text-tertiary">{t('auth.apikey_expires')}:</span>
            <span className={expiresWarning ? 'text-warning font-medium' : 'text-text-secondary'}>
              {expiresLabel}
            </span>
          </div>
        )}

        {!expiresAt && (
          <div className="flex items-center gap-2 text-text-tertiary">
            <Clock className="w-3.5 h-3.5" />
            <span>{t('auth.apikey_expires')}: {t('auth.apikey_never')}</span>
          </div>
        )}

        {effectiveRate != null && Number.isFinite(effectiveRate) && effectiveRate >= 0 && (
          <div className="flex items-center gap-2">
            <Percent className="w-3.5 h-3.5 text-text-tertiary" />
            <span className="text-text-tertiary">{t('auth.apikey_rate', '倍率')}:</span>
            <span className="text-text-secondary font-mono">{formatRateMultiplier(effectiveRate)}x</span>
          </div>
        )}

        <Button
          type="button"
          onPress={handleImportCcs}
          isDisabled={!canImportCcs}
          className="ml-auto"
          size="sm"
          variant="outline"
        >
          <Upload className="w-3.5 h-3.5" />
          <span>{t('user_keys.import_ccs')}</span>
        </Button>

        <CcsImportModal
          open={ccsOpen}
          ccsKeyValue={sessionKey}
          groupBound
          onClose={() => setCcsOpen(false)}
        />
      </Card.Content>
    </Card>
  );
}

export default function UserUsageContent() {
  const { t } = useTranslation();
  const { user, isAPIKeySession } = useAuth();
  const customerScope = isAPIKeySession || getTokenAPIKeyID() != null || !!user?.api_key_id;
  const { activeSnapshot, beforeId, page, setPage, pageSize, setPageSize, resetCursorPagination } = useCursorPagination(20, 'user.usage');
  const [initialFilterState] = useState(() => readUserUsageFilterState(customerScope));
  const [filters, setFilters] = useState<Partial<UsageQuery>>(() => initialFilterState.filters);
  const [selectedAPIKeyLabel, setSelectedAPIKeyLabel] = useState(initialFilterState.apiKeyLabel);
  const [searchField, setSearchField] = useState<UsageSearchField>(() => initialFilterState.searchField);
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(USER_USAGE_AUTO_UPDATE_STORAGE_KEY, 0, USER_AUTO_REFRESH_OPTIONS);
  const autoRefreshEnabled = autoRefresh > 0;
  const searchFields = customerScope ? CUSTOMER_USAGE_SEARCH_FIELDS : USER_USAGE_SEARCH_FIELDS;
  const effectiveSearchField: UsageSearchField = customerScope ? 'model' : searchField;

  const handleModelChange = useCallback((model: string) => {
    const nextModel = model || undefined;
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => (prev.model === nextModel ? prev : { ...prev, model: nextModel }));
    });
  }, [resetCursorPagination]);

  const handleAPIKeyChange = useCallback((key: string, label: string) => {
    setSelectedAPIKeyLabel(key ? label : '');
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => ({
        ...prev,
        api_key_id: key ? Number(key) : undefined,
      }));
    });
  }, [resetCursorPagination]);

  const handleSearchFieldChange = useCallback((nextField: UsageSearchField) => {
    setSearchField(nextField);
    setSelectedAPIKeyLabel('');
    startTransition(() => {
      resetCursorPagination();
      setFilters((prev) => {
        if (prev.model == null && prev.api_key_id == null) return prev;
        return { ...prev, api_key_id: undefined, model: undefined };
      });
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

  const queryParams = useMemo<UsageQuery>(() => ({
    page,
    page_size: pageSize,
    before_id: beforeId,
    snapshot: activeSnapshot?.snapshot,
    ...filters,
  }), [activeSnapshot?.snapshot, beforeId, filters, page, pageSize]);

  const { info: pageInfo, error: pageIndexError, refresh: refreshPageIndex } = useUsagePageIndex('user', filters, page === 1 || !activeSnapshot);
  const paginationView = activeSnapshot ?? (pageInfo?.status === 'ready' ? pageInfo : undefined);

  const { platforms, platformName } = usePlatforms();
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

  const {
    data,
    dataUpdatedAt,
    isFetching: isUsageFetching,
    isLoading,
    isPlaceholderData,
    refetch: refetchUsage,
    error: usageError,
  } = useQuery({
    queryKey: queryKeys.userUsage(queryParams),
    queryFn: ({ signal }) => usageApi.list(queryParams, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: autoRefreshEnabled,
    refetchOnWindowFocus: autoRefreshEnabled,
    placeholderData: keepPreviousData,
    structuralSharing: shareUserUsageRows,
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

  // 聚合统计（跟随筛选条件，独立于分页）
  const { data: stats, isFetching: isStatsFetching, refetch: refetchStats } = useQuery({
    queryKey: queryKeys.userUsageStats(filters),
    queryFn: ({ signal }) => usageApi.userStats(filters, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
  });

  const isRefreshing = isUsageFetching || isStatsFetching;
  const isUsageTableRefreshing = isUsageFetching;

  const handleManualRefresh = useCallback(() => {
    refreshPagination();
    void refetchStats({ cancelRefetch: false });
  }, [refetchStats, refreshPagination]);

  const handleAutoRefresh = useCallback(() => {
    void refetchUsage({ cancelRefetch: false });
  }, [refetchUsage]);

  const updateFilter = useCallback((key: string, value: string) => {
    const nextValue = key === 'api_key_id' && value ? Number(value) : value || undefined;
    startTransition(() => {
      setFilters((prev) => ({ ...prev, [key]: nextValue }));
      resetCursorPagination();
    });
  }, [resetCursorPagination]);

  const handlePlatformChange = useCallback((key: string) => {
    updateFilter('platform', key);
  }, [updateFilter]);

  useEffect(() => {
    if (!customerScope) return;
    setSelectedAPIKeyLabel('');
    setFilters((prev) => {
      if (prev.api_key_id == null && !prev.platform) return prev;
      const next = { ...prev };
      delete next.api_key_id;
      delete next.platform;
      return next;
    });
  }, [customerScope]);

  useEffect(() => {
    writeUserUsageFilterState(filters, selectedAPIKeyLabel, searchField, customerScope);
  }, [customerScope, filters.api_key_id, filters.model, filters.platform, searchField, selectedAPIKeyLabel]);

  const list = data?.list ?? EMPTY_USAGE_ROWS;
  const total = paginationView?.total ?? data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);
  const summaryTotal = paginationView?.total;
  const canUseCursor = !isPlaceholderData;
  const totalExact = Boolean(paginationView || (canUseCursor && data?.total_exact));
  const paginationStatus = paginationView ? 'ready' : pageIndexError ? 'failed' : pageInfo?.status ?? 'preparing';
  const visibleActualCost = customerScope ? (stats?.total_billed_cost ?? 0) : (stats?.total_actual_cost ?? 0);
  const highlightResetKey = useMemo(
    () => JSON.stringify({ ...filters, page, pageSize }),
    [filters, page, pageSize],
  );

  const { columns } = useUsageTableColumns(customerScope ? 'apiKey' : 'user');

  return (
    <div>
      {/* API Key 登录信息 */}
      <APIKeyInfoBar />

      {/* 概览统计 */}
      <div className={`ag-overview-metrics-grid mb-6 grid gap-3 ${customerScope ? 'ag-overview-metrics-grid--three' : ''}`}>
        <StatCard
          title={t('usage.total_requests')}
          value={(stats?.total_requests ?? 0).toLocaleString()}
          icon={<Activity className="w-5 h-5" />}
          tone="violet"
        />
        <StatCard
          title={t('usage.total_tokens')}
          value={fmtNum(stats?.total_tokens ?? 0)}
          icon={<Sigma className="w-5 h-5" />}
          tone="stream"
        />
        <StatCard
          title={t('usage.actual_cost')}
          value={<CostValue value={visibleActualCost} decimals={4} tone="actual" />}
          icon={<DollarSign className="w-5 h-5" />}
          tone="amber"
        />
        {!customerScope && (
          <StatCard
            title={t('usage.total_cost')}
            value={<CostValue value={stats?.total_cost ?? 0} decimals={4} tone="standard" />}
            icon={<DollarSign className="w-5 h-5" />}
            tone="emerald"
          />
        )}
      </div>

      <TablePage
        className="ag-usage-page"
        footer={(
          <TablePaginationFooter
            page={page}
            pageSize={pageSize}
            pageSizeOptions={PAGE_SIZE_OPTIONS}
            setPage={(nextPage) => setPage(nextPage, canUseCursor ? data?.next_cursor : undefined, pageInfo)}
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
                activeField={effectiveSearchField}
                apiKeyScope="user"
                fields={searchFields}
                modelValue={filters.model ?? ''}
                selectedAPIKey={filters.api_key_id ? String(filters.api_key_id) : null}
                selectedAPIKeyLabel={selectedAPIKeyLabel}
                onAPIKeyChange={handleAPIKeyChange}
                onFieldChange={handleSearchFieldChange}
                onModelChange={handleModelChange}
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
        <div className="ag-page-toolbar-actions">
          <RefreshControl
            value={autoRefresh}
            options={USER_AUTO_REFRESH_OPTIONS}
            ariaLabel={t('usage.auto_update')}
            refreshAriaLabel={t('common.refresh', 'Refresh')}
            onChange={setAutoRefresh}
            onAutoRefresh={handleAutoRefresh}
            onRefresh={handleManualRefresh}
            isAutoRefreshing={isUsageTableRefreshing}
            isRefreshing={isRefreshing}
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
          mobileLayout="usageGrid"
          page={page}
          pageSize={pageSize}
          rows={list}
          setPage={(nextPage) => setPage(nextPage, canUseCursor ? data?.next_cursor : undefined, pageInfo)}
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
