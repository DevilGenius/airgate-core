import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import {
  Button,
  Form,
  Input,
  Label,
  TextArea,
  TextField as HeroTextField,
  useOverlayState,
} from '@heroui/react';
import { Gauge, Hash, Layers } from 'lucide-react';
import { accountsApi } from '../../../shared/api/accounts';
import { groupsApi } from '../../../shared/api/groups';
import { proxiesApi } from '../../../shared/api/proxies';
import { usePlatforms } from '../../../shared/hooks/usePlatforms';
import { queryKeys } from '../../../shared/queryKeys';
import { FETCH_ALL_PARAMS } from '../../../shared/constants';
import {
  usePluginAccountForm,
  createPluginOAuthBridge,
  detectCredentialAccountType,
  getSchemaSelectedAccountType,
  getSchemaVisibleFields,
  filterCredentialsForAccountType,
  syncAccountIdentity,
} from './accountUtils';
import { SchemaCredentialsForm } from './CredentialForm';
import { CommonModal } from '../../../shared/components/CommonModal';
import { NativeCheckbox } from '../../../shared/components/NativeCheckbox';
import { AccountPlanTypeInput } from './AccountPlanTypeInput';
import { ProxyBindingFields, resolveProxyBinding } from './ProxyBindingFields';
import {
  MAX_RATE_MULTIPLIER,
  MIN_POSITIVE_RATE_MULTIPLIER,
  RATE_MULTIPLIER_STEP,
  isEmptyRateMultiplierInput,
  isValidRateMultiplierValue,
  parseRateMultiplier,
} from '../../../shared/utils/rateMultiplier';
import type { AccountResp, ModelPolicy, UpdateAccountReq } from '../../../shared/types';
import {
  MAX_SCHEDULING_WEIGHT,
  parseSchedulingWeightInput,
  ACCOUNT_PRIORITY_MAX,
  ACCOUNT_PRIORITY_MIN,
  commitAccountPriorityInput,
  DEFAULT_ACCOUNT_MAX_CONCURRENCY,
  DEFAULT_ACCOUNT_PRIORITY,
  DEFAULT_MODEL_DOWNGRADE_THRESHOLD,
  getAccountMessageLockEnabled,
  isValidModelDowngradeThresholdInput,
  isAccountPriorityDraft,
  parseModelDowngradeThresholdInput,
  parseAccountPriorityInput,
  setAccountMessageLockEnabled,
} from './accountDefaults';

export function EditAccountModal({
  open,
  account,
  onClose,
  onSubmit,
  loading,
}: {
  open: boolean;
  account: AccountResp;
  onClose: () => void;
  onSubmit: (data: UpdateAccountReq) => void;
  loading: boolean;
}) {
  const { t } = useTranslation();
  const { platformName: pName } = usePlatforms();
  const initialAccountType = account.type || detectCredentialAccountType(account.credentials);
  const [planType, setPlanType] = useState(account.credentials.plan_type ?? '');
  const [accountType, setAccountType] = useState(initialAccountType);
  const [form, setForm] = useState<UpdateAccountReq>({
    name: account.name,
    email: account.email,
    type: initialAccountType || undefined,
    priority: account.priority,
    max_concurrency: account.max_concurrency,
    rate_multiplier: account.rate_multiplier,
    model_downgrade_threshold: account.model_downgrade_threshold ?? DEFAULT_MODEL_DOWNGRADE_THRESHOLD,
    upstream_is_pool: account.upstream_is_pool,
    proxy_id: account.proxy_id,
    extra: account.extra ?? {},
  });
  const origCredentials = useRef(account.credentials);
  const [credentials, setCredentials] = useState<Record<string, string>>(account.credentials);
  const [groupIds, setGroupIds] = useState<number[]>(account.group_ids ?? []);
  const [proxySlotInput, setProxySlotInput] = useState(
    account.proxy_slot == null ? '' : String(account.proxy_slot),
  );
  const [priorityInput, setPriorityInput] = useState(String(account.priority ?? DEFAULT_ACCOUNT_PRIORITY));
  const [rateMultiplierInput, setRateMultiplierInput] = useState(String(account.rate_multiplier ?? 1));
  const [schedulingWeightInput, setSchedulingWeightInput] = useState(String(account.scheduling_weight));
  const schedulingWeightValue = parseSchedulingWeightInput(schedulingWeightInput);
  const schedulingWeightValid = schedulingWeightValue != null;
  const [modelDowngradeThresholdInput, setModelDowngradeThresholdInput] = useState(
    String(account.model_downgrade_threshold ?? DEFAULT_MODEL_DOWNGRADE_THRESHOLD),
  );
  const [modelAllowlistInput, setModelAllowlistInput] = useState(() =>
    modelPatternsToInput(account.model_policy?.allow),
  );
  const [modelDenylistInput, setModelDenylistInput] = useState(() =>
    modelPatternsToInput(account.model_policy?.deny),
  );

  const { data: schema } = useQuery({
    queryKey: queryKeys.credentialsSchema(account.platform),
    queryFn: () => accountsApi.credentialsSchema(account.platform),
  });

  const { data: groupsData } = useQuery({
    queryKey: queryKeys.groupsAll(),
    queryFn: () => groupsApi.list(FETCH_ALL_PARAMS),
  });

  const { data: proxiesData } = useQuery({
    queryKey: queryKeys.proxiesAll(),
    queryFn: () => proxiesApi.list(FETCH_ALL_PARAMS),
  });

  const { Form: PluginAccountForm, pluginId, loaded: pluginFormLoaded } = usePluginAccountForm(account.platform, 'edit');
  const pluginOAuth = createPluginOAuthBridge(pluginId);
  const passwordFieldsCleared = useRef(false);

  useEffect(() => {
    // 插件有自定义表单时，由插件自己控制脱敏展示，不清空 password 字段；
    // 插件表单异步加载，需等探测结束再判断，避免加载完成前误清空已有凭证值。
    if (!pluginFormLoaded || PluginAccountForm || !schema || passwordFieldsCleared.current) return;
    const passwordKeys = getSchemaVisibleFields(schema, accountType)
      .filter((field) => field.type === 'password')
      .map((field) => field.key);
    if (passwordKeys.length === 0) return;

    passwordFieldsCleared.current = true;
    setCredentials((prev) => {
      const next = { ...prev };
      for (const key of passwordKeys) next[key] = '';
      return next;
    });
  }, [schema, accountType, PluginAccountForm, pluginFormLoaded]);

  useEffect(() => {
    const selectedType = getSchemaSelectedAccountType(schema, accountType);
    if (!selectedType || selectedType.key === accountType) return;
    setAccountType(selectedType.key);
    setForm((prev) => ({ ...prev, type: selectedType.key || undefined }));
  }, [schema, accountType]);

  const handleAccountTypeChange = (type: string) => {
    setAccountType(type);
    setForm((prev) => ({ ...prev, type: type || undefined }));
  };

  const handleCredentialsChange = (next: Record<string, string>) => {
    setCredentials(next);
  };

  const handleSchemaAccountTypeChange = (type: string) => {
    const selectedType = getSchemaSelectedAccountType(schema, type);
    handleAccountTypeChange(type);
    setCredentials((prev) => filterCredentialsForAccountType(prev, selectedType));
  };

  const proxies = proxiesData?.list ?? [];
  const proxyBinding = resolveProxyBinding(proxies, form.proxy_id, proxySlotInput);
  const proxySlotInputValid = proxyBinding.valid;

  const handleSubmit = () => {
    const priority = commitAccountPriorityInput(priorityInput, form.priority ?? DEFAULT_ACCOUNT_PRIORITY);
    const rateMultiplierValue = parseRateMultiplier(rateMultiplierInput);
    const rateMultiplierEmpty = isEmptyRateMultiplierInput(rateMultiplierInput);
    if (!rateMultiplierEmpty && !isValidRateMultiplierValue(rateMultiplierValue)) return;
    if (!modelDowngradeThresholdValid || !schedulingWeightValid) return;
    if (!proxySlotInputValid) return;
    const rateMultiplier = rateMultiplierEmpty ? null : rateMultiplierValue;
    const merged = { ...credentials };
    const passwordKeys = new Set(
      getSchemaVisibleFields(schema, accountType)
        .filter((field) => field.type === 'password')
        .map((field) => field.key),
    );

    for (const [key, value] of Object.entries(origCredentials.current)) {
      if (passwordKeys.has(key) && merged[key] === '' && value) merged[key] = value;
    }

    const identity = syncAccountIdentity(merged, form.email);

    const proxyAssignmentPatch: Pick<UpdateAccountReq, 'proxy_assignment' | 'proxy_slot'> = {};
    if (proxyBinding.assignment) {
      proxyAssignmentPatch.proxy_assignment = proxyBinding.assignment;
      proxyAssignmentPatch.proxy_slot = proxyBinding.slot;
    }

    onSubmit({
      ...form,
      ...proxyAssignmentPatch,
      email: identity.email,
      ...(planType !== (account.credentials.plan_type ?? '') ? { plan_type: planType.trim() } : {}),
      priority,
      rate_multiplier: rateMultiplier,
      model_downgrade_threshold: modelDowngradeThresholdValue,
      scheduling_weight: schedulingWeightValue!,
      type: accountType || undefined,
      credentials: identity.credentials,
      model_policy: buildModelPolicy(modelAllowlistInput, modelDenylistInput),
      extra: form.extra,
      group_ids: groupIds,
    });
  };
  const handlePriorityChange = (value: string) => {
    if (!isAccountPriorityDraft(value)) return;
    setPriorityInput(value);
    const priority = parseAccountPriorityInput(value);
    if (priority != null) {
      setForm((prev) => ({ ...prev, priority }));
    }
  };
  const commitPriorityChange = () => {
    const priority = commitAccountPriorityInput(priorityInput, form.priority ?? DEFAULT_ACCOUNT_PRIORITY);
    setPriorityInput(String(priority));
    setForm((prev) => ({ ...prev, priority }));
  };

  const handleProxySelectionChange = (nextProxyID: number | null, nextProxy: typeof proxyBinding.proxy) => {
    setForm((previous) => ({ ...previous, proxy_id: nextProxyID }));
    if (nextProxy?.mode !== 'group') {
      setProxySlotInput('');
      return;
    }
    if (nextProxyID === account.proxy_id && account.proxy_slot != null) {
      setProxySlotInput(String(account.proxy_slot));
      return;
    }
    setProxySlotInput('random');
  };
  const rateMultiplierValid =
    isEmptyRateMultiplierInput(rateMultiplierInput) ||
    isValidRateMultiplierValue(parseRateMultiplier(rateMultiplierInput));
  const modelDowngradeThresholdValue = parseModelDowngradeThresholdInput(modelDowngradeThresholdInput);
  const modelDowngradeThresholdValid = isValidModelDowngradeThresholdInput(modelDowngradeThresholdInput);
  const availableGroups = (groupsData?.list ?? []).filter(
    (group) => group.platform === account.platform,
  );

  const toggleGroup = (id: number) => {
    if (groupIds.includes(id)) {
      setGroupIds((prev) => prev.filter((groupId) => groupId !== id));
      return;
    }
    setGroupIds((prev) => [...prev, id]);
  };

  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (!nextOpen) onClose();
    },
  });

  return (
    <CommonModal
      className="ag-account-page-modal ag-create-account-modal ag-edit-account-modal"
      footer={(
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" onPress={onClose}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            onPress={handleSubmit}
            isDisabled={loading || !form.name || !rateMultiplierValid || !modelDowngradeThresholdValid || !schedulingWeightValid || !proxySlotInputValid}
            aria-busy={loading}
          >
            {t('common.save')}
          </Button>
        </div>
      )}
      icon={<Layers className="size-5" />}
      size="lg"
      state={modalState}
      title={t('accounts.edit')}
    >
              <Form
                className="ag-form-scroll-safe ag-create-account-form"
                onSubmit={(event) => event.preventDefault()}
              >
                <section className="space-y-4">
                  <div className="grid gap-4 md:grid-cols-2">
                    <HeroTextField fullWidth isDisabled>
                      <Label>{t('accounts.platform')}</Label>
                      <Input name="platform" value={pName(account.platform)} disabled />
                    </HeroTextField>

                    <HeroTextField fullWidth isRequired>
                      <Label>{t('common.name')}</Label>
                      <div className="relative">
                        <Layers className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
                        <Input
                          className="pl-9"
                          name="name"
                          autoComplete="off"
                          value={form.name ?? ''}
                          onChange={(event) => setForm({ ...form, name: event.target.value })}
                          required
                        />
                      </div>
                    </HeroTextField>

                  </div>
                </section>

                {PluginAccountForm ? (
                  <section className="ag-plugin-scope border-t border-border pt-4">
                    <PluginAccountForm
                      credentials={credentials}
                      onChange={handleCredentialsChange}
                      mode="edit"
                      accountType={accountType}
                      onAccountTypeChange={handleAccountTypeChange}
                      oauth={pluginOAuth}
                    />
                  </section>
                ) : schema && getSchemaVisibleFields(schema, accountType).length > 0 ? (
                  <SchemaCredentialsForm
                    schema={schema}
                    accountType={accountType}
                    onAccountTypeChange={handleSchemaAccountTypeChange}
                    credentials={credentials}
                    onCredentialsChange={handleCredentialsChange}
                    mode="edit"
                  />
                ) : null}

                <section className="ag-create-account-advanced space-y-4">
                  <div className="grid gap-4 md:grid-cols-2">
                    <HeroTextField fullWidth>
                      <Label>{t('accounts.priority_hint')}</Label>
                      <div className="relative">
                        <Hash className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
                        <Input
                          className="pl-9"
                          type="text"
                          inputMode="numeric"
                          pattern="-?[0-9]*"
                          min={ACCOUNT_PRIORITY_MIN}
                          max={ACCOUNT_PRIORITY_MAX}
                          step={1}
                          value={priorityInput}
                          onBlur={commitPriorityChange}
                          onChange={(event) => handlePriorityChange(event.target.value)}
                        />
                      </div>
                    </HeroTextField>

                    <HeroTextField fullWidth isInvalid={!schedulingWeightValid}>
                      <Label>{t('accounts.scheduling_weight')}</Label>
                      <Input aria-label={t('accounts.scheduling_weight')} type="number" min={0} max={MAX_SCHEDULING_WEIGHT} step={1}
                        value={schedulingWeightInput} onChange={(event) => setSchedulingWeightInput(event.target.value)} />
                      {!schedulingWeightValid && <p className="mt-1 text-[11px] leading-4 text-danger">{t('accounts.scheduling_weight_invalid')}</p>}
                    </HeroTextField>

                    <HeroTextField fullWidth>
                      <Label>{t('accounts.concurrency')}</Label>
                      <div className="relative">
                        <Gauge className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
                        <Input
                          className="pl-9"
                          type="number"
                          value={String(form.max_concurrency ?? DEFAULT_ACCOUNT_MAX_CONCURRENCY)}
                          onChange={(event) =>
                            setForm({ ...form, max_concurrency: Number(event.target.value) })
                          }
                        />
                      </div>
                    </HeroTextField>

                    <HeroTextField fullWidth isInvalid={!modelDowngradeThresholdValid}>
                      <Label>{t('accounts.model_downgrade_threshold')}</Label>
                      <Input
                        type="number"
                        min={0}
                        max={1}
                        step={0.01}
                        value={modelDowngradeThresholdInput}
                        onChange={(event) => setModelDowngradeThresholdInput(event.target.value)}
                      />
                      {!modelDowngradeThresholdValid && (
                        <p className="mt-1 text-[11px] leading-4 text-danger">
                          {t('accounts.model_downgrade_threshold_invalid')}
                        </p>
                      )}
                    </HeroTextField>

                    <AccountPlanTypeInput
                      showLabel
                      label={t('accounts.plan_type')}
                      value={planType}
                      onChange={setPlanType}
                    />

                    <HeroTextField fullWidth>
                      <Label>{t('accounts.rate_multiplier')}</Label>
                      <Input
                        type="number"
                        min={MIN_POSITIVE_RATE_MULTIPLIER}
                        max={MAX_RATE_MULTIPLIER}
                        step={RATE_MULTIPLIER_STEP}
                        value={rateMultiplierInput}
                        onChange={(event) => setRateMultiplierInput(event.target.value)}
                      />
                    </HeroTextField>
                  </div>

                  <div className="ag-edit-account-routing-row">
                    <ProxyBindingFields
                      emptyLabel={t('accounts.no_proxy')}
                      onProxyChange={handleProxySelectionChange}
                      onSlotChange={setProxySlotInput}
                      proxies={proxies}
                      proxyId={form.proxy_id}
                      slotInput={proxySlotInput}
                    />

                  </div>

                  <div className="flex flex-wrap items-center gap-4 pb-2">
                    <NativeCheckbox isSelected={form.extra?.routing_verified === true} onChange={checked=>setForm({...form,extra:{...form.extra,routing_verified:checked}})}>已核验原模型及推理权限（路由）</NativeCheckbox>
                    <NativeCheckbox
                      isSelected={form.extra?.plan_type_locked === true}
                      onChange={(checked) => setForm({ ...form, extra: { ...form.extra, plan_type_locked: checked } })}
                    >
                      {t('accounts.plan_type_locked')}
                    </NativeCheckbox>
                    <NativeCheckbox
                      isSelected={form.upstream_is_pool ?? false}
                      onChange={(checked) => setForm({ ...form, upstream_is_pool: checked })}
                    >
                      {t('accounts.upstream_is_pool', '池模式')}
                    </NativeCheckbox>
                    <NativeCheckbox
                      isSelected={getAccountMessageLockEnabled(form.extra)}
                      onChange={(checked) =>
                        setForm({ ...form, extra: setAccountMessageLockEnabled(form.extra, checked) })
                      }
                    >
                      {t('accounts.message_lock')}
                    </NativeCheckbox>
                  </div>

                  {availableGroups.length > 0 && (
                    <div className="ag-create-account-groups">
                      <Label>{t('accounts.groups')}</Label>
                      <div className="ag-create-account-group-list">
                        {availableGroups.map((group) => {
                          const selected = groupIds.includes(group.id);
                          return (
                            <div
                              key={group.id}
                              className="ag-create-account-group-item"
                              data-checked={selected ? 'true' : undefined}
                            >
                              <NativeCheckbox
                                className="ag-create-account-group-check"
                                isSelected={selected}
                                onChange={() => toggleGroup(group.id)}
                              >
                                <span className="min-w-0">
                                  <span className="block truncate">{group.name}</span>
                                  <span className="block truncate text-[10px] text-text-tertiary">
                                    {pName(group.platform)}
                                  </span>
                                </span>
                              </NativeCheckbox>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  )}

                  <div className="space-y-2">
                    <div>
                      <p className="text-sm font-medium text-text">
                        {t('accounts.model_policy')}
                      </p>
                      <p className="text-[11px] text-text-tertiary">
                        {t('accounts.model_policy_hint')}
                      </p>
                    </div>
                    <div className="grid gap-3 sm:grid-cols-2">
                      <HeroTextField fullWidth>
                        <Label className="text-xs font-medium text-text-secondary">
                          {t('accounts.model_allowlist')}
                        </Label>
                        <TextArea
                          aria-label={t('accounts.model_allowlist')}
                          rows={3}
                          value={modelAllowlistInput}
                          onChange={(event) => setModelAllowlistInput(event.target.value)}
                          placeholder={t('accounts.model_policy_placeholder')}
                        />
                      </HeroTextField>
                      <HeroTextField fullWidth>
                        <Label className="text-xs font-medium text-text-secondary">
                          {t('accounts.model_denylist')}
                        </Label>
                        <TextArea
                          aria-label={t('accounts.model_denylist')}
                          rows={3}
                          value={modelDenylistInput}
                          onChange={(event) => setModelDenylistInput(event.target.value)}
                          placeholder={t('accounts.model_policy_placeholder')}
                        />
                      </HeroTextField>
                    </div>
                  </div>
                </section>
              </Form>
    </CommonModal>
  );
}

function modelPatternsToInput(patterns?: string[]) {
  return (patterns ?? []).join('\n');
}

function inputToModelPatterns(value: string): string[] | undefined {
  const patterns = value
    .split(/\r?\n|,/)
    .map((item) => item.trim())
    .filter(Boolean);
  return patterns.length > 0 ? patterns : undefined;
}

function buildModelPolicy(allowInput: string, denyInput: string): ModelPolicy {
  const allow = inputToModelPatterns(allowInput);
  const deny = inputToModelPatterns(denyInput);
  return {
    ...(allow ? { allow } : {}),
    ...(deny ? { deny } : {}),
  };
}
