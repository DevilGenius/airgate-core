import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import {
  Button,
  Chip,
  Description,
  Input,
  Label,
  Modal,
  Spinner,
  TextField as HeroTextField,
  useOverlayState,
} from '@heroui/react';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { ArrowUpDown, Layers, X } from 'lucide-react';
import { groupOperations, groupTools, toolNames } from '../../../shared/toolPolicies';
import { groupsApi } from '../../../shared/api/groups';
import { queryKeys } from '../../../shared/queryKeys';
import { NativeCheckbox } from '../../../shared/components/NativeCheckbox';
import { NativeSwitch } from '../../../shared/components/NativeSwitch';
import { SimpleSelect } from '../../../shared/components/SimpleSelect';
import {
  MAX_RATE_MULTIPLIER,
  MIN_POSITIVE_RATE_MULTIPLIER,
  RATE_MULTIPLIER_STEP,
  isEmptyRateMultiplierInput,
  isValidRateMultiplierValue,
  parseRateMultiplier,
} from '../../../shared/utils/rateMultiplier';
import type { GroupOverviewResp, GroupResp, CreateGroupReq, UpdateGroupReq } from '../../../shared/types';

function parseQuotas(quotas?: Record<string, unknown>): { daily: string; weekly: string; monthly: string } {
  return {
    daily: quotas?.daily ? String(quotas.daily) : '',
    monthly: quotas?.monthly ? String(quotas.monthly) : '',
    weekly: quotas?.weekly ? String(quotas.weekly) : '',
  };
}

function buildQuotas(q: { daily: string; weekly: string; monthly: string }): Record<string, unknown> | undefined {
  const result: Record<string, number> = {};
  if (q.daily && Number(q.daily) > 0) result.daily = Number(q.daily);
  if (q.weekly && Number(q.weekly) > 0) result.weekly = Number(q.weekly);
  if (q.monthly && Number(q.monthly) > 0) result.monthly = Number(q.monthly);
  return Object.keys(result).length > 0 ? result : undefined;
}

function clonePluginSettings(
  settings?: Record<string, Record<string, string>>,
): Record<string, Record<string, string>> {
  const result: Record<string, Record<string, string>> = {};
  for (const [plugin, values] of Object.entries(settings ?? {})) {
    const entries = Object.entries(values).filter(([key]) =>
      !(plugin.toLowerCase() === 'openai' && key.toLowerCase() === 'basispoints') &&
      !/(^|[_.-])(price|billing|cost)([_.-]|$)/i.test(key),
    );
    if (entries.length) result[plugin] = Object.fromEntries(entries);
  }
  return result;
}

export function GroupFormModal({
  open,
  title,
  group,
  onClose,
  onSubmit,
  loading,
}: {
  open: boolean;
  title: string;
  group?: GroupResp;
  onClose: () => void;
  onSubmit: (data: CreateGroupReq | UpdateGroupReq) => void;
  loading: boolean;
}) {
  const { t } = useTranslation();
  const isEdit = !!group;

  const [form, setForm] = useState({
    is_exclusive: group?.is_exclusive ?? false,
    name: group?.name ?? '',
    note: group?.note ?? '',
    rate_multiplier: String(group?.rate_multiplier ?? 1),
    priority: group?.priority ?? 0,
    status_visible: group?.status_visible ?? true,
    subscription_type: group?.subscription_type ?? 'standard' as const,
  });
  const [quotas, setQuotas] = useState(parseQuotas(group?.quotas as Record<string, unknown> | undefined));
  const [claudeCodeOnly, setClaudeCodeOnly] = useState(group?.plugin_settings?.claude?.claude_code_only === 'true');
  const [imagesApi, setImagesApi] = useState(Boolean(group?.operation_policies?.['images.generate'] || group?.operation_policies?.['images.edit']));
  const [tools, setTools] = useState(() => groupTools(group?.operation_policies));
  const [copyFromGroupIds, setCopyFromGroupIds] = useState<number[]>([]);

  const { data: copySourceData } = useQuery({
    queryKey: queryKeys.groupsOverview('copy'),
    queryFn: () => groupsApi.overview({ page: 1, page_size: 100 }),
    enabled: !isEdit && open,
  });
  const copySourceGroups: GroupOverviewResp[] = copySourceData?.list ?? [];
  const copyFromGroupIdSet = new Set(copyFromGroupIds);
  const copySourceGroupById = new Map(copySourceGroups.map((group) => [group.id, group]));
  const copyAccountOptions = [
    {
      id: '',
      label: copySourceGroups.length === 0
        ? t('groups.copy_accounts_empty')
        : t('groups.copy_accounts_placeholder'),
    },
    ...copySourceGroups
      .filter((copyGroup) => !copyFromGroupIdSet.has(copyGroup.id))
      .map((copyGroup) => ({
        id: String(copyGroup.id),
        label: `${copyGroup.name} (${t('groups.copy_accounts_count', { count: copyGroup.account_total })})`,
      })),
  ];
  const subscriptionTypeOptions = [
    { id: 'standard', label: t('groups.type_standard') },
    { id: 'subscription', label: t('groups.type_subscription') },
  ];
  const selectedSubscriptionTypeLabel =
    subscriptionTypeOptions.find((item) => item.id === form.subscription_type)?.label ?? t('groups.type_standard');
  const rateMultiplierValue = parseRateMultiplier(form.rate_multiplier);
  const rateMultiplierEmpty = isEmptyRateMultiplierInput(form.rate_multiplier);
  const rateMultiplierValid = rateMultiplierEmpty || isValidRateMultiplierValue(rateMultiplierValue);

  const handleSubmit = () => {
    if (!form.name.trim()) return;
    if (!rateMultiplierEmpty && !isValidRateMultiplierValue(rateMultiplierValue)) return;
    const rateMultiplier = rateMultiplierEmpty ? null : rateMultiplierValue;

    const pluginSettings = clonePluginSettings(group?.plugin_settings);
    pluginSettings.claude = { ...pluginSettings.claude, claude_code_only: String(claudeCodeOnly) };

    onSubmit({
      ...form,
      rate_multiplier: rateMultiplier,
      operation_policies: groupOperations(imagesApi, tools),
      plugin_settings: pluginSettings,
      quotas: form.subscription_type === 'subscription' ? buildQuotas(quotas) : undefined,
      subscription_type: form.subscription_type as 'standard' | 'subscription',
      ...(!isEdit && copyFromGroupIds.length > 0
        ? { copy_accounts_from_group_ids: copyFromGroupIds }
        : {}),
    });
  };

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
          >
            <Modal.Header>
              <Modal.Heading>{title}</Modal.Heading>
              <Modal.CloseTrigger />
            </Modal.Header>
            <Modal.Body>
      <div className="space-y-4">
        <HeroTextField fullWidth isRequired>
          <Label>{t('common.name')}</Label>
          <div className="relative">
            <Layers className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
            <Input
              className="pl-9"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              required
            />
          </div>
        </HeroTextField>

        {!isEdit ? (
          <div>
            <p className="mb-1.5 text-xs font-medium text-text-secondary">
              {t('groups.copy_accounts_title')}
            </p>
            {copyFromGroupIds.length > 0 ? (
              <div className="mb-2 flex flex-wrap gap-1.5">
                {copyFromGroupIds.map((groupId) => {
                  const sourceGroup = copySourceGroupById.get(groupId);
                  return (
                    <Chip key={groupId} color="accent" size="sm" variant="soft">
                      {sourceGroup ? sourceGroup.name : `#${groupId}`}
                      <Button
                        isIconOnly
                        aria-label="remove"
                        size="sm"
                        variant="ghost"
                        onPress={() => setCopyFromGroupIds(copyFromGroupIds.filter((id) => id !== groupId))}
                      >
                        <X className="h-3 w-3" />
                      </Button>
                    </Chip>
                  );
                })}
              </div>
            ) : null}
            <SimpleSelect
              fullWidth
              ariaLabel={t('groups.copy_accounts_title')}
              items={copyAccountOptions.map((item) => ({ key: item.id, label: item.label }))}
              selectedKey=""
              selectedLabel={copyAccountOptions[0]?.label}
              onSelectionChange={(key) => {
                const value = Number(key);
                if (value && !copyFromGroupIds.includes(value)) {
                  setCopyFromGroupIds([...copyFromGroupIds, value]);
                }
              }}
            />
            <p className="mt-1 text-[11px] text-text-tertiary">{t('groups.copy_accounts_hint')}</p>
          </div>
        ) : null}

        <HeroTextField fullWidth>
          <Label>{t('groups.rate_multiplier')}</Label>
          <Input
            type="number"
            min={MIN_POSITIVE_RATE_MULTIPLIER}
            max={MAX_RATE_MULTIPLIER}
            step={RATE_MULTIPLIER_STEP}
            value={form.rate_multiplier}
            onChange={(e) => setForm({ ...form, rate_multiplier: e.target.value })}
          />
        </HeroTextField>

        <div className="grid grid-cols-2 gap-3">
          <NativeSwitch
            isSelected={form.is_exclusive}
            label={<span className="text-sm text-text">{t('groups.exclusive_hint')}</span>}
            onChange={(selected) => setForm({ ...form, is_exclusive: selected })}
          />

          <NativeSwitch
            isSelected={form.status_visible}
            label={<span className="text-sm text-text">{t('groups.status_visible_hint')}</span>}
            onChange={(selected) => setForm({ ...form, status_visible: selected })}
          />
        </div>

        <div className="space-y-1.5">
          <Label>{t('groups.subscription_type')}</Label>
          <SimpleSelect
            ariaLabel={t('groups.subscription_type')}
          fullWidth
            items={subscriptionTypeOptions.map((item) => ({ key: item.id, label: item.label }))}
          selectedKey={form.subscription_type}
            selectedLabel={selectedSubscriptionTypeLabel}
          onSelectionChange={(key) =>
            setForm({ ...form, subscription_type: (key || 'standard') as 'standard' | 'subscription' })
          }
          />
        </div>

        <HeroTextField fullWidth>
          <Label>{t('groups.priority')}</Label>
          <div className="relative">
            <ArrowUpDown className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
            <Input
              className="pl-9"
              type="number"
              aria-label={t('groups.priority')}
              value={String(form.priority)}
              onChange={(e) => setForm({ ...form, priority: Number(e.target.value) })}
            />
          </div>
          <Description>{t('groups.priority_hint')}</Description>
        </HeroTextField>

        <HeroTextField fullWidth>
          <Label>{t('groups.note')}</Label>
          <Input
            value={form.note}
            onChange={(e) => setForm({ ...form, note: e.target.value })}
            placeholder={t('groups.note_placeholder')}
          />
          <Description>{t('groups.note_hint')}</Description>
        </HeroTextField>

        <section className="space-y-3">
          <h3 className="text-sm font-medium">OpenAI</h3>
          <div className="grid grid-cols-2 items-start gap-4">
            <NativeCheckbox
              contentStyle={{ alignItems: 'flex-start' }}
              isSelected={imagesApi}
              onChange={setImagesApi}
            >
              <span>
                <span className="block text-sm text-text">{t('groups.openai_images_api')}</span>
                <span className="mt-1 block text-[11px] text-text-tertiary">
                  {t('groups.openai_images_api_hint')}
                </span>
              </span>
            </NativeCheckbox>
          </div>
        </section>

        <details>
          <summary className="cursor-pointer text-sm font-medium">{t('groups.tool_policies')} · {Object.values(tools).filter(Boolean).length}</summary>
          <p className="mt-1 text-xs text-text-tertiary">{t('groups.tool_policies_hint')}</p>
          <div className="mt-3 grid grid-cols-2 gap-3">
            {[...new Set([...toolNames, ...Object.keys(tools)])].map((name) => (
              <label key={name} className="flex flex-col gap-1 text-xs text-text-secondary">
                {name}
                <select aria-label={name} className="rounded-lg border border-default-200 bg-transparent p-2 text-text"
                  value={tools[name] ?? ''} onChange={(event) => setTools({ ...tools, [name]: event.target.value })}>
                  <option value="">{t('groups.tool_inherit')}</option>
                  <option value="strip">{t('groups.tool_strip')}</option>
                  <option value="deny">{t('groups.tool_deny')}</option>
                </select>
              </label>
            ))}
          </div>
        </details>

        <section className="space-y-3">
          <h3 className="text-sm font-medium">Claude</h3>
          <NativeSwitch
            isSelected={claudeCodeOnly}
            label={(
              <span>
                <span className="block text-sm">{t('groups.claude_code_only')}</span>
                <span className="mt-1 block text-[11px] text-text-tertiary">
                  {t('groups.claude_code_only_hint')}
                </span>
              </span>
            )}
            onChange={setClaudeCodeOnly}
          />
        </section>

        {form.subscription_type === 'subscription' ? (
          <div>
            <p className="mb-1.5 text-xs font-medium text-text-secondary">
              {t('groups.quotas')}
            </p>
            <p className="mb-2 text-[11px] text-text-tertiary">{t('groups.quota_hint')}</p>
            <div className="grid grid-cols-3 gap-3">
              <HeroTextField fullWidth>
                <Label>{t('groups.quota_daily')}</Label>
                <Input
                  type="number"
                  min="0"
                  value={quotas.daily}
                  onChange={(e) => setQuotas({ ...quotas, daily: e.target.value })}
                />
              </HeroTextField>
              <HeroTextField fullWidth>
                <Label>{t('groups.quota_weekly')}</Label>
                <Input
                  type="number"
                  min="0"
                  value={quotas.weekly}
                  onChange={(e) => setQuotas({ ...quotas, weekly: e.target.value })}
                />
              </HeroTextField>
              <HeroTextField fullWidth>
                <Label>{t('groups.quota_monthly')}</Label>
                <Input
                  type="number"
                  min="0"
                  value={quotas.monthly}
                  onChange={(e) => setQuotas({ ...quotas, monthly: e.target.value })}
                />
              </HeroTextField>
            </div>
          </div>
        ) : null}
      </div>
            </Modal.Body>
            <Modal.Footer>
              <Button variant="secondary" onPress={onClose}>
                {t('common.cancel')}
              </Button>
              <Button variant="primary" isDisabled={loading || !rateMultiplierValid} onPress={handleSubmit}>
                {loading ? <Spinner size="sm" /> : null}
                {isEdit ? t('common.save') : t('common.create')}
              </Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  );
}
