import { useOverlayState } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { CommonModal } from '../../../shared/components/CommonModal';
import type { MonitorEventResp } from '../../../shared/types';
import { monitorDetailEntries, monitorSubject } from './MonitorTableCells';
import { chainTime } from './RequestChain';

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
  const state = useOverlayState({ isOpen: true, onOpenChange: (open) => { if (!open) onClose(); } });
  const resolved = row.status === 'resolved';
  const source = t(`monitor.source_${row.source}`, row.source);
  const title = row.title || row.error_code || row.type;
  const subject = monitorSubject(row);
  const details = monitorDetailEntries(row);
  const canResolve = !resolved && (row.recovery_mode === 'manual' || row.recovery_mode === 'success');

  return (
    <CommonModal state={state} size="md" title={title} description={`${source} · ${row.type}`}>
      <div className="mc-incident-modal">
        <div className="mc-incident-meta">
          <strong>{subject}</strong>
          <span>{row.platform || row.subject_type}</span>
          <span>{t(`monitor.severity_${row.severity}`, row.severity)}</span>
        </div>
        <div className="mc-state-box">
          <span className="mc-state" data-tone={resolved ? 'ok' : 'bad'}>
            {t(resolved ? 'monitor.status_resolved' : 'monitor.unresolved')}
          </span>
          <p className="mc-fault-reason">{row.message}</p>
        </div>
        <div className="mc-fact-grid">
          <div>
            <span>{t('monitor.first_seen')}</span>
            <b>{chainTime(row.created_at)}</b>
          </div>
          <div>
            <span>{t('monitor.last_seen')}</span>
            <b>{chainTime(row.updated_at)}</b>
          </div>
          <div>
            <span>{t('monitor.recovered_at')}</span>
            <b>{row.resolved_at ? chainTime(row.resolved_at) : '—'}</b>
          </div>
          <div>
            <span>{t('monitor.occurrences')}</span>
            <b>{t('monitor.fault_times', { count: row.occurrences ?? 1 })}</b>
          </div>
        </div>
        <p className="mc-fault-code">
          {[row.error_code || row.type, details, `#${row.id}`].filter(Boolean).join(' · ')}
        </p>
        {canResolve && (
          <div className="mc-incident-actions">
            <button
              type="button"
              className="mc-resolve-btn"
              disabled={resolvePending}
              onClick={() => onResolve(row.id)}
            >
              {t('monitor.resolve')}
            </button>
          </div>
        )}
      </div>
    </CommonModal>
  );
}
