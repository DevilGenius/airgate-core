import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { Button, useOverlayState } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { AlertCircle, Check, CheckCircle2, Copy, Info, TriangleAlert } from 'lucide-react';
import { CommonModal } from '../../../shared/components/CommonModal';

export type MonitorDetailTone = 'ok' | 'warn' | 'bad' | 'info' | 'neutral';

export interface MonitorDetailField {
  label: ReactNode;
  value: ReactNode;
  mono?: boolean;
  span?: 2;
  title?: string;
}

export function MonitorCopyBadge({ label, value }: { label?: string; value: string }) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(timerRef.current), []);

  const handleCopy = useCallback(() => {
    void navigator.clipboard?.writeText(value).then(() => {
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1600);
    }).catch(() => {});
  }, [value]);

  return (
    <button
      type="button"
      className="mc-detail-copy"
      title={copied ? t('common.copied') : `${t('common.copy')}: ${value}`}
      onClick={handleCopy}
    >
      {label ? <span className="mc-detail-copy-label">{label}</span> : null}
      <code className="mc-detail-copy-val">{value}</code>
      {copied
        ? <Check className="h-3.5 w-3.5 shrink-0 text-success" aria-hidden="true" />
        : <Copy className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
    </button>
  );
}

export function MonitorDetailShell({
  children,
  description,
  footerActions,
  onClose,
  title,
}: {
  children: ReactNode;
  description?: ReactNode;
  footerActions?: ReactNode;
  onClose: () => void;
  title: ReactNode;
}) {
  const { t } = useTranslation();
  const state = useOverlayState({
    isOpen: true,
    onOpenChange: (open) => {
      if (!open) onClose();
    },
  });

  return (
    <CommonModal
      bodyClassName="mc-detail-modal-body"
      className="mc-detail-modal-dialog"
      description={description}
      footer={(
        <div className="mc-detail-footer">
          <div className="mc-detail-footer-left">{footerActions}</div>
          <Button variant="secondary" onPress={onClose}>
            {t('common.close')}
          </Button>
        </div>
      )}
      size="lg"
      state={state}
      surface={false}
      title={title}
    >
      <div className="mc-detail-modal">{children}</div>
    </CommonModal>
  );
}

export function MonitorDetailHero({
  badges,
  copyLabel,
  copyValue,
  headline,
  statusLabel,
  statusTone,
  subtitle,
}: {
  badges?: ReactNode;
  copyLabel?: string;
  copyValue?: string;
  headline: ReactNode;
  statusLabel: ReactNode;
  statusTone: MonitorDetailTone;
  subtitle?: ReactNode;
}) {
  return (
    <section className="mc-detail-hero" data-tone={statusTone}>
      <div className="mc-detail-hero-top">
        <div className="mc-detail-hero-badges">
          <span className="mc-detail-status-pill" data-tone={statusTone}>
            {statusLabel}
          </span>
          {badges}
        </div>
        {copyValue ? <MonitorCopyBadge label={copyLabel} value={copyValue} /> : null}
      </div>
      <div className="mc-detail-hero-main">
        <div className="mc-detail-hero-title">{headline}</div>
        {subtitle ? <div className="mc-detail-hero-sub">{subtitle}</div> : null}
      </div>
    </section>
  );
}

export function MonitorDetailCallout({
  code,
  message,
  role,
  tone = 'bad',
}: {
  code?: ReactNode;
  message: ReactNode;
  role?: 'alert' | 'status';
  tone?: MonitorDetailTone;
}) {
  const Icon = tone === 'ok'
    ? CheckCircle2
    : tone === 'warn'
      ? TriangleAlert
      : tone === 'info' || tone === 'neutral'
        ? Info
        : AlertCircle;

  return (
    <div className="mc-detail-callout" data-tone={tone} role={role}>
      <Icon className="mc-detail-callout-icon h-4 w-4 shrink-0" aria-hidden="true" />
      <div className="mc-detail-callout-copy">
        {code ? <span className="mc-detail-callout-code">{code}</span> : null}
        <div className="mc-detail-callout-msg">{message}</div>
      </div>
    </div>
  );
}

export function MonitorDetailSection({
  action,
  children,
  count,
  icon,
  title,
}: {
  action?: ReactNode;
  children: ReactNode;
  count?: ReactNode;
  icon?: ReactNode;
  title: ReactNode;
}) {
  return (
    <section className="mc-detail-section">
      <header className="mc-detail-section-head">
        <div className="mc-detail-section-title">
          {icon ? <span className="mc-detail-section-icon" aria-hidden="true">{icon}</span> : null}
          <span>{title}</span>
          {count !== undefined && count !== null ? (
            <span className="mc-detail-section-count">{count}</span>
          ) : null}
        </div>
        {action ? <div className="mc-detail-section-action">{action}</div> : null}
      </header>
      <div className="mc-detail-section-body">{children}</div>
    </section>
  );
}

export function MonitorDetailGrid({
  columns = 2,
  items,
}: {
  columns?: 2 | 3;
  items: MonitorDetailField[];
}) {
  if (!items.length) return null;
  return (
    <dl className="mc-detail-grid" data-cols={columns}>
      {items.map((item, idx) => (
        <div
          key={idx}
          className={`mc-detail-kv${item.span === 2 ? ' mc-detail-kv--span2' : ''}`}
          title={item.title}
        >
          <dt className="mc-detail-kv-label">{item.label}</dt>
          <dd className={`mc-detail-kv-value${item.mono ? ' mc-detail-mono' : ''}`}>
            {item.value}
          </dd>
        </div>
      ))}
    </dl>
  );
}
