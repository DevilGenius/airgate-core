import { startTransition, useCallback, useEffect, useMemo, useState } from 'react';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Trash2 } from 'lucide-react';
import { monitorApi } from '../../shared/api/monitor';
import { subscribeAdminEvents } from '../../shared/api/adminEvents';
import { queryKeys } from '../../shared/queryKeys';
import { PageToolbarFrame } from '../../shared/components/PageToolbar';
import { RefreshControl } from '../../shared/components/RefreshControl';
import { NativeSwitch } from '../../shared/components/NativeSwitch';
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

export default function MonitorPage() {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(STORAGE_KEYS.ui.adminMonitorAutoRefresh, 0, MONITOR_AUTO_REFRESH_OPTIONS);
  const [timelineRow, setTimelineRow] = useState<MonitorRequestEventResp>();
  const [incidentRow, setIncidentRow] = useState<MonitorEventResp>();
  const [terms, setTerms] = useState<MonitorSearchTerm[]>([]);
  const [draftQuery, setDraftQuery] = useState('');
  const [timeAnchor, setTimeAnchor] = useState(() => Date.now());
  const [cursors, setCursors] = useState<Record<number, PageCursorState>>({});
  const { page, pageSize, setPage, setPageSize } = usePagination(DEFAULT_PAGE_SIZE, 'admin.monitor.requests');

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
      resetPagination();
      void queryClient.invalidateQueries({ queryKey: queryKeys.monitorRequests() });
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const clearRequestTracesMutation = useMutation({
    mutationFn: () => monitorApi.clearRequestTraces(),
    onSuccess: (result) => {
      toast('success', t('monitor.request_trace_clear_success', { count: result.deleted }));
    },
    onError: (err: Error) => toast('error', err.message),
  });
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
          <div className="ag-page-toolbar-actions">
            <RefreshControl
              beforeRefresh={showRequests ? (
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <NativeSwitch
                    ariaLabel={t('monitor.text_hash')}
                    className="ag-page-toolbar-switch"
                    isDisabled={featuresBusy}
                    isSelected={pendingFeatures?.text_hash_enabled ?? features?.text_hash_enabled ?? true}
                    label={t('monitor.text_hash')}
                    onChange={enabled => runtimeFeaturesMutation.mutate({ text_hash_enabled: enabled })}
                  />
                  <NativeSwitch
                    ariaLabel={t('monitor.image_hash')}
                    className="ag-page-toolbar-switch"
                    isDisabled={featuresBusy}
                    isSelected={pendingFeatures?.image_hash_enabled ?? features?.image_hash_enabled ?? true}
                    label={t('monitor.image_hash')}
                    onChange={enabled => runtimeFeaturesMutation.mutate({ image_hash_enabled: enabled })}
                  />
                  <NativeSwitch
                    ariaLabel={t('monitor.request_trace')}
                    className="ag-page-toolbar-switch"
                    isDisabled={featuresBusy}
                    isSelected={pendingFeatures?.request_trace_enabled ?? features?.request_trace_enabled ?? false}
                    label={t('monitor.request_trace')}
                    onChange={enabled => runtimeFeaturesMutation.mutate({ request_trace_enabled: enabled })}
                  />
                </div>
              ) : null}
              value={autoRefresh}
              options={MONITOR_AUTO_REFRESH_OPTIONS}
              ariaLabel={t('monitor.auto_update')}
              refreshAriaLabel={t('common.refresh', 'Refresh')}
              onChange={setAutoRefresh}
              onAutoRefresh={handleRuntimeAutoRefresh}
              onRefresh={handleManualRefresh}
              isAutoRefreshing={runtimeQuery.isFetching}
              isRefreshing={isFetching || requestSummaryQuery.isFetching || summaryQuery.isFetching || runtimeQuery.isFetching}
              afterAutoRefresh={showRequests ? (
                <button
                  type="button"
                  aria-label={t('monitor.clear_request_traces')}
                  className="mc-toolbar-btn mc-toolbar-btn--danger"
                  disabled={clearRequestTracesMutation.isPending}
                  onClick={() => { if (window.confirm(`${t('monitor.clear_request_traces')} — ${t('monitor.confirm_clear')}`)) clearRequestTracesMutation.mutate(); }}
                >
                  <span>{t('monitor.clear_request_traces')}</span>
                </button>
              ) : null}
            />
            {showRequests && (
              <button
                type="button"
                aria-label={t('monitor.clear_request_events')}
                title={t('monitor.clear_request_events')}
                className="mc-toolbar-btn mc-toolbar-btn--danger"
                disabled={clearRequestsMutation.isPending || requests.isFetching}
                onClick={() => { if (window.confirm(`${t('monitor.clear_request_events')} — ${t('monitor.confirm_clear')}`)) clearRequestsMutation.mutate(); }}
              >
                <Trash2 className="h-4 w-4 shrink-0" />
                <span>{t('monitor.clear_request_events_short')}</span>
              </button>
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
    </div>
  );
}
