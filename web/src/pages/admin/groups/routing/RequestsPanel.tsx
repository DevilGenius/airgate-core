import type { ReactNode } from 'react';
import { Button } from '@heroui/react';
import { ArrowRight, ArrowUpRight, Plus } from 'lucide-react';
import type { RoutingRequest } from '../../../../shared/api/routing';
import { priceModel, pricingForKey, uniqueKey } from '../routingEditor';
import { ToolPolicyPanel } from './ToolPolicyPanel';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, requestSummary, type CatalogPanelProps } from './CatalogSection';
import { Field, KeyField, PriceFields, Select, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';
import { isImagePrice, suggestImages } from './imageRouting';

export function RequestsPanel({ catalog, picker, modelOrder, onChange, disabled, selectedIndex, onSelect, onManageContracts, onOpenModels, onArrange, onPreview, onShowBindings, footer }: CatalogPanelProps & {
  onArrange: () => void;
  modelOrder: number[];
  onManageContracts: (index?: number) => void;
  onOpenModels: (index?: number) => void;
  onPreview: () => void;
  onShowBindings: () => void;
  footer: ReactNode;
}) {
  const confirm = useRoutingConfirmation();
  const request = catalog.requests[selectedIndex];
  const models = modelOrder.map((index) => catalog.models[index]!);
  const source = request && priceModel(request);
  const priceIndex = catalog.models.findIndex((model) => model.key === source);
  const price = catalog.models[priceIndex]?.pricing;
  const imageHint = request && suggestImages(request) && !isImagePrice(request.pricing ?? price);
  const priceOptions = models.map(({ key }) => ({
    value: `model:${key}`, label: key === request?.key ? `同名模型 · ${key}` : key,
  }));
  if (request?.price_model && !price) priceOptions.push({ value: `model:${source}`, label: `${source}（不存在）` });
  priceOptions.push({ value: 'custom', label: '自定义售价' });
  const contractIndex = catalog.contracts.findIndex((item) => item.key === request?.contract);
  const contractOptions = catalog.contracts.map((item) => ({ value: item.key, label: item.key }));
  if (request?.contract && contractIndex < 0) contractOptions.push({ value: request.contract, label: `${request.contract}（不存在）` });
  function addRequest() {
    const key = uniqueKey('request', catalog.requests.map((item) => item.key));
    onChange({ ...catalog, requests: [...catalog.requests, { key, layers: [] }] });
    onSelect(catalog.requests.length);
  }
  function update(patch: Partial<RoutingRequest>) {
    if (request) onChange({ ...catalog, requests: replaceAt(catalog.requests, selectedIndex, { ...request, ...patch }) });
  }
  return (
    <CatalogSection picker={picker} count={catalog.requests.length} title="请求模型" description="设置请求名、售价来源和接口条件，在下方绑定分组并预览路由。"
      footer={footer}
      actions={!disabled && <div className={styles.row}>
        <Button size="sm" variant="ghost" onPress={onShowBindings}>分组绑定</Button>
        <Button size="sm" variant="secondary" onPress={addRequest}>
          <Plus aria-hidden="true" size={16} /> 添加请求模型
        </Button>
      </div>}
      empty="尚无对外公开的请求名。可直接添加请求模型，也可以从实际模型添加别名。">
      {request && <>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>客户端入口</h4><p className={styles.hint}>{requestSummary(request)}</p></div>
            <div className={styles.row}>
              <Button size="sm" variant="ghost" isDisabled={disabled} onPress={onPreview}>预览此请求 <ArrowUpRight aria-hidden="true" size={14} /></Button>
              <Button size="sm" variant="primary" isDisabled={disabled} onPress={onArrange}>编排线路 <ArrowRight aria-hidden="true" size={14} /></Button>
            </div>
          </div>
          <div className={styles.grid3}>
            <Field label="请求名">
              <KeyField value={request.key} ariaLabel="请求名" taken={catalog.requests.map((item) => item.key)} disabled={disabled} onCommit={(key) => {
                const keepPrice = !request.pricing && !request.price_model && price && !models.some((item) => item.key === key);
                const pricing = request.pricing && pricingForKey(key, request.pricing, request.key);
                update({ key, pricing, price_model: keepPrice ? request.key : request.price_model });
              }} />
            </Field>
            <Field label="售价来源" hint="回退不变">
              <Select value={request.pricing ? 'custom' : `model:${source}`} options={priceOptions} placeholder="请选择售价来源" disabled={disabled}
                onChange={(value) => {
                  if (value === 'custom') return update({ price_model: undefined, pricing: request.pricing ?? pricingForKey(request.key, price) });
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
          </div>
          <div className={styles.row}>
            <Button variant="ghost" size="sm" onPress={() => onManageContracts(contractIndex < 0 ? undefined : contractIndex)}>
              {contractIndex < 0 ? '管理模型路由接口' : '查看所选接口'} <ArrowUpRight aria-hidden="true" size={14} />
            </Button>
            {!models.length && <Button size="sm" variant="ghost" onPress={() => onOpenModels()}>查看实际模型 <ArrowUpRight aria-hidden="true" size={14} /></Button>}
          </div>
          {imageHint && <div className={styles.row}>
            <p className={styles.hint}>如需图片生成或编辑，请按图片计费，并在线路中选择 Images。自动桥接不包含图片接口。</p>
            {priceIndex >= 0 && <Button size="sm" variant="secondary" onPress={() => onOpenModels(priceIndex)}>编辑模型价 <ArrowUpRight aria-hidden="true" size={14} /></Button>}
          </div>}
        </section>
        <ToolPolicyPanel request value={request.tool_policies} defaults={catalog.tool_policies} disabled={disabled}
          onChange={(tool_policies) => update({ tool_policies })} />
        {request.pricing && <PriceFields label="请求售价" modelKey={request.key} pricing={request.pricing} disabled={disabled} onChange={(pricing) => update({ pricing })} />}
      </>}
    </CatalogSection>
  );
}
