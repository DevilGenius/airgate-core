import { Button } from '@heroui/react';
import { ArrowDown, ArrowUp, ArrowUpRight, Trash2 } from 'lucide-react';
import type { RoutingRequest } from '../../../../shared/api/routing';
import { defaultPricing, priceModel, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Field, KeyField, PriceFields, Select, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

function modeLabel(request: RoutingRequest) {
  const models = request.models ?? [];
  if (models.length > 1) return '有序回退';
  if (models.length === 1) return models[0] === request.key ? '同名直连' : '模型别名';
  return request.contract ? '按接口匹配' : '未指定目标';
}

export function RequestsPanel({ catalog, order, modelOrder, onChange, disabled, selectedIndex, onSelect, onManageContracts, onOpenModels, onPreview }: CatalogPanelProps & {
  modelOrder: number[];
  onManageContracts: (index?: number) => void;
  onOpenModels: () => void;
  onPreview: (model: string) => void;
}) {
  const confirm = useRoutingConfirmation();
  const request = catalog.requests[selectedIndex];
  const kinds = ['apikey', 'oauth', 'session_key'] as const;
  const allowedTypes = request?.credential_types ?? [...kinds];
  const models = request?.models ?? [];
  const modelOptions = modelOrder.map((index) => catalog.models[index]!).map((item) => ({
    value: item.key, label: `${item.display_name && item.display_name !== item.key ? `${item.display_name} · ` : ''}${item.key}${item.enabled ? '' : '（已停用）'}`,
  }));
  const source = request && priceModel(request);
  const price = catalog.models.find((model) => model.key === source)?.pricing;
  const priceOptions = modelOptions.map(({ value, label }) => ({
    value: `model:${value}`, label: value === request?.key ? `同名模型 · ${value}` : label,
  }));
  if (request?.price_model && !price) priceOptions.push({ value: `model:${source}`, label: `${source}（不存在）` });
  priceOptions.push({ value: 'custom', label: '自定义售价' });
  const contractIndex = catalog.contracts.findIndex((item) => item.key === request?.contract);
  const contractOptions = catalog.contracts.map((item) => ({ value: item.key, label: item.key }));
  if (request?.contract && contractIndex < 0) contractOptions.push({ value: request.contract, label: `${request.contract}（不存在）` });

  function update(patch: Partial<RoutingRequest>) {
    if (request) onChange({ ...catalog, requests: replaceAt(catalog.requests, selectedIndex, { ...request, ...patch }) });
  }

  function choosePrimary(value: string) {
    if (value) return update({ models: [value, ...models.slice(1)] });
    if (!request?.contract || !models.length) return;
    confirm({
      title: '改为按接口自动匹配？',
      message: '将清除首选和回退模型。符合接口的所有模型都会进入同一候选层。',
      confirmLabel: '切换为自动匹配',
      onConfirm: () => update({ models: undefined }),
    });
  }

  function move(index: number, offset: number) {
    const next = [...models];
    [next[index], next[index + offset]] = [next[index + offset]!, next[index]!];
    update({ models: next });
  }

  const primaryOptions = modelOptions.filter((item) => !models.slice(1).includes(item.value));
  if (models[0] && !primaryOptions.some((item) => item.value === models[0])) primaryOptions.push({ value: models[0], label: `${models[0]}（不存在）` });

  return (
    <CatalogSection singleLine order={order} title="请求模型" description="客户端只看到这里定义的请求名。显式目标按顺序回退；不指定目标时，按模型路由接口筛选。"
      entries={catalog.requests.map((item) => ({ key: item.key, summary: `${modeLabel(item)}${item.models?.length ? ` · ${item.models[0]}` : ''}` }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加请求模型" onAdd={disabled ? undefined : () => {
        const key = uniqueKey('request', catalog.requests.map((item) => item.key));
        onChange({ ...catalog, requests: [...catalog.requests, { key }] });
        onSelect(catalog.requests.length);
      }} empty="尚无对外公开的请求名。可直接添加请求模型，也可以从实际模型添加别名。">
      {request && <>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>客户端入口</h4><p className={styles.hint}>{modeLabel(request)}</p></div>
            <Button size="sm" variant="secondary" onPress={() => onPreview(request.key)}>预览此请求 <ArrowUpRight aria-hidden="true" size={14} /></Button>
          </div>
          <div className={styles.formGrid}>
            <Field label="请求名">
              <KeyField value={request.key} ariaLabel="请求名" taken={catalog.requests.map((item) => item.key)} disabled={disabled} onCommit={(key) => {
                const keepPrice = !request.pricing && !request.price_model && price && !catalog.models.some((item) => item.key === key);
                update({ key, price_model: keepPrice ? request.key : request.price_model });
              }} />
            </Field>
            <Field label="售价来源" hint="回退不变">
              <Select value={request.pricing ? 'custom' : `model:${source}`} options={priceOptions} placeholder="请选择售价来源" disabled={disabled}
                onChange={(value) => {
                  if (value === 'custom') {
                    update({ price_model: undefined, pricing: request.pricing ?? price ?? defaultPricing('') });
                    return;
                  }
                  const model = value.slice('model:'.length);
                  const apply = () => update({ price_model: model === request.key ? undefined : model, pricing: undefined });
                  if (!request.pricing) return apply();
                  confirm({ title: '切换售价来源？', message: `将清除自定义售价，改用「${model}」的模型价。`, confirmLabel: '切换', onConfirm: apply });
                }} />
            </Field>
          </div>
          {request.pricing && <PriceFields label="请求售价" pricing={request.pricing} disabled={disabled} onChange={(pricing) => update({ pricing })} />}
          <details open={!!request.credential_types}>
            <summary>凭证限制 · {request.credential_types?.join(' / ') ?? '跟随执行线路'}</summary>
            <div className={styles.row}>
              {kinds.map((type) => {
                const checked = allowedTypes.includes(type);
                return <Toggle key={type} label={{ apikey: 'API Key', oauth: 'OAuth', session_key: 'Session Key' }[type]} checked={checked}
                  disabled={disabled || checked && allowedTypes.length === 1} onChange={(allowed) => {
                    const next = allowed ? [...allowedTypes, type] : allowedTypes.filter((item) => item !== type);
                    update({ credential_types: next.length === kinds.length ? undefined : next });
                  }} />;
              })}
            </div>
            <p className={styles.hint}>默认使用线路匹配的分组凭证；同层按分组有效优先级选号。</p>
          </details>
        </section>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>路由目标</h4><p className={styles.hint}>先尝试首选模型，合格候选耗尽后才按序回退。</p></div>
            {!catalog.models.length && <Button size="sm" variant="ghost" onPress={onOpenModels}>查看实际模型 <ArrowUpRight aria-hidden="true" size={14} /></Button>}
          </div>
          <div className={styles.formGrid}>
            <Field label="模型路由接口" hint="限制首选与回退">
              <Select value={request.contract ?? ''} options={[{ value: '', label: '无额外条件' }, ...contractOptions]} disabled={disabled}
                onChange={(contract) => update({ contract: contract || undefined })} />
            </Field>
            <Field label="首选实际模型">
              <Select value={models[0] ?? ''} disabled={disabled} placeholder="选择实际模型" onChange={choosePrimary}
                options={request.contract ? [{ value: '', label: '按接口自动匹配' }, ...primaryOptions] : primaryOptions} />
            </Field>
          </div>
          <div className={styles.row}>
            {models.length === 0 && <p className={styles.hint}>{request.contract ? '自动匹配不会放宽接口条件；无合格候选时拒绝。' : '请选择实际模型，或选择一个接口以开启自动匹配。'}</p>}
            <Button variant="ghost" size="sm" onPress={() => onManageContracts(contractIndex < 0 ? undefined : contractIndex)}>
              {contractIndex < 0 ? '管理模型路由接口' : '查看所选接口'} <ArrowUpRight aria-hidden="true" size={14} />
            </Button>
          </div>
          {models.length > 1 && <ol className={styles.fallbackList}>
            {models.slice(1).map((model, offset) => {
              const index = offset + 1;
              return <li key={model} className={styles.fallbackRow}>
                <span className={styles.badge}>回退 {index}</span><strong>{model}</strong>
                {!disabled && <div className={styles.row}>
                  <Button size="sm" variant="ghost" aria-label={`上移 ${model}`} onPress={() => move(index, -1)}><ArrowUp aria-hidden="true" size={16} /></Button>
                  <Button size="sm" variant="ghost" aria-label={`下移 ${model}`} isDisabled={index === models.length - 1} onPress={() => move(index, 1)}><ArrowDown aria-hidden="true" size={16} /></Button>
                  <Button size="sm" variant="ghost" aria-label={`移除回退 ${model}`} onPress={() => update({ models: models.filter((_, pos) => pos !== index) })}><Trash2 aria-hidden="true" size={16} /></Button>
                </div>}
              </li>;
            })}
          </ol>}
          {models.length > 0 && !disabled && <Field label="添加回退模型">
            <Select value="" placeholder="选择另一个实际模型" options={modelOptions.filter((item) => !models.includes(item.value))}
              onChange={(value) => { if (value) update({ models: [...models, value] }); }} />
          </Field>}
        </section>
        {!disabled && <div className={styles.detailActions}>
          <Button size="sm" variant="ghost" onPress={() => confirm({
            title: '移除请求名？', message: `将不再公开「${request.key}」。实际模型和线路不受影响。`, confirmLabel: '移除请求名',
            onConfirm: () => onChange({ ...catalog, requests: catalog.requests.filter((_, index) => index !== selectedIndex) }),
          })}><Trash2 aria-hidden="true" size={16} /> 移除请求名</Button>
        </div>}
      </>}
    </CatalogSection>
  );
}
