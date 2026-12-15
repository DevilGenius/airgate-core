import { Button, Spinner } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { CheckCircle2, Clock, FileCode2 } from 'lucide-react';
import type { MonitorEventResp } from '../../../shared/types';
import { monitorDetailEntries, monitorSubject } from './MonitorTableCells';
import {
  MonitorDetailCallout,
  MonitorDetailGrid,
  MonitorDetailHero,
  MonitorDetailSection,
  MonitorDetailShell,
  type MonitorDetailField,
  type MonitorDetailTone,
} from './MonitorDetailShell';
import { chainTime } from './RequestChain';

function incidentTone(row: MonitorEventResp): MonitorDetailTone {
  if (row.status === 'resolved') return 'ok';
  if (row.severity === 'warning') return 'warn';
  if (row.severity === 'info') return 'info';
  return 'bad';
}

export function IncidentDetailModal({
  row,
  onClose,
  onResolve,
  resolvePending,
}: {
  row: MonitorEventResp;
  onClose: () => void;
  onResolve: (id: number) => void;
  resolvePending: boolean;
}) {
  const { t } = useTranslation();
  const resolved = row.status === 'resolved';
  const source = t(`monitor.source_${row.source}`, row.source);
  const title = row.title || row.error_code || row.type;
  const subject = monitorSubject(row);
  const details = monitorDetailEntries(row);
  const canResolve = !resolved && (row.recovery_mode === 'manual' || row.recovery_mode === 'success');
  const tone = incidentTone(row);
  const severityLabel = t(`monitor.severity_${row.severity}`, row.severity);

  const timelineItems: MonitorDetailField[] = [
    { label: t('monitor.first_seen'), value: chainTime(row.created_at), mono: true },
    { label: t('monitor.last_seen'), value: chainTime(row.updated_at), mono: true },
    { label: t('monitor.recovered_at'), value: row.resolved_at ? chainTime(row.resolved_at) : '—', mono: true },
    { label: t('monitor.occurrences'), value: t('monitor.fault_times', { count: row.occurrences ?? 1 }), mono: true },
  ];

  const contextItems: MonitorDetailField[] = [
    ...(!row.message && row.error_code ? [{ label: t('monitor.error_code', '错误码'), value: row.error_code, mono: true }] : []),
    { label: t('monitor.type', '类型'), value: row.type, mono: true },
    { label: t('monitor.source'), value: source },
    { label: t('monitor.detail_recovery_mode', '恢复策略'), value: row.recovery_mode || '—', mono: true },
    { label: t('monitor.detail_event_id', '事件编号'), value: `#${row.id}`, mono: true },
    ...(details ? [{ label: t('monitor.detail_diagnostic', '故障诊断'), value: details, mono: true, span: 2 as const }] : []),
  ];

  return (
    <MonitorDetailShell
      description={`${source} · ${row.type}`}
      footerActions={canResolve ? (
        <Button
          aria-busy={resolvePending}
          isDisabled={resolvePending}
          variant="primary"
          onPress={() => onResolve(row.id)}
        >
          {resolvePending
            ? <Spinner size="sm" />
            : <CheckCircle2 className="h-4 w-4 shrink-0" aria-hidden="true" />}
          <span>{t('monitor.resolve')}</span>
        </Button>
      ) : null}
      title={title}
      onClose={onClose}
    >
      <MonitorDetailHero
        badges={(
          <>
            <span className="mc-detail-chip" data-tone={tone}>{severityLabel}</span>
            <span className="mc-detail-chip">{source}</span>
            <span className="mc-detail-chip">{row.platform || row.subject_type}</span>
          </>
        )}
        copyLabel="ID"
        copyValue={`#${row.id}`}
        headline={subject}
        statusLabel={t(resolved ? 'monitor.status_resolved' : 'monitor.unresolved')}
        statusTone={tone}
        subtitle={`${t('monitor.detail_subject', '受影响对象')}: ${row.subject_type}${row.subject_id ? ` #${row.subject_id}` : ''}`}
      />

      {row.message ? (
        <MonitorDetailCallout
          code={row.error_code || row.type}
          message={row.message}
          tone={resolved ? 'ok' : tone}
        />
      ) : null}

      <MonitorDetailSection icon={<Clock className="h-3.5 w-3.5" />} title={t('monitor.detail_diagnostic', '故障诊断')}>
        <MonitorDetailGrid columns={2} items={timelineItems} />
      </MonitorDetailSection>

      <MonitorDetailSection icon={<FileCode2 className="h-3.5 w-3.5" />} title={t('monitor.detail_context', '诊断上下文')}>
        <MonitorDetailGrid columns={2} items={contextItems} />
      </MonitorDetailSection>
    </MonitorDetailShell>
  );
}
