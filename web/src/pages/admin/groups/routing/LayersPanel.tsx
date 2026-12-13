import { useEffect, useId, useRef, useState } from 'react';
import { Button, Checkbox } from '@heroui/react';
import { ArrowDown, ArrowUp, Copy, GripVertical, Plus, SlidersHorizontal, Trash2 } from 'lucide-react';
import { routingApi, type PoolScope, type RouteLayer, type RoutingModel, type RoutingRequest, type RoutingRoute } from '../../../../shared/api/routing';
import { executionTemplates, isExecutionTemplate, newLayer, newRoute, routesOf, validPool } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { EffortInput, Field, NumberInput, PriceFields, Select, SuggestedInput, TagsInput, TextInput, Toggle, replaceAt, type SelectOption } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

const budgets = Array.from({ length: 32 }, (_, index) => ({ value: String(index + 1), label: `${index + 1} 次` }));
const columns = ['启用', '凭证池', '实际模型', '平台', '执行模板', '协议 / 成本', '操作'];

export function LayersPanel({ request, requests, models, platforms, platformName, disabled, maxAttempts, priceSource, onLimitChange, onChange }: {
  priceSource: string;
  onLimitChange: (limit: number) => void;
  request: RoutingRequest;
  requests: RoutingRequest[];
  models: RoutingModel[];
  platforms: string[];
  platformName: (id: string) => string;
  disabled: boolean;
  maxAttempts: number;
  onChange: (layers: RouteLayer[]) => void;
}) {
  const confirm = useRoutingConfirmation();
  const dragging = useRef<number | null>(null);
  const [scopes, setScopes] = useState<PoolScope[]>([]);
  useEffect(() => {
    let active = true;
    // Suggestions only: editing a portable bundle never requires live accounts.
    void routingApi.pools().then(({ items }) => { if (active) setScopes(items); }).catch(() => {});
    return () => { active = false; };
  }, []);
  const { layers } = request;
  const modelKey = models.find((m) => m.key === request.key)?.key ?? request.price_model ?? models.find((m) => m.enabled)?.key ?? '';
  const pools = [...new Set(['default', ...scopes.map((s) => s.pool), ...requests.flatMap(routesOf).map((r) => r.pool)])]
    .filter(validPool).map((value) => ({ value, label: value }));
  const platformOptions = [...new Set([...platforms, ...scopes.map((s) => s.platform), ...routesOf(request).map((r) => r.platform), 'openai'])]
    .filter(Boolean).map((value) => ({ value, label: platformName(value) }));
  const modelOptions = models.map((item) => ({ value: item.key, label: item.key + (item.enabled ? '' : '（已停用）') }));
  const sources = requests.filter((r) => r !== request && r.layers.length).map((r) => ({ value: r.key, label: r.key }));
  function move(from: number, to: number) {
    const next = [...layers];
    next.splice(to, 0, ...next.splice(from, 1));
    onChange(next);
  }
  return <>
    <section className={`${styles.card} ${styles.layerToolbar}`}>
      <div className={styles.requestIdentity}>
        <h4>{request.key}</h4>
        <p className={styles.hint}>售价：{priceSource} · 接口：{request.contract || '无额外条件'}</p>
      </div>
      <Field label="总尝试上限" hint="整份配置共享">
        <Select value={String(maxAttempts)} options={budgets} disabled={disabled} onChange={(value) => onLimitChange(Number(value))} />
      </Field>
      {sources.length > 0 && <Field label="复制其他请求的编排">
        <Select value="" placeholder="选择请求模型" disabled={disabled} options={sources} onChange={(key) => {
          const source = requests.find((r) => r.key === key);
          if (!source) return;
          confirm({ title: '复制顺位编排？', message: `使用「${key}」的全部顺位替换当前编排，不更改售价或接口。`, confirmLabel: '复制编排',
            onConfirm: () => onChange(structuredClone(source.layers)) });
        }} />
      </Field>}
      <Button size="sm" variant="primary" isDisabled={disabled || layers.length >= 32} onPress={() => onChange([...layers, newLayer(modelKey)])}>
        <Plus size={15} aria-hidden="true" />添加顺位
      </Button>
      {!layers.length && <p className={styles.hint}>添加第一个顺位作为首选，再添加回退顺位。</p>}
      {layers.reduce((sum, layer) => sum + layer.max_attempts, 0) > maxAttempts &&
        <p className={styles.hint} role="status">总上限为 {maxAttempts} 次，前面的顺位可能用完预算。</p>}
    </section>
    {layers.length > 0 && <div className={styles.routeSheet}>
      <table key={request.key} className={styles.routeTable} aria-label={`${request.key} 顺位线路`}>
        <thead><tr>{columns.map((label) => <th key={label} scope="col">{label}</th>)}</tr></thead>
        {layers.map((layer, index) => {
          const setLayer = (patch: Partial<RouteLayer>) => onChange(replaceAt(layers, index, { ...layer, ...patch }));
          const setRoutes = (routes: RoutingRoute[]) => setLayer({ routes });
          const removeLayer = () => onChange(layers.filter((_, i) => i !== index));
          const full = layer.routes.length >= 128;
          const name = `顺位 ${index + 1}`;
          return <tbody key={layer.routes[0]?.id ?? index} aria-label={name}
            onDragOver={(event) => { if (!disabled && dragging.current !== null) event.preventDefault(); }}
            onDrop={(event) => {
              if (disabled || dragging.current === null) return;
              event.preventDefault();
              if (dragging.current !== index) move(dragging.current, index);
              dragging.current = null;
            }}>
            <tr><th scope="rowgroup" colSpan={columns.length} className={styles.layerHeading}>
              <div className={styles.layerBar}>
                <h4 draggable={!disabled} title="拖动调整顺位"
                  onDragStart={(event) => { dragging.current = index; event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', String(index)); }}
                  onDragEnd={() => { dragging.current = null; }}>
                  <GripVertical size={15} aria-hidden="true" />{name} · {index === 0 ? '首选' : '回退'}
                  <small>{layer.routes.length} 条线路</small>
                </h4>
                <div className={styles.layerBudget}>
                  最多尝试<Select ariaLabel={`${name} 最多尝试`} disabled={disabled} value={String(layer.max_attempts)} options={budgets}
                    onChange={(v) => setLayer({ max_attempts: Number(v) })} />
                </div>
                <div className={styles.layerActions}>
                  <Button size="sm" variant="ghost" aria-label="添加同顺位线路" isDisabled={disabled || full} onPress={() => setRoutes([...layer.routes, newRoute(modelKey)])}>
                    <Plus size={14} aria-hidden="true" />添加线路
                  </Button>
                  <span title="上移顺位"><Button isIconOnly size="sm" variant="ghost" aria-label={`上移${name}`} isDisabled={disabled || !index} onPress={() => move(index, index - 1)}><ArrowUp size={15} /></Button></span>
                  <span title="下移顺位"><Button isIconOnly size="sm" variant="ghost" aria-label={`下移${name}`} isDisabled={disabled || index === layers.length - 1} onPress={() => move(index, index + 1)}><ArrowDown size={15} /></Button></span>
                  <span title="删除顺位"><Button isIconOnly size="sm" variant="ghost" aria-label={`删除${name}`} isDisabled={disabled} onPress={() => confirm({
                    title: '删除此顺位？', message: `将同时移除${name} 的 ${layer.routes.length} 条线路。`, confirmLabel: '删除顺位', onConfirm: removeLayer,
                  })}><Trash2 size={15} /></Button></span>
                </div>
              </div>
            </th></tr>
            {layer.routes.map((route, pos) => <RouteRow key={route.id ?? pos} route={route} model={models.find((m) => m.key === route.model)}
              disabled={disabled} full={full} pools={pools} scopes={scopes} platformOptions={platformOptions} modelOptions={modelOptions}
              update={(patch) => setRoutes(replaceAt(layer.routes, pos, { ...route, ...patch }))}
              copy={() => setRoutes([...layer.routes, { ...route, id: crypto.randomUUID(), verified: false }])}
              remove={() => confirm({ title: '删除线路？', message: `${route.pool} → ${route.model}${layer.routes.length === 1 ? '。同时删除空顺位。' : ''}`, confirmLabel: '删除线路',
                onConfirm: () => layer.routes.length === 1 ? removeLayer() : setRoutes(layer.routes.filter((_, i) => i !== pos)) })} />)}
          </tbody>;
        })}
      </table>
    </div>}
  </>;
}

function RouteRow({ route, model, disabled, full, pools, scopes, platformOptions, modelOptions, update, copy, remove }: {
  route: RoutingRoute;
  model?: RoutingModel;
  disabled: boolean;
  full: boolean;
  pools: SelectOption[];
  scopes: PoolScope[];
  platformOptions: SelectOption[];
  modelOptions: SelectOption[];
  update: (patch: Partial<RoutingRoute>) => void;
  copy: () => void;
  remove: () => void;
}) {
  const [open, setOpen] = useState(false);
  const detailID = useId();
  const caps = route.capability_overrides;
  const restrict = (patch: RoutingRoute['capability_overrides']) => update({ capability_overrides: { ...caps, ...patch }, verified: false });
  const summary = `${route.protocol || '自动桥接'} · ${route.actual_pricing ? '自定义' : '模型'}`;
  const custom = !!(route.protocol || route.actual_pricing || route.upstream_model || route.max_effort || route.verified || caps?.features?.length || caps?.context_window || caps?.max_output_tokens);
  return <>
    <tr className={styles.routeRow} data-inactive={!!route.disabled} data-expanded={open}>
      <td className={styles.routeEnabled}>
        <Checkbox aria-label="启用" isSelected={!route.disabled} isDisabled={disabled || (!!route.disabled && !model?.enabled)} onChange={(enabled) => update({ disabled: !enabled })}>
          <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
        </Checkbox>
      </td>
      <td><Field label="凭证池"><SuggestedInput value={route.pool} options={pools} disabled={disabled} onChange={(pool) => {
        const matches = scopes.filter((s) => s.pool === pool);
        const unique = matches.length === 1 ? matches[0] : undefined;
        const template = unique?.type === 'apikey' ? 'api_key' : unique?.type;
        update({ pool, verified: false, ...(unique && template && isExecutionTemplate(template)
          ? { platform: unique.platform, execution_template: template, protocol: undefined } : {}) });
      }} /></Field></td>
      <td><Field label="实际模型"><Select disabled={disabled} value={route.model} placeholder={route.model || '选择模型'} options={modelOptions}
        onChange={(value) => update({ model: value, upstream_model: undefined, verified: false })} /></Field></td>
      <td><Field label="平台"><Select disabled={disabled} options={platformOptions} value={route.platform}
        onChange={(platform) => update({ platform, protocol: undefined, verified: false })} /></Field></td>
      <td><Field label="执行模板"><Select value={route.execution_template} placeholder="选择模板" options={executionTemplates} disabled={disabled}
        onChange={(execution_template) => {
          if (isExecutionTemplate(execution_template)) update({ execution_template, protocol: undefined, verified: false });
        }} /></Field></td>
      <td className={styles.routeSettings} title={`高级设置 · ${summary}成本`}>
        <Button size="sm" variant="ghost" aria-label="高级设置" aria-expanded={open} aria-controls={open ? detailID : undefined}
          data-custom={custom} onPress={() => setOpen(!open)}>
          <SlidersHorizontal aria-hidden="true" size={14} /><span>{summary}</span>
        </Button>
      </td>
      <td><div className={styles.routeActions}>
        <span title="复制线路"><Button isIconOnly size="sm" variant="ghost" aria-label="复制线路" isDisabled={disabled || full} onPress={copy}><Copy size={14} /></Button></span>
        <span title="删除线路"><Button isIconOnly size="sm" variant="ghost" aria-label="删除线路" isDisabled={disabled} onPress={remove}><Trash2 size={14} /></Button></span>
      </div></td>
    </tr>
    {!validPool(route.pool) && <tr><td className={styles.routeError} colSpan={columns.length} role="alert">池名为 1–64 位小写字母、数字或 . _ -，首位为字母或数字。</td></tr>}
    {open && <tr id={detailID}><td colSpan={columns.length}>
      <div className={styles.routeDetails}>
        <div className={styles.formGrid}>
          <Field label="上游模型"><TextInput value={route.upstream_model ?? ''} placeholder={route.model} disabled={disabled}
            onChange={(v) => update({ upstream_model: v || undefined, verified: false })} /></Field>
          <Field label="出站协议"><SuggestedInput value={route.protocol ?? ''} options={[{ value: 'bps', label: 'BPS' }]} placeholder="自动桥接" disabled={disabled}
            onChange={(v) => update({ protocol: v || undefined, verified: false })} /></Field>
          <Field label="推理上限"><EffortInput value={route.max_effort} emptyLabel="继承模型" disabled={disabled}
            onChange={(max_effort) => update({ max_effort, verified: false })} /></Field>
          <Field label="线路能力" hint="仅收窄"><TagsInput value={caps?.features} disabled={disabled}
            onChange={(features) => restrict({ features: features.length ? features : undefined })} /></Field>
          <Field label="线路上下文窗口"><NumberInput value={caps?.context_window} disabled={disabled} placeholder="继承模型"
            onChange={(context_window) => restrict({ context_window })} /></Field>
          <Field label="线路最大输出 tokens"><NumberInput value={caps?.max_output_tokens} disabled={disabled} placeholder="继承模型"
            onChange={(max_output_tokens) => restrict({ max_output_tokens })} /></Field>
        </div>
        <div className={styles.row}>
          <Toggle checked={!!route.verified} label="模型与档位已核验" disabled={disabled} onChange={(verified) => update({ verified })} />
          <Button size="sm" variant="ghost" isDisabled={disabled || !model} onPress={() => update({ actual_pricing: route.actual_pricing ? undefined : model?.pricing })}>
            {route.actual_pricing ? '恢复模型成本' : '自定义成本'}
          </Button>
        </div>
        {route.actual_pricing && <PriceFields label="上游成本价" pricing={route.actual_pricing} disabled={disabled} onChange={(actual_pricing) => update({ actual_pricing })} />}
      </div>
    </td></tr>}
  </>;
}
