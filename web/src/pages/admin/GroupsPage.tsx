import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Link,
  Plus,
  RefreshCw,
  Unlink,
} from 'lucide-react';
import { AlertDialog, Button, EmptyState, Spinner } from '@heroui/react';
import { DialogTriggerShim } from '../../shared/components/DialogTriggerShim';
import { groupsApi } from '../../shared/api/groups';
import { usePagination } from '../../shared/hooks/usePagination';
import { useCrudMutation } from '../../shared/hooks/useCrudMutation';
import { queryKeys } from '../../shared/queryKeys';
import { DEFAULT_PAGE_SIZE } from '../../shared/constants';
import { getTotalPages } from '../../shared/utils/pagination';
import { TablePaginationFooter } from '../../shared/components/TablePaginationFooter';
import { TableLoadingRow } from '../../shared/components/TableLoadingRow';
import { CommonTable } from '../../shared/components/CommonTable';
import { TablePage } from '../../shared/components/TablePage';
import { TableRowActionButton } from '../../shared/components/TableRowActionButton';
import { TableRowMoreMenu } from '../../shared/components/TableRowMoreMenu';
import { MetricChips } from '../../shared/components/MetricChips';
import { NativeTag } from '../../shared/components/NativeStatusChip';
import { GroupFormModal } from './groups/EditGroupModal';
import { GroupRateOverridesModal } from './groups/GroupRateOverridesModal';
import { RoutingConfigEditor } from './groups/RoutingConfigEditor';
import type { GroupResp, CreateGroupReq, UpdateGroupReq } from '../../shared/types';

function GroupRoutingCell({ bundleId, title }: { bundleId: number; title: string }) {
  const { t } = useTranslation();
  const bound = bundleId > 0;
  const StatusIcon = bound ? Link : Unlink;
  const hint = t('groups.routing_unbound_hint');
  return (
    <span className="ag-group-routing" data-bound={bound} title={bound ? `${title} · #${bundleId}` : hint}>
      <span className="ag-group-routing__status">
        <StatusIcon aria-hidden="true" size={13} strokeWidth={2} />
        {bound ? t('groups.routing_bound') : t('groups.routing_unbound')}
      </span>
      {bound && (
        <span className="ag-group-routing__detail">
          <span className="min-w-0 truncate">{title}</span>
          <span className="shrink-0 font-mono text-text-tertiary">#{bundleId}</span>
        </span>
      )}
    </span>
  );
}

export default function GroupsPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { page, setPage, pageSize, setPageSize } = usePagination(DEFAULT_PAGE_SIZE, 'admin.groups');

  // 弹窗状态
  const [showCreateModal, setShowCreateModal] = useState(false);
  const [editingGroup, setEditingGroup] = useState<GroupResp | null>(null);
  const [deletingGroup, setDeletingGroup] = useState<GroupResp | null>(null);
  const [rateOverrideGroup, setRateOverrideGroup] = useState<GroupResp | null>(null);
  const [showRoutingConfig, setShowRoutingConfig] = useState(false);

  // 查询分组列表
  const { data, isLoading, isFetching, refetch } = useQuery({
    queryKey: queryKeys.groupsOverview(page, pageSize),
    queryFn: () =>
      groupsApi.overview({
        page,
        page_size: pageSize,
      }),
    placeholderData: keepPreviousData,
  });

  // 创建分组
  const createMutation = useCrudMutation<unknown, CreateGroupReq>({
    mutationFn: (data) => groupsApi.create(data),
    successMessage: t('groups.create_success'),
    queryKey: queryKeys.groups(),
    onSuccess: () => setShowCreateModal(false),
  });

  // 更新分组
  const updateMutation = useCrudMutation<unknown, { id: number; data: UpdateGroupReq }>({
    mutationFn: ({ id, data }) => groupsApi.update(id, data),
    successMessage: t('groups.update_success'),
    queryKey: queryKeys.groups(),
    onSuccess: () => setEditingGroup(null),
  });

  // 删除分组
  const deleteMutation = useCrudMutation<unknown, number>({
    mutationFn: (id) => groupsApi.delete(id),
    successMessage: t('groups.delete_success'),
    queryKey: queryKeys.groups(),
    onSuccess: () => {
      setDeletingGroup(null);
      if ((data?.list?.length ?? 0) === 1 && page > 1) {
        setPage(page - 1);
      }
    },
  });

  const rows = data?.list ?? [];
  const total = data?.total ?? 0;
  const totalPages = getTotalPages(total, pageSize);

  return (
    <TablePage
      className="ag-toolbar-standard-page"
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
          <Button className="ag-page-toolbar-button" variant="secondary" onPress={() => setShowRoutingConfig(true)}>全局路由配置</Button>
          <Button className="ag-page-toolbar-button" variant="primary" onPress={() => setShowCreateModal(true)}>
            <Plus className="w-4 h-4" />
            {t('groups.create')}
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

      {/* 表格 */}
      <CommonTable
        ariaLabel={t('groups.title', 'Groups')}
        className="ag-groups-table"
        contentClassName="ag-groups-table-content"
        minWidth={1128}
      >
            <CommonTable.Header>
              <CommonTable.Column id="name" style={{ width: 184 }}>{t('common.name')}</CommonTable.Column>
              <CommonTable.Column id="global_routing" style={{ width: 168 }}>{t('groups.global_routing')}</CommonTable.Column>
              <CommonTable.Column id="subscription_type" style={{ width: 84 }}>{t('groups.subscription_type')}</CommonTable.Column>
              <CommonTable.Column id="rate_multiplier" style={{ width: 72 }}>
                {t('groups.rate_multiplier')}
              </CommonTable.Column>
              <CommonTable.Column id="is_exclusive" style={{ width: 72 }}>
                {t('groups.group_type')}
              </CommonTable.Column>
              <CommonTable.Column id="account_stats" style={{ width: '10.25rem' }}>
                {t('groups.account_stats')}
              </CommonTable.Column>
              <CommonTable.Column id="usage" style={{ width: '10.25rem' }}>
                {t('groups.usage')}
              </CommonTable.Column>
              <CommonTable.Column id="capacity" style={{ width: 100 }}>
                {t('groups.capacity')}
              </CommonTable.Column>
              <CommonTable.Column id="priority" style={{ width: 64 }}>
                {t('groups.priority')}
              </CommonTable.Column>
              <CommonTable.Column id="actions" style={{ width: 124 }}>
                {t('common.actions')}
              </CommonTable.Column>
            </CommonTable.Header>
            <CommonTable.Body>
              {isLoading ? (
                <TableLoadingRow colSpan={10} />
              ) : rows.length === 0 ? (
                <CommonTable.Row id="empty">
                  <CommonTable.Cell colSpan={10}>
                    <EmptyState>
                      <div className="text-sm text-text-tertiary">{t('common.no_data')}</div>
                    </EmptyState>
                  </CommonTable.Cell>
                </CommonTable.Row>
              ) : (
                rows.map((row) => (
                    <CommonTable.Row id={String(row.id)} key={row.id}>
                    <CommonTable.Cell>
                      <span className="inline-flex max-w-full items-center gap-1.5" title={`#${row.id} ${row.name}`}>
                        <span className="shrink-0 font-mono text-xs text-text-tertiary">#{row.id}</span>
                        <span className="truncate font-medium text-text">
                          {row.name}
                        </span>
                      </span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <GroupRoutingCell bundleId={row.routing_bundle_id} title={row.routing_bundle_title} />
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <NativeTag tone={row.subscription_type === 'subscription' ? 'accent' : 'default'}>
                        {row.subscription_type === 'subscription' ? t('groups.type_subscription') : t('groups.type_standard')}
                      </NativeTag>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <div className="min-w-0">
                        <span className={`font-mono tabular-nums ${row.rate_multiplier !== 1 ? 'font-medium text-accent' : 'text-text-secondary'}`}>
                          {row.rate_multiplier}x
                        </span>
                      </div>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      {row.is_exclusive ? (
                        <NativeTag tone="warning">{t('groups.type_exclusive')}</NativeTag>
                      ) : (
                        <NativeTag tone="default">{t('groups.type_public')}</NativeTag>
                      )}
                    </CommonTable.Cell>
                    <CommonTable.Cell className="ag-groups-metric-cell">
                      <MetricChips
                        className="ag-metric-chips--stack ag-metric-chips--markup ag-metric-chips--account-stats ag-metric-chips--compact-y"
                        items={[
                          {
                            color: 'default' as const,
                            label: `${t('groups.account_available')}/${t('groups.account_total')}`,
                            value: `${row.account_active}/${row.account_total}`,
                          },
                          {
                            color: row.account_error > 0 ? 'danger' as const : 'default' as const,
                            label: t('groups.account_error'),
                            value: `${row.account_error}/${row.account_disabled}`,
                          },
                        ]}
                      />
                    </CommonTable.Cell>
                    <CommonTable.Cell className="ag-groups-metric-cell">
                      <MetricChips
                        className="ag-metric-chips--stack ag-metric-chips--markup ag-metric-chips--compact-y"
                        items={[
                          {
                            amount: row.today_cost,
                            color: 'warning' as const,
                            dollarTone: 'warning',
                            label: t('groups.today_cost'),
                            mutedWhenZero: true,
                          },
                          {
                            amount: row.total_cost,
                            color: 'warning' as const,
                            dollarTone: 'warning',
                            label: t('groups.total_cost'),
                            mutedWhenZero: true,
                          },
                        ]}
                      />
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <div className="inline-flex min-w-[6.75rem] items-center justify-end whitespace-nowrap font-mono tabular-nums">
                        <span className={row.capacity_used > 0 ? 'font-medium text-accent' : 'text-text-secondary'}>
                          {row.capacity_used}
                        </span>
                        <span className="mx-0.5 text-text-tertiary">/</span>
                        <span className="text-text-secondary">{row.capacity_total}</span>
                      </div>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <span className="inline-flex items-center font-mono tabular-nums text-text-secondary">
                        {row.priority}
                      </span>
                    </CommonTable.Cell>
                    <CommonTable.Cell>
                      <div className="ag-table-row-actions flex items-center justify-center gap-1">
                        <TableRowActionButton
                          ariaLabel={t('common.edit')}
                          size="text"
                          title={t('common.edit')}
                          onClick={() => setEditingGroup(row)}
                        >
                          {t('common.edit_short', '编辑')}
                        </TableRowActionButton>
                        <TableRowActionButton
                          ariaLabel={t('groups.rate_override_manage')}
                          size="text"
                          title={t('groups.rate_override_manage')}
                          onClick={() => setRateOverrideGroup(row)}
                        >
                          {t('groups.rate_override_short', '倍率')}
                        </TableRowActionButton>
                        <TableRowMoreMenu
                          ariaLabel={t('common.more')}
                          menuLabel={t('common.actions')}
                          items={[
                            {
                              key: 'delete',
                              label: t('common.delete'),
                              onSelect: () => setDeletingGroup(row),
                              tone: 'danger',
                            },
                          ]}
                        />
                      </div>
                    </CommonTable.Cell>
                    </CommonTable.Row>
                ))
              )}
            </CommonTable.Body>
      </CommonTable>

      {/* 创建弹窗 */}
      <GroupFormModal
        open={showCreateModal}
        title={t('groups.create')}
        onClose={() => setShowCreateModal(false)}
        onSubmit={(data) => createMutation.mutate(data as CreateGroupReq)}
        loading={createMutation.isPending}
      />

      {/* 编辑弹窗 */}
      {editingGroup && (
        <GroupFormModal
          open
          title={t('groups.edit')}
          group={editingGroup}
          onClose={() => setEditingGroup(null)}
          onSubmit={(data) =>
            updateMutation.mutate({ id: editingGroup.id, data })
          }
          loading={updateMutation.isPending}
        />
      )}

      {/* 分组专属倍率管理 */}
      {rateOverrideGroup && (
        <GroupRateOverridesModal
          open
          group={rateOverrideGroup}
          onClose={() => setRateOverrideGroup(null)}
        />
      )}
      {/* 删除确认 */}
      <AlertDialog
        isOpen={!!deletingGroup}
        onOpenChange={(open) => {
          if (!open) setDeletingGroup(null);
        }}
      >
        <DialogTriggerShim />
        <AlertDialog.Backdrop>
          <AlertDialog.Container placement="center" size="sm">
            <AlertDialog.Dialog className="ag-elevation-modal">
              <AlertDialog.Header>
                <AlertDialog.Icon status="danger" />
                <AlertDialog.Heading>{t('groups.delete_title')}</AlertDialog.Heading>
              </AlertDialog.Header>
              <AlertDialog.Body>{t('groups.delete_confirm', { name: deletingGroup?.name })}</AlertDialog.Body>
              <AlertDialog.Footer>
                <Button variant="secondary" onPress={() => setDeletingGroup(null)}>
                  {t('common.cancel')}
                </Button>
                <Button
                  aria-busy={deleteMutation.isPending}
                  isDisabled={deleteMutation.isPending}
                  variant="danger"
                  onPress={() => deletingGroup && deleteMutation.mutate(deletingGroup.id)}
                >
                  {deleteMutation.isPending ? <Spinner size="sm" /> : null}
                  {t('common.confirm')}
                </Button>
              </AlertDialog.Footer>
            </AlertDialog.Dialog>
          </AlertDialog.Container>
        </AlertDialog.Backdrop>
      </AlertDialog>
      {showRoutingConfig && (
        <RoutingConfigEditor onClose={() => {
          setShowRoutingConfig(false);
          void queryClient.invalidateQueries({ queryKey: queryKeys.groupsOverview() });
        }} />
      )}
    </TablePage>
  );
}
