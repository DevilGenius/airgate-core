import { meteredTools } from '../../../shared/toolPolicies';
import modelDefaults from './routing/modelDefaults.json';
import type {
  RoutingCatalog,
  RoutingModel,
  RoutingPricing,
  RoutingRequest,
  RoutingRoute,
  RouteLayer,
} from '../../../shared/api/routing';

export const efforts = ['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];
export const priceDimensions = [
  { id: 'input', label: '输入' },
  { id: 'output', label: '输出' },
  { id: 'cache_read', label: '缓存读取' },
  { id: 'cache_write', label: '缓存写入' },
] as const;
export const emptyCatalog = (): RoutingCatalog => ({
  models: [],
  requests: [],
  contracts: [],
});
const modelKeys = new Intl.Collator('en', { numeric: true, sensitivity: 'base' });

// Sort the view, not the DSL. Editors and cross-tab links use the original indices.
export function modelOrder(items: readonly { key: string }[]) {
  return items.map((_, index) => index).sort((a, b) => {
    const left = items[a]!.key;
    const right = items[b]!.key;
    return modelKeys.compare(right, left) || (left > right ? -1 : left < right ? 1 : 0);
  });
}

export const canonicalKey = (value: string) => value.trim().toLowerCase();
export const formatRouting = (value: unknown) => JSON.stringify(value, null, 2);
export const uniqueKey = (prefix: string, used: Iterable<string>) => {
  const keys = new Set(used);
  let index = 1;
  while (keys.has(`${prefix}-${index}`)) index++;
  return `${prefix}-${index}`;
};
export function timestampConfigName(now = new Date()) {
  const pad = (value: number) => String(value).padStart(2, '0');
  return `配置-${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
}
const { tokens, images } = modelDefaults;
const tokenPresets = [...tokens.models].sort((a, b) => b.prefix.length - a.prefix.length);
function tokenPreset(key: string) {
  const id = canonicalKey(key);
  return tokenPresets.find(({ prefix }) => id.startsWith(prefix));
}

export const defaultPricing = (amount = '0'): RoutingPricing => ({
  currency: 'USD',
  meter_scheme: 'auto',
  meter_scheme_version: 1,
  rates: priceDimensions.map(({ id }) => ({ dimension: id, amount, per: tokens.per })),
});
export const imageMeter = 'openai.images.outputs';
export const imageDimension = 'output_images';
export const isGPTImage = (key: string) => canonicalKey(key).startsWith(images.prefix);
export const imagePricing = (): RoutingPricing => ({
  currency: 'USD', meter_scheme: imageMeter, meter_scheme_version: 1,
  rates: [{ dimension: imageDimension, amount: images.amount, per: '1' }],
});

// Keep decimal prices as strings and materialize separate, editable DSL cards.
export function tokenPricingForKey(key: string): RoutingPricing | undefined {
  const preset = tokenPreset(key);
  if (!preset) return;
  const rates = (amounts: typeof preset.standard) => priceDimensions.map(({ id }) =>
    ({ dimension: id, amount: amounts[id], per: tokens.per }));
  const { sum, from } = tokens.long_context;
  return {
    currency: 'USD', meter_scheme: 'auto', meter_scheme_version: 1,
    rates: rates(preset.standard),
    tiering: { sum: [...sum], bands: [{ from, rates: rates(preset.long) }] },
  };
}

function presetPricing(key: string) {
  return isGPTImage(key) ? imagePricing() : tokenPricingForKey(key);
}

// Re-select defaults on rename only while the entire rate card is still a preset.
// A manual price, meter, condition or tier must survive a change of model ID.
export function pricingForKey(key: string, price = defaultPricing(''), previousKey = '') {
  const next = presetPricing(key);
  if (!next) return price;
  const previous = presetPricing(previousKey);
  if (previous) return JSON.stringify(price) === JSON.stringify(previous) ? next : price;
  if (price.currency !== 'USD' || price.meter_scheme !== 'auto' || price.tiering) return price;
  const untouched = price.rates.length === priceDimensions.length && priceDimensions.every(({ id }) =>
    price.rates.some(rate => rate.dimension === id && !rate.when && rate.per === tokens.per && (rate.amount === '0' || rate.amount === '')));
  return untouched ? next : price;
}

function modelWithKey(model: RoutingModel, key: string): RoutingModel {
  const next = { ...model, key, pricing: pricingForKey(key, model.pricing, model.key) };
  const preset = tokenPreset(key);
  if (!preset && !isGPTImage(key)) return next;
  const previous = tokenPreset(model.key);
  const previousEffort = previous && (previous.max_effort ?? tokens.max_effort);
  if (model.context_window == null || (previous && model.context_window === tokens.context_window)) {
    next.context_window = preset && tokens.context_window;
  }
  if (model.max_output_tokens == null || (previous && model.max_output_tokens === tokens.max_output_tokens)) {
    next.max_output_tokens = preset && tokens.max_output_tokens;
  }
  if (!model.profile?.max_effort || model.profile.max_effort === previousEffort) {
    const max_effort = preset && (preset.max_effort ?? tokens.max_effort);
    if (max_effort || previousEffort) next.profile = { ...model.profile, max_effort };
  }
  return next;
}

export const newModel = (key = ''): RoutingModel => modelWithKey({ key: '', enabled: true, pricing: defaultPricing() }, key);
export const executionTemplates = [
  { value: 'api_key', label: 'API Key' },
  { value: 'oauth', label: 'OAuth' },
] as const;
export const isExecutionTemplate = (name: string): name is typeof executionTemplates[number]['value'] =>
  executionTemplates.some(({ value }) => value === name);
export function supportsImages(route: RoutingRoute) {
  return route.platform === 'openai' && route.execution_template === 'api_key';
}

export function isGPTImageRoute(route: RoutingRoute) {
  return isGPTImage(route.model) || isGPTImage(route.upstream_model ?? '');
}

export function withDefaultProtocol(route: RoutingRoute): RoutingRoute {
  return !route.protocol && supportsImages(route) && isGPTImageRoute(route) ? { ...route, protocol: images.protocol } : route;
}

export const newRoute = (model: string, platform = 'openai', execution_template: RoutingRoute['execution_template'] = 'api_key'): RoutingRoute => withDefaultProtocol({
  id: crypto.randomUUID(), pool: 'default', model, platform, execution_template,
});
export const newLayer = (model: string): RouteLayer => ({ max_attempts: 1, routes: [newRoute(model)] });
export const routesOf = (request: RoutingRequest) => request.layers.flatMap((layer) => layer.routes);
export const mapRoutes = (request: RoutingRequest, fn: (route: RoutingRoute) => RoutingRoute): RoutingRequest => ({
  ...request, layers: request.layers.map((layer) => ({ ...layer, routes: layer.routes.map(fn) })),
});
export const baseRate = (price: RoutingPricing, dimension: string) =>
  price.rates.find((rate) => rate.dimension === dimension && !rate.when);
export const conditionalRateCount = (price: RoutingPricing) => price.rates.filter((rate) => rate.when).length;
export function setBaseRate(price: RoutingPricing, dimension: string, amount: string) {
  const prev = baseRate(price, dimension);
  return {
    ...price,
    rates: prev
      ? price.rates.map((rate) => (rate === prev ? { ...rate, amount } : rate))
      : [...price.rates, { dimension, amount, per: tokens.per }],
  };
}
const object = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value);
const strings = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((item) => typeof item === 'string');
const optionalStrings = (...values: unknown[]) => values.every((value) => value === undefined || typeof value === 'string');
const isPricing = (value: unknown): value is RoutingPricing =>
  object(value) && typeof value.currency === 'string' &&
  ((value.meter_scheme === undefined && value.meter_scheme_version === undefined) ||
    (value.meter_scheme === 'auto' && (value.meter_scheme_version === undefined || value.meter_scheme_version === 1)) ||
    (typeof value.meter_scheme === 'string' && value.meter_scheme !== 'auto' && !!value.meter_scheme.trim() &&
      typeof value.meter_scheme_version === 'number' && Number.isInteger(value.meter_scheme_version) && value.meter_scheme_version > 0)) &&
  Array.isArray(value.rates) && value.rates.every((rate) =>
    object(rate) && typeof rate.dimension === 'string' && typeof rate.amount === 'string' && typeof rate.per === 'string' &&
    (rate.when === undefined || object(rate.when) && Object.values(rate.when).every((entry) => typeof entry === 'string')),
  );
const amount = (value: unknown) => typeof value === 'string' && value.length <= 96 && /^(0|[1-9]\d*)(\.\d+)?$/.test(value);
function validateTools(policies: unknown) {
  if (policies === undefined) return;
  if (!object(policies) || Object.keys(policies).length > 64) throw Error('工具策略应为不超过 64 项的对象');
  for (const [name, rule] of Object.entries(policies)) {
    if (!/^[a-z][a-z0-9_]{0,63}$/.test(name) || !object(rule)) throw Error(`工具 ${name} 的策略格式无效`);
    if (rule.action === 'bill') {
      if (!meteredTools.includes(name) || !amount(rule.price) || !amount(rule.cost) || typeof rule.per !== 'string' ||
        !/^[1-9]\d{0,95}$/.test(rule.per) || Object.keys(rule).length !== 4) throw Error(`工具 ${name} 需要有效的售价、成本和计量单位`);
    } else if (!['strip', 'deny'].includes(String(rule.action)) || Object.keys(rule).length !== 1) throw Error(`工具 ${name} 的策略无效`);
  }
}
function validateToolCosts(costs: unknown) {
  if (costs !== undefined && (!object(costs) || Object.entries(costs).some(([name, value]) => !meteredTools.includes(name) || !amount(value))))
    throw Error('工具成本格式无效');
}
// Compare form defaults like omitted optional fields, without rewriting the DSL.
// Object key order is irrelevant; array order (especially fallback routes) is not.
export function routingComparisonKey(catalog: RoutingCatalog) {
  const { models, requests, contracts } = catalog;
  return JSON.stringify({
    ...catalog, bundle_id: 0,
    models: models.map(model => ({
      ...model, display_name: model.display_name ?? '',
      profile: { ...model.profile, series: model.profile?.series ?? '', edition: model.profile?.edition ?? '',
        max_effort: model.profile?.max_effort ?? '', tags: model.profile?.tags ?? [] },
    })),
    contracts: contracts.map(contract => ({
      ...contract, series: contract.series ?? '', edition: contract.edition ?? '', min_effort: contract.min_effort ?? '',
      tags: contract.tags ?? [], cognition_passed: contract.cognition_passed ?? false, min_success_rate: contract.min_success_rate ?? 0,
    })),
    requests: requests.map(request => ({
      ...request, contract: request.contract ?? '',
      layers: request.layers.map(layer => ({
        ...layer, routes: layer.routes.map(route => ({
          ...route, disabled: route.disabled ?? false, upstream_model: route.upstream_model ?? '',
          protocol: route.protocol ?? '', max_effort: route.max_effort ?? '',
          capability_overrides: { ...route.capability_overrides, features: route.capability_overrides?.features ?? [] },
        })),
      })),
    })),
  }, (_, value: unknown) => object(value)
    ? Object.fromEntries(Object.keys(value).sort().map(key => [key, value[key]])) : value);
}

export function parseCatalog(text: string): RoutingCatalog {
  if (new TextEncoder().encode(text).length > 16 * 1024 * 1024) throw Error('配置超过 16 MiB');
  const value: unknown = JSON.parse(text);
  if (!object(value)) throw Error('配置必须是 JSON 对象');
  const sections = ['models', 'requests', 'contracts'] as const;
  for (const key of Object.keys(value))
    if (![...sections, 'policy_snapshot', 'bundle_id', 'tool_policies'].includes(key)) throw Error(`未知配置字段 ${key}`);
  for (const key of sections)
    if (!Array.isArray(value[key]) || !value[key].every((item) => object(item) && typeof item.key === 'string'))
      throw Error(`${key} 必须是具备 key 的对象数组`);
  const catalog = value as unknown as RoutingCatalog;
  validateTools(catalog.tool_policies);
  for (const model of catalog.models) {
    validateToolCosts(model.tool_costs);
    if ('requestable' in model) throw Error('实际模型不能自行公开请求名');
    if (!isPricing(model.pricing)) throw Error(`实际模型 ${model.key} 的定价格式无效`);
    if (!optionalStrings(model.display_name, model.description) || (model.profile !== undefined && (
      !object(model.profile) || !optionalStrings(model.profile.series, model.profile.edition, model.profile.max_effort) ||
      (model.profile.tags !== undefined && !strings(model.profile.tags))
    ))) throw Error(`实际模型 ${model.key} 的资料格式无效`);
  }
  for (const request of catalog.requests) {
    validateTools(request.tool_policies);
    if (request.pricing !== undefined && (!isPricing(request.pricing) || request.price_model !== undefined))
      throw Error(`请求模型 ${request.key} 的自定义售价无效或与售价来源冲突`);
    if (request.price_model !== undefined && (typeof request.price_model !== 'string' || !request.price_model.trim()))
      throw Error(`请求模型 ${request.key} 的售价来源无效`);
    if (Object.keys(request).some((key) => !['key', 'price_model', 'pricing', 'contract', 'layers', 'tool_policies'].includes(key)) ||
      !optionalStrings(request.contract) || !Array.isArray(request.layers)) throw Error(`请求模型 ${request.key} 的路由设置格式无效`);
    for (const layer of request.layers) {
      if (!object(layer) || Object.keys(layer).some((key) => !['max_attempts', 'routes'].includes(key)) ||
        !Number.isInteger(layer.max_attempts) || layer.max_attempts < 1 || layer.max_attempts > 32 || !Array.isArray(layer.routes))
        throw Error(`请求模型 ${request.key} 的顺位或尝试次数无效`);
      for (const route of layer.routes) {
        if (!object(route) || Object.keys(route).some((key) => !['id', 'pool', 'model', 'platform', 'execution_template', 'disabled',
          'capability_overrides', 'upstream_model', 'protocol', 'max_effort', 'actual_pricing', 'tool_costs'].includes(key)) ||
          typeof route.model !== 'string' || typeof route.pool !== 'string' || typeof route.platform !== 'string' ||
          typeof route.execution_template !== 'string' || !optionalStrings(route.id, route.upstream_model, route.protocol, route.max_effort) ||
          (route.disabled !== undefined && typeof route.disabled !== 'boolean') ||
          (route.capability_overrides !== undefined && !object(route.capability_overrides))) throw Error(`请求模型 ${request.key} 的线路接入设置格式无效`);
        if (route.execution_template !== '' && !isExecutionTemplate(route.execution_template))
          throw Error(`请求模型 ${request.key} 的 execution_template 只能是 api_key 或 oauth`);
        validateToolCosts(route.tool_costs);
        const caps = route.capability_overrides;
        if (caps && ((caps.features !== undefined && !strings(caps.features)) ||
          [caps.context_window, caps.max_output_tokens].some((v) => v !== undefined && !Number.isSafeInteger(v))))
          throw Error(`请求模型 ${request.key} 的线路能力设置格式无效`);
        if (route.actual_pricing !== undefined && !isPricing(route.actual_pricing)) throw Error('线路成本价格式无效');
      }
    }
  }
  for (const contract of catalog.contracts)
    if (Object.keys(contract).some((key) => !['key', 'series', 'edition', 'min_effort', 'tags', 'min_success_rate', 'cognition_passed'].includes(key)) ||
      (contract.cognition_passed !== undefined && typeof contract.cognition_passed !== 'boolean') ||
      (contract.min_success_rate !== undefined && (typeof contract.min_success_rate !== 'number' || contract.min_success_rate < 0 || contract.min_success_rate > 1)) ||
      !optionalStrings(contract.series, contract.edition, contract.min_effort) || (contract.tags !== undefined && !strings(contract.tags)))
      throw Error(`接口 ${contract.key} 的模型条件格式无效`);
  return catalog;
}
export function priceModel(request: RoutingRequest) {
  return request.pricing ? undefined : request.price_model ?? request.key;
}

export function renameModel(catalog: RoutingCatalog, index: number, key: string) {
  const source = catalog.models[index];
  if (!source) return catalog;
  const old = source.key;
  const renamed = modelWithKey(source, key);
  const leavingImages = isGPTImage(old) && !isGPTImage(key) && renamed.pricing !== source.pricing;
  function renameRoute(route: RoutingRoute) {
    if (!old || route.model !== old) return route;
    const next = { ...route, model: key };
    if (leavingImages && !route.actual_pricing && supportsImages(route) && route.protocol === images.protocol) {
      next.protocol = undefined;
    }
    return withDefaultProtocol(next);
  }
  return {
    ...catalog,
    models: catalog.models.map((model, pos) => pos === index ? renamed : model),
    requests: catalog.requests.map((request) => ({
      ...mapRoutes(request, renameRoute),
      price_model: old && priceModel(request) === old ? key : request.price_model,
    })),
  };
}
export function removeModel(catalog: RoutingCatalog, index: number) {
  const removed = catalog.models[index];
  if (!removed) return catalog;
  const { key } = removed;
  return {
    ...catalog,
    models: catalog.models.filter((_, pos) => pos !== index),
    requests: catalog.requests.flatMap((request) => {
      const layers = request.layers.map((layer) => ({ ...layer, routes: layer.routes.filter((r) => r.model !== key) }))
        .filter((layer) => layer.routes.length);
      if (request.layers.length && !layers.length) return [];
      // Never let deleting a referenced price silently switch the sale price.
      return priceModel(request) === key
        ? [{ ...request, layers, price_model: undefined, pricing: removed.pricing }]
        : [{ ...request, layers }];
    }),
  };
}
