import { useMemo } from 'react';
import { Button } from '@heroui/react';
import { ArrowUpRight, Plus, Trash2 } from 'lucide-react';
import type { RoutingModel } from '../../../../shared/api/routing';
import { newModel, priceModel, removeModel, renameModel, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Collapsible, EffortInput, Field, KeyField, NumberInput, PriceFields, TagsInput, TextInput, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';
import { TargetsPanel } from './TargetsPanel';

export function ModelsPanel({ catalog, order, onChange, disabled, selectedIndex, onSelect, platforms, platformName, onOpenRequest, onAddAlias }: CatalogPanelProps & {
  platforms: string[];
  platformName: (platform: string) => string;
  onOpenRequest: (index: number) => void;
  onAddAlias: (modelKey: string) => void;
}) {
  const confirm = useRoutingConfirmation();
  const model = catalog.models[selectedIndex];
  const lineCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const target of catalog.targets) counts.set(target.model_key, (counts.get(target.model_key) ?? 0) + 1);
    return counts;
  }, [catalog.targets]);
  const linkedRequests = model ? catalog.requests.flatMap((request, index) =>
    request.models?.includes(model.key) || priceModel(request) === model.key ? [{ key: request.key, index }] : [],
  ) : [];

  function addModel() {
    const key = uniqueKey('model', catalog.models.map((item) => item.key));
    onChange({ ...catalog, models: [...catalog.models, { ...newModel(), key }] });
    onSelect(catalog.models.length);
  }

  function update(patch: Partial<RoutingModel>) {
    if (model) onChange({ ...catalog, models: replaceAt(catalog.models, selectedIndex, { ...model, ...patch }) });
  }

  function setEnabled(enabled: boolean) {
    if (!model) return;
    const targets = catalog.targets.filter((target) => target.enabled && target.model_key === model.key);
    if (enabled || !targets.length) return update({ enabled });
    confirm({
      title: '停用此模型及其线路？',
      message: `将同时停用「${model.key}」的 ${targets.length} 条线路，保留价格和请求关联。重新启用模型后可逐条恢复线路。`,
      confirmLabel: '停用模型',
      onConfirm: () => onChange({
        ...catalog,
        models: replaceAt(catalog.models, selectedIndex, { ...model, enabled: false }),
        targets: catalog.targets.map((target) => target.model_key === model.key ? { ...target, enabled: false } : target),
      }),
    });
  }

  return (
    <CatalogSection singleLine order={order} title="实际模型" description="模型价用作默认上游成本，也可被请求模型引用为售价。"
      entries={catalog.models.map((item) => ({
        key: item.key, title: item.display_name, inactive: !item.enabled,
        summary: `${lineCounts.get(item.key) ?? 0} 条线路${item.enabled ? '' : ' · 已停用'}`,
      }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加模型" onAdd={disabled ? undefined : addModel}
      empty="尚无实际模型。先添加一个模型，登记模型标识和模型价。">
      {model && <>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <h4>模型资料</h4>
            <Toggle checked={model.enabled} label="启用模型" disabled={disabled} onChange={setEnabled} />
          </div>
          <div className={styles.formGrid}>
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
            <div className={styles.formGrid}>
              <Field label="模型系列"><TextInput value={model.profile?.series ?? ''} disabled={disabled} onChange={(series) => update({ profile: { ...model.profile, series } })} /></Field>
              <Field label="模型版本"><TextInput value={model.profile?.edition ?? ''} disabled={disabled} onChange={(edition) => update({ profile: { ...model.profile, edition } })} /></Field>
              <Field label="推理上限"><EffortInput value={model.profile?.max_effort} emptyLabel="不限制" disabled={disabled} onChange={(max_effort) => update({ profile: { ...model.profile, max_effort } })} /></Field>
              <Field label="能力标签"><TagsInput value={model.profile?.tags} disabled={disabled} onChange={(tags) => update({ profile: { ...model.profile, tags } })} /></Field>
              <Field label="上下文窗口"><NumberInput value={model.context_window} disabled={disabled} onChange={(context_window) => update({ context_window })} /></Field>
              <Field label="最大输出 tokens"><NumberInput value={model.max_output_tokens} disabled={disabled} onChange={(max_output_tokens) => update({ max_output_tokens })} /></Field>
            </div>
          </Collapsible>
        </section>
        <PriceFields label="模型价" pricing={model.pricing} disabled={disabled} onChange={(pricing) => update({ pricing })} />
        <TargetsPanel key={model.key} model={model} catalog={catalog} onChange={onChange} disabled={disabled} platforms={platforms} platformName={platformName} />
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
        {!disabled && <div className={styles.detailActions}>
          <Button size="sm" variant="ghost" onPress={() => confirm({
            title: '删除实际模型？',
            message: `将删除「${model.key}」及其线路和仅路由到该模型的请求名。其他请求会移除此路由目标，引用的售价将保留为自定义售价。`,
            confirmLabel: '删除模型',
            onConfirm: () => onChange(removeModel(catalog, selectedIndex)),
          })}><Trash2 aria-hidden="true" size={16} /> 删除模型</Button>
        </div>}
      </>}
    </CatalogSection>
  );
}
