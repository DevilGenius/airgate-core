import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { ArrowDown } from 'lucide-react';
import type { MonitorRequestEventResp } from '../../../shared/types';
import {
  monitorGroupLabel, monitorKeyLabel, monitorRequestSubject, monitorRequestSubjectContext,
  requestEndpointLabel, requestEndpointContext, requestDurationLabel, shortTime,
} from './MonitorTableCells';
import { RequestChain, chainTime } from './RequestChain';
import type { MonitorRequestColumnConfig } from './types';

export function useMonitorRequestColumns(onTimeline: (row: MonitorRequestEventResp) => void, sort: 'started_at' | 'finished_at' = 'finished_at') {
  const { t } = useTranslation();
  return useMemo<MonitorRequestColumnConfig[]>(() => [
    { key: 'time', title: <span className="mc-sort" title={t(`monitor.${sort}`)}>{t('monitor.time')}<ArrowDown size={13} /></span>, render: row => {
      const title = [
        `${t('monitor.started_at')}: ${chainTime(row.started_at)}`,
        `${t('monitor.finished_at')}: ${chainTime(row.finished_at)}`,
        `${t('monitor.chain_updated_at')}: ${chainTime(row.updated_at)}`,
        `${t('monitor.duration_ms')}: ${requestDurationLabel(row)}`,
      ].join('\n');
      const value = row[sort] || row.created_at;
      const date = new Date(value);
      return <time dateTime={value} title={title}>
        <span className="mc-num">{shortTime(value)}</span>
        <span className="mc-sub">{!Number.isNaN(+date) && `${date.getMonth() + 1}/${date.getDate()}`}</span>
      </time>;
    } },
    { key: 'locator', title: t('monitor.model_endpoint'), render: row => (
      <>
        <span className="mc-main" title={requestEndpointContext(row)}>{requestEndpointContext(row) || '—'}</span>
        <span className="mc-sub" title={requestEndpointLabel(row)}>
          {row.method && <span className="mc-verb">{row.method} </span>}{row.endpoint || (!row.method && row.source)}
        </span>
      </>
    ) },
    { key: 'subject', title: t('monitor.key_group'), render: row => (
      <>
        <span className="mc-main" title={monitorRequestSubject(row)}>{monitorKeyLabel(row) || '—'}</span>
        <span className="mc-sub" title={monitorRequestSubjectContext(row)}>{monitorGroupLabel(row) || '—'}</span>
      </>
    ) },
    { key: 'event', title: t('monitor.chain'), render: row => <RequestChain row={row} onOpen={onTimeline} /> },
    { key: 'detail', title: t('monitor.related_events'), render: row => <RequestChain row={row} events onOpen={onTimeline} /> },
    { key: 'status_error_code', title: t('monitor.request_result'), render: row => (
      <div title={[t(`monitor.type_${row.type}`, row.type), row.error_code, row.type !== 'succeeded' && row.message].filter(Boolean).join(' · ')}>
        <span className="mc-result" data-tone={row.type === 'succeeded' ? 'ok' : row.type === 'failed' ? 'bad' : 'warn'}>
          {t(`monitor.result_${row.type}`, row.type)}{row.http_status ? <> <span>{row.http_status}</span></> : null}
        </span>
        <span className="mc-sub mc-num">{requestDurationLabel(row)}</span>
      </div>
    ) },
  ], [onTimeline, sort, t]);
}
