import type {
  RoutingCatalog,
  RoutingChannel,
  RoutingModel,
  RoutingPricing,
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
  channels: [],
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
export const defaultPricing = (): RoutingPricing => ({
  currency: 'USD',
  meter_scheme: 'openai.api.tokens',
  meter_scheme_version: 1,
  rates: priceDimensions.map(({ id }) => ({ dimension: id, amount: '0', per: '1000000' })),
});
export const newModel = (): RoutingModel => ({ key: '', enabled: true, pricing: defaultPricing() });
export const newChannel = (platform = 'openai'): RoutingChannel => ({
  key: '',
  platform,
  enabled: true,
  execution_template: 'api_key',
});
export const newTarget = (): RoutingTarget => ({
  key: '',
  model_key: '',
  channel_key: '',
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
  object(value) && typeof value.currency === 'string' && typeof value.meter_scheme === 'string' &&
  typeof value.meter_scheme_version === 'number' && Array.isArray(value.rates) && value.rates.every((rate) =>
    object(rate) && typeof rate.dimension === 'string' && typeof rate.amount === 'string' && typeof rate.per === 'string' &&
    (rate.when === undefined || object(rate.when) && Object.values(rate.when).every((entry) => typeof entry === 'string')),
  );
export function parseCatalog(text: string): RoutingCatalog {
  if (new TextEncoder().encode(text).length > 16 * 1024 * 1024) throw Error('配置超过 16 MiB');
  const value: unknown = JSON.parse(text);
  if (!object(value)) throw Error('配置必须是 JSON 对象');
  const sections = ['models', 'channels', 'targets', 'requests', 'contracts'] as const;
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
  for (const channel of catalog.channels) {
    for (const key of Object.keys(channel))
      if (
        ![
          'key',
          'enabled',
          'platform',
          'display_name',
          'execution_template',
          'endpoint_config',
          'capability_overrides',
        ].includes(key)
      )
        throw Error(`渠道字段 ${key} 无效；账号授权仅由分组管理`);
    if (typeof channel.execution_template !== 'string' || typeof channel.platform !== 'string' ||
      !optionalStrings(channel.display_name) || (channel.endpoint_config !== undefined &&
        (!object(channel.endpoint_config) || !optionalStrings(channel.endpoint_config.endpoint) || Object.keys(channel.endpoint_config).some((k) => k !== 'endpoint'))))
      throw Error(`渠道 ${channel.key} 的接入设置格式无效`);
  }
  for (const target of catalog.targets) {
    if (!optionalStrings(target.model_key, target.channel_key, target.upstream_model, target.protocol, target.max_effort))
      throw Error(`线路 ${target.key} 的接入设置格式无效`);
    if (target.actual_pricing !== undefined && !isPricing(target.actual_pricing))
      throw Error(`线路 ${target.key} 的成本价格式无效`);
  }
  for (const request of catalog.requests)
    if ((request.credential_types !== undefined && (!strings(request.credential_types) || !request.credential_types.length || request.credential_types.some((type) => !['apikey', 'oauth', 'session_key'].includes(type)))) || (request.models !== undefined && !strings(request.models)) || !optionalStrings(request.contract))
      throw Error(`请求模型 ${request.key} 的路由设置格式无效`);
  for (const contract of catalog.contracts)
    if ((contract.min_success_rate !== undefined && (typeof contract.min_success_rate !== 'number' || contract.min_success_rate < 0 || contract.min_success_rate > 1)) ||
      !optionalStrings(contract.series, contract.edition, contract.min_effort) || (contract.tags !== undefined && !strings(contract.tags)))
      throw Error(`接口 ${contract.key} 的模型条件格式无效`);
  return catalog;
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
      models: request.models?.map((model) => (old && model === old ? key : model)),
    })),
  };
}
export function renameChannel(catalog: RoutingCatalog, index: number, key: string) {
  const old = catalog.channels[index]?.key;
  return {
    ...catalog,
    channels: catalog.channels.map((channel, pos) => (pos === index ? { ...channel, key } : channel)),
    targets: catalog.targets.map((target) =>
      old && target.channel_key === old ? { ...target, channel_key: key } : target,
    ),
  };
}
export function removeModel(catalog: RoutingCatalog, index: number) {
  const key = catalog.models[index]?.key;
  return {
    ...catalog,
    models: catalog.models.filter((_, pos) => pos !== index),
    targets: catalog.targets.filter((target) => target.model_key !== key),
    requests: catalog.requests.flatMap((request) => {
      if (!request.models?.includes(key ?? '')) return [request];
      const models = request.models.filter((model) => model !== key);
      return models.length ? [{ ...request, models }] : [];
    }),
  };
}
export function removeChannel(catalog: RoutingCatalog, index: number) {
  return {
    ...catalog,
    channels: catalog.channels.filter((_, pos) => pos !== index),
    targets: catalog.targets.filter((target) => target.channel_key !== catalog.channels[index]?.key),
  };
}
