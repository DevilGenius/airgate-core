import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { MobileRecordList, type MobileRecordItem } from '../../../shared/components/MobileRecordList';
import { NativeTag } from '../../../shared/components/NativeStatusChip';
import type { TableRowMoreMenuItem } from '../../../shared/components/TableRowMoreMenu';
import type { UserResp } from '../../../shared/types';
import { TimeCell } from '../../../shared/components/TimeCell';

export function UsersMobileList({
  emptyTitle,
  getMoreMenuItems,
  isLoading,
  renderActions,
  renderStatus,
  rows,
}: {
  emptyTitle: string;
  getMoreMenuItems: (row: UserResp) => TableRowMoreMenuItem[];
  isLoading: boolean;
  renderActions: (row: UserResp) => ReactNode;
  renderStatus: (row: UserResp) => ReactNode;
  rows: UserResp[];
}) {
  const { t } = useTranslation();
  const items: MobileRecordItem[] = rows.map((row) => ({
    id: row.id,
    title: (
      <span className="flex min-w-0 items-center gap-2">
        <span className="ag-users-avatar ag-users-avatar--sm" data-role={row.role}>
          {(row.email[0] ?? '?').toUpperCase()}
        </span>
        <span className="truncate font-medium text-text" title={row.email}>{row.email}</span>
      </span>
    ),
    description: row.username || '-',
    meta: (
      <NativeTag tone={row.role === 'admin' ? 'warning' : 'default'}>
        {row.role === 'admin' ? t('users.role_admin') : t('users.role_user')}
      </NativeTag>
    ),
    fields: [
      {
        label: t('users.balance'),
        value: <span className={`font-mono tabular-nums ${row.balance > 0 ? 'font-medium text-text' : 'text-text-tertiary'}`}>${row.balance.toFixed(2)}</span>,
      },
      {
        label: t('common.status'),
        value: renderStatus(row),
      },
      {
        label: t('users.created_at'),
        value: <TimeCell value={row.created_at} />,
      },
      {
        label: 'ID',
        value: <span className="font-mono">{row.id}</span>,
      },
    ],
    actions: renderActions(row),
    longPressMenu: {
      ariaLabel: t('common.actions'),
      items: getMoreMenuItems(row),
    },
  }));

  return (
    <div className="ag-users-mobile">
      <MobileRecordList emptyTitle={emptyTitle} isLoading={isLoading} items={items} />
    </div>
  );
}
