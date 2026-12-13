import { useState, type ReactNode } from 'react';
import styles from './BulkEditAccountModal.module.css';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import {
  Button,
  Form,
  Input,
  TextField as HeroTextField,
  useOverlayState,
} from '@heroui/react';
import { Gauge } from 'lucide-react';
import { validPool } from '../../../shared/utils/credentialPool';
import { groupsApi } from '../../../shared/api/groups';
import { proxiesApi } from '../../../shared/api/proxies';
import { queryKeys } from '../../../shared/queryKeys';
import { FETCH_ALL_PARAMS } from '../../../shared/constants';
import { CommonModal } from '../../../shared/components/CommonModal';
import { NativeCheckbox } from '../../../shared/components/NativeCheckbox';
import { NativeSwitch } from '../../../shared/components/NativeSwitch';
import { ProxyBindingFields, resolveProxyBinding } from './ProxyBindingFields';
import { priorityOperation, type BulkEditPatch, type PriorityDraft, type PriorityScope } from './bulkEditSupport';
import {
  ACCOUNT_PRIORITY_MIN,
  ACCOUNT_PRIORITY_MAX,
  DEFAULT_ACCOUNT_MAX_CONCURRENCY,
  DEFAULT_MODEL_DOWNGRADE_THRESHOLD,
  isEmptyModelDowngradeThresholdInput,
  isValidModelDowngradeThresholdInput,
  parseModelDowngradeThresholdInput,
  setAccountMessageLockEnabled,
} from './accountDefaults';

/**
 * 批量编辑弹窗：每个字段前有「启用」开关，只有启用的字段会进入 patch。
 * 分组为整体替换模式：启用后会用当前勾选列表覆盖账号已有分组。
 */
export function BulkEditAccountModal({
  open,
  count,
  initialGroupIds,
  priorityScope,
  initialMaxConcurrency,
  initialPoolMode,
  initialMessageLockEnabled,
  initialDispatchEnabled,
  initialModelDowngradeThreshold,
  onClose,
  onSubmit,
  loading,
}: {
  open: boolean;
  count: number;
  initialGroupIds?: number[];
  priorityScope?: PriorityScope;
  initialMaxConcurrency?: number;
  initialPoolMode?: boolean;
  initialMessageLockEnabled?: boolean;
  initialDispatchEnabled?: boolean;
  initialModelDowngradeThreshold?: number;
  onClose: () => void;
  onSubmit: (data: BulkEditPatch) => void;
  loading: boolean;
}) {
  const { t } = useTranslation();

  // 每个字段独立的「启用」开关
  const [enableSchedulingOptions, setEnableSchedulingOptions] = useState(false);
  const [enableDispatchState, setEnableDispatchState] = useState(false);
  const [enableConcurrency, setEnableConcurrency] = useState(false);
  const [enablePoolMode, setEnablePoolMode] = useState(false);
  const [poolMode, setPoolMode] = useState(initialPoolMode ?? false);
  const [enableModelDowngradeThreshold, setEnableModelDowngradeThreshold] = useState(false);
  const [priority, setPriority] = useState<PriorityDraft>(() => ({
    mode: null,
    priority: String(priorityScope && priorityScope.min === priorityScope.max ? priorityScope.min : 1000),
    offset: '', initial: '1000', step: '-1', groupSize: '5',
  }));
  const [enableGroupPool, setEnableGroupPool] = useState(false);
  const [groupPool, setGroupPool] = useState(priorityScope?.pool ?? '');
  const [enableGroups, setEnableGroups] = useState(false);
  const [enableProxy, setEnableProxy] = useState(false);
  const [enableMessageLock, setEnableMessageLock] = useState(false);

  // 字段值
  const [status, setStatus] = useState<'active' | 'disabled'>(initialDispatchEnabled === false ? 'disabled' : 'active');
  const [maxConcurrency, setMaxConcurrency] = useState(() => initialMaxConcurrency ?? DEFAULT_ACCOUNT_MAX_CONCURRENCY);
  const [modelDowngradeThreshold, setModelDowngradeThreshold] = useState(
    () => String(initialModelDowngradeThreshold ?? DEFAULT_MODEL_DOWNGRADE_THRESHOLD),
  );
  const [groupIds, setGroupIds] = useState<number[]>(() => [...(initialGroupIds ?? [])]);
  const [proxyId, setProxyId] = useState<number | null>(null);
  const [proxySlotInput, setProxySlotInput] = useState('random');
  const [messageLockEnabled, setMessageLockEnabled] = useState(initialMessageLockEnabled ?? false);

  const { data: groupsData } = useQuery({
    queryKey: queryKeys.groupsAll(),
    queryFn: () => groupsApi.list(FETCH_ALL_PARAMS),
  });

  const { data: proxiesData } = useQuery({
    queryKey: queryKeys.proxiesAll(),
    queryFn: () => proxiesApi.list(FETCH_ALL_PARAMS),
  });

  // The group checkbox only permits edits; it never changes account state itself.
  const hasSchedulingChanges = enableSchedulingOptions && (
    enableDispatchState || enablePoolMode || enableMessageLock
  );
  const operation = priorityScope && priorityOperation(priorityScope, priority, count);
  const priorityHint = priorityScope && priority.mode && {
    priority: t('accounts.group_priority_hint'),
    priority_offset: t('accounts.priority_offset_hint', {
      min: ACCOUNT_PRIORITY_MIN - priorityScope.min, max: ACCOUNT_PRIORITY_MAX - priorityScope.max,
    }),
    priority_sequence: t('accounts.priority_sequence_hint'),
  }[priority.mode];
  const removingTarget = priorityScope && enableGroups && !groupIds.includes(priorityScope.groupID);
  const editingMember = enableGroupPool || priority.mode !== null;
  const hasAnyField =
    editingMember ||
    hasSchedulingChanges ||
    enableConcurrency ||
    enableModelDowngradeThreshold ||
    enableGroups ||
    enableProxy;
  const modelDowngradeThresholdValue = parseModelDowngradeThresholdInput(modelDowngradeThreshold);
  const modelDowngradeThresholdEmpty = isEmptyModelDowngradeThresholdInput(modelDowngradeThreshold);
  const modelDowngradeThresholdValid = !enableModelDowngradeThreshold || isValidModelDowngradeThresholdInput(modelDowngradeThreshold);
  const proxies = proxiesData?.list ?? [];
  const proxyBinding = resolveProxyBinding(proxies, proxyId, proxySlotInput);
  const canSubmit = hasAnyField
    && (!editingMember || (!!priorityScope && !removingTarget))
    && (!enableGroupPool || validPool(groupPool.trim()))
    && (priority.mode === null || !!operation)
    && modelDowngradeThresholdValid
    && (!enableProxy || proxyBinding.valid);

  const handleSubmit = () => {
    if (!canSubmit) return;

    const patch: BulkEditPatch = {};
    if (priorityScope && editingMember) {
      patch.membership = {
        groupID: priorityScope.groupID,
        ...(operation && { operation }),
        ...(enableGroupPool && { pool: groupPool.trim() }),
      };
    }
    if (enableSchedulingOptions && enableDispatchState) patch.state = status;
    if (enableConcurrency) patch.max_concurrency = maxConcurrency;
    if (enableSchedulingOptions && enablePoolMode) patch.upstream_is_pool = poolMode;
    if (enableModelDowngradeThreshold) {
      patch.model_downgrade_threshold = modelDowngradeThresholdEmpty ? null : modelDowngradeThresholdValue;
    }
    if (enableGroups) patch.group_ids = groupIds;
    if (enableProxy) {
      patch.proxy_id = proxyId;
      if (proxyBinding.assignment) {
        patch.proxy_assignment = proxyBinding.assignment;
        patch.proxy_slot = proxyBinding.slot;
      }
    }
    if (enableSchedulingOptions && enableMessageLock) {
      patch.extra = setAccountMessageLockEnabled(undefined, messageLockEnabled);
    }
    onSubmit(patch);
  };
  const handleProxyChange = (nextProxyID: number | null, proxy: typeof proxyBinding.proxy) => {
    setProxyId(nextProxyID);
    setProxySlotInput(proxy?.mode === 'group' ? 'random' : '');
  };
  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (!nextOpen) onClose();
    },
  });
  const toggleGroup = (id: number) => {
    if (groupIds.includes(id)) {
      setGroupIds((prev) => prev.filter((groupId) => groupId !== id));
      return;
    }
    setGroupIds((prev) => [...prev, id]);
  };

  return (
    <CommonModal
      className={`ag-account-page-modal ${styles.modal}`}
      footer={(
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" onPress={onClose}>
            {t('common.cancel')}
          </Button>
          <Button variant="primary" onPress={handleSubmit} isDisabled={loading || !canSubmit} aria-busy={loading}>
            {t('common.save')}
          </Button>
        </div>
      )}
      size="lg"
      state={modalState}
      title={`${t('accounts.bulk_update_title')} (${count})`}
    >
      <Form className={styles.form} onSubmit={(event) => event.preventDefault()}>
        <p className={styles.hint}>{t('accounts.bulk_update_hint')}</p>
        <div className={styles.fields}>
          <FieldRow
            enabled={enableConcurrency}
            onToggle={setEnableConcurrency}
            label={t('accounts.concurrency')}
          >
            <HeroTextField fullWidth isDisabled={!enableConcurrency}>
              <div className="relative">
                <Gauge className="pointer-events-none absolute left-3 top-1/2 z-10 w-4 h-4 -translate-y-1/2 text-text-tertiary" />
                <Input
                  aria-label={t('accounts.concurrency')}
                  className="pl-9"
                  type="number"
                  value={String(maxConcurrency)}
                  disabled={!enableConcurrency}
                  onChange={(e) => setMaxConcurrency(Number(e.target.value))}
                />
              </div>
            </HeroTextField>
          </FieldRow>

          <FieldRow
            enabled={enableModelDowngradeThreshold}
            onToggle={setEnableModelDowngradeThreshold}
            label={t('accounts.model_downgrade_threshold')}
          >
            <HeroTextField fullWidth isDisabled={!enableModelDowngradeThreshold} isInvalid={enableModelDowngradeThreshold && !modelDowngradeThresholdValid}>
              <Input
                aria-label={t('accounts.model_downgrade_threshold')}
                type="number"
                min={0}
                max={1}
                step={0.01}
                value={modelDowngradeThreshold}
                disabled={!enableModelDowngradeThreshold}
                onChange={(event) => setModelDowngradeThreshold(event.target.value)}
              />
              {enableModelDowngradeThreshold && !modelDowngradeThresholdValid && (
                <p className="mt-1 text-[11px] leading-4 text-danger">
                  {t('accounts.model_downgrade_threshold_invalid')}
                </p>
              )}
            </HeroTextField>
          </FieldRow>

        </div>

        <div className={styles.field} data-enabled={editingMember || undefined}>
          <p className={styles.hint}>
            {priorityScope ? t('accounts.priority_target', {
              name: groupsData?.list.find((g) => g.id === priorityScope.groupID)?.name ?? `#${priorityScope.groupID}`,
            }) : t('accounts.priority_choose_group')}
          </p>
          <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm">
            <NativeCheckbox isDisabled={!priorityScope} isSelected={enableGroupPool} onChange={setEnableGroupPool}>
              {t('accounts.group_pool')}
            </NativeCheckbox>
            {(['priority', 'priority_offset', 'priority_sequence'] as const).map((mode) => (
              <NativeCheckbox key={mode} isDisabled={!priorityScope} isSelected={priority.mode === mode}
                onChange={(checked) => setPriority({ ...priority, mode: checked ? mode : null })}>
                {t(`accounts.${mode}`)}
              </NativeCheckbox>
            ))}
          </div>
          {enableGroupPool && <>
            <Input aria-label={t('accounts.group_pool')} placeholder="default" value={groupPool}
              onChange={(event) => setGroupPool(event.target.value)} aria-invalid={!validPool(groupPool.trim())} />
            <p className={validPool(groupPool.trim()) ? styles.hint : 'text-xs text-danger'}>{t('accounts.group_pool_hint')}</p>
          </>}
          {editingMember && removingTarget && <p className="text-xs text-danger">{t('accounts.priority_keep_group')}</p>}
          {priorityScope && priority.mode && <>
            <div className="flex flex-wrap gap-2">
              {priorityFields[priority.mode].map((key) => {
                const label = t(`accounts.${priorityLabels[key]}`);
                return (
                  <label className="min-w-24 flex-1 space-y-1 text-xs" key={key}>
                    {priority.mode === 'priority_sequence' && label}
                    <Input aria-label={label} type="number" step={1} value={priority[key]}
                      onChange={(event) => setPriority({ ...priority, [key]: event.target.value })} />
                  </label>
                );
              })}
            </div>
            <p className={operation ? styles.hint : 'text-xs text-danger'}>{priorityHint}</p>
          </>}
        </div>

        <FieldRow
          enabled={enableProxy}
          onToggle={setEnableProxy}
          label={t('accounts.proxy')}
        >
          <ProxyBindingFields
            showProxyLabel={false}
            disabled={!enableProxy}
            emptyLabel={t('accounts.no_proxy')}
            onProxyChange={handleProxyChange}
            onSlotChange={setProxySlotInput}
            proxies={proxies}
            proxyId={proxyId}
            slotInput={proxySlotInput}
          />
        </FieldRow>

        <div className={styles.switches}>
          <div className={styles.dispatch}>
            <NativeCheckbox
              ariaLabel={t('accounts.dispatch_toggle')}
              isSelected={enableSchedulingOptions}
              onChange={setEnableSchedulingOptions}
            >
              <span className={enableSchedulingOptions ? 'text-sm text-text' : 'text-sm text-text-tertiary'}>
                {t('accounts.dispatch_toggle')}
              </span>
            </NativeCheckbox>
          </div>
          <div className={styles.switchCell} data-edited={(enableSchedulingOptions && enableDispatchState) || undefined}>
            <NativeSwitch
              isDisabled={!enableSchedulingOptions}
              isSelected={status === 'active'}
              label={t('accounts.dispatch_enabled')}
              onChange={(on) => { setEnableDispatchState(true); setStatus(on ? 'active' : 'disabled'); }}
            />
          </div>
          <div className={styles.switchCell} data-edited={(enableSchedulingOptions && enablePoolMode) || undefined}>
            <NativeSwitch
              isDisabled={!enableSchedulingOptions}
              isSelected={poolMode}
              label={t('accounts.upstream_is_pool')}
              onChange={(on) => { setEnablePoolMode(true); setPoolMode(on); }}
            />
          </div>
          <div className={styles.switchCell} data-edited={(enableSchedulingOptions && enableMessageLock) || undefined}>
            <NativeSwitch
              isDisabled={!enableSchedulingOptions}
              isSelected={messageLockEnabled}
              label={t('accounts.message_lock')}
              onChange={(on) => { setEnableMessageLock(true); setMessageLockEnabled(on); }}
            />
          </div>
        </div>

        <FieldRow
          enabled={enableGroups}
          onToggle={setEnableGroups}
          label={t('accounts.groups')}
        >
          <div className={styles.groups}>
            {(groupsData?.list ?? []).map((group) => {
              const selected = groupIds.includes(group.id);
              return (
                <div
                  key={group.id}
                  className={styles.groupItem}
                  data-checked={selected ? 'true' : undefined}
                  data-disabled={!enableGroups ? 'true' : undefined}
                >
                  <NativeCheckbox
                    className={styles.groupCheck}
                    isDisabled={!enableGroups}
                    isSelected={selected}
                    onChange={() => toggleGroup(group.id)}
                  >
                    <span className="min-w-0">
                      <span className="block truncate">{group.name}</span>
                      <span className="block truncate text-[10px] text-text-tertiary">
                        #{group.id}
                      </span>
                    </span>
                  </NativeCheckbox>
                </div>
              );
            })}
          </div>
        </FieldRow>
      </Form>
    </CommonModal>
  );
}

const priorityFields = {
  priority: ['priority'],
  priority_offset: ['offset'],
  priority_sequence: ['initial', 'step', 'groupSize'],
} as const;

const priorityLabels = {
  priority: 'priority', offset: 'priority_offset', initial: 'priority_sequence_initial',
  step: 'priority_sequence_step', groupSize: 'priority_sequence_group_size',
} as const;

function FieldRow({
  enabled,
  onToggle,
  label,
  children,
  wide = false,
}: {
  enabled: boolean;
  onToggle: (on: boolean) => void;
  label: string;
  children: ReactNode;
  wide?: boolean;
}) {
  return (
    <div className={`${styles.field} ${wide ? styles.wide : ''}`} data-enabled={enabled || undefined}>
      <NativeCheckbox
        className={styles.fieldToggle}
        isSelected={enabled}
        onChange={onToggle}
      >
        <span className={enabled ? 'text-sm text-text' : 'text-sm text-text-tertiary'}>
          {label}
        </span>
      </NativeCheckbox>
      <div className={styles.fieldControl}>{children}</div>
    </div>
  );
}
