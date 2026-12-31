import { useCallback, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertDialog, Button, EmptyState, Spinner } from '@heroui/react';
import { DialogTriggerShim } from '../../shared/components/DialogTriggerShim';
import { usersApi } from '../../shared/api/users';
import { settingsApi } from '../../shared/api/settings';
import { usePagination } from '../../shared/hooks/usePagination';
import { useCrudMutation } from '../../shared/hooks/useCrudMutation';
import { useMediaQuery } from '../../shared/hooks/useMediaQuery';
import { queryKeys } from '../../shared/queryKeys';
import { DEFAULT_PAGE_SIZE } from '../../shared/constants';
import { getTotalPages } from '../../shared/utils/pagination';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { SearchFilterInput } from '../../shared/components/SearchFilterInput';
import { TableLoadingRow } from '../../shared/components/TableLoadingRow';
import { CommonTable } from '../../shared/components/CommonTable';
import { TablePage } from '../../shared/components/TablePage';
import { TableRowActionButton } from '../../shared/components/TableRowActionButton';
import { TableRowMoreMenu, type TableRowMoreMenuItem } from '../../shared/components/TableRowMoreMenu';
import { NativeTag } from '../../shared/components/NativeStatusChip';
import { NativeSwitch } from '../../shared/components/NativeSwitch';
import { SimpleSelect } from '../../shared/components/SimpleSelect';
import { TimeCell } from '../../shared/components/TimeCell';
import { CreateUserModal } from './users/CreateUserModal';
import { EditUserModal } from './users/EditUserModal';
import { BalanceModal } from './users/BalanceModal';
import { UserApiKeysModal } from './users/UserApiKeysModal';
import { BalanceHistoryModal } from './users/BalanceHistoryModal';
import { UserGroupsModal } from './users/UserGroupsModal';
import { UsersMobileList } from './users/UsersMobileList';
import type { UserResp } from '../../shared/types';
import { Plus, RefreshCw } from 'lucide-react';

const FALLBACK_DEFAULT_USER_MAX_CONCURRENCY = 5;

function defaultUserMaxConcurrency(settings?: Array<{ key: string; value: string }>) {
  const raw = settings?.find((item) => item.key === 'default_concurrency')?.value;
  const value = Number.parseInt((raw ?? '').trim(), 10);
  return Number.isFinite(value) && value > 0 ? value : FALLBACK_DEFAULT_USER_MAX_CONCURRENCY;
}

export default function UsersPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();

  const { page, setPage, pageSize, setPageSize } = usePagination(DEFAULT_PAGE_SIZE, 'admin.users');
  const [keyword, setKeyword] = useState('');
  const [statusFilter, setStatusFilter] = useState('');

  const [showCreateModal, setShowCreateModal] = useState(false);
  const [editingUser, setEditingUser] = useState<UserResp | null>(null);
  const [balanceUser, setBalanceUser] = useState<{ user: UserResp; defaultAction: 'add' | 'subtract' } | null>(null);
  const [deletingUser, setDeletingUser] = useState<UserResp | null>(null);
  const [disablingUser, setDisablingUser] = useState<UserResp | null>(null);
  const [apiKeysUser, setApiKeysUser] = useState<UserResp | null>(null);
  const [balanceHistoryUser, setBalanceHistoryUser] = useState<UserResp | null>(null);
  const [groupsUser, setGroupsUser] = useState<UserResp | null>(null);

  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: queryKeys.users(page, pageSize, keyword, statusFilter),
    queryFn: () =>
      usersApi.list({
        page,
        page_size: pageSize,
        keyword: keyword || undefined,
        status: statusFilter || undefined,
      }),
    placeholderData: keepPreviousData,
  });

  const { data: settings, isError: settingsFailed, refetch: retrySettings, isFetching: loadingSettings } = useQuery({
    queryKey: queryKeys.settings(),
    queryFn: settingsApi.list,
    enabled: showCreateModal,
  });

  const createMutation = useCrudMutation({
    mutationFn: usersApi.create,
    successMessage: t('users.create_success'),
    queryKey: queryKeys.users(),
    onSuccess: () => setShowCreateModal(false),
  });

  const updateMutation = useCrudMutation({
    mutationFn: ({ id, data }: { id: number; data: Parameters<typeof usersApi.update>[1] }) =>
      usersApi.update(id, data),
    successMessage: t('users.update_success'),
    queryKey: queryKeys.users(),
    onSuccess: () => setEditingUser(null),
  });

  const balanceMutation = useCrudMutation({
    mutationFn: ({ id, data }: { id: number; data: Parameters<typeof usersApi.adjustBalance>[1] }) =>
      usersApi.adjustBalance(id, data),
    successMessage: t('users.balance_success'),
    queryKey: queryKeys.users(),
    onSuccess: () => setBalanceUser(null),
  });

  const toggleMutation = useCrudMutation({
    mutationFn: usersApi.toggleStatus,
    successMessage: t('users.toggle_success'),
    queryKey: queryKeys.users(),
    onSuccess: () => setDisablingUser(null),
  });

  const deleteMutation = useCrudMutation({
    mutationFn: usersApi.delete,
    successMessage: t('users.delete_success'),
    queryKey: queryKeys.users(),
    onSuccess: () => setDeletingUser(null),
  });

  const rows = data?.list ?? [];
  const total = data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);
  const isMobileLayout = useMediaQuery('(max-width: 767px)');
  const statusOptions = [
    { id: '', label: t('users.all_status') },
    { id: 'active', label: t('status.active') },
    { id: 'disabled', label: t('status.disabled') },
  ];
  const selectedStatusLabel = statusOptions.find((item) => item.id === statusFilter)?.label ?? t('users.all_status');
  const handleKeywordChange = useCallback((nextKeyword: string) => {
    setKeyword(nextKeyword);
    setPage(1);
  }, [setPage]);

  const getUserMoreMenuItems = (row: UserResp): TableRowMoreMenuItem[] => (
    row.role === 'admin'
      ? []
      : [
          {
            key: 'delete',
            label: t('common.delete'),
            onSelect: () => setDeletingUser(row),
            tone: 'danger',
          },
        ]
  );

  const renderUserStatus = (row: UserResp) => (
    <NativeSwitch
      ariaLabel={row.status === 'active' ? t('users.disable') : t('users.enable')}
      isDisabled={row.role === 'admin'}
      isSelected={row.status === 'active'}
      contentClassName={row.status === 'active' ? 'text-xs font-medium text-success' : 'text-xs text-text-tertiary'}
      label={row.status === 'active' ? t('status.enabled') : t('status.disabled')}
      onChange={(isSelected) => {
        if (isSelected) {
          toggleMutation.mutate(row.id);
        } else {
          setDisablingUser(row);
        }
      }}
    />
  );

  const renderUserActions = (row: UserResp, showMoreMenu = true) => (
    <div className="ag-table-row-actions ag-users-row-actions flex items-center justify-center gap-0.5">
      <TableRowActionButton
        ariaLabel={t('common.edit')}
        title={t('common.edit')}
        onClick={() => setEditingUser(row)}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label">{t('common.edit_short', '编辑')}</span>
      </TableRowActionButton>
      <TableRowActionButton
        ariaLabel={t('users.api_keys')}
        title={t('users.api_keys')}
        onClick={() => setApiKeysUser(row)}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label">{t('users.api_keys_short', '密钥')}</span>
      </TableRowActionButton>
      <TableRowActionButton
        ariaLabel={t('users.groups')}
        title={t('users.groups')}
        onClick={() => setGroupsUser(row)}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label">{t('users.groups_short', '分组')}</span>
      </TableRowActionButton>
      <TableRowActionButton
        ariaLabel={t('users.topup')}
        title={t('users.topup')}
        tone="success"
        onClick={() => setBalanceUser({ user: row, defaultAction: 'add' })}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label ag-table-row-native-action__label--circle">+</span>
      </TableRowActionButton>
      <TableRowActionButton
        ariaLabel={t('users.refund')}
        title={t('users.refund')}
        tone="warning"
        onClick={() => setBalanceUser({ user: row, defaultAction: 'subtract' })}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label ag-table-row-native-action__label--circle">-</span>
      </TableRowActionButton>
      <TableRowActionButton
        ariaLabel={t('users.balance_history')}
        title={t('users.balance_history')}
        onClick={() => setBalanceHistoryUser(row)}
      >
        <span aria-hidden="true" className="ag-table-row-native-action__label">{t('users.balance_history_short', '记录')}</span>
      </TableRowActionButton>
      {showMoreMenu ? (
        row.role === 'admin' ? (
          <span className="ag-users-row-action-placeholder" aria-hidden="true" />
        ) : (
          <TableRowMoreMenu
            ariaLabel={t('common.more')}
            menuLabel={t('common.actions')}
            items={getUserMoreMenuItems(row)}
          />
        )
      ) : null}
    </div>
  );

  return (
    <TablePage
      className="ag-users-page ag-toolbar-standard-page"
      toolbar={(
        <div className="ag-page-toolbar-filter-row">
            <div className="ag-users-toolbar-search ag-toolbar-control">
              <SearchFilterInput
                ariaLabel={t('users.search_placeholder')}
                placeholder={t('users.search_placeholder')}
                value={keyword}
                onSearchChange={handleKeywordChange}
              />
            </div>
            <div className="ag-users-toolbar-status ag-toolbar-control">
              <SimpleSelect
                ariaLabel={t('common.status')}
                fullWidth
                items={statusOptions.map((item) => ({ key: item.id, label: item.label }))}
                selectedKey={statusFilter}
                selectedLabel={selectedStatusLabel}
                onSelectionChange={(key) => {
                  setStatusFilter(key);
                  setPage(1);
                }}
              />
            </div>
        </div>
      )}
      actions={(
        <>
          <Button
            isIconOnly
            aria-label={t('common.refresh', 'Refresh')}
            className="ag-page-toolbar-button"
            isDisabled={isFetching}
            size="sm"
            variant="ghost"
            onPress={() => refetch()}
          >
            <RefreshCw className={`w-4 h-4 ${isFetching ? 'animate-spin' : ''}`} />
          </Button>
          <Button className="ag-page-toolbar-button" variant="primary" onPress={() => setShowCreateModal(true)}>
            <Plus className="w-4 h-4" />
            {t('users.create')}
          </Button>
        </>
      )}
      footer={(
        <TablePaginationFooter
          page={page}
          pageSize={pageSize}
          setPage={setPage}
          setPageSize={setPageSize}
          total={total}
          totalPages={totalPages}
        />
      )}
      isFetching={isFetching && !isLoading}
    >

      {isMobileLayout ? (
        <UsersMobileList
          emptyTitle={t('common.no_data')}
          getMoreMenuItems={getUserMoreMenuItems}
          isLoading={isLoading}
          renderActions={(row) => renderUserActions(row, false)}
          renderStatus={renderUserStatus}
          rows={rows}
        />
      ) : (
      <CommonTable
        ariaLabel={t('users.title', 'Users')}
        className="ag-users-table"
        minWidth={1140}
      >
            <CommonTable.Header>
              <CommonTable.Column id="id" className="ag-users-column-id">
                ID
              </CommonTable.Column>
              <CommonTable.Column id="email" className="ag-users-column-email">
                <span className="ag-users-cell-start">{t('users.email')}</span>
              </CommonTable.Column>
              <CommonTable.Column id="username" className="ag-users-column-username">{t('users.username')}</CommonTable.Column>
              <CommonTable.Column id="role" className="ag-users-column-role">{t('users.role')}</CommonTable.Column>
              <CommonTable.Column id="balance" className="ag-users-column-balance">{t('users.balance')}</CommonTable.Column>
              <CommonTable.Column id="status" className="ag-users-column-status">{t('common.status')}</CommonTable.Column>
              <CommonTable.Column id="created_at" className="ag-users-column-created">{t('users.created_at')}</CommonTable.Column>
              <CommonTable.Column id="actions" className="ag-users-column-actions">{t('common.actions')}</CommonTable.Column>
            </CommonTable.Header>
            <CommonTable.Body>
              {isLoading ? (
                <TableLoadingRow colSpan={8} />
              ) : rows.length === 0 ? (
                <CommonTable.Row id="empty">
                  <CommonTable.Cell colSpan={8}>
                    <EmptyState>
                      <div className="text-sm text-text-tertiary">{t('common.no_data')}</div>
                    </EmptyState>
                  </CommonTable.Cell>
                </CommonTable.Row>
              ) : (
                rows.map((row) => (
                  <CommonTable.Row id={String(row.id)} key={row.id}>
                    <CommonTable.Cell>
                      <span className="font-mono text-xs text-text-tertiary tabular-nums">{row.id}</span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <div className="ag-users-identity">
                        <span className="ag-users-avatar" data-role={row.role}>
                          {(row.email[0] ?? '?').toUpperCase()}
                        </span>
                        <span className="truncate font-medium text-text" title={row.email}>{row.email}</span>
                      </div>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span className="ag-users-cell-truncate text-text-secondary" title={row.username || undefined}>{row.username || '-'}</span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <NativeTag tone={row.role === 'admin' ? 'warning' : 'default'}>
                        {row.role === 'admin' ? t('users.role_admin') : t('users.role_user')}
                      </NativeTag>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span
                        className={`ag-users-cell-truncate font-mono tabular-nums ${row.balance > 0 ? 'font-medium text-text' : 'text-text-tertiary'}`}
                        title={`$${row.balance.toFixed(2)}`}
                      >
                        ${row.balance.toFixed(2)}
                      </span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      {renderUserStatus(row)}
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <TimeCell value={row.created_at} />
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      {renderUserActions(row)}
                    </CommonTable.Cell>
                  </CommonTable.Row>
                ))
              )}
            </CommonTable.Body>
      </CommonTable>
      )}

      {showCreateModal ? (
        <CreateUserModal
          open={showCreateModal}
          onClose={() => setShowCreateModal(false)}
          onSubmit={(data) => createMutation.mutate(data)}
          loading={createMutation.isPending}
          defaultMaxConcurrency={settings ? defaultUserMaxConcurrency(settings) : undefined}
          onRetryDefaults={settingsFailed && !loadingSettings ? () => void retrySettings() : undefined}
        />
      ) : null}

      {editingUser && (
        <EditUserModal
          open
          user={editingUser}
          onClose={() => setEditingUser(null)}
          onSubmit={(data) => updateMutation.mutate({ id: editingUser.id, data })}
          loading={updateMutation.isPending}
        />
      )}

      {balanceUser && (
        <BalanceModal
          open
          user={balanceUser.user}
          defaultAction={balanceUser.defaultAction}
          onClose={() => setBalanceUser(null)}
          onSubmit={(data) => balanceMutation.mutate({ id: balanceUser.user.id, data })}
          loading={balanceMutation.isPending}
        />
      )}

      {disablingUser ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open) setDisablingUser(null);
          }}
        >
          <DialogTriggerShim />
          <AlertDialog.Backdrop>
            <AlertDialog.Container placement="center" size="sm">
              <AlertDialog.Dialog className="ag-elevation-modal">
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>{t('users.disable_title')}</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body>{t('users.disable_confirm', { email: disablingUser.email })}</AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="secondary" onPress={() => setDisablingUser(null)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    aria-busy={toggleMutation.isPending}
                    isDisabled={toggleMutation.isPending}
                    variant="danger"
                    onPress={() => toggleMutation.mutate(disablingUser.id)}
                  >
                    {toggleMutation.isPending ? <Spinner size="sm" /> : null}
                    {t('common.confirm')}
                  </Button>
                </AlertDialog.Footer>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      ) : null}

      {deletingUser ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open) setDeletingUser(null);
          }}
        >
          <DialogTriggerShim />
          <AlertDialog.Backdrop>
            <AlertDialog.Container placement="center" size="sm">
              <AlertDialog.Dialog className="ag-elevation-modal">
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>{t('users.delete_title')}</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body>{t('users.delete_confirm', { email: deletingUser.email })}</AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="secondary" onPress={() => setDeletingUser(null)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    aria-busy={deleteMutation.isPending}
                    isDisabled={deleteMutation.isPending}
                    variant="danger"
                    onPress={() => deleteMutation.mutate(deletingUser.id)}
                  >
                    {deleteMutation.isPending ? <Spinner size="sm" /> : null}
                    {t('common.confirm')}
                  </Button>
                </AlertDialog.Footer>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      ) : null}

      {apiKeysUser && (
        <UserApiKeysModal open user={apiKeysUser} onClose={() => setApiKeysUser(null)} />
      )}

      {balanceHistoryUser && (
        <BalanceHistoryModal open user={balanceHistoryUser} onClose={() => setBalanceHistoryUser(null)} />
      )}

      {groupsUser && (
        <UserGroupsModal
          open
          user={groupsUser}
          onClose={() => setGroupsUser(null)}
          onSaved={() => {
            queryClient.invalidateQueries({ queryKey: queryKeys.users() });
            setGroupsUser(null);
          }}
        />
      )}
    </TablePage>
  );
}
