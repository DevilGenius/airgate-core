import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { EmptyState, Modal, Skeleton, useOverlayState } from '@heroui/react';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { useQuery } from '@tanstack/react-query';
import { usersApi } from '../../../shared/api/users';
import { getTotalPages } from '../../../shared/utils/pagination';
import { CommonTable } from '../../../shared/components/CommonTable';
import { NativeTag, type NativeTagTone } from '../../../shared/components/NativeStatusChip';
import { TimeCell } from '../../../shared/components/TimeCell';
import { TablePaginationFooter } from '../../../shared/components/TablePaginationFooter';
import { DEFAULT_PAGE_SIZE } from '../../../shared/constants';
import type { UserResp, BalanceLogResp } from '../../../shared/types';

interface BalanceHistoryModalProps {
  open: boolean;
  user: UserResp;
  onClose: () => void;
}

export function BalanceHistoryModal({ open, user, onClose }: BalanceHistoryModalProps) {
  const { t } = useTranslation();
  const [page, setPage] = useState(1);
  const pageSize = DEFAULT_PAGE_SIZE;

  const { data, isLoading } = useQuery({
    queryKey: ['user-balance-history', user.id, page, pageSize],
    queryFn: () => usersApi.balanceHistory(user.id, { page, page_size: pageSize }),
    enabled: open,
  });

  const actionLabel = (action: string) => {
    switch (action) {
      case 'add': return t('users.action_add');
      case 'subtract': return t('users.action_subtract');
      case 'set': return t('users.action_set');
      default: return action;
    }
  };

  const actionColor = (action: string): NativeTagTone => {
    switch (action) {
      case 'add': return 'success';
      case 'subtract': return 'warning';
      default: return 'accent';
    }
  };

  const rows = data?.list ?? [];
  const total = data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);
  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (!nextOpen) onClose();
    },
  });

  return (
    <Modal state={modalState}>
      <DialogTriggerShim />
      <Modal.Backdrop>
        <Modal.Container placement="center" scroll="inside" size="md">
          <Modal.Dialog
            className="ag-elevation-modal"
            style={{ maxWidth: '750px', width: 'min(100%, calc(100vw - 2rem))' }}
          >
            <Modal.Header>
              <Modal.Heading>{`${t('users.balance_history')} - ${user.email}`}</Modal.Heading>
              <Modal.CloseTrigger />
            </Modal.Header>
            <Modal.Body>
              <div className="mb-4 rounded-lg border border-border/75 bg-surface-secondary/60 px-4 py-3">
                <p className="text-xs font-medium text-text-tertiary">{t('users.current_balance')}</p>
                <p className="mt-1 font-mono text-lg font-bold tabular-nums text-text">${user.balance.toFixed(2)}</p>
              </div>

              <CommonTable
                ariaLabel={t('users.balance_history')}
                footer={(
                  <TablePaginationFooter
                    page={page}
                    setPage={setPage}
                    total={total}
                    totalPages={totalPages}
                  />
                )}
              >
            <CommonTable.Header>
              <CommonTable.Column id="action" isRowHeader style={{ width: 96 }}>
                {t('users.action_type')}
              </CommonTable.Column>
              <CommonTable.Column id="amount">{t('users.amount')}</CommonTable.Column>
              <CommonTable.Column id="balance_change">
                {t('users.before_balance')} → {t('users.after_balance')}
              </CommonTable.Column>
              <CommonTable.Column id="remark">{t('users.remark')}</CommonTable.Column>
              <CommonTable.Column id="created_at">{t('users.created_at')}</CommonTable.Column>
            </CommonTable.Header>
            <CommonTable.Body>
              {isLoading ? (
                Array.from({ length: 5 }).map((_, index) => (
                  <CommonTable.Row id={`loading-${index}`} key={`loading-${index}`}>
                    {Array.from({ length: 5 }).map((__, cellIndex) => (
                      <CommonTable.Cell key={cellIndex}>
                        <Skeleton className="h-4 w-24" />
                      </CommonTable.Cell>
                    ))}
                  </CommonTable.Row>
                ))
              ) : rows.length === 0 ? (
                <CommonTable.Row id="empty">
                  <CommonTable.Cell colSpan={5}>
                    <EmptyState>
                      <div className="text-sm text-text-tertiary">{t('common.no_data')}</div>
                    </EmptyState>
                  </CommonTable.Cell>
                </CommonTable.Row>
              ) : (
                rows.map((row: BalanceLogResp) => (
                  <CommonTable.Row id={String(row.id)} key={row.id}>
                    <CommonTable.Cell>
                      <NativeTag tone={actionColor(row.action)}>
                        {actionLabel(row.action)}
                      </NativeTag>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span className={`font-mono text-xs font-semibold tabular-nums ${row.action === 'add' ? 'text-success' : row.action === 'subtract' ? 'text-warning' : 'text-accent'}`}>
                        {row.action === 'add' ? '+' : row.action === 'subtract' ? '-' : '='}{row.amount.toFixed(2)}
                      </span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span className="font-mono text-xs text-text-secondary">
                        ${row.before_balance.toFixed(2)} → ${row.after_balance.toFixed(2)}
                      </span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span className="text-xs text-text-tertiary">{row.remark || '-'}</span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <TimeCell value={row.created_at} />
                    </CommonTable.Cell>
                  </CommonTable.Row>
                ))
              )}
            </CommonTable.Body>
              </CommonTable>
            </Modal.Body>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  );
}
