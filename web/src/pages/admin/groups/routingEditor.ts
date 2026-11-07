import type {
  RoutingCatalog,
  RoutingChannel,
  RoutingDraft,
  RoutingModel,
  RoutingPricing,
  RoutingRate,
  RoutingRule,
  RoutingTarget,
} from '../../../shared/api/routing';

export const catalogSections = ['models', 'channels', 'targets'] as const;
export type CatalogSection = typeof catalogSections[number];

/** The four buckets reported by the OpenAI-compatible token scheme. */
export const priceDimensions = [
  { id: 'input', label: '输入' },
  { id: 'output', label: '输出' },
  { id: 'cache_read', label: '缓存读取' },
  { id: 'cache_write', label: '缓存写入' },
] as const;

export function emptyCatalog(): RoutingCatalog {
  return { models: [], channels: [], targets: [], dsl: { version: 1, unmatched: 'reject', rules: [] }, authorized_targets: [] };
}

export function timestampConfigName(now = new Date()): string {
  const pad = (value: number) => String(value).padStart(2, '0');
  return `配置-${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
}

export function formatRouting(value: unknown): string {
  return JSON.stringify(value, null, 2);
}

export function defaultPricing(): RoutingPricing {
  return {
    currency: 'USD',
    meter_scheme: 'openai.api.tokens',
    meter_scheme_version: 1,
    rates: priceDimensions.map(item => ({ dimension: item.id, amount: '0', per: '1000000' })),
  };
}

// Shape validation only. Semantic/price/capability validation belongs to Core.
export function parseCatalog(text: string): RoutingCatalog {
  if (new TextEncoder().encode(text).length > 16 * 1024 * 1024) throw new Error('配置包不能超过 16 MiB');
  const value: unknown = JSON.parse(text);
  if (!isObject(value)) throw new Error('配置包必须是 JSON 对象');
  const visit = (node: unknown, depth: number): void => {
    if (depth > 24) throw new Error('配置嵌套超过编辑器上限');
    if (Array.isArray(node)) node.forEach(item => visit(item, depth + 1));
    else if (isObject(node)) Object.values(node).forEach(item => visit(item, depth + 1));
  };
  visit(value, 0);
  for (const section of catalogSections) {
    if (!Array.isArray(value[section]) || !value[section].every(isObject)) {
      throw new Error(`${section} 必须是对象数组`);
    }
  }
  if (Array.isArray(value.prices)) {
    throw new Error('配置包仍包含已移除的 prices；当前版本的模型必须自带 pricing');
  }
  for (const model of value.models as RoutingModel[]) {
    if (!isObject(model.pricing) || !Array.isArray(model.pricing.rates)) {
      throw new Error(`模型 ${String(model.key || '（未命名）')} 缺少内联 pricing，旧版配置不可再编辑`);
    }
  }
  const channelFields = new Set(['key', 'display_name', 'enabled', 'platform', 'execution_template', 'endpoint_config', 'allowed_protocols', 'capability_overrides']);
  for (const channel of value.channels as Record<string, unknown>[]) {
    for (const key of Object.keys(channel)) {
      if (!channelFields.has(key)) throw new Error(`渠道包含不支持的字段 ${key}；账号授权仅由分组管理`);
    }
    if (typeof channel.execution_template !== 'string' || !channel.execution_template.trim()) throw new Error('渠道需要 execution_template');
  }
  if ('configs' in value || 'groups' in value) throw new Error('configs/groups 已移除；Bundle 直接包含 dsl，分组独立绑定已发布版本');
  if (!isObject(value.dsl) || value.dsl.version !== 1 || !Array.isArray(value.dsl.rules)) throw new Error('需要 version 1 的 Bundle DSL');
  if (!Array.isArray(value.authorized_targets) || !value.authorized_targets.every(key => typeof key === 'string')) throw new Error('authorized_targets 必须为字符串数组');  return value as unknown as RoutingCatalog;
}

export function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

// Patch only the edited field: optional false/zero and advanced DSL fields survive.
export function patchCatalog(catalog: RoutingCatalog, section: CatalogSection, index: number, field: string, value: unknown): RoutingCatalog {
  const rows = catalog[section] as unknown as Array<Record<string, unknown>>;
  return { ...catalog, [section]: rows.map((row, i) => (i === index ? { ...row, [field]: value } : row)) } as RoutingCatalog;
}

export function newCatalogObject<S extends CatalogSection>(section: S, platform = 'openai'): RoutingCatalog[S][number] {
  const value = (() => {
    switch (section) {
      case 'models': return newModel();
      case 'channels': return newChannel(platform);
      case 'targets': return newTarget();
    }
  })();
  return value as RoutingCatalog[S][number];
}

export function newModel(): RoutingModel {
  return { key: '', display_name: '', enabled: true, requestable: true, pricing: defaultPricing() };
}

export function newChannel(platform = 'openai'): RoutingChannel {
  return { key: '', enabled: true, platform, execution_template: 'api_key' };
}

export function newTarget(): RoutingTarget {
  return { key: '', enabled: true, model_key: '', channel_key: '', upstream_model: '', protocol: 'auto' };
}

export function newRule(index: number): RoutingRule {
  return { id: `rule-${index}`, action: 'route', when: {} };
}

export function baseRate(pricing: RoutingPricing, dimension: string): RoutingRate | undefined {
  return pricing.rates.find(rate => rate.dimension === dimension && !rate.when);
}

export function setBaseRate(pricing: RoutingPricing, dimension: string, amount: string): RoutingPricing {
  const index = pricing.rates.findIndex(rate => rate.dimension === dimension && !rate.when);
  if (index < 0) return { ...pricing, rates: [...pricing.rates, { dimension, amount, per: '1000000' }] };
  return { ...pricing, rates: pricing.rates.map((rate, i) => (i === index ? { ...rate, amount } : rate)) };
}

export function conditionalRateCount(pricing: RoutingPricing): number {
  return pricing.rates.filter(rate => !!rate.when).length;
}

export function canonicalKey(value: string): string {
  return value.trim().toLowerCase();
}

export function sanitizeKey(value: string): string {
  return canonicalKey(value).replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '');
}

export function uniqueKey(prefix: string, used: Iterable<string>): string {
  const keys = new Set(used);
  let index = 1;
  while (keys.has(`${prefix}-${index}`)) index += 1;
  return `${prefix}-${index}`;
}

/** Compiler-enforced: rules can only name registered models outright. */
export function ruleModels(rule: RoutingRule): string[] {
  return rule.when.models ?? [];
}

export function setRuleModels(rule: RoutingRule, models: string[]): RoutingRule {
  return { ...rule, when: { ...rule.when, models: models.length > 0 ? models : undefined } };
}

/** Ordered candidates; priority is derived from position, first wins. */
export function setRuleTargets(rule: RoutingRule, refs: string[]): RoutingRule {
  return { ...rule, targets: refs.length > 0 ? refs.map((ref, index) => ({ ref, priority: 100 - index })) : undefined };
}

export function ruleTargetRefs(rule: RoutingRule): string[] {
  return (rule.targets ?? []).map(target => target.ref);
}

/** Models a rule can select, mirroring the compiler's AND semantics. */
export function ruleModelKeys(rule: RoutingRule, models: RoutingModel[]): string[] {
  const when = rule.when;
  return models
    .filter(model => {
      const exact = !when.models?.length || when.models.includes(model.key);
      const prefix = !when.model_prefixes?.length || when.model_prefixes.some(item => model.key.startsWith(item));
      const suffix = !when.model_suffixes?.length || when.model_suffixes.some(item => model.key.endsWith(item));
      return exact && prefix && suffix;
    })
    .map(model => model.key);
}

/** Targets an "automatic" rule (no explicit targets) may execute through. */
export function autoRuleTargets(rule: RoutingRule, catalog: RoutingCatalog): RoutingTarget[] {
  // Compiler auto-selection always uses the mapped model's targets, even when
  // billing keeps the requested model (use_mapped_model=false).
  const modelKeys = rule.map_to ? [rule.map_to] : ruleModelKeys(rule, catalog.models);
  return catalog.targets.filter(target => target.enabled && modelKeys.includes(target.model_key));
}

/**
 * Request-facing keys are canonical: trimmed and lower-case. Provider model IDs
 * stay in upstream_model and keep their original casing.
 */
function normalizeCatalogKeys(catalog: RoutingCatalog): RoutingCatalog {
  const modelMap = new Map<string, string>();
  const models = catalog.models.map(model => {
    const key = canonicalKey(model.key);
    if (model.key && key && key !== model.key) modelMap.set(model.key, key);
    return key === model.key ? model : { ...model, key };
  });
  const channelMap = new Map<string, string>();
  const channels = catalog.channels.map(channel => {
    const key = canonicalKey(channel.key);
    if (channel.key && key && key !== channel.key) channelMap.set(channel.key, key);
    return key === channel.key ? channel : { ...channel, key };
  });
  if (modelMap.size === 0 && channelMap.size === 0) return catalog;
  const targets = catalog.targets.map(target => {
    const modelKey = modelMap.get(target.model_key) ?? target.model_key;
    const channelKey = channelMap.get(target.channel_key) ?? target.channel_key;
    return modelKey === target.model_key && channelKey === target.channel_key
      ? target
      : { ...target, model_key: modelKey, channel_key: channelKey };
  });
  const dsl = {
      ...catalog.dsl,
      rules: (catalog.dsl?.rules ?? []).map(rule => ({
        ...rule,
        map_to: rule.map_to ? modelMap.get(rule.map_to) ?? rule.map_to : rule.map_to,
        when: { ...rule.when, models: rule.when.models?.map(key => modelMap.get(key) ?? key) },
      })),
  };
  return { ...catalog, models, channels, targets, dsl };
}

/** Fill in derived fields so the simplified form always persists a complete catalog. */
export function reconcileCatalog(input: RoutingCatalog): RoutingCatalog {
  const catalog = normalizeCatalogKeys(input);
  const targetKeys = new Set(catalog.targets.map(target => target.key).filter(Boolean));
  const dsl = catalog.dsl;
  const authorized = new Set(catalog.authorized_targets.filter(key => targetKeys.has(key)));
  for (const rule of dsl.rules) {
    if (rule.enabled === false || rule.action === 'deny') continue;
    for (const key of rule.targets?.map(target => target.ref) ?? autoRuleTargets(rule,catalog).map(target => target.key)) {
      if (targetKeys.has(key)) authorized.add(key);
    }
  }
  return { ...catalog, authorized_targets: [...authorized] };
}
export function draftFromSaved(catalog: RoutingCatalog, baseBundle: number | null, previous: RoutingDraft | null, saved: RoutingDraft): RoutingDraft {
  return { id: saved.id, revision: saved.revision, state: saved.state, base_bundle_id: previous?.base_bundle_id ?? baseBundle, payload: catalog };
}

function cleanRules(catalog: RoutingCatalog, targetKeys: Set<string>, droppedModels: Set<string>): RoutingCatalog {
  const rules = catalog.dsl.rules.filter(rule => !rule.when.models?.length || rule.when.models.some(key => !droppedModels.has(key))).map(rule => ({
    ...rule,
    when: { ...rule.when, models: rule.when.models?.filter(key => !droppedModels.has(key)) },
    targets: rule.targets?.filter(target => targetKeys.has(target.ref)),
  }));
  return { ...catalog, dsl: { ...catalog.dsl, rules }, authorized_targets: catalog.authorized_targets.filter(key => targetKeys.has(key)) };
}
/** Rename a model key everywhere it is referenced. */
export function renameModel(catalog: RoutingCatalog, index: number, next: string): RoutingCatalog {
  const current = catalog.models[index];
  if (!current) return catalog;
  const previous = current.key;
  if (!previous || previous === next) {
    return { ...catalog, models: catalog.models.map((model, i) => (i === index ? { ...model, key: next } : model)) };
  }
  const models = catalog.models.map((model, i) => (i === index ? { ...model, key: next } : model));
  const targets = catalog.targets.map(target => target.model_key !== previous ? target : {
    ...target,
    model_key: next,
    upstream_model: target.upstream_model === previous ? next : target.upstream_model,
  });
  const dsl = {
      ...catalog.dsl,
      rules: (catalog.dsl?.rules ?? []).map(rule => ({
        ...rule,
        map_to: rule.map_to === previous ? next : rule.map_to,
        when: { ...rule.when, models: rule.when.models?.map(key => (key === previous ? next : key)) },
      })),
  };
  return { ...catalog, models, targets, dsl };
}

/** Rename a channel key everywhere it is referenced. */
export function renameChannel(catalog: RoutingCatalog, index: number, next: string): RoutingCatalog {
  const current = catalog.channels[index];
  if (!current) return catalog;
  const previous = current.key;
  const channels = catalog.channels.map((channel, i) => (i === index ? { ...channel, key: next } : channel));
  if (!previous || previous === next) return { ...catalog, channels };
  return {
    ...catalog,
    channels,
    targets: catalog.targets.map(target => (target.channel_key === previous ? { ...target, channel_key: next } : target)),
  };
}

export function removeTarget(catalog: RoutingCatalog, key: string): RoutingCatalog {
  const targets = catalog.targets.filter(target => target.key !== key);
  const kept = new Set(targets.map(target => target.key));
  return { ...cleanRules(catalog, kept, new Set()), targets };
}

export function removeModel(catalog: RoutingCatalog, index: number): RoutingCatalog {
  const model = catalog.models[index];
  if (!model) return catalog;
  const models = catalog.models.filter((_, i) => i !== index);
  const targets = catalog.targets.filter(target => target.model_key !== model.key);
  const kept = new Set(targets.map(target => target.key));
  return { ...cleanRules(catalog, kept, new Set([model.key])), models, targets };
}

export function removeChannel(catalog: RoutingCatalog, index: number): RoutingCatalog {
  const channel = catalog.channels[index];
  if (!channel) return catalog;
  const channels = catalog.channels.filter((_, i) => i !== index);
  const targets = catalog.targets.filter(target => target.channel_key !== channel.key);
  const kept = new Set(targets.map(target => target.key));
  return { ...cleanRules(catalog, kept, new Set()), channels, targets };
}
