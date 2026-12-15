import { useState } from 'react';
import { ChainFacts, ChainSteps, chainTime } from './RequestChain';
import { useOverlayState } from '@heroui/react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { monitorApi } from '../../../shared/api/monitor';
import { CommonModal } from '../../../shared/components/CommonModal';
import { queryKeys } from '../../../shared/queryKeys';
import type { MonitorAttemptError, MonitorRequestEventResp } from '../../../shared/types';
import { requestAttemptErrors, requestDurationLabel, requestStatusLabel } from './MonitorTableCells';

function diagnostic(problem: MonitorAttemptError) {
  return [problem.code || problem.type || problem.class, problem.message].filter(Boolean).join(': ');
}

export function RequestTimeline({ summary, onClose }: { summary: MonitorRequestEventResp; onClose: () => void }) {
  const { t } = useTranslation();
  const state = useOverlayState({ isOpen: true, onOpenChange: (open) => { if (!open) onClose(); } });
  const [traceState, setTraceState] = useState<'idle' | 'busy' | 'missing'>('idle');
  const download = async (hash: string) => {
    setTraceState('busy');
    try {
      const { payload } = await monitorApi.requestTrace(hash);
      const url = URL.createObjectURL(new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json' }));
      const link = document.createElement('a');
      link.href = url;
      link.download = `trace-${hash}.json`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      setTraceState('idle');
    } catch { setTraceState('missing'); }
  };
  const query = useQuery({
    queryKey: queryKeys.monitorRequests('timeline', summary.id),
    queryFn: ({ signal }) => monitorApi.requestList({ id: summary.id, limit: 1 }, { signal }),
    gcTime: 0,
    retry: false,
    meta: { globalLoading: false },
  });
  const row = query.data?.list.find((item) => item.id === summary.id);
  const errors = requestAttemptErrors(row ?? summary);
  return (
    <CommonModal state={state} size="lg" title={t('monitor.timeline')} description={summary.request_id}>
      <div className="grid gap-4 break-words text-sm">
        <div className="font-medium">
          {t(`monitor.type_${summary.type}`)} · {requestStatusLabel(summary)} · {requestDurationLabel(summary)} · {summary.model}
        </div>
        <div className="grid gap-1 text-xs text-text-secondary">
          <span>{t('monitor.started_at')}: {chainTime(summary.started_at)}</span>
          <span>{t('monitor.finished_at')}: {chainTime(summary.finished_at)}</span>
          <span>{t('monitor.chain_updated_at')}: {chainTime(summary.updated_at)}</span>
          <span>{summary.method} {summary.endpoint} · {summary.api_key_name_snapshot} · {summary.detail?.group_name?.toString()}</span>
          {row?.settlement && <span title={row.settlement}>{t('monitor.settlement')}: {t(`monitor.settlement_${row.settlement}`, row.settlement)}</span>}
          {summary.fingerprint && <span>Fingerprint: {summary.fingerprint}</span>}
          {summary.type !== 'succeeded' && <span>{summary.error_code} {summary.message}</span>}
          {!!summary.detail?.trace_dropped && <span>{t('monitor.trace_dropped')}: {String(summary.detail.trace_dropped)}</span>}
        </div>
        <ChainFacts row={row ?? summary} />
        {summary.trace_hash && <button type="button" className="text-left text-primary" disabled={traceState === 'busy'} onClick={() => void download(summary.trace_hash!)}>
          {t(traceState === 'missing' ? 'monitor.trace_gone' : traceState === 'busy' ? 'common.loading' : 'monitor.trace_download')}
        </button>}
        {query.isPending ? (
          <ChainSteps row={summary} />
        ) : row && !row.attempts?.length && !Number(row.detail?.attempt_count) ? (
          <p>{t('monitor.no_dispatch')}</p>
        ) : !row?.attempts?.length ? (
          <>
            <p role="alert">{t('monitor.timeline_unavailable')}</p>
            {errors.map((error) => (
              <p key={error.attempt_id}>#{error.attempt} · {t('monitor.account_placeholder')} #{error.account_id} · {error.duration_ms} ms · {diagnostic(error)}</p>
            ))}
          </>
        ) : (
          <ol className="grid gap-4">
            {row.attempts.map((attempt, i) => {
              // Diagnostics are sparse: a successful dispatch has no corresponding error.
              const error = errors.find((item) => item.attempt_id === attempt.attempt_id);
              const status = attempt.upstream_status || error?.status;
              const account = attempt.account_id || error?.account_id;
              const model = attempt.execution_model || attempt.effective_model;
              return (
                <li key={attempt.attempt_id} className="grid gap-1 border-l-2 border-default pl-3">
                  <div className="flex flex-wrap justify-between gap-1 font-medium">
                    <span>#{i + 1} · {t(`monitor.kind_${attempt.kind}`)}{account && ` · ${t('monitor.account_placeholder')} #${account}`}</span>
                    <span className={attempt.completed ? 'text-success' : 'text-warning'}>
                      {attempt.status || attempt.failure_class || error?.class} {status ? `HTTP ${status}` : ''} · {attempt.duration_ms} ms
                    </span>
                  </div>
                  <div className="text-xs text-text-secondary">
                    {[attempt.route_id && `${t('monitor.layer')} ${attempt.layer + 1} / ${attempt.route_id}`,
                      attempt.platform, attempt.protocol, model, attempt.failure_class, attempt.evidence].filter(Boolean).join(' · ')}
                  </div>
                  {error && <div className="whitespace-pre-wrap text-warning">{diagnostic(error)}</div>}
                </li>
              );
            })}
          </ol>
        )}
      </div>
    </CommonModal>
  );
}
