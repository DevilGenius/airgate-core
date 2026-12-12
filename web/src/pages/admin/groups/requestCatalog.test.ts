import { describe, it, expect } from 'vitest';
import {
  emptyCatalog,
  parseCatalog,
  formatRouting,
  newModel,
  removeModel,
  renameModel,
  defaultPricing,
  newTarget,
  setBaseRate,
} from './routingEditor';
describe('request-model catalog', () => {
  it('rejects retired route formats and account selectors', () => {
    for (const key of ['dsl', 'authorized_targets', 'groups', 'configs', 'channels'])
      expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), [key]: [] }))).toThrow();
    expect(() =>
      parseCatalog(
        formatRouting({
          ...emptyCatalog(),
          targets: [{ ...newTarget(), account_ids: [1] }],
        }),
      ),
    ).toThrow('账号授权仅由分组管理');
  });
  it('does not widen an explicit model list into automatic discovery after deletion', () => {
    const catalog = emptyCatalog();
    catalog.models = [{ ...newModel(), key: 'first' }];
    catalog.targets = [{ ...newTarget(), key: 'path', model_key: 'first', upstream_model: 'first' }];
    catalog.requests = [{ key: 'coding', models: ['first'], contract: 'strict', credential_types: ['oauth'] }];
    const renamed = renameModel(catalog, 0, 'second');
    expect(renamed.requests[0]?.models).toEqual(['second']);
    expect(renamed.targets[0]).toMatchObject({ model_key: 'second', upstream_model: 'first' });
    expect(removeModel(catalog, 0).requests).toEqual([]);
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
  });
  it('preserves conditional rates', () => {
    const price = defaultPricing();
    price.rates.push({ dimension: 'input', per: '1', amount: '9', when: { tier: 'priority' } });
    expect(setBaseRate(price, 'input', '3').rates[price.rates.length - 1]?.amount).toBe('9');
  });
  it('reopens an unfinished template without treating it as published configuration', () => {
    const catalog = { ...emptyCatalog(), targets: [newTarget('openai', '')] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
  });
  it('accepts automatic routing and rejects retired protocol lists or invalid rates', () => {
    const catalog = { ...emptyCatalog(), requests: [{ key: 'a', contract: 'q' }], contracts: [{ key: 'q', min_success_rate: 0.95 }] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
    for (const retired of [{ channel_key: 'c' }, { allowed_protocols: ['chat'] }, { endpoint_config: {} }, { endpoint: 'https://relay.example/v1' }, { base_url: 'https://relay.example/v1' }])
      expect(() => parseCatalog(formatRouting({ ...catalog, targets: [{ ...newTarget(), ...retired }] }))).toThrow();
    expect(() => parseCatalog(formatRouting({ ...catalog, contracts: [{ key: 'q', min_success_rate: 95 }] }))).toThrow();
  });
  it('rejects malformed nested fields before mounting the form', () => {
    const model = { ...newModel(), key: 'broken', pricing: { ...defaultPricing(), rates: [null] } };
    expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), models: [model] }))).toThrow('定价格式无效');
    const target = { ...newTarget(), key: 'broken', upstream_model: {} };
    expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), targets: [target] }))).toThrow('接入设置格式无效');
  });
});
