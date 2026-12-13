import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Button, useOverlayState } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { monitorApi } from '../../../shared/api/monitor';
import { CommonModal } from '../../../shared/components/CommonModal';
import type { MonitorRequestEventResp } from '../../../shared/types';
import { useToast } from '../../../shared/ui';

function TraceDownload({ hash }: { hash: string }) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const [busy, setBusy] = useState(false);
  async function download() {
    setBusy(true);
    try {
      // Do not retain potentially sensitive ingress data in the query cache.
      const { payload } = await monitorApi.requestTrace(hash);
      const link = document.createElement('a');
      link.href = URL.createObjectURL(new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json' }));
      link.download = `trace-${hash}.json`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 1000);
    } catch {
      toast('error', t('monitor.trace_unavailable'));
    } finally {
      setBusy(false);
    }
  }
  return <Button isDisabled={busy} onPress={download}>{t('monitor.trace_download')}</Button>;
}

export function RequestTimeline({ row }: { row: MonitorRequestEventResp }) {
  const { t } = useTranslation();
  const state = useOverlayState();
  return (
    <>
      <button type="button" onClick={state.open} className="flex w-full min-w-0 flex-col gap-1 text-left focus-visible:outline-primary">
        <span className="w-full truncate text-[13px] font-medium text-primary hover:underline">
          {row.model || row.endpoint || t('monitor.timeline')} · {t('monitor.attempt_count', { count: Number(row.detail?.attempt_count ?? row.attempts?.length ?? 0) })}
        </span>
        <span className="w-full truncate font-mono text-[11px] text-text-tertiary">{row.source} · {row.request_id}</span>
      </button>
      {state.isOpen && <TimelineModal state={state} summary={row} />}
    </>
  );
}

function TimelineModal({ state, summary }: { state: ReturnType<typeof useOverlayState>; summary: MonitorRequestEventResp }) {
  const { t } = useTranslation();
  const query = useQuery({
    queryKey: ['monitor', 'timeline', summary.id],
    queryFn: ({ signal }) => monitorApi.requestList({ id: summary.id, limit: 1 }, { signal }),
    gcTime: 0,
    retry: false,
    meta: { globalLoading: false },
  });
  const row = query.data?.list.find((item) => item.id === summary.id);
  const detail = row?.detail;
  return (
    <CommonModal
      state={state}
      size="lg"
      title={t('monitor.timeline')}
      description={summary.request_id}
      footer={row?.trace_hash && <TraceDownload hash={row.trace_hash} />}
    >
      {query.isPending ? (
        <p>{t('common.loading')}</p>
      ) : !row ? (
        <p role="alert">{t('monitor.timeline_unavailable')}</p>
      ) : (
          <div className="grid gap-3 break-words text-sm">
            <div className="font-mono">{row.source} · {row.method} {row.endpoint} · {row.model} · {String(detail?.protocol ?? '')}</div>
            <div>{t(`monitor.type_${row.type}`)} · {row.http_status} · {row.duration_ms ?? 0} ms · {String(detail?.stage ?? '')} {row.error_code}</div>
            {detail?.wire_status != null && detail.wire_status !== row.http_status && <div>HTTP: {String(detail.wire_status)}</div>}
            <div className="text-text-secondary">
              {t('monitor.settlement')}: {row.settlement || '—'} · {t('monitor.blocked')}: {Number(detail?.blocked_count ?? 0)} · {t('monitor.written')}: {String(detail?.output_written ?? false)}
            </div>
            {!row.attempts?.length && <p>{t('monitor.no_attempts')}</p>}
            <ol className="grid gap-3">
              {row.attempts?.map((a, i) => (
                <li key={a.attempt_id} className="grid gap-1 border-l-2 border-default pl-3">
                  <div className="flex flex-wrap justify-between gap-1 font-medium">
                    <span>#{i + 1} · {t(`monitor.kind_${a.kind}`)} · {t('monitor.layer')} {a.layer + 1} / {a.route_id}</span>
                    <span className={a.completed ? 'text-success' : 'text-warning'}>{a.status} {a.upstream_status} · {a.duration_ms} ms</span>
                  </div>
                  <div>{a.platform} / {a.account_id} · {a.protocol} · {a.effective_model} → {a.execution_model}</div>
                  <div className="font-mono text-xs">{[a.evidence, a.failure_class, a.failure_scope, a.meter_state].filter(Boolean).join(' · ')}</div>
                  <div className="text-xs text-text-secondary">
                    {t('monitor.committed')}: {String(a.committed)} · WS: {a.timing.ws_dial_ms ?? '—'} · FRT: {a.timing.first_event_ms ?? '—'} · TTFT: {a.timing.first_token_ms ?? '—'} ms
                  </div>
                  {a.usage?.length ? <div className="font-mono text-xs">{a.meter_scheme} · {a.usage.map((item) => Object.entries(item).map(([k, v]) => `${k}: ${v}`).join(', ')).join(' / ')}</div> : null}
                  <div className="font-mono text-xs text-text-tertiary">{a.attempt_id}</div>
                </li>
              ))}
            </ol>
          </div>
      )}
    </CommonModal>
  );
}
