import { Button } from '@heroui/react';
import { ArrowUpRight, Trash2 } from 'lucide-react';
import type { RoutingRequest } from '../../../../shared/api/routing';
import { defaultPricing, priceModel, routesOf, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Field, KeyField, PriceFields, Select, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';
import { LayersPanel } from './LayersPanel';
import { BatchLayers } from './BatchLayers';

function summary(request: RoutingRequest) {
  const routes = routesOf(request).filter((route) => !route.disabled);
  return routes.length ? `${request.layers.length} 个顺位 · ${routes.length} 条线路` : '无启用线路';
}

export function RequestsPanel({ catalog, order, modelOrder, onChange, disabled, selectedIndex, onSelect, onManageContracts, onOpenModels, onPreview, platforms, platformName }: CatalogPanelProps & {
  modelOrder: number[];
  platforms: string[];
  platformName: (platform: string) => string;
  onManageContracts: (index?: number) => void;
  onOpenModels: () => void;
  onPreview: (model: string) => void;
}) {
  const confirm = useRoutingConfirmation();
  const request = catalog.requests[selectedIndex];
  const models = modelOrder.map((index) => catalog.models[index]!);
  const source = request && priceModel(request);
  const price = models.find((model) => model.key === source)?.pricing;
  const priceOptions = models.map(({ key }) => ({
    value: `model:${key}`, label: key === request?.key ? `同名模型 · ${key}` : key,
  }));
  if (request?.price_model && !price) priceOptions.push({ value: `model:${source}`, label: `${source}（不存在）` });
  priceOptions.push({ value: 'custom', label: '自定义售价' });
  const contractIndex = catalog.contracts.findIndex((item) => item.key === request?.contract);
  const contractOptions = catalog.contracts.map((item) => ({ value: item.key, label: item.key }));
  if (request?.contract && contractIndex < 0) contractOptions.push({ value: request.contract, label: `${request.contract}（不存在）` });
  function update(patch: Partial<RoutingRequest>) {
    if (request) onChange({ ...catalog, requests: replaceAt(catalog.requests, selectedIndex, { ...request, ...patch }) });
  }
  const policy = catalog.policy_snapshot as { max_attempts?: number; max_repairs?: number } | undefined;
  const maxAttempts = policy?.max_attempts ?? 3;
  return (
    <CatalogSection singleLine order={order} title="请求模型" description="这里定义客户端请求名、售价和执行顺位。路由接口只收窄显式线路。"
      entries={catalog.requests.map((item) => ({ key: item.key, summary: summary(item) }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加请求模型" onAdd={disabled ? undefined : () => {
        const key = uniqueKey('request', catalog.requests.map((item) => item.key));
        onChange({ ...catalog, requests: [...catalog.requests, { key, layers: [] }] });
        onSelect(catalog.requests.length);
      }} empty="尚无对外公开的请求名。可直接添加请求模型，也可以从实际模型添加别名。">
      {request && <>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>客户端入口</h4><p className={styles.hint}>{summary(request)}</p></div>
            <Button size="sm" variant="secondary" onPress={() => onPreview(request.key)}>预览此请求 <ArrowUpRight aria-hidden="true" size={14} /></Button>
          </div>
          <div className={styles.formGrid}>
            <Field label="请求名">
              <KeyField value={request.key} ariaLabel="请求名" taken={catalog.requests.map((item) => item.key)} disabled={disabled} onCommit={(key) => {
                const keepPrice = !request.pricing && !request.price_model && price && !models.some((item) => item.key === key);
                update({ key, price_model: keepPrice ? request.key : request.price_model });
              }} />
            </Field>
            <Field label="售价来源" hint="回退不变">
              <Select value={request.pricing ? 'custom' : `model:${source}`} options={priceOptions} placeholder="请选择售价来源" disabled={disabled}
                onChange={(value) => {
                  if (value === 'custom') return update({ price_model: undefined, pricing: request.pricing ?? price ?? defaultPricing('') });
                  const model = value.slice('model:'.length);
                  const apply = () => update({ price_model: model === request.key ? undefined : model, pricing: undefined });
                  if (!request.pricing) return apply();
                  confirm({ title: '切换售价来源？', message: `将清除自定义售价，改用「${model}」的模型价。`, confirmLabel: '切换', onConfirm: apply });
                }} />
            </Field>
            <Field label="模型路由接口" hint="限制所有顺位">
              <Select value={request.contract ?? ''} options={[{ value: '', label: '无额外条件' }, ...contractOptions]} disabled={disabled}
                onChange={(contract) => update({ contract: contract || undefined })} />
            </Field>
            <Field label="总尝试上限" hint="整份配置共享">
              <Select value={String(maxAttempts)} options={Array.from({ length: 32 }, (_, i) => ({ value: String(i + 1), label: `${i + 1} 次` }))}
                disabled={disabled} onChange={(value) => {
                  const limit = Number(value);
                  const repairs = policy?.max_repairs ?? 1;
                  const apply = () => onChange({ ...catalog, policy_snapshot: { ...policy, max_attempts: limit, max_repairs: Math.min(repairs, limit - 1) } });
                  confirm({ title: '调整全局尝试上限？', message: `此配置下所有请求将最多尝试 ${limit} 次。${repairs >= limit ? `续接上限同时降至 ${limit - 1} 次。` : ''}`, confirmLabel: '调整上限', onConfirm: apply });
                }} />
            </Field>
          </div>
          <div className={styles.row}>
            <Button variant="ghost" size="sm" onPress={() => onManageContracts(contractIndex < 0 ? undefined : contractIndex)}>
              {contractIndex < 0 ? '管理模型路由接口' : '查看所选接口'} <ArrowUpRight aria-hidden="true" size={14} />
            </Button>
            {!models.length && <Button size="sm" variant="ghost" onPress={onOpenModels}>查看实际模型 <ArrowUpRight aria-hidden="true" size={14} /></Button>}
          </div>
          {request.pricing && <PriceFields label="请求售价" pricing={request.pricing} disabled={disabled} onChange={(pricing) => update({ pricing })} />}
        </section>
        <LayersPanel request={request} requests={catalog.requests} models={models} platforms={platforms} platformName={platformName}
          disabled={disabled} maxAttempts={maxAttempts} onChange={(layers) => update({ layers })} />
        {!disabled && <BatchLayers catalog={catalog} source={request} onChange={onChange} />}
        {!disabled && <div className={styles.detailActions}>
          <Button size="sm" variant="ghost" onPress={() => confirm({
            title: '移除请求名？', message: `将移除「${request.key}」和它的全部编排，不影响其他请求名。`, confirmLabel: '移除请求名',
            onConfirm: () => onChange({ ...catalog, requests: catalog.requests.filter((_, index) => index !== selectedIndex) }),
          })}><Trash2 aria-hidden="true" size={16} /> 移除请求名</Button>
        </div>}
      </>}
    </CatalogSection>
  );
}
