import type {
  RoutingCatalog,
  RoutingModel,
  RoutingPricing,
  RoutingRequest,
  RoutingTarget,
} from '../../../shared/api/routing';

export const efforts = ['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];
export const priceDimensions = [
  { id: 'input', label: '输入' },
  { id: 'output', label: '输出' },
  { id: 'cache_read', label: '缓存读取' },
  { id: 'cache_write', label: '缓存写入' },
];
export const emptyCatalog = (): RoutingCatalog => ({
  models: [],
  targets: [],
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
export const defaultPricing = (amount = '0'): RoutingPricing => ({
  currency: 'USD',
  meter_scheme: 'auto',
  meter_scheme_version: 1,
  rates: priceDimensions.map(({ id }) => ({ dimension: id, amount, per: '1000000' })),
});
export const newModel = (): RoutingModel => ({ key: '', enabled: true, pricing: defaultPricing() });
export const newTarget = (platform = 'openai', execution_template = 'api_key'): RoutingTarget => ({
  key: '',
  model_key: '',
  platform,
  execution_template,
  enabled: true,
  upstream_model: '',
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
      : [...price.rates, { dimension, amount, per: '1000000' }],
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
export function parseCatalog(text: string): RoutingCatalog {
  if (new TextEncoder().encode(text).length > 16 * 1024 * 1024) throw Error('配置超过 16 MiB');
  const value: unknown = JSON.parse(text);
  if (!object(value)) throw Error('配置必须是 JSON 对象');
  const sections = ['models', 'targets', 'requests', 'contracts'] as const;
  for (const key of Object.keys(value))
    if (![...sections, 'policy_snapshot', 'bundle_id'].includes(key)) throw Error(`未知配置字段 ${key}`);
  for (const key of sections)
    if (!Array.isArray(value[key]) || !value[key].every((item) => object(item) && typeof item.key === 'string'))
      throw Error(`${key} 必须是具备 key 的对象数组`);
  const catalog = value as unknown as RoutingCatalog;
  for (const model of catalog.models) {
    if ('requestable' in model) throw Error('实际模型不能自行公开请求名');
    if (!isPricing(model.pricing)) throw Error(`实际模型 ${model.key} 的定价格式无效`);
    if (!optionalStrings(model.display_name, model.description) || (model.profile !== undefined && (
      !object(model.profile) || !optionalStrings(model.profile.series, model.profile.edition, model.profile.max_effort) ||
      (model.profile.tags !== undefined && !strings(model.profile.tags))
    ))) throw Error(`实际模型 ${model.key} 的资料格式无效`);
  }
  for (const target of catalog.targets) {
    for (const key of Object.keys(target))
      if (!['key', 'enabled', 'model_key', 'platform', 'execution_template', 'capability_overrides',
        'upstream_model', 'protocol', 'verified', 'max_effort', 'actual_pricing'].includes(key))
        throw Error(`线路字段 ${key} 无效；账号授权仅由分组管理`);
    if (typeof target.platform !== 'string' || typeof target.execution_template !== 'string' ||
      typeof target.model_key !== 'string' || typeof target.upstream_model !== 'string' || typeof target.enabled !== 'boolean' ||
      (target.verified !== undefined && typeof target.verified !== 'boolean') ||
      (target.capability_overrides !== undefined && !object(target.capability_overrides)) ||
      !optionalStrings(target.protocol, target.max_effort))
      throw Error(`线路 ${target.key} 的接入设置格式无效`);
    if (target.actual_pricing !== undefined && !isPricing(target.actual_pricing))
      throw Error(`线路 ${target.key} 的成本价格式无效`);
  }
  for (const request of catalog.requests) {
    if (request.pricing !== undefined && (!isPricing(request.pricing) || request.price_model !== undefined))
      throw Error(`请求模型 ${request.key} 的自定义售价无效或与售价来源冲突`);
    if (request.price_model !== undefined && (typeof request.price_model !== 'string' || !request.price_model.trim()))
      throw Error(`请求模型 ${request.key} 的售价来源无效`);
    if ((request.credential_types !== undefined && (!strings(request.credential_types) || !request.credential_types.length || request.credential_types.some((type) => !['apikey', 'oauth', 'session_key'].includes(type)))) || (request.models !== undefined && !strings(request.models)) || !optionalStrings(request.contract))
      throw Error(`请求模型 ${request.key} 的路由设置格式无效`);
  }
  for (const contract of catalog.contracts)
    if ((contract.min_success_rate !== undefined && (typeof contract.min_success_rate !== 'number' || contract.min_success_rate < 0 || contract.min_success_rate > 1)) ||
      !optionalStrings(contract.series, contract.edition, contract.min_effort) || (contract.tags !== undefined && !strings(contract.tags)))
      throw Error(`接口 ${contract.key} 的模型条件格式无效`);
  return catalog;
}
export function priceModel(request: RoutingRequest) {
  return request.pricing ? undefined : request.price_model ?? request.key;
}

export function renameModel(catalog: RoutingCatalog, index: number, key: string) {
  const old = catalog.models[index]?.key;
  return {
    ...catalog,
    models: catalog.models.map((model, pos) => (pos === index ? { ...model, key } : model)),
    targets: catalog.targets.map((target) =>
      old && target.model_key === old ? { ...target, model_key: key } : target,
    ),
    requests: catalog.requests.map((request) => ({
      ...request,
      price_model: old && priceModel(request) === old ? key : request.price_model,
      models: request.models?.map((model) => (old && model === old ? key : model)),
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
    targets: catalog.targets.filter((target) => target.model_key !== key),
    requests: catalog.requests.flatMap((request) => {
      const models = request.models?.filter((model) => model !== key);
      if (request.models?.length && !models?.length) return [];
      // Never let deleting a referenced price silently switch the sale price.
      return priceModel(request) === key
        ? [{ ...request, models, price_model: undefined, pricing: removed.pricing }]
        : [{ ...request, models }];
    }),
  };
}
