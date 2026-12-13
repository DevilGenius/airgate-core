import { applyLayers } from './routing/BatchLayers';
import { describe, it, expect } from 'vitest';
import {
  emptyCatalog,
  parseCatalog,
  formatRouting,
  newModel,
  removeModel,
  renameModel,
  defaultPricing,
  newRoute, newLayer,
  setBaseRate,
} from './routingEditor';
describe('request-model catalog', () => {
  it('rejects retired route formats and account selectors', () => {
    for (const key of ['dsl', 'authorized_targets', 'groups', 'configs', 'channels', 'targets'])
      expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), [key]: [] }))).toThrow();
    for (const request of [
      { key: 'a', models: ['a'] },
      { key: 'a', credential_types: ['apikey'], layers: [] },
      { key: 'a', layers: [{ max_attempts: 1, routes: [{ ...newRoute('a'), account_ids: [1] }] }] },
    ]) expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), requests: [request] }))).toThrow();
  });
  it('does not widen an explicit model list into automatic discovery after deletion', () => {
    const catalog = emptyCatalog();
    catalog.models = [{ ...newModel(), key: 'first' }];
    catalog.requests = [{ key: 'coding', contract: 'strict', layers: [{ max_attempts: 1, routes: [{ ...newRoute('first'), upstream_model: 'first' }] }] }];
    const renamed = renameModel(catalog, 0, 'second');
    expect(renamed.requests[0]?.layers[0]?.routes[0]).toMatchObject({ model: 'second', upstream_model: 'first' });
    expect(removeModel(catalog, 0).requests).toEqual([]);
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
  });
  it('keeps implicit and explicit sale cards pinned independently of the route', () => {
    const catalog = emptyCatalog();
    catalog.models = ['retail', 'upstream'].map((key) => ({ ...newModel(), key }));
    catalog.requests = [
      { key: 'retail', layers: [newLayer('upstream')] },
      { key: 'alias', price_model: 'retail', layers: [newLayer('upstream')] },
      { key: 'custom', pricing: defaultPricing(), layers: [newLayer('upstream')] },
    ];
    const renamed = renameModel(catalog, 0, 'renamed');
    expect(renamed.requests.map((item) => item.price_model)).toEqual(['renamed', 'renamed', undefined]);
    expect(renamed.requests[0]?.layers[0]?.routes[0]?.model).toBe('upstream');
    const removed = removeModel(renamed, 0);
    expect(removed.requests[0]?.pricing).toEqual(catalog.models[0]?.pricing);
    expect(removed.requests[1]?.price_model).toBeUndefined();
    expect(parseCatalog(formatRouting(removed))).toEqual(removed);
    for (const patch of [{ price_model: 3 }, { pricing: {} }, { pricing: defaultPricing(), price_model: 'upstream' }]) {
      expect(() => parseCatalog(formatRouting({ ...catalog, requests: [{ key: 'bad', ...patch }] }))).toThrow('售价');
    }
  });
  it('expands independent same-name layers and keeps sale overrides and other fallback models', () => {
    const catalog = emptyCatalog();
    catalog.models = ['a', 'b', 'c', 'fallback'].map((key) => ({ ...newModel(), key }));
    const request = { key: 'a', layers: [{ max_attempts: 2, routes: [{ ...newRoute('a'), actual_pricing: defaultPricing(), upstream_model: 'provider-a' }] }, newLayer('fallback')] };
    catalog.requests = [request, { key: 'b', price_model: 'c', layers: [] }];
    const changed = applyLayers(catalog, request, new Set(['b', 'c']));
    expect(changed.requests[1]).toMatchObject({ key: 'b', price_model: 'c' });
    expect(changed.requests[2]?.layers[0]?.routes[0]).toMatchObject({ model: 'c', upstream_model: undefined, actual_pricing: undefined });
    expect(changed.requests[2]?.layers[1]?.routes[0]?.model).toBe('fallback');
    expect(changed.requests[2]?.layers[1]).not.toBe(request.layers[1]);
    expect(request.layers[0]?.routes[0]?.model).toBe('a');
    expect(catalog.requests).toHaveLength(2);
  });
  it('preserves conditional rates', () => {
    const price = defaultPricing();
    price.rates.push({ dimension: 'input', per: '1', amount: '9', when: { tier: 'priority' } });
    expect(setBaseRate(price, 'input', '3').rates[price.rates.length - 1]?.amount).toBe('9');
  });
  it('rejects unsupported execution templates, including disabled routes', () => {
    for (const execution_template of ['session_key', 'custom']) {
      const route = { ...newRoute('a'), execution_template, disabled: true };
      const catalog = { ...emptyCatalog(), requests: [{ key: 'a', layers: [{ max_attempts: 1, routes: [route] }] }] };
      expect(() => parseCatalog(JSON.stringify(catalog))).toThrow(/execution_template/);
    }
  });
  it('reopens an unfinished template without treating it as published configuration', () => {
    const catalog = { ...emptyCatalog(), requests: [{ key: 'a', layers: [{ max_attempts: 1, routes: [newRoute('a', 'openai', '')] }] }] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
  });
  it('accepts automatic routing and rejects retired protocol lists or invalid rates', () => {
    const catalog = { ...emptyCatalog(), requests: [{ key: 'a', contract: 'q', layers: [newLayer('a')] }], contracts: [{ key: 'q', min_success_rate: 0.95 }] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
    for (const retired of [{ channel_key: 'c' }, { allowed_protocols: ['chat'] }, { endpoint_config: {} }, { endpoint: 'https://relay.example/v1' }, { base_url: 'https://relay.example/v1' }])
      expect(() => parseCatalog(formatRouting({ ...catalog, requests: [{ key: 'a', layers: [{ max_attempts: 1, routes: [{ ...newRoute('a'), ...retired }] }] }] }))).toThrow();
    expect(() => parseCatalog(formatRouting({ ...catalog, contracts: [{ key: 'q', min_success_rate: 95 }] }))).toThrow();
  });
  it('accepts the cognition requirement and rejects unsupported routing conditions', () => {
    const contract = { key: 'strict', cognition_passed: true, min_effort: 'high' };
    const catalog = { ...emptyCatalog(), contracts: [contract] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
    for (const extra of [{ cognition_passed: 'true' }, { unknown_condition: true }]) {
      expect(() => parseCatalog(formatRouting({ ...catalog, contracts: [{ ...contract, ...extra }] }))).toThrow('接口 strict');
    }
  });
  it('rejects malformed nested fields before mounting the form', () => {
    const model = { ...newModel(), key: 'broken', pricing: { ...defaultPricing(), rates: [null] } };
    expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), models: [model] }))).toThrow('定价格式无效');
    const target = { ...newRoute('a'), key: 'broken', upstream_model: {} };
    expect(() => parseCatalog(formatRouting({ ...emptyCatalog(), requests: [{ key: 'a', layers: [{ max_attempts: 1, routes: [target] }] }] }))).toThrow('接入设置格式无效');
  });
});
