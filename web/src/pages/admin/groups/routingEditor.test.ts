import { describe, expect, it } from 'vitest';
import {
  canonicalKey,
  defaultPricing,
  emptyCatalog,
  formatRouting,
  newCatalogObject,
  parseCatalog,
  patchCatalog,
  reconcileCatalog,
  setBaseRate,
  timestampConfigName,
} from './routingEditor';

describe('routing configuration editor', () => {
  it('uses a reusable execution template and rejects account selectors', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ key: 'oauth', enabled: true, platform: 'openai', execution_template: 'oauth' }];
    expect(parseCatalog(formatRouting(catalog)).channels[0]?.execution_template).toBe('oauth');
    for (const removed of [{ account_selector: { template: 'oauth', account_ids: ['1'] } }, { account_ids: ['1'] }]) {
      const payload = { ...catalog, channels: [{ ...catalog.channels[0], ...removed }] };
      expect(() => parseCatalog(formatRouting(payload))).toThrow('账号授权仅由分组管理');
    }
  });
  it('generates a zero-padded local timestamp name', () => {
    expect(timestampConfigName(new Date(2026, 10, 8, 9, 3, 5))).toBe('配置-20261108-090305');
  });
  it('preserves one DSL and policy independently of editable assets', () => {
    const source=emptyCatalog();source.policy_snapshot={charge_multiplier:'0'};
    source.dsl.rules=[{id:'rule',use_mapped_model:false,when:{path_prefixes:['/v1/']}}];
    source.models=[{key:'a',enabled:false,requestable:true,pricing:defaultPricing()}];
    const edited=patchCatalog(parseCatalog(formatRouting(source)),'models',0,'enabled',true);
    expect(edited.dsl).toEqual(source.dsl);expect(edited.policy_snapshot).toEqual(source.policy_snapshot);
    expect(source.models[0]?.enabled).toBe(false);
  });  it('rejects invalid catalog shapes rather than silently discarding data', () => {
    for (const value of [null, [], {}, { ...emptyCatalog(), targets: [null] }, { ...emptyCatalog(), models: {} }]) {
      expect(() => parseCatalog(formatRouting(value))).toThrow();
    }
    expect(() => parseCatalog('{')).toThrow();
  });

  it('rejects separated prices and version 2 catalogs', () => {
    expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), prices: [] }))).toThrow(/prices/);
    expect(() => parseCatalog(formatRouting({
      ...emptyCatalog(),
      models: [{ key: 'a', enabled: true, requestable: true }],
    }))).toThrow(/pricing/);
    expect(() => parseCatalog(formatRouting({
      ...emptyCatalog(),
      dsl: { version: 2, rules: [] },
    }))).toThrow(/version 1/);
  });

 it('rejects group and nested config data in bundles',()=>{
  expect(()=>parseCatalog(formatRouting({...emptyCatalog(),configs:[]}))).toThrow();
  expect(()=>parseCatalog(formatRouting({...emptyCatalog(),groups:[]}))).toThrow();
  expect(newCatalogObject('models').pricing.rates).toHaveLength(4);
 });
});
describe('reconcileCatalog', () => {
  it('authorizes every line an automatic rule can select', () => {
    const catalog = emptyCatalog();
    catalog.models = [{ key: 'a', enabled: true, requestable: true, pricing: defaultPricing() }];
    catalog.channels = [{ key: 'c', enabled: true, platform: 'openai', execution_template: 'api_key' }];
    catalog.targets = [
      { key: 'primary', enabled: true, model_key: 'a', channel_key: 'c', upstream_model: 'a', protocol: 'auto' },
      { key: 'spare', enabled: false, model_key: 'a', channel_key: 'c', upstream_model: 'a', protocol: 'auto' },
    ];
    catalog.dsl = { version: 1, defaults: { use_mapped_model: false }, unmatched: 'reject', rules: [{ id: 'rule-1', action: 'route', when: { models: ['a'] } }] };
    const next = reconcileCatalog(catalog);
    expect(next.authorized_targets).toEqual(['primary']);
    expect(next.dsl).toMatchObject({ version: 1, unmatched: 'reject' });
  });

  it('authorizes the mapped model lines even when billing keeps the requested model', () => {
    const catalog = emptyCatalog();
    catalog.models = ['a', 'b'].map(key => ({ key, enabled: true, requestable: true, pricing: defaultPricing() }));
    catalog.channels = [{ key: 'c', enabled: true, platform: 'openai', execution_template: 'api_key' }];
    catalog.targets = ['a', 'b'].map(model => ({ key: `line-${model}`, enabled: true, model_key: model, channel_key: 'c', upstream_model: model, protocol: 'auto' }));
    catalog.dsl = { version: 1, unmatched: 'reject', rules: [{ id: 'rule-1', action: 'route', map_to: 'b', use_mapped_model: false, when: { models: ['a'] } }] };
    const next = reconcileCatalog(catalog);
    expect(next.authorized_targets).toEqual(['line-b']);
  });

  it('canonicalizes model and channel keys plus every reference', () => {
    expect(canonicalKey('  GPT-A  ')).toBe('gpt-a');
    const catalog = emptyCatalog();
    catalog.models = [{ key: ' GPT-A ', enabled: true, requestable: true, pricing: defaultPricing() }];
    catalog.channels = [{ key: ' Openai ', enabled: true, platform: 'openai', execution_template: 'api_key' }];
    catalog.targets = [{ key: 'primary', enabled: true, model_key: ' GPT-A ', channel_key: ' Openai ', upstream_model: 'GPT-A-Upstream', protocol: 'auto' }];
    catalog.dsl = { version: 1, unmatched: 'reject', rules: [{ id: 'rule-1', action: 'route', when: { models: [' GPT-A '] } }] };
    const next = reconcileCatalog(catalog);
    expect(next.models[0]?.key).toBe('gpt-a');
    expect(next.channels[0]?.key).toBe('openai');
    expect(next.targets[0]?.model_key).toBe('gpt-a');
    expect(next.targets[0]?.channel_key).toBe('openai');
    expect(next.targets[0]?.upstream_model).toBe('GPT-A-Upstream');
    expect(next.dsl.rules[0]?.when.models).toEqual(['gpt-a']);
    expect(next.authorized_targets).toEqual(['primary']);
  });

  it('only rewrites the unconditional base rate', () => {
    const pricing = defaultPricing();
    pricing.rates.push({ dimension: 'input', amount: '9', per: '1000000', when: { service_tier: 'priority' } });
    const next = setBaseRate(pricing, 'input', '3');
    const base = next.rates.find(rate => rate.dimension === 'input' && !rate.when);
    const conditional = next.rates.find(rate => rate.dimension === 'input' && rate.when);
    expect(base?.amount).toBe('3');
    expect(conditional?.amount).toBe('9');
  });
});
