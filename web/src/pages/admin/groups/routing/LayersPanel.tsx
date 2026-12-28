import { Fragment, useEffect, useId, useState, type ReactNode } from 'react';
import { Button, Checkbox, Input } from '@heroui/react';
import { AlertTriangle, ArrowRight, Copy, Plus, SlidersHorizontal, Trash2 } from 'lucide-react';
import { routingApi, type PoolScope, type RouteLayer, type RoutingModel, type RoutingRequest, type RoutingRoute } from '../../../../shared/api/routing';
import { validPool } from '../../../../shared/utils/credentialPool';
import { executionTemplates, isExecutionTemplate, isGPTImageRoute, routesOf, supportsImages, withDefaultProtocol } from '../routingEditor';
import { isImageCost, layerForModel } from './imageRouting';
import { ToolCosts } from './ToolPolicyPanel';
import styles from '../RoutingConfigModal.module.css';
import { EffortInput, Field, NumberInput, PriceFields, Select, SuggestedInput, TagsInput, TextInput, replaceAt, type SelectOption } from './Fields';
import { useRoutingConfirmation } from './Confirmation';
import { RouteRank } from './RouteRank';
import { maxRanks, maxRoutesPerRank, stepRoute } from './routeOrder';

const columns = ['顺位', '启用', '凭证池', '实际模型', '平台', '执行模板', '协议 / 成本', '操作'];

function AttemptInput({ value, onChange, disabled, ariaLabel }: {
  value: number;
  onChange: (value: number) => void;
  disabled: boolean;
  ariaLabel: string;
}) {
  const [prevValue, setPrevValue] = useState(value);
  const [draft, setDraft] = useState(String(value));
  if (prevValue !== value) {
    setPrevValue(value);
    setDraft(String(value));
  }
  function commit(raw: string) {
    const trimmed = raw.trim();
    if (!trimmed) {
      setDraft(String(value));
      return;
    }
    const parsed = Number(trimmed);
    if (!Number.isFinite(parsed)) {
      setDraft(String(value));
      return;
    }
    const clamped = Math.min(32, Math.max(1, Math.round(parsed)));
    setDraft(String(clamped));
    if (clamped !== value) onChange(clamped);
  }
  return (
    <span className={styles.budgetInputGroup}>
      <Input
        className={`${styles.controlInput} ${styles.numericInput} ${styles.budgetInput}`}
        type="number"
        data-show-stepper="true"
        inputMode="numeric"
        min={1}
        max={32}
        step={1}
        aria-label={ariaLabel}
        value={draft}
        disabled={disabled}
        onChange={(event) => {
          const raw = event.target.value;
          setDraft(raw);
          if (!raw.trim()) return;
          const next = Number(raw);
          if (Number.isInteger(next) && next >= 1 && next <= 32 && next !== value) onChange(next);
        }}
        onBlur={() => commit(draft)}
        onKeyDown={(event) => {
          if (event.key === 'Enter') event.currentTarget.blur();
        }}
      />
      <span className={styles.budgetUnit} aria-hidden="true">次</span>
    </span>
  );
}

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
  // Keep identity and same-rank order stable even for DSL routes without IDs.
  const [rows] = useState(() => {
    const keys = new WeakMap<RoutingRoute, number>();
    let next = 0;
    return {
      key(route: RoutingRoute) {
        if (!keys.has(route)) keys.set(route, next++);
        return keys.get(route)!;
      },
      replace(route: RoutingRoute, key: number) { keys.set(route, key); },
    };
  });
  const [scopes, setScopes] = useState<PoolScope[]>([]);
  useEffect(() => {
    let active = true;
    // Suggestions only: editing a portable bundle never requires live accounts.
    void routingApi.pools().then(({ items }) => { if (active) setScopes(items); }).catch(() => {});
    return () => { active = false; };
  }, []);
  const { layers } = request;
  const tableRows = layers.flatMap((layer, index) => {
    const routes = layer.routes.length ? layer.routes : [undefined];
    return routes.map((route, pos) => ({ layer, index, route, pos, key: route ? rows.key(route) : -index - 1 }));
  });
  const modelKey = models.find((m) => m.key === request.key)?.key ?? request.price_model ?? models.find((m) => m.enabled)?.key ?? '';
  const pools = [...new Set(['default', ...scopes.map((s) => s.pool), ...requests.flatMap(routesOf).map((r) => r.pool)])]
    .filter(validPool).map((value) => ({ value, label: value }));
  const platformOptions = [...new Set([...platforms, ...scopes.map((s) => s.platform), ...routesOf(request).map((r) => r.platform), 'openai'])]
    .filter(Boolean).map((value) => ({ value, label: platformName(value) }));
  const modelOptions = models.map((item) => ({ value: item.key, label: item.key + (item.enabled ? '' : '（已停用）') }));
  const sources = requests.filter((r) => r !== request && r.layers.length).map((r) => ({ value: r.key, label: r.key }));
  const allocated = layers.reduce((sum, layer) => sum + layer.max_attempts, 0);
  const overflow = allocated > maxAttempts;

  function setLayerAt(index: number, patch: Partial<RouteLayer>) {
    const target = layers[index];
    if (target) onChange(replaceAt(layers, index, { ...target, ...patch }));
  }

  function removeLayer(index: number) {
    onChange(layers.filter((_, i) => i !== index));
  }

  return <>
    <section className={`${styles.card} ${styles.orchestrationCard}`}>
      <div className={styles.layerToolbar}>
        <div className={styles.requestIdentity}>
          <h4>{request.key}</h4>
          <p className={styles.hint}>售价：{priceSource} · 接口：{request.contract || '无额外条件'}</p>
        </div>
        <div className={styles.layerToolbarActions}>
          {sources.length > 0 && (
            <div className={styles.copyOrchestration}>
              <Select ariaLabel="复制其他请求的编排" value="" placeholder="复制其他请求的编排" disabled={disabled} options={sources} onChange={(key) => {
                const source = requests.find((r) => r.key === key);
                if (!source) return;
                confirm({ title: '复制线路编排？', message: `使用「${key}」的全部线路和顺位替换当前编排，不更改售价或接口。`, confirmLabel: '复制编排',
                  onConfirm: () => onChange(structuredClone(source.layers)) });
              }} />
            </div>
          )}
          <Button size="sm" variant="primary" isDisabled={disabled || layers.length >= maxRanks} onPress={() => onChange([...layers, layerForModel(modelKey, models)])}>
            <Plus size={15} aria-hidden="true" />添加线路
          </Button>
        </div>
      </div>

      <div className={styles.retryBudgetBand} role="region" aria-label="重试与尝试预算">
        <div className={styles.retryBudgetRow}>
          <div className={styles.retryLayerItem}>
            <span className={styles.retryLayerMeta}>
              <span className={styles.retryLayerName}>总尝试上限</span>
            </span>
            <AttemptInput ariaLabel="总尝试上限" value={maxAttempts} disabled={disabled} onChange={onLimitChange} />
          </div>
          <span className={styles.inlineDivider} aria-hidden="true" />
          {layers.length > 0 ? (
            <div className={styles.retryLayerStrip}>
              {layers.map((layer, index) => {
                const name = `顺位 ${index + 1}`;
                return (
                  <Fragment key={index}>
                    {index > 0 && <ArrowRight size={13} className={styles.retryLayerArrow} aria-hidden="true" />}
                    <div className={styles.retryLayerItem} data-primary={index === 0 || undefined}>
                      <span className={styles.retryLayerDot} aria-hidden="true" />
                      <span className={styles.retryLayerMeta}>
                        <span className={styles.retryLayerName}>{name}</span>
                        <small className={styles.retryLayerRole}>{index === 0 ? '首选' : '回退'}</small>
                      </span>
                      <AttemptInput ariaLabel={`${name} 最多尝试`} disabled={disabled} value={layer.max_attempts}
                        onChange={(v) => setLayerAt(index, { max_attempts: v })} />
                    </div>
                  </Fragment>
                );
              })}
            </div>
          ) : (
            <p className={styles.hint}>添加第一条线路作为首选，后续添加的线路依次回退。</p>
          )}
          <div className={styles.budgetSummaryWrap}>
            <span className={styles.budgetSummary} data-overflow={overflow || undefined} tabIndex={overflow ? 0 : undefined}>
              {overflow && <AlertTriangle size={13} aria-hidden="true" />}
              <span>{layers.length ? `已分配 ${allocated} / ${maxAttempts} 次` : `上限 ${maxAttempts} 次`}</span>
            </span>
            {overflow && (
              <p className={styles.budgetWarning} role="status">
                <AlertTriangle size={14} aria-hidden="true" />
                <span>总上限为 {maxAttempts} 次，当前各顺位之和为 {allocated} 次，前面的顺位可能用完预算。</span>
              </p>
            )}
          </div>
        </div>
      </div>
    </section>

    {layers.length > 0 && <div className={styles.routeSheet}>
      <table key={request.key} className={styles.routeTable} aria-label={`${request.key} 线路编排`}>
        <thead><tr>{columns.map((label) => <th key={label} scope="col">{label}</th>)}</tr></thead>
        {tableRows.map(({ layer, index, route, pos, key }) => {
          const setRoutes = (routes: RoutingRoute[]) => setLayerAt(index, { routes });
          if (!route) return <tbody key={key}><tr className={styles.routeRow}>
            <td className={styles.routeRank}>顺位 {index + 1}</td>
            <td colSpan={columns.length - 1}>
              <Button size="sm" variant="ghost" isDisabled={disabled} onPress={() => setRoutes(layerForModel(modelKey, models).routes)}>补充线路</Button>
              <Button size="sm" variant="ghost" isDisabled={disabled} onPress={() => removeLayer(index)}>删除空顺位</Button>
            </td>
          </tr></tbody>;

          return <tbody key={key} data-primary={index === 0 || undefined}>
            <RouteRow route={route} model={models.find((m) => m.key === route.model)}
              rank={<RouteRank layers={layers} index={index} label={`${route.pool} → ${route.model}`} disabled={disabled}
                onStep={(delta) => onChange(stepRoute(layers, index, route, delta, rows.key))} />}
              disabled={disabled} full={layer.routes.length >= maxRoutesPerRank} pools={pools} scopes={scopes} platformOptions={platformOptions} modelOptions={modelOptions}
              update={(patch) => {
                const next = { ...route, ...patch };
                const targetChanged = 'model' in patch || 'upstream_model' in patch || 'platform' in patch || 'execution_template' in patch;
                if (targetChanged && next.protocol === 'images' && isGPTImageRoute(route) && !isGPTImageRoute(next) &&
                  !isImageCost(next.actual_pricing ?? models.find((m) => m.key === next.model)?.pricing)) next.protocol = undefined;
                const updated = targetChanged ? withDefaultProtocol(next) : next;
                rows.replace(updated, key);
                setRoutes(replaceAt(layer.routes, pos, updated));
              }}
              copy={() => setRoutes([...layer.routes, { ...route, id: crypto.randomUUID() }])}
              remove={() => confirm({ title: '删除线路？', message: `${route.pool} → ${route.model}`, confirmLabel: '删除线路',
                onConfirm: () => layer.routes.length === 1 ? removeLayer(index) : setRoutes(layer.routes.filter((_, i) => i !== pos)) })} />
          </tbody>;
        })}
      </table>
    </div>}
  </>;
}

function RouteRow({ rank, route, model, disabled, full, pools, scopes, platformOptions, modelOptions, update, copy, remove }: {
  rank: ReactNode;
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
  const restrict = (patch: RoutingRoute['capability_overrides']) => update({ capability_overrides: { ...caps, ...patch } });
  const image = route.protocol === 'images';
  const imageCost = isImageCost(route.actual_pricing ?? model?.pricing);
  const available = supportsImages(route);
  const summary = `${image ? 'Images' : route.protocol || '自动桥接'} · ${route.actual_pricing ? '自定义' : '模型'}`;
  const protocols = [
    { value: 'chat', label: 'Chat Completions（chat）' },
    { value: 'responses', label: 'Responses（responses）' },
    { value: 'messages', label: 'Anthropic Messages（messages）' },
    { value: 'gemini', label: 'Gemini（gemini）' },
    ...(available ? [{ value: 'images', label: '图片生成 / 编辑（Images）' }] : []),
    { value: 'bps', label: 'BPS' },
  ];
  const custom = !!(route.protocol || route.actual_pricing || route.upstream_model || route.max_effort || caps?.features?.length || caps?.context_window || caps?.max_output_tokens);
  return <>
    <tr className={styles.routeRow} data-inactive={!!route.disabled} data-expanded={open}>
      {rank}
      <td className={styles.routeEnabled}>
        <Checkbox aria-label="启用" isSelected={!route.disabled} isDisabled={disabled || (!!route.disabled && !model?.enabled)} onChange={(enabled) => update({ disabled: !enabled })}>
          <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
        </Checkbox>
      </td>
      <td><Field label="凭证池"><SuggestedInput value={route.pool} options={pools} disabled={disabled} onChange={(pool) => {
        const matches = scopes.filter((s) => s.pool === pool);
        const unique = matches.length === 1 ? matches[0] : undefined;
        const template = unique?.type === 'apikey' ? 'api_key' : unique?.type;
        update({ pool, ...(unique && template && isExecutionTemplate(template) &&
          (unique.platform !== route.platform || template !== route.execution_template)
          ? { platform: unique.platform, execution_template: template, protocol: undefined } : {}) });
      }} /></Field></td>
      <td><Field label="实际模型"><Select disabled={disabled} value={route.model} placeholder={route.model || '选择模型'} options={modelOptions}
        onChange={(value) => update({ model: value, upstream_model: undefined })} /></Field></td>
      <td><Field label="平台"><Select disabled={disabled} options={platformOptions} value={route.platform}
        onChange={(platform) => update({ platform, protocol: undefined })} /></Field></td>
      <td><Field label="执行模板"><Select value={route.execution_template} placeholder="选择模板" options={executionTemplates} disabled={disabled}
        onChange={(execution_template) => {
          if (isExecutionTemplate(execution_template)) update({ execution_template, protocol: undefined });
        }} /></Field></td>
      <td className={styles.routeSettings} title={`高级设置 · ${summary}成本`}>
        <Button size="sm" variant="ghost" aria-label="高级设置" aria-expanded={open} aria-controls={open ? detailID : undefined}
          data-custom={custom} onPress={() => {
            if (!open && !disabled && !route.protocol && available && isGPTImageRoute(route)) update({ protocol: 'images' });
            setOpen(!open);
          }}>
          <SlidersHorizontal aria-hidden="true" size={14} /><span>{summary}</span>
        </Button>
      </td>
      <td><div className={styles.routeActions}>
        <span title="复制为同级线路"><Button isIconOnly size="sm" variant="ghost" aria-label="复制线路" isDisabled={disabled || full} onPress={copy}><Copy size={14} /></Button></span>
        <span title="删除线路"><Button isIconOnly size="sm" variant="ghost" aria-label="删除线路" isDisabled={disabled} onPress={remove}><Trash2 size={14} /></Button></span>
      </div></td>
    </tr>
    {!validPool(route.pool) && <tr><td className={styles.routeError} colSpan={columns.length} role="alert">池名为 1–64 位小写字母、数字或 . _ -，首位为字母或数字。</td></tr>}
    {!route.disabled && route.platform === 'openai' && (available ? image && !imageCost : image || imageCost) && <tr><td colSpan={columns.length}>
      <div className={styles.row}>
        {!available ? <span className={styles.error}>OpenAI 图片接口需选择 API Key 执行模板。</span>
          : <span className={styles.error}>请将{route.actual_pricing ? '自定义成本' : `实际模型「${route.model}」的模型价`}切换为「按图片计费」。</span>}
      </div>
    </td></tr>}
    {open && <tr id={detailID}><td colSpan={columns.length}>
      <div className={styles.routeDetails}>
        <div className={styles.formGrid}>
          <Field label="上游模型"><TextInput value={route.upstream_model ?? ''} placeholder={route.model} disabled={disabled}
            onChange={(v) => update({ upstream_model: v || undefined })} /></Field>
          <Field label="出站协议" hint="留空自动桥接；指定协议须由执行模板支持。"><SuggestedInput value={route.protocol ?? ''} options={protocols} placeholder="自动桥接" disabled={disabled}
            onChange={(v) => update({ protocol: v || undefined })} /></Field>
          <Field label="推理上限"><EffortInput value={route.max_effort} emptyLabel="继承模型" disabled={disabled}
            onChange={(max_effort) => update({ max_effort })} /></Field>
          <Field label="线路能力" hint="仅收窄"><TagsInput value={caps?.features} disabled={disabled}
            onChange={(features) => restrict({ features: features.length ? features : undefined })} /></Field>
          <Field label="线路上下文窗口"><NumberInput value={caps?.context_window} disabled={disabled} placeholder="继承模型"
            onChange={(context_window) => restrict({ context_window })} /></Field>
          <Field label="线路最大输出 tokens"><NumberInput value={caps?.max_output_tokens} disabled={disabled} placeholder="继承模型"
            onChange={(max_output_tokens) => restrict({ max_output_tokens })} /></Field>
        </div>
        <div className={styles.row}>
          <Button size="sm" variant="ghost" isDisabled={disabled || !model} onPress={() => update({ actual_pricing: route.actual_pricing ? undefined : model?.pricing })}>
            {route.actual_pricing ? '恢复模型成本' : '自定义成本'}
          </Button>
        </div>
        {!image && <ToolCosts value={route.tool_costs} disabled={disabled} onChange={(tool_costs) => update({ tool_costs })} />}
        {route.actual_pricing && <PriceFields label="上游成本价" modelKey={route.model} pricing={route.actual_pricing} disabled={disabled} onChange={(actual_pricing) => update({ actual_pricing })} />}
      </div>
    </td></tr>}
  </>;
}
