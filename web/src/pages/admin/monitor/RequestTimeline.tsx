import { useState } from 'react';
import { Button, Spinner } from '@heroui/react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Bell, Clock, Download, Info, Network } from 'lucide-react';
import { monitorApi } from '../../../shared/api/monitor';
import { queryKeys } from '../../../shared/queryKeys';
import type { MonitorAttempt, MonitorAttemptError, MonitorRequestEventResp } from '../../../shared/types';
import { requestAttemptErrors, requestDurationLabel, requestStatusLabel } from './MonitorTableCells';
import {
  MonitorDetailCallout,
  MonitorDetailGrid,
  MonitorDetailHero,
  MonitorDetailSection,
  MonitorDetailShell,
  type MonitorDetailField,
  type MonitorDetailTone,
} from './MonitorDetailShell';
import { ChainFacts, ChainSteps, chainTime } from './RequestChain';

function diagnostic(problem: MonitorAttemptError) {
  return [problem.code || problem.type || problem.class, problem.message].filter(Boolean).join(': ');
}

function requestTone(type: MonitorRequestEventResp['type']): MonitorDetailTone {
  if (type === 'succeeded') return 'ok';
  if (type === 'failed' || type === 'rejected') return 'bad';
  return 'warn';
}

function attemptTone(attempt: MonitorAttempt, status?: number): MonitorDetailTone {
  if (attempt.completed) return 'ok';
  if (status && status >= 500) return 'bad';
  return 'warn';
}

export function RequestTimeline({ summary, onClose }: { summary: MonitorRequestEventResp; onClose: () => void }) {
  const { t } = useTranslation();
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
    } catch {
      setTraceState('missing');
    }
  };

  const query = useQuery({
    queryKey: queryKeys.monitorRequests('timeline', summary.id),
    queryFn: ({ signal }) => monitorApi.requestList({ id: summary.id, limit: 1 }, { signal }),
    gcTime: 0,
    retry: false,
    meta: { globalLoading: false },
  });

  const row = query.data?.list.find((item) => item.id === summary.id);
  const activeRow = row ?? summary;
  const errors = requestAttemptErrors(activeRow);
  const tone = requestTone(summary.type);
  const keyAndGroup = [summary.api_key_name_snapshot, summary.detail?.group_name?.toString()].filter(Boolean).join(' · ');
  const endpointText = [summary.method, summary.endpoint].filter(Boolean).join(' ');

  const overviewItems: MonitorDetailField[] = [
    ...(endpointText ? [{ label: t('monitor.endpoint', '端点'), value: endpointText, mono: true }] : []),
    ...(keyAndGroup ? [{ label: t('monitor.detail_key_group', '密钥 / 分组'), value: keyAndGroup }] : []),
    { label: t('monitor.started_at'), value: chainTime(summary.started_at), mono: true },
    { label: t('monitor.finished_at'), value: chainTime(summary.finished_at), mono: true },
    { label: t('monitor.chain_updated_at'), value: chainTime(summary.updated_at), mono: true },
    ...(summary.fingerprint ? [{ label: 'Fingerprint', value: summary.fingerprint, mono: true }] : []),
  ];

  const traceDownloadButton = summary.trace_hash ? (
    <Button
      isDisabled={traceState === 'busy'}
      size="sm"
      variant="secondary"
      onPress={() => void download(summary.trace_hash!)}
    >
      {traceState === 'busy'
        ? <Spinner size="sm" />
        : <Download className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
      <span>{t(traceState === 'missing' ? 'monitor.trace_gone' : traceState === 'busy' ? 'common.loading' : 'monitor.trace_download')}</span>
    </Button>
  ) : null;

  return (
    <MonitorDetailShell
      description={summary.request_id}
      footerActions={traceDownloadButton}
      title={t('monitor.timeline')}
      onClose={onClose}
    >
      <MonitorDetailHero
        badges={(
          <>
            <span className="mc-detail-chip mc-detail-mono">{requestStatusLabel(summary)}</span>
            <span className="mc-detail-chip mc-detail-mono">
              <Clock className="h-3 w-3 shrink-0" aria-hidden="true" />
              {requestDurationLabel(summary)}
            </span>
            {row?.settlement ? (
              <span className="mc-detail-chip" title={row.settlement}>
                {t('monitor.settlement')}: {t(`monitor.settlement_${row.settlement}`, row.settlement)}
              </span>
            ) : null}
          </>
        )}
        copyLabel="Request ID"
        copyValue={summary.request_id}
        headline={summary.model || endpointText || summary.request_id}
        statusLabel={t(`monitor.type_${summary.type}`)}
        statusTone={tone}
        subtitle={endpointText || undefined}
      />

      {summary.type !== 'succeeded' && (summary.error_code || summary.message) ? (
        <MonitorDetailCallout
          code={summary.error_code || undefined}
          message={summary.message || summary.error_code}
          tone={tone}
        />
      ) : null}

      {summary.detail?.trace_dropped ? (
        <MonitorDetailCallout
          message={`${t('monitor.trace_dropped')}: ${String(summary.detail.trace_dropped)}`}
          tone="warn"
        />
      ) : null}

      <MonitorDetailSection icon={<Info className="h-3.5 w-3.5" />} title={t('monitor.detail_overview', '请求概览')}>
        <MonitorDetailGrid columns={3} items={overviewItems} />
      </MonitorDetailSection>

      {activeRow.events?.length ? (
        <MonitorDetailSection
          count={activeRow.events.length}
          icon={<Bell className="h-3.5 w-3.5" />}
          title={t('monitor.related_events')}
        >
          <div className="mc-detail-facts-card">
            <ChainFacts row={activeRow} />
          </div>
        </MonitorDetailSection>
      ) : null}

      <MonitorDetailSection
        count={row?.attempts?.length}
        icon={<Network className="h-3.5 w-3.5" />}
        title={t('monitor.detail_steps', '执行步骤')}
      >
        {query.isPending ? (
          <div className="mc-detail-steps-fallback">
            <ChainSteps row={summary} />
          </div>
        ) : row && !row.attempts?.length && !Number(row.detail?.attempt_count) ? (
          <p className="mc-detail-empty">{t('monitor.no_dispatch')}</p>
        ) : !row?.attempts?.length ? (
          <div className="mc-detail-unavailable">
            <MonitorDetailCallout message={t('monitor.timeline_unavailable')} role="alert" tone="warn" />
            {errors.length > 0 ? (
              <div className="mc-detail-compact-errors">
                {errors.map((error) => (
                  <div key={error.attempt_id} className="mc-detail-compact-error">
                    #{error.attempt} · {t('monitor.account_placeholder')} #{error.account_id} · {error.duration_ms} ms · {diagnostic(error)}
                  </div>
                ))}
              </div>
            ) : null}
          </div>
        ) : (
          <ol className="mc-timeline-list">
            {row.attempts.map((attempt, i) => {
              // Diagnostics are sparse: a successful dispatch has no corresponding error.
              const error = errors.find((item) => item.attempt_id === attempt.attempt_id);
              const status = attempt.upstream_status || error?.status;
              const account = attempt.account_id || error?.account_id;
              const model = attempt.execution_model || attempt.effective_model;
              const stepTone = attemptTone(attempt, status);
              const metaTags = [
                attempt.route_id && `${t('monitor.layer')} ${attempt.layer + 1} / ${attempt.route_id}`,
                attempt.platform,
                attempt.protocol,
                model,
                attempt.failure_class,
                attempt.evidence,
              ].filter(Boolean) as string[];

              return (
                <li key={attempt.attempt_id} className="mc-timeline-item" data-tone={stepTone}>
                  <span className="mc-timeline-marker" aria-hidden="true">{i + 1}</span>
                  <div className="mc-timeline-card">
                    <div className="mc-timeline-card-head">
                      <span className="mc-timeline-card-title">
                        #{i + 1} · {t(`monitor.kind_${attempt.kind}`)}{account ? ` · ${t('monitor.account_placeholder')} #${account}` : ''}
                      </span>
                      <div className="mc-timeline-card-status">
                        <span className="mc-detail-status-pill mc-detail-status-pill--sm" data-tone={stepTone}>
                          {attempt.status || attempt.failure_class || error?.class}
                          {status ? ` HTTP ${status}` : ''}
                        </span>
                        <span className="mc-timeline-duration">{attempt.duration_ms} ms</span>
                      </div>
                    </div>
                    {metaTags.length > 0 ? (
                      <div className="mc-timeline-meta">
                        {metaTags.map((tag, idx) => (
                          <span key={idx} className="mc-timeline-tag">{tag}</span>
                        ))}
                      </div>
                    ) : null}
                    {error ? (
                      <div className="mc-timeline-error">{diagnostic(error)}</div>
                    ) : null}
                  </div>
                </li>
              );
            })}
          </ol>
        )}
      </MonitorDetailSection>
    </MonitorDetailShell>
  );
}
