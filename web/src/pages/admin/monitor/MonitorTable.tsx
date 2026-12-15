import { memo, useEffect, useMemo, useState } from 'react';
import { EmptyState, Spinner } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { Activity, ArrowDown, ArrowLeftRight, ClipboardCheck } from 'lucide-react';
import { useNewRowMarkers } from '../../../shared/hooks/useNewRowMarkers';
import type { MonitorEventResp, MonitorRequestEventResp } from '../../../shared/types';
import {
  monitorDetailEntries,
  monitorGroupLabel,
  monitorKeyLabel,
  monitorRequestSubject,
  monitorRequestSubjectContext,
  monitorSubject,
  requestDurationLabel,
  requestEndpointContext,
  requestEndpointLabel,
  shortTime,
} from './MonitorTableCells';
import { Preview, RequestChain, chainTime } from './RequestChain';
import type { MonitorSourceBucket, UnifiedMonitorRow } from './types';
import './monitor-table.css';

function SourceTag({
  bucket,
  label,
  mini = false,
}: {
  bucket: MonitorSourceBucket;
  label: string;
  mini?: boolean;
}) {
  const Icon = bucket === 'requests' ? ArrowLeftRight : bucket === 'service' ? Activity : ClipboardCheck;
  return (
    <span className={mini ? 'mc-source-tag mc-mini-src' : 'mc-source-tag'}>
      <Icon aria-hidden size={mini ? 11 : 13} />
      <span>{label}</span>
    </span>
  );
}

function splitKeyLabel(label: string): [string, string] {
  const match = /^(.*?)(?: (#\d+))?$/.exec(label);
  return [match?.[1] || label, match?.[2] || ''];
}

function formatMonthDay(value?: string): string {
  if (!value) return '';
  const date = new Date(value);
  return Number.isNaN(+date) ? '' : `${date.getMonth() + 1}/${date.getDate()}`;
}

const IncidentDiagnostic = memo(function IncidentDiagnostic({
  row,
  sourceBucket,
  sourceLabel,
  onOpen,
}: {
  row: MonitorEventResp;
  sourceBucket: 'checks' | 'service';
  sourceLabel: string;
  onOpen: (row: MonitorEventResp) => void;
}) {
  const { t } = useTranslation();
  const [target, setTarget] = useState<HTMLElement>();
  useEffect(() => {
    if (!target) return;
    const close = () => setTarget(undefined);
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') close(); };
    const onScroll = (event: Event) => {
      if (event.target instanceof Node && event.target.contains(target)) close();
    };
    window.addEventListener('keydown', onKey);
    window.addEventListener('scroll', onScroll, true);
    window.addEventListener('resize', close);
    return () => {
      window.removeEventListener('keydown', onKey);
      window.removeEventListener('scroll', onScroll, true);
      window.removeEventListener('resize', close);
    };
  }, [target]);

  const code = row.error_code || row.type;
  const resolved = row.status === 'resolved';
  const title = row.title || code;
  const subject = monitorSubject(row);
  const Icon = sourceBucket === 'service' ? Activity : ClipboardCheck;
  const details = monitorDetailEntries(row);

  return (
    <>
      <button
        type="button"
        aria-haspopup="dialog"
        className="mc-diagnostic"
        data-preview={!!target || undefined}
        onMouseEnter={event => setTarget(event.currentTarget)}
        onMouseLeave={() => setTarget(undefined)}
        onFocus={event => { if (event.currentTarget.matches(':focus-visible')) setTarget(event.currentTarget); }}
        onBlur={() => setTarget(undefined)}
        onClick={() => { setTarget(undefined); onOpen(row); }}
      >
        <span className="mc-error-code" title={code}>{code}</span>
        <span className="mc-sub" title={row.message}>{row.message}</span>
      </button>
      {target && (
        <Preview target={target}>
          <div className="mc-heading">
            <Icon aria-hidden size={16} />
            <strong>{title}</strong>
          </div>
          <p>{sourceLabel} · {t(`monitor.source_${row.source}`, row.source)}</p>
          <p><b>{subject}</b>{row.platform || row.subject_type ? ` · ${row.platform || row.subject_type}` : ''}</p>
          <div className="mc-state-box">
            <span className="mc-state" data-tone={resolved ? 'ok' : 'bad'}>
              {t(resolved ? 'monitor.status_resolved' : 'monitor.unresolved')}
            </span>
            <p className="mc-fault-reason">{row.message}</p>
          </div>
          <div className="mc-fact-grid">
            <div><span>{t('monitor.first_seen')}</span><b>{chainTime(row.created_at)}</b></div>
            <div><span>{t('monitor.last_seen')}</span><b>{chainTime(row.updated_at)}</b></div>
            <div><span>{t('monitor.recovered_at')}</span><b>{row.resolved_at ? chainTime(row.resolved_at) : '—'}</b></div>
            <div><span>{t('monitor.occurrences')}</span><b>{t('monitor.fault_times', { count: row.occurrences ?? 1 })}</b></div>
          </div>
          <div className="mc-foot">{[code, details, `#${row.id}`].filter(Boolean).join(' · ')}</div>
        </Preview>
      )}
    </>
  );
});

interface UnifiedRowProps {
  item: UnifiedMonitorRow;
  sort: 'started_at' | 'finished_at';
  marked: boolean;
  clear: (id: string) => void;
  onOpenRequest: (row: MonitorRequestEventResp) => void;
  onOpenIncident: (row: MonitorEventResp) => void;
}

function areUnifiedRowPropsEqual(prev: UnifiedRowProps, next: UnifiedRowProps): boolean {
  if (
    prev.sort !== next.sort
    || prev.marked !== next.marked
    || prev.clear !== next.clear
    || prev.onOpenRequest !== next.onOpenRequest
    || prev.onOpenIncident !== next.onOpenIncident
  ) {
    return false;
  }
  const a = prev.item;
  const b = next.item;
  if (a === b) return true;
  if (a.kind !== b.kind || a.rowKey !== b.rowKey || a.sortTime !== b.sortTime) return false;
  if (a.kind === 'request' && b.kind === 'request') {
    const r1 = a.row;
    const r2 = b.row;
    return r1.updated_at === r2.updated_at
      && r1.type === r2.type
      && r1.http_status === r2.http_status
      && r1.duration_ms === r2.duration_ms
      && r1.error_code === r2.error_code
      && r1.message === r2.message
      && (r1.events?.length ?? 0) === (r2.events?.length ?? 0)
      && (r1.detail?.steps?.length ?? 0) === (r2.detail?.steps?.length ?? 0);
  }
  if (a.kind === 'incident' && b.kind === 'incident') {
    const e1 = a.row;
    const e2 = b.row;
    return e1.updated_at === e2.updated_at
      && e1.status === e2.status
      && e1.occurrences === e2.occurrences
      && e1.resolved_at === e2.resolved_at
      && e1.message === e2.message
      && e1.error_code === e2.error_code
      && e1.title === e2.title;
  }
  return false;
}

const UnifiedRow = memo(function UnifiedRow({
  item,
  sort,
  marked,
  clear,
  onOpenRequest,
  onOpenIncident,
}: UnifiedRowProps) {
  const { t } = useTranslation();

  if (item.kind === 'request') {
    const row = item.row;
    const value = row[sort] || row.created_at;
    const timeTitle = [
      `${t('monitor.started_at')}: ${chainTime(row.started_at)}`,
      `${t('monitor.finished_at')}: ${chainTime(row.finished_at)}`,
      `${t('monitor.chain_updated_at')}: ${chainTime(row.updated_at)}`,
      `${t('monitor.duration_ms')}: ${requestDurationLabel(row)}`,
    ].join('\n');
    const sourceLabel = t('monitor.chains');
    const keyText = monitorKeyLabel(row);
    const [keyName, keyId] = splitKeyLabel(keyText);
    const endpointCtx = requestEndpointContext(row);
    const groupText = monitorGroupLabel(row);

    return (
      <tr
        data-slot="tr"
        data-key={item.rowKey}
        data-source="requests"
        className={marked ? 'mc-row mc-new' : 'mc-row'}
        onAnimationEnd={marked ? () => clear(item.rowKey) : undefined}
        onClick={(event) => {
          if ((event.target as HTMLElement).closest('button, a')) return;
          onOpenRequest(row);
        }}
      >
        <td data-slot="td" className="mc-col-time">
          <time dateTime={value} title={timeTitle}>
            <span className="mc-num">{shortTime(value)}</span>
            <span className="mc-sub mc-date">{formatMonthDay(value)}</span>
          </time>
          <SourceTag bucket="requests" label={sourceLabel} mini />
        </td>
        <td data-slot="td" className="mc-col-owner">
          <div className="mc-cell-stack" title={[monitorRequestSubject(row), monitorRequestSubjectContext(row)].filter(Boolean).join('\n')}>
            {keyText ? (
              <span className="mc-main mc-key-label">
                <span className="mc-key-name">{keyName}</span>
                {keyId && <span className="mc-key-id">{keyId}</span>}
              </span>
            ) : (
              <span className="mc-none">—</span>
            )}
            <span className="mc-sub">{groupText || '—'}</span>
          </div>
        </td>
        <td data-slot="td" className="mc-col-subject">
          <div className="mc-cell-stack">
            <span className="mc-main" title={endpointCtx}>{endpointCtx || '—'}</span>
            <span className="mc-sub" title={requestEndpointLabel(row)}>
              {row.method && <span className="mc-verb">{row.method} </span>}
              {row.endpoint || (!row.method && row.source)}
            </span>
          </div>
        </td>
        <td data-slot="td" className="mc-col-trace">
          <RequestChain row={row} onOpen={onOpenRequest} />
        </td>
        <td data-slot="td" className="mc-col-related">
          <RequestChain row={row} events onOpen={onOpenRequest} />
        </td>
        <td data-slot="td" className="mc-col-source">
          <SourceTag bucket="requests" label={sourceLabel} />
        </td>
        <td data-slot="td" className="mc-col-spent">
          <div className="mc-cell-stack mc-cell-stack--end" title={[t(`monitor.type_${row.type}`, row.type), row.error_code, row.type !== 'succeeded' && row.message].filter(Boolean).join(' · ')}>
            <span className="mc-result" data-tone={row.type === 'succeeded' ? 'ok' : row.type === 'failed' ? 'bad' : 'warn'}>
              {t(`monitor.result_${row.type}`, row.type)}
              {row.http_status ? <> <span>{row.http_status}</span></> : null}
            </span>
            <span className="mc-sub mc-num">{requestDurationLabel(row)}</span>
          </div>
        </td>
      </tr>
    );
  }

  const row = item.row;
  const resolved = row.status === 'resolved';
  const sourceLabel = item.sourceBucket === 'service'
    ? t('monitor.service_faults')
    : row.source === 'account_checker' || row.source === 'token_refresh'
      ? t('monitor.checks')
      : t(`monitor.source_${row.source}`, row.source);
  const title = row.title || row.error_code || row.type;
  const subject = monitorSubject(row);
  const subjectSub = [subject, row.platform || row.subject_type].filter(Boolean).join(' · ');
  const occurrences = row.occurrences ?? 1;
  const timeTitle = [
    `${t('monitor.first_seen')}: ${chainTime(row.created_at)}`,
    `${t('monitor.last_seen')}: ${chainTime(row.updated_at)}`,
    row.resolved_at ? `${t('monitor.recovered_at')}: ${chainTime(row.resolved_at)}` : '',
  ].filter(Boolean).join('\n');

  return (
    <tr
      data-slot="tr"
      data-key={item.rowKey}
      data-source={item.sourceBucket}
      className={marked ? 'mc-row mc-new' : 'mc-row'}
      onAnimationEnd={marked ? () => clear(item.rowKey) : undefined}
      onClick={(event) => {
        if ((event.target as HTMLElement).closest('button, a')) return;
        onOpenIncident(row);
      }}
    >
      <td data-slot="td" className="mc-col-time">
        <time dateTime={row.updated_at} title={timeTitle}>
          <span className="mc-num">{shortTime(row.updated_at)}</span>
          <span className="mc-sub mc-date">{formatMonthDay(row.updated_at)}</span>
        </time>
        <SourceTag bucket={item.sourceBucket} label={sourceLabel} mini />
      </td>
      <td data-slot="td" className="mc-col-owner">
        <span className="mc-none">—</span>
      </td>
      <td data-slot="td" className="mc-col-subject">
        <div className="mc-cell-stack">
          <span className="mc-main" title={title}>{title}</span>
          <span className="mc-sub" title={subjectSub}>{subjectSub || '—'}</span>
        </div>
      </td>
      <td data-slot="td" className="mc-col-trace">
        <IncidentDiagnostic
          row={row}
          sourceBucket={item.sourceBucket}
          sourceLabel={sourceLabel}
          onOpen={onOpenIncident}
        />
      </td>
      <td data-slot="td" className="mc-col-related">
        <span className="mc-none" aria-label={t('monitor.chain_event_none')}>—</span>
      </td>
      <td data-slot="td" className="mc-col-source">
        <SourceTag bucket={item.sourceBucket} label={sourceLabel} />
      </td>
      <td data-slot="td" className="mc-col-spent">
        <div className="mc-cell-stack mc-cell-stack--end">
          <span className="mc-state" data-tone={resolved ? 'ok' : 'bad'}>
            {t(resolved ? 'monitor.status_resolved' : 'monitor.unresolved')}
          </span>
          {occurrences > 1 && (
            <span className="mc-sub mc-num">{t('monitor.fault_times', { count: occurrences })}</span>
          )}
        </div>
      </td>
    </tr>
  );
}, areUnifiedRowPropsEqual);

export const MonitorTable = memo(function MonitorTable({
  label,
  rows,
  sort = 'finished_at',
  dataVersion,
  highlight,
  resetKey,
  loading,
  placeholder,
  hasActiveFilter = false,
  onClearFilter,
  onOpenRequest,
  onOpenIncident,
}: {
  label: string;
  rows: UnifiedMonitorRow[];
  sort?: 'started_at' | 'finished_at';
  dataVersion: number;
  highlight: boolean;
  resetKey: string;
  loading: boolean;
  placeholder: boolean;
  hasActiveFilter?: boolean;
  onClearFilter?: () => void;
  onOpenRequest: (row: MonitorRequestEventResp) => void;
  onOpenIncident: (row: MonitorEventResp) => void;
}) {
  const { t } = useTranslation();
  const markerRows = useMemo(() => rows.map(item => ({ id: item.rowKey })), [rows]);
  const { clearMarkedRowId, markedRowIds } = useNewRowMarkers({
    dataVersion,
    enabled: highlight,
    paused: loading || placeholder,
    resetKey,
    rows: markerRows,
  });

  const visibleRows = loading ? [] : rows;
  const isEmpty = visibleRows.length === 0;

  return (
    <div className="ag-resource-table ag-monitor-table mc-table" aria-busy={loading}>
      <div className="ag-resource-table-scroll ag-monitor-table-scroll" data-slot="wrapper">
        <table
          aria-label={label}
          className="ag-resource-table-content ag-monitor-table-content"
          data-slot="table"
        >
          <thead data-slot="thead">
            <tr data-slot="tr">
              <th data-slot="th" scope="col" className="mc-col-time" aria-sort="descending">
                <span className="mc-sort" title={t(`monitor.${sort}`)}>
                  {t('monitor.time')}
                  <ArrowDown size={12} />
                </span>
              </th>
              <th data-slot="th" scope="col" className="mc-col-owner">{t('monitor.key_group')}</th>
              <th data-slot="th" scope="col" className="mc-col-subject">{t('monitor.model_task')}</th>
              <th data-slot="th" scope="col" className="mc-col-trace">{t('monitor.chain_diagnostic')}</th>
              <th data-slot="th" scope="col" className="mc-col-related">{t('monitor.related_events')}</th>
              <th data-slot="th" scope="col" className="mc-col-source">{t('monitor.source')}</th>
              <th data-slot="th" scope="col" className="mc-col-spent">{t('monitor.result_status')}</th>
            </tr>
          </thead>
          <tbody data-slot="tbody" data-empty={isEmpty ? 'true' : undefined}>
            {loading ? (
              <tr data-slot="tr" data-key="loading">
                <td data-slot="td" colSpan={7}>
                  <EmptyState className="mc-empty-state">
                    <div className="flex items-center gap-2 text-sm text-default-500">
                      <Spinner size="sm" />
                      <span>{t('common.loading')}</span>
                    </div>
                  </EmptyState>
                </td>
              </tr>
            ) : isEmpty ? (
              <tr data-slot="tr" data-key="empty">
                <td data-slot="td" colSpan={7}>
                  <EmptyState className="mc-empty-state">
                    {hasActiveFilter && onClearFilter ? (
                      <div className="text-sm text-default-500">
                        {t('monitor.no_matching_records')}
                        <button type="button" className="mc-empty-reset" onClick={onClearFilter}>
                          {t('monitor.query_clear')}
                        </button>
                      </div>
                    ) : (
                      <div className="text-sm text-default-500">{t('common.no_data')}</div>
                    )}
                  </EmptyState>
                </td>
              </tr>
            ) : (
              visibleRows.map((item) => (
                <UnifiedRow
                  key={item.rowKey}
                  item={item}
                  sort={sort}
                  marked={markedRowIds.has(item.rowKey)}
                  clear={clearMarkedRowId}
                  onOpenRequest={onOpenRequest}
                  onOpenIncident={onOpenIncident}
                />
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
});
