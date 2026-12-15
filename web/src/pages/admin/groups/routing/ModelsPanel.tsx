import { Button } from '@heroui/react';
import { ArrowUpRight, Copy, Plus } from 'lucide-react';
import type { RoutingModel } from '../../../../shared/api/routing';
import { mapRoutes, routesOf, newModel, priceModel, renameModel, uniqueKey, withDefaultProtocol } from '../routingEditor';
import { ToolCosts } from './ToolPolicyPanel';
import { isImagePrice } from './imageRouting';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Collapsible, EffortInput, Field, KeyField, NumberInput, PriceFields, TagsInput, TextInput, replaceAt } from './Fields';

export function ModelsPanel({ catalog, picker, onChange, disabled, selectedIndex, onSelect, onOpenRequest, onAddAlias }: CatalogPanelProps & {
  onOpenRequest: (index: number) => void;
  onAddAlias: (modelKey: string) => void;
}) {
  const model = catalog.models[selectedIndex];
  const linkedRequests = model ? catalog.requests.flatMap((request, index) =>
    routesOf(request).some((route) => route.model === model.key) || priceModel(request) === model.key ? [{ key: request.key, index }] : [],
  ) : [];

  function addModel() {
    const key = uniqueKey('model', catalog.models.map((item) => item.key));
    onChange({ ...catalog, models: [...catalog.models, newModel(key)] });
    onSelect(catalog.models.length);
  }

  function copyModel() {
    if (!model) return;
    const key = uniqueKey(model.key || 'model', catalog.models.map((item) => item.key));
    const cloned = structuredClone(model);
    const copied: RoutingModel = {
      ...cloned,
      key,
      display_name: cloned.display_name ? `${cloned.display_name} 副本` : undefined,
    };
    onChange({ ...catalog, models: [...catalog.models, copied] });
    onSelect(catalog.models.length);
  }

  function update(patch: Partial<RoutingModel>) {
    if (!model) return;
    const requests = isImagePrice(patch.pricing) && !isImagePrice(model.pricing)
      ? catalog.requests.map((request) => mapRoutes(request, (route) => route.model === model.key ? withDefaultProtocol(route) : route))
      : catalog.requests;
    onChange({ ...catalog, requests, models: replaceAt(catalog.models, selectedIndex, { ...model, ...patch }) });
  }

  return (
    <CatalogSection picker={picker} count={catalog.models.length} title="实际模型" description="模型价用作默认上游成本，也可被请求模型引用为售价。"
      actions={!disabled && <div className={model ? styles.actionPair : styles.row} role="group" aria-label="实际模型操作">
        {model && <Button size="sm" variant="ghost" onPress={copyModel}>
          <Copy aria-hidden="true" size={15} /> 复制模型
        </Button>}
        <Button size="sm" variant="secondary" onPress={addModel}>
          <Plus aria-hidden="true" size={16} /> 添加模型
        </Button>
      </div>}
      empty="尚无实际模型。先添加一个模型，登记模型标识和模型价。">
      {model && <>
        <section className={styles.card}>
          <h4>模型资料</h4>
          <div className={styles.grid2}>
            <Field label="模型 ID" hint="供线路和请求引用">
              <KeyField value={model.key} ariaLabel="模型 ID" placeholder="例如 gpt-6.1-sol" disabled={disabled}
                taken={catalog.models.map((item) => item.key)} onCommit={(key) => onChange(renameModel(catalog, selectedIndex, key))} />
            </Field>
            <Field label="显示名称" hint="可选">
              <TextInput value={model.display_name ?? ''} disabled={disabled} onChange={(display_name) => update({ display_name })} />
            </Field>
          </div>
          <Collapsible title="能力与用量限制">
            <p className={styles.hint}>接口要求最低推理档位时，模型和线路均需登记上限。</p>
            <div className={styles.grid3}>
              <Field label="模型系列"><TextInput value={model.profile?.series ?? ''} disabled={disabled} onChange={(series) => update({ profile: { ...model.profile, series } })} /></Field>
              <Field label="模型版本"><TextInput value={model.profile?.edition ?? ''} disabled={disabled} onChange={(edition) => update({ profile: { ...model.profile, edition } })} /></Field>
              <Field label="推理上限"><EffortInput value={model.profile?.max_effort} emptyLabel="不限制" disabled={disabled} onChange={(max_effort) => update({ profile: { ...model.profile, max_effort } })} /></Field>
              <Field label="能力标签"><TagsInput value={model.profile?.tags} disabled={disabled} onChange={(tags) => update({ profile: { ...model.profile, tags } })} /></Field>
              <Field label="上下文窗口"><NumberInput value={model.context_window} disabled={disabled} onChange={(context_window) => update({ context_window })} /></Field>
              <Field label="最大输出 tokens"><NumberInput value={model.max_output_tokens} disabled={disabled} onChange={(max_output_tokens) => update({ max_output_tokens })} /></Field>
            </div>
          </Collapsible>
        </section>
        <PriceFields label="模型价" modelKey={model.key} pricing={model.pricing} disabled={disabled} onChange={(pricing) => update({ pricing })} />
        <ToolCosts value={model.tool_costs} disabled={disabled} onChange={(tool_costs) => update({ tool_costs })} />
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>关联请求名</h4><p className={styles.hint}>包含直接引用此模型的线路和售价的请求名。</p></div>
            <Button size="sm" variant="secondary" isDisabled={disabled || !model.key} onPress={() => onAddAlias(model.key)}>
              <Plus aria-hidden="true" size={16} /> 添加请求别名
            </Button>
          </div>
          {linkedRequests.length ? <div className={styles.row}>
            {linkedRequests.map((request) => <Button key={request.index} size="sm" variant="ghost" onPress={() => onOpenRequest(request.index)}>
              {request.key} <ArrowUpRight aria-hidden="true" size={14} />
            </Button>)}
          </div> : <p className={styles.hint}>还没有请求直接引用此模型。</p>}
        </section>
      </>}
    </CatalogSection>
  );
}
