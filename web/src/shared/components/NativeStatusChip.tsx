import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';

export type NativeTagTone = 'accent' | 'danger' | 'default' | 'info' | 'success' | 'warning';

const statusMap: Record<string, { label: string; tone: NativeTagTone }> = {
  active: { label: 'status.active', tone: 'success' },
  disabled: { label: 'status.disabled', tone: 'default' },
  enabled: { label: 'status.enabled', tone: 'success' },
  error: { label: 'status.error', tone: 'danger' },
  expired: { label: 'status.expired', tone: 'warning' },
  failed: { label: 'status.failed', tone: 'danger' },
  installed: { label: 'status.installed', tone: 'accent' },
  paid: { label: 'status.paid', tone: 'success' },
  pending: { label: 'status.pending', tone: 'accent' },
  suspended: { label: 'status.suspended', tone: 'warning' },
};

export function NativeTag({
  children,
  className,
  title,
  tone = 'default',
  withDot = false,
}: {
  children: ReactNode;
  className?: string;
  title?: string;
  tone?: NativeTagTone;
  withDot?: boolean;
}) {
  return (
    <span
      className={className ? `ag-native-status-chip ${className}` : 'ag-native-status-chip'}
      data-tone={tone}
      title={title}
    >
      {withDot ? <span aria-hidden="true" className="ag-native-status-chip__dot" /> : null}
      <span className="ag-native-status-chip__label">{children}</span>
    </span>
  );
}

export function NativeStatusChip({ status }: { status: string }) {
  const { t } = useTranslation();
  const config = statusMap[status] ?? { label: status, tone: 'default' as const };

  return (
    <NativeTag tone={config.tone} withDot>
      {t(config.label)}
    </NativeTag>
  );
}
