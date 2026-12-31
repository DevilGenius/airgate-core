import { memo, startTransition, useCallback, useEffect, useMemo, useState } from 'react';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { AlertDialog, Button, Spinner } from '@heroui/react';
import { SlidersHorizontal, Trash2 } from 'lucide-react';
import { monitorApi } from '../../shared/api/monitor';
import { subscribeAdminEvents } from '../../shared/api/adminEvents';
import { queryKeys } from '../../shared/queryKeys';
import { DialogTriggerShim } from '../../shared/components/DialogTriggerShim';
import { PageToolbarFrame } from '../../shared/components/PageToolbar';
import { RefreshControl } from '../../shared/components/RefreshControl';
import { ToolbarMenu, ToolbarMenuItem } from '../../shared/components/ToolbarMenu';
import { TablePage } from '../../shared/components/TablePage';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { PAGE_SIZE_OPTIONS } from '../../shared/constants';
import { usePersistentAutoRefresh } from '../../shared/hooks/usePersistentAutoRefresh';
import { usePagination } from '../../shared/hooks/usePagination';
import { STORAGE_KEYS } from '../../shared/storageKeys';
import type { MonitorEventResp, MonitorRequestEventResp, MonitorRuntimeFeatureUpdateReq } from '../../shared/types';
import { getTotalPages } from '../../shared/utils/pagination';
import { useToast } from '../../shared/ui';
import { DEFAULT_PAGE_SIZE } from './monitor/constants';
import { IncidentDetailModal } from './monitor/IncidentDetailModal';
import { MonitorQueryBar } from './monitor/MonitorQueryBar';
import { MonitorRuntimeStats } from './monitor/MonitorRuntimeStats';
import { MonitorTable } from './monitor/MonitorTable';
import { RequestTimeline } from './monitor/RequestTimeline';
import { totalForCursorPage } from './monitor/pagination';
import { buildMonitorQuery, type MonitorSearchTerm } from './monitor/monitorSearch';
import { incidentSourceBucket, type UnifiedMonitorRow } from './monitor/types';

const MONITOR_AUTO_REFRESH_OPTIONS = [0, 5, 15, 30] as const;

type CursorPoint = { cursor: string; cursor_id: number };
type PageCursorState = {
  req?: CursorPoint;
  reqDone?: boolean;
  inc?: CursorPoint;
  incDone?: boolean;
};

function parseTimestampMs(value?: string): number {
  if (!value) return 0;
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? 0 : ms;
}

const MonitorFeaturesMenu = memo(function MonitorFeaturesMenu({
  busy,
  imageHashEnabled,
  label,
  onToggle,
  requestTraceEnabled,
  textHashEnabled,
  textHashLabel,
  imageHashLabel,
  requestTraceLabel,
}: {
  busy: boolean;
  imageHashEnabled: boolean;
  imageHashLabel: string;
  label: string;
  onToggle: (patch: MonitorRuntimeFeatureUpdateReq) => void;
  requestTraceEnabled: boolean;
  requestTraceLabel: string;
  textHashEnabled: boolean;
  textHashLabel: string;
}) {
  const enabledCount = Number(textHashEnabled) + Number(imageHashEnabled) + Number(requestTraceEnabled);

  return (
    <ToolbarMenu
      ariaLabel={label}
      className="ag-page-toolbar-button button button--sm button--secondary inline-flex min-w-0 items-center justify-start gap-2 whitespace-nowrap px-3"
      icon={<SlidersHorizontal className="h-4 w-4 shrink-0" aria-hidden="true" />}
      label={(
        <>
          <span className="ag-monitor-features-label">{label}</span>
          <span className="ag-monitor-features-count">{enabledCount}/3</span>
        </>
      )}
      rootClassName="ag-monitor-features-menu"
    >
      {() => (
        <>
          <ToolbarMenuItem
            isDisabled={busy}
            isSelected={textHashEnabled}
            role="menuitemcheckbox"
            onSelect={() => onToggle({ text_hash_enabled: !textHashEnabled })}
          >
            {textHashLabel}
          </ToolbarMenuItem>
          <ToolbarMenuItem
            isDisabled={busy}
            isSelected={imageHashEnabled}
            role="menuitemcheckbox"
            onSelect={() => onToggle({ image_hash_enabled: !imageHashEnabled })}
          >
            {imageHashLabel}
          </ToolbarMenuItem>
          <ToolbarMenuItem
            isDisabled={busy}
            isSelected={requestTraceEnabled}
            role="menuitemcheckbox"
            onSelect={() => onToggle({ request_trace_enabled: !requestTraceEnabled })}
          >
            {requestTraceLabel}
          </ToolbarMenuItem>
        </>
      )}
    </ToolbarMenu>
  );
});

type MonitorClearTarget = 'request_events' | 'traces' | 'monitor_events';

const MonitorClearMenu = memo(function MonitorClearMenu({
  busy,
  label,
  monitorEventsLabel,
  onSelect,
  requestEventsLabel,
  tracesLabel,
}: {
  busy: boolean;
  label: string;
  monitorEventsLabel: string;
  onSelect: (target: MonitorClearTarget) => void;
  requestEventsLabel: string;
  tracesLabel: string;
}) {
  return (
    <ToolbarMenu
      ariaLabel={label}
      className="ag-page-toolbar-button button button--sm button--secondary mc-toolbar-btn--danger inline-flex min-w-0 items-center justify-start gap-2 whitespace-nowrap px-3"
      disabled={busy}
      icon={<Trash2 className="h-4 w-4 shrink-0" aria-hidden="true" />}
      label={<span className="ag-monitor-features-label">{label}</span>}
      rootClassName="ag-monitor-clear-menu"
    >
      {(close) => (
        <>
          <ToolbarMenuItem
            isDisabled={busy}
            role="menuitem"
            showCheckIndicator={false}
            onSelect={() => {
              close();
              onSelect('request_events');
            }}
          >
            {requestEventsLabel}
          </ToolbarMenuItem>
          <ToolbarMenuItem
            isDisabled={busy}
            role="menuitem"
            showCheckIndicator={false}
            onSelect={() => {
              close();
              onSelect('traces');
            }}
          >
            {tracesLabel}
          </ToolbarMenuItem>
          <ToolbarMenuItem
            isDisabled={busy}
            role="menuitem"
            showCheckIndicator={false}
            onSelect={() => {
              close();
              onSelect('monitor_events');
            }}
          >
            {monitorEventsLabel}
          </ToolbarMenuItem>
        </>
      )}
    </ToolbarMenu>
  );
});

const ADMIN_MONITOR_FILTERS_STORAGE_KEY = STORAGE_KEYS.ui.adminMonitorFilters;

function readStoredMonitorTerms(): MonitorSearchTerm[] {
  if (typeof window === 'undefined') return [];
  try {
    const raw = window.localStorage.getItem(ADMIN_MONITOR_FILTERS_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    const items = Array.isArray(parsed) ? parsed : (parsed && typeof parsed === 'object' && Array.isArray((parsed as { terms?: unknown }).terms) ? (parsed as { terms: unknown[] }).terms : []);
    return items.filter(
      (item): item is MonitorSearchTerm =>
        item != null
        && typeof item === 'object'
        && typeof (item as MonitorSearchTerm).field === 'string'
        && typeof (item as MonitorSearchTerm).value === 'string'
        && (item as MonitorSearchTerm).value.trim().length > 0,
    ).map((item) => ({ field: item.field, value: item.value.trim() }));
  } catch {
    return [];
  }
}

function writeStoredMonitorTerms(terms: MonitorSearchTerm[]) {
  if (typeof window === 'undefined') return;
  try {
    if (terms.length > 0) {
      window.localStorage.setItem(ADMIN_MONITOR_FILTERS_STORAGE_KEY, JSON.stringify({ terms }));
    } else {
      window.localStorage.removeItem(ADMIN_MONITOR_FILTERS_STORAGE_KEY);
    }
  } catch {
    // localStorage may be unavailable in restricted browser modes.
  }
}

export default function MonitorPage() {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(STORAGE_KEYS.ui.adminMonitorAutoRefresh, 0, MONITOR_AUTO_REFRESH_OPTIONS);
  const [timelineRow, setTimelineRow] = useState<MonitorRequestEventResp>();
  const [incidentRow, setIncidentRow] = useState<MonitorEventResp>();
  const [pendingClearAction, setPendingClearAction] = useState<MonitorClearTarget | null>(null);
  const [terms, setTerms] = useState<MonitorSearchTerm[]>(readStoredMonitorTerms);
  const [draftQuery, setDraftQuery] = useState('');
  const [timeAnchor, setTimeAnchor] = useState(() => Date.now());
  const [cursors, setCursors] = useState<Record<number, PageCursorState>>({});
  const { page, pageSize, setPage, setPageSize } = usePagination(DEFAULT_PAGE_SIZE, 'admin.monitor.requests');

  useEffect(() => {
    writeStoredMonitorTerms(terms);
  }, [terms]);

  const resetPagination = useCallback(() => {
    setCursors({});
    setPage(1);
  }, [setPage]);

  const handleDraftChange = useCallback((value: string) => {
    startTransition(() => {
      setDraftQuery(value);
      setTimeAnchor(Date.now());
      resetPagination();
    });
  }, [resetPagination]);

  const handleTermsChange = useCallback((next: MonitorSearchTerm[]) => {
    startTransition(() => {
      setTerms(next);
      setTimeAnchor(Date.now());
      resetPagination();
    });
  }, [resetPagination]);

  const handleClearFilters = useCallback(() => {
    startTransition(() => {
      setTerms([]);
      setDraftQuery('');
      setTimeAnchor(Date.now());
      resetPagination();
    });
  }, [resetPagination]);

  const parsed = useMemo(
    () => buildMonitorQuery(terms, draftQuery, timeAnchor),
    [terms, draftQuery, timeAnchor],
  );
  const { showRequests, showIncidents, sourceScope, requestFilters, incidentFilters } = parsed;
  const sort = requestFilters.sort ?? 'finished_at';
  const pageCursor = cursors[page] ?? {};
  const fetchRequests = showRequests && !pageCursor.reqDone;
  const fetchIncidents = showIncidents && !pageCursor.incDone;
  const requestListParams = { ...requestFilters, ...pageCursor.req, limit: pageSize, compact: true };
  const incidentListParams = { ...incidentFilters, ...pageCursor.inc, limit: pageSize };
  const hasActiveFilter = terms.length > 0 || draftQuery.trim().length > 0;
  const resetKey = useMemo(() => JSON.stringify({ terms, draftQuery, page, pageSize }), [terms, draftQuery, page, pageSize]);
  const showRequestStats = showRequests || !showIncidents;

  const runtimeQuery = useQuery({
    queryKey: queryKeys.monitorRuntime(),
    queryFn: ({ signal }) => monitorApi.runtime({ signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: autoRefresh > 0,
    refetchOnWindowFocus: autoRefresh > 0,
    placeholderData: keepPreviousData,
  });
  const summaryQuery = useQuery({
    queryKey: queryKeys.monitorSummary(),
    queryFn: ({ signal }) => monitorApi.summary({ signal }),
    enabled: showIncidents,
    meta: { globalLoading: false },
  });
  const requestSummaryQuery = useQuery({
    queryKey: queryKeys.monitorRequests('summary'),
    queryFn: ({ signal }) => monitorApi.requestSummary({ signal }),
    enabled: showRequests,
    meta: { globalLoading: false },
  });
  const runtimeFeaturesQuery = useQuery({
    queryKey: queryKeys.monitorRuntimeFeatures(),
    queryFn: ({ signal }) => monitorApi.runtimeFeatures({ signal }),
    enabled: showRequests,
    meta: { globalLoading: false },
  });
  const incidents = useQuery({
    queryKey: queryKeys.monitor('list', incidentListParams),
    enabled: fetchIncidents,
    queryFn: ({ signal }) => monitorApi.list(incidentListParams, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
  });
  const requests = useQuery({
    queryKey: queryKeys.monitorRequests('list', requestListParams),
    enabled: fetchRequests,
    queryFn: ({ signal }) => monitorApi.requestList(requestListParams, { signal }),
    meta: { globalLoading: false },
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
  });

  const resolveMutation = useMutation({
    mutationFn: monitorApi.resolve,
    onSuccess: () => {
      toast('success', t('monitor.resolve_success'));
      setIncidentRow(undefined);
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitor() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorSummary() });
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const clearRequestsMutation = useMutation({
    mutationFn: () => monitorApi.clearRequests(),
    onSuccess: (result) => {
      toast('success', t('monitor.request_clear_success', { count: result.deleted }));
      setPendingClearAction(null);
      resetPagination();
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorRequests() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorRuntime() });
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const clearRequestTracesMutation = useMutation({
    mutationFn: () => monitorApi.clearRequestTraces(),
    onSuccess: (result) => {
      toast('success', t('monitor.request_trace_clear_success', { count: result.deleted }));
      setPendingClearAction(null);
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorRuntime() });
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const clearMonitorEventsMutation = useMutation({
    mutationFn: () => monitorApi.clearEvents(),
    onSuccess: (result) => {
      toast('success', t('monitor.monitor_events_clear_success', { count: result.deleted }));
      setPendingClearAction(null);
      resetPagination();
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitor() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorSummary() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorRuntime() });
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const clearBusy = clearRequestsMutation.isPending || clearRequestTracesMutation.isPending || clearMonitorEventsMutation.isPending;
  const clearPending = pendingClearAction === 'traces'
    ? clearRequestTracesMutation.isPending
    : pendingClearAction === 'monitor_events'
      ? clearMonitorEventsMutation.isPending
      : clearRequestsMutation.isPending;
  const handleConfirmClear = useCallback(() => {
    if (pendingClearAction === 'traces') {
      clearRequestTracesMutation.mutate();
    } else if (pendingClearAction === 'request_events') {
      clearRequestsMutation.mutate();
    } else if (pendingClearAction === 'monitor_events') {
      clearMonitorEventsMutation.mutate();
    }
  }, [clearMonitorEventsMutation, clearRequestTracesMutation, clearRequestsMutation, pendingClearAction]);
  const runtimeFeaturesMutation = useMutation({
    mutationFn: monitorApi.updateRuntimeFeatures,
    onSuccess: (result, input: MonitorRuntimeFeatureUpdateReq) => {
      queryClient.setQueryData(queryKeys.monitorRuntimeFeatures(), result);
      if (typeof input.text_hash_enabled === 'boolean') {
        toast('success', t(input.text_hash_enabled ? 'monitor.text_hash_enabled' : 'monitor.text_hash_disabled'));
      } else if (typeof input.image_hash_enabled === 'boolean') {
        toast('success', t(input.image_hash_enabled ? 'monitor.image_hash_enabled' : 'monitor.image_hash_disabled'));
      } else if (typeof input.request_trace_enabled === 'boolean') {
        toast('success', t(input.request_trace_enabled ? 'monitor.request_trace_enabled' : 'monitor.request_trace_disabled'));
      }
    },
    onError: (err: Error) => toast('error', err.message),
  });

  const { refetch: refetchRequests } = requests;
  const { refetch: refetchIncidents } = incidents;
  const { refetch: refetchRequestSummary } = requestSummaryQuery;
  const { refetch: refetchSummary } = summaryQuery;
  const { refetch: refetchRuntime } = runtimeQuery;

  const refresh = useCallback((manual = false) => {
    if (manual && parsed.windowMinutes) {
      setTimeAnchor(Date.now());
    }
    if (manual || page === 1) {
      if (fetchRequests) void refetchRequests({ cancelRefetch: false });
      if (fetchIncidents) void refetchIncidents({ cancelRefetch: false });
    }
    if (showRequests) void refetchRequestSummary({ cancelRefetch: false });
    if (showIncidents) void refetchSummary({ cancelRefetch: false });
  }, [fetchIncidents, fetchRequests, page, parsed.windowMinutes, refetchIncidents, refetchRequestSummary, refetchRequests, refetchSummary, showIncidents, showRequests]);

  const handleManualRefresh = useCallback(() => {
    void refetchRuntime({ cancelRefetch: false });
    refresh(true);
  }, [refresh, refetchRuntime]);

  const handleRuntimeAutoRefresh = useCallback(() => {
    void refetchRuntime({ cancelRefetch: false });
    refresh();
  }, [refresh, refetchRuntime]);

  useEffect(() => {
    let timeoutId: number | undefined;
    let pendingWhileHidden = false;
    const refreshFromEvent = () => {
      timeoutId = undefined;
      if (document.hidden) {
        pendingWhileHidden = true;
        return;
      }
      refresh();
    };
    const handleVisibilityChange = () => {
      if (document.hidden || !pendingWhileHidden) return;
      pendingWhileHidden = false;
      window.clearTimeout(timeoutId);
      refreshFromEvent();
    };
    const unsubscribe = subscribeAdminEvents((event) => {
      if ((event.type !== 'monitor.changed' && event.type !== 'admin_events.reconnected' && event.type !== 'admin_events.gap') || timeoutId !== undefined) return;
      timeoutId = window.setTimeout(refreshFromEvent, 250);
    });
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      unsubscribe();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      window.clearTimeout(timeoutId);
    };
  }, [refresh]);

  const mergedPage = useMemo(() => {
    const reqList = fetchRequests ? (requests.data?.list ?? []) : [];
    const incList = fetchIncidents ? (incidents.data?.list ?? []) : [];

    const combined: UnifiedMonitorRow[] = [];
    for (const row of reqList) {
      const sortTime = row[sort] || row.created_at;
      combined.push({
        kind: 'request',
        rowKey: `req:${row.id}`,
        sortTime,
        sortMs: parseTimestampMs(sortTime),
        sourceBucket: 'requests',
        row,
      });
    }
    for (const row of incList) {
      const sortTime = row.updated_at;
      combined.push({
        kind: 'incident',
        rowKey: `inc:${row.id}`,
        sortTime,
        sortMs: parseTimestampMs(sortTime),
        sourceBucket: incidentSourceBucket(row.source),
        row,
      });
    }
    combined.sort((a, b) => {
      if (b.sortMs !== a.sortMs) return b.sortMs - a.sortMs;
      if (b.sortTime !== a.sortTime) return b.sortTime.localeCompare(a.sortTime);
      if (a.kind !== b.kind) return a.kind === 'request' ? -1 : 1;
      return b.row.id - a.row.id;
    });

    const visible = combined.slice(0, pageSize);
    let usedReq = 0;
    let usedInc = 0;
    let lastReq: Extract<UnifiedMonitorRow, { kind: 'request' }> | undefined;
    let lastInc: Extract<UnifiedMonitorRow, { kind: 'incident' }> | undefined;
    for (const item of visible) {
      if (item.kind === 'request') {
        usedReq += 1;
        lastReq = item;
      } else {
        usedInc += 1;
        lastInc = item;
      }
    }

    const nextReqDone = !fetchRequests || (!requests.data?.has_more && usedReq >= reqList.length);
    const nextIncDone = !fetchIncidents || (!incidents.data?.has_more && usedInc >= incList.length);
    const nextCursor: PageCursorState = {
      reqDone: nextReqDone,
      req: nextReqDone ? undefined : (lastReq ? { cursor: lastReq.sortTime, cursor_id: lastReq.row.id } : pageCursor.req),
      incDone: nextIncDone,
      inc: nextIncDone ? undefined : (lastInc ? { cursor: lastInc.row.updated_at, cursor_id: lastInc.row.id } : pageCursor.inc),
    };

    return {
      rows: visible,
      hasMore: !nextReqDone || !nextIncDone,
      nextCursor,
    };
  }, [fetchIncidents, fetchRequests, incidents.data, pageCursor.inc, pageCursor.req, pageSize, requests.data, sort]);

  const isPlaceholderData = (fetchRequests && requests.isPlaceholderData) || (fetchIncidents && incidents.isPlaceholderData);
  const isFetching = (fetchRequests && requests.isFetching) || (fetchIncidents && incidents.isFetching);
  const isLoading = (fetchRequests && requests.isLoading && !requests.data) || (fetchIncidents && incidents.isLoading && !incidents.data);
  const dataUpdatedAt = Math.max(
    fetchRequests ? requests.dataUpdatedAt : 0,
    fetchIncidents ? incidents.dataUpdatedAt : 0,
  );

  const changePage = (nextPage: number) => {
    if (nextPage === page + 1) {
      if (!mergedPage.hasMore || isPlaceholderData) return;
      setCursors(current => ({ ...current, [nextPage]: mergedPage.nextCursor }));
    } else if (nextPage > 1 && !cursors[nextPage]) {
      return;
    }
    setPage(nextPage);
  };

  const rowCount = mergedPage.rows.length;
  const total = totalForCursorPage(page, pageSize, rowCount, mergedPage.hasMore);
  const pendingFeatures = runtimeFeaturesMutation.isPending ? runtimeFeaturesMutation.variables : undefined;
  const features = runtimeFeaturesQuery.data;
  const featuresBusy = runtimeFeaturesQuery.isLoading || runtimeFeaturesMutation.isPending;
  const textHashEnabled = pendingFeatures?.text_hash_enabled ?? features?.text_hash_enabled ?? true;
  const imageHashEnabled = pendingFeatures?.image_hash_enabled ?? features?.image_hash_enabled ?? true;
  const requestTraceEnabled = pendingFeatures?.request_trace_enabled ?? features?.request_trace_enabled ?? false;
  const handleToggleFeature = useCallback(
    (patch: MonitorRuntimeFeatureUpdateReq) => runtimeFeaturesMutation.mutate(patch),
    [runtimeFeaturesMutation],
  );
  const tableLabel = sourceScope === 'requests'
    ? t('monitor.chains')
    : sourceScope === 'checks'
      ? t('monitor.checks')
      : sourceScope === 'service'
        ? t('monitor.service_faults')
        : t('monitor.unified_records');
  const failedRequestCount = requestSummaryQuery.data?.failed ?? 0;
  const openFaultCount = summaryQuery.data?.active_total ?? 0;

  return (
    <div>
      <MonitorRuntimeStats
        requestTable={showRequestStats}
        requestSummary={requestSummaryQuery.data}
        snapshot={runtimeQuery.data}
        summary={summaryQuery.data}
      />
      <TablePage
        className="ag-monitor-page ag-toolbar-standard-page"
        footer={(
          <TablePaginationFooter
            page={page}
            pageSize={pageSize}
            pageSizeOptions={PAGE_SIZE_OPTIONS}
            setPage={changePage}
            setPageSize={size => { resetPagination(); setPageSize(size); }}
            total={total}
            hasMore={mergedPage.hasMore}
            totalExact={false}
            totalPages={getTotalPages(total, pageSize)}
          />
        )}
        isFetching={rowCount > 0 && isPlaceholderData && isFetching}
      >
        <PageToolbarFrame>
          <div className="ag-page-toolbar-filters">
            <div className="ag-page-toolbar-filter-row">
              <MonitorQueryBar
                terms={terms}
                draft={draftQuery}
                matchCount={hasActiveFilter ? rowCount : undefined}
                hasMore={mergedPage.hasMore}
                onTermsChange={handleTermsChange}
                onDraftChange={handleDraftChange}
                onClear={handleClearFilters}
              />
            </div>
          </div>
          {(showRequests || showIncidents) && (
            <div className="mc-inline-summary">
              {showRequests && (
                <>
                  <span>{t('monitor.summary_request_failed')}</span>
                  <b>{failedRequestCount}</b>
                </>
              )}
              {showRequests && showIncidents && <i aria-hidden />}
              {showIncidents && (
                <>
                  <span>{t('monitor.summary_open_faults')}</span>
                  <b className={openFaultCount > 0 ? 'mc-alert' : undefined}>{openFaultCount}</b>
                </>
              )}
            </div>
          )}
          <div className={`ag-page-toolbar-actions ag-monitor-toolbar-actions${showRequests ? '' : ' ag-monitor-toolbar-actions--single'}`}>
            {showRequests ? (
              <>
                <div className="ag-monitor-action-pair ag-monitor-action-pair--trailing">
                  <MonitorFeaturesMenu
                    busy={featuresBusy}
                    imageHashEnabled={imageHashEnabled}
                    imageHashLabel={t('monitor.image_hash')}
                    label={t('monitor.feature_toggles', '监控开关')}
                    requestTraceEnabled={requestTraceEnabled}
                    requestTraceLabel={t('monitor.request_trace')}
                    textHashEnabled={textHashEnabled}
                    textHashLabel={t('monitor.text_hash')}
                    onToggle={handleToggleFeature}
                  />
                </div>
                <div className="ag-monitor-action-pair">
                  <RefreshControl
                    value={autoRefresh}
                    options={MONITOR_AUTO_REFRESH_OPTIONS}
                    ariaLabel={t('monitor.auto_update')}
                    refreshAriaLabel={t('common.refresh', 'Refresh')}
                    onChange={setAutoRefresh}
                    onAutoRefresh={handleRuntimeAutoRefresh}
                    onRefresh={handleManualRefresh}
                    isAutoRefreshing={runtimeQuery.isFetching}
                    isRefreshing={isFetching || requestSummaryQuery.isFetching || summaryQuery.isFetching || runtimeQuery.isFetching}
                  />
                  <MonitorClearMenu
                    busy={clearBusy}
                    label={t('monitor.clear_data', '清理数据')}
                    monitorEventsLabel={t('monitor.clear_monitor_events_option', '系统事件')}
                    requestEventsLabel={t('monitor.clear_request_events_option', '请求记录')}
                    tracesLabel={t('monitor.clear_request_traces_option', 'Trace 数据')}
                    onSelect={setPendingClearAction}
                  />
                </div>
              </>
            ) : (
              <div className="ag-monitor-action-pair">
                <RefreshControl
                  value={autoRefresh}
                  options={MONITOR_AUTO_REFRESH_OPTIONS}
                  ariaLabel={t('monitor.auto_update')}
                  refreshAriaLabel={t('common.refresh', 'Refresh')}
                  onChange={setAutoRefresh}
                  onAutoRefresh={handleRuntimeAutoRefresh}
                  onRefresh={handleManualRefresh}
                  isAutoRefreshing={runtimeQuery.isFetching}
                  isRefreshing={isFetching || requestSummaryQuery.isFetching || summaryQuery.isFetching || runtimeQuery.isFetching}
                />
                <MonitorClearMenu
                  busy={clearBusy}
                  label={t('monitor.clear_data', '清理数据')}
                  monitorEventsLabel={t('monitor.clear_monitor_events_option', '系统事件')}
                  requestEventsLabel={t('monitor.clear_request_events_option', '请求记录')}
                  tracesLabel={t('monitor.clear_request_traces_option', 'Trace 数据')}
                  onSelect={setPendingClearAction}
                />
              </div>
            )}
          </div>
        </PageToolbarFrame>

        <MonitorTable
          label={tableLabel}
          rows={mergedPage.rows}
          sort={sort}
          dataVersion={rowCount ? dataUpdatedAt : 0}
          highlight={rowCount > 0 && page === 1}
          resetKey={resetKey}
          loading={isLoading}
          placeholder={isPlaceholderData}
          hasActiveFilter={hasActiveFilter}
          onClearFilter={handleClearFilters}
          onOpenRequest={setTimelineRow}
          onOpenIncident={setIncidentRow}
        />
      </TablePage>
      {timelineRow && <RequestTimeline summary={timelineRow} onClose={() => setTimelineRow(undefined)} />}
      {incidentRow && (
        <IncidentDetailModal
          row={incidentRow}
          onClose={() => setIncidentRow(undefined)}
          onResolve={resolveMutation.mutate}
          resolvePending={resolveMutation.isPending}
        />
      )}
      {pendingClearAction != null ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open && !clearPending) setPendingClearAction(null);
          }}
        >
          <DialogTriggerShim />
          <AlertDialog.Backdrop>
            <AlertDialog.Container placement="center" size="sm">
              <AlertDialog.Dialog className="ag-elevation-modal">
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>
                    {pendingClearAction === 'traces'
                      ? t('monitor.clear_request_traces')
                      : pendingClearAction === 'monitor_events'
                        ? t('monitor.clear_monitor_events')
                        : t('monitor.clear_request_events')}
                  </AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body>{t('monitor.confirm_clear')}</AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button isDisabled={clearPending} variant="secondary" onPress={() => setPendingClearAction(null)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    aria-busy={clearPending}
                    isDisabled={clearPending}
                    variant="danger"
                    onPress={handleConfirmClear}
                  >
                    {clearPending ? <Spinner size="sm" /> : null}
                    {t('common.confirm')}
                  </Button>
                </AlertDialog.Footer>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      ) : null}
    </div>
  );
}
