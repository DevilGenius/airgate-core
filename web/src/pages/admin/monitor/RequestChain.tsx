import { Fragment, memo, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { AlertCircle, ArrowRight, Bell, FileText, Network } from 'lucide-react';
import type { ChainEventKind, ChainStep, MonitorAttemptError, MonitorRequestEventResp } from '../../../shared/types';
import { durationMsLabel, monitorGroupLabel, monitorKeyLabel, requestAttemptErrors, requestDurationLabel, requestEndpointLabel } from './MonitorTableCells';

type Row = MonitorRequestEventResp;

export function chainTime(value?: string) {
  if (!value) return '—';
  const date = new Date(value);
  return Number.isNaN(+date) ? value : `${date.toLocaleDateString()} ${date.toTimeString().slice(0, 8)}.${String(date.getMilliseconds()).padStart(3, '0')}`;
}

function outcome(step: ChainStep, error?: MonitorAttemptError) {
  const succeeded = step.status === 'succeeded';
  const status = step.upstream_status || error?.status;
  const code = error?.code?.trim();
  const label = succeeded ? 'succeeded' : code || status || error?.class || step.status;
  const heading = !succeeded && status ? `HTTP ${status}` : label;
  const reason = code && status ? code : error?.type;
  return { label, heading, reason, tone: succeeded ? 'ok' : status && status >= 500 ? 'bad' : 'warn' };
}

function EventBadge({ kind }: { kind: ChainEventKind }) {
  const { t } = useTranslation();
  return <span className="mc-badge" data-kind={kind}>
    {kind === 'trace_written' && <FileText aria-hidden size={13} />}{t(`monitor.chain_event_${kind}`)}
  </span>;
}

export function Preview({ target, children, highlightKey }: { target: HTMLElement; children: ReactNode; highlightKey?: number }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const rect = target.getBoundingClientRect();
    const top = rect.top - 12;
    const bottom = window.innerHeight - rect.bottom - 12;
    const above = bottom < el.scrollHeight && top > bottom;
    el.style.maxHeight = `${Math.max(90, above ? top : bottom)}px`;
    el.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - el.offsetWidth - 8))}px`;
    el.style.top = `${above ? rect.top - el.offsetHeight - 6 : rect.bottom + 6}px`;
  }, [target]);
  useEffect(() => {
    if (highlightKey === undefined) return;
    const el = ref.current;
    const selected = el?.querySelector<HTMLElement>('[data-highlighted]');
    if (el && selected) el.scrollTop = Math.max(0, selected.offsetTop - (el.clientHeight - selected.offsetHeight) / 2);
  }, [highlightKey]);
  return createPortal(<div ref={ref} role="tooltip" className="mc-preview">{children}</div>, document.body);
}

export function ChainFacts({ row }: { row: Row }) {
  const { t } = useTranslation();
  const errors = requestAttemptErrors(row);
  if (!row.events?.length) return null;
  return <div className="mc-facts">
    {row.events.map((e, i) => {
      const problem = e.attempt && errors.find(error => error.attempt === e.attempt);
      const account = e.attempt && row.detail?.steps?.[e.attempt - 1]?.account_name;
      const target = e.account_id ? `${account || t('monitor.account_placeholder')} #${e.account_id}`
        : e.kind === 'no_available_upstream' ? [row.model, monitorGroupLabel(row)].filter(Boolean).join(' · ') : row.request_id;
      const diagnostic = problem ? [problem.status && `HTTP ${problem.status}`, problem.code || problem.type, problem.message].filter(Boolean).join(': ')
        : e.kind === 'trace_written' ? `Trace Hash: ${row.trace_hash || '—'}`
        : e.kind === 'no_available_upstream' ? 'No available upstream' : e.kind === 'pending_reconciliation' ? e.kind : '';
      return <div key={i}>
        <div className="mc-heading"><EventBadge kind={e.kind} /><strong>{target}</strong></div>
        {diagnostic && <p>{diagnostic}</p>}
        <span>{chainTime(e.at)} · {e.attempt ? `${e.attempt}#` : t('monitor.whole_request')}</span>
      </div>;
    })}
  </div>;
}

export function ChainSteps({ row, active }: { row: Row; active?: number }) {
  const { t } = useTranslation();
  const errors = requestAttemptErrors(row);
  const steps = row.detail?.steps ?? [];
  const requestEvents = row.events?.filter(e => !e.attempt);
  return <div className="mc-steps">
    {!steps.length && <p>{row.message || row.error_code || t('monitor.no_dispatch')}</p>}
    <ol>{steps.map((step, i) => {
      const error = errors.find(e => e.attempt === i + 1);
      const { heading, reason, tone } = outcome(step, error);
      return <li key={i} data-tone={tone} data-highlighted={active === i || undefined}>
        <span className="mc-index">{i + 1}#</span>
        <div>
          <div className="mc-heading">
            <strong>{step.kind === 'retry' ? t('monitor.preview_retry', { count: i }) : t(`monitor.kind_${step.kind}`)}</strong>
            <span className="mc-outcome">{heading}</span>
            <span className="mc-num">{durationMsLabel(step.duration_ms)}</span>
          </div>
          <p>{[`${step.account_name || t('monitor.account_placeholder')} #${step.account_id}`, error?.platform || row.platform, error?.model || row.detail?.execution_model?.toString() || row.model].filter(Boolean).join(' · ')}</p>
          {error && (reason || error.message) && <p>{[reason, error.message].filter(Boolean).join(': ')}</p>}
          {row.events?.filter(e => e.attempt === i + 1).map(e => <EventBadge key={e.kind} kind={e.kind} />)}
        </div>
      </li>;
    })}</ol>
    {!!requestEvents?.length && <div className="mc-heading">{requestEvents.map((e, i) => <EventBadge key={i} kind={e.kind} />)}</div>}
  </div>;
}

// Preview uses the compact snapshot. Only opening a record fetches the ledger.
export const RequestChain = memo(function RequestChain({ row, events = false, onOpen }: { row: Row; events?: boolean; onOpen: (row: Row) => void }) {
  const { t } = useTranslation();
  const [target, setTarget] = useState<HTMLElement>();
  const [active, setActive] = useState<number>();
  useEffect(() => {
    if (!target) return;
    const close = () => { setTarget(undefined); setActive(undefined); };
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') close(); };
    const onScroll = (event: Event) => { if (event.target instanceof Node && event.target.contains(target)) close(); };
    window.addEventListener('keydown', escape);
    window.addEventListener('scroll', onScroll, true);
    window.addEventListener('resize', close);
    return () => {
      window.removeEventListener('keydown', escape);
      window.removeEventListener('scroll', onScroll, true);
      window.removeEventListener('resize', close);
    };
  }, [target]);
  const steps = row.detail?.steps ?? [];
  const errors = requestAttemptErrors(row);
  const facts = row.events ?? [];
  if (events && !facts.length) return <span aria-label={t('monitor.chain_event_none')} className="mc-none">—</span>;
  const noUpstream = facts.some(e => e.kind === 'no_available_upstream');
  return <>
    <button type="button" aria-haspopup="dialog" className={events ? 'mc-events' : 'mc-chain'} data-preview={!!target || undefined}
      onMouseEnter={e => setTarget(e.currentTarget)} onMouseLeave={() => { setTarget(undefined); setActive(undefined); }}
      onFocus={e => { if (e.currentTarget.matches(':focus-visible')) setTarget(e.currentTarget); }} onBlur={() => setTarget(undefined)}
      onClick={() => { setTarget(undefined); onOpen(row); }}>
      {events ? facts.map((event, i) => <EventBadge key={i} kind={event.kind} />)
        : !steps.length ? (
          noUpstream ? (
            <span className="mc-node mc-no-route-card" data-tone="bad">
              <AlertCircle aria-hidden size={12} />
              <span>No available upstream</span>
            </span>
          ) : (
            <span className="mc-no-route">{row.message || row.error_code || t('monitor.no_dispatch')}</span>
          )
        )
        : steps.map((step, i) => {
          const { label, tone } = outcome(step, errors.find(e => e.attempt === i + 1));
          return <span key={i} className="mc-link">
            {i > 0 && <ArrowRight aria-hidden className="mc-arrow" />}
            <span className="mc-node" data-tone={tone} onMouseEnter={() => setActive(i)}><b>{i + 1}#</b> {label}</span>
          </span>;
        })}
    </button>
    {target && <Preview target={target} highlightKey={active}>
      <div className="mc-heading">{events ? <Bell size={16} /> : <Network size={16} />}
        <strong>{t(events ? 'monitor.event_preview' : 'monitor.step_preview', { count: events ? facts.length : steps.length })}</strong>
      </div>
      <p><b>{row.model}</b>{[monitorKeyLabel(row), monitorGroupLabel(row)].filter(Boolean).map((value, i) => <Fragment key={i}> · {value}</Fragment>)}</p>
      <p>{t(`monitor.type_${row.type}`)} · HTTP {row.http_status || '—'} · {requestDurationLabel(row)} · {t('monitor.event_preview', { count: facts.length })}</p>
      {events ? <ChainFacts row={row} /> : <ChainSteps row={row} active={active} />}
      <div className="mc-foot">{[requestEndpointLabel(row), row.request_id].filter(Boolean).join(' · ')}</div>
    </Preview>}
  </>;
});
