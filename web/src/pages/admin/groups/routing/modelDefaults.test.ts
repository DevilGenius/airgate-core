import { describe, expect, it } from 'vitest';
import { defaultPricing, emptyCatalog, formatRouting, newLayer, newModel, parseCatalog, pricingForKey, renameModel, setBaseRate } from '../routingEditor';
import { catalogIssue } from './imageRouting';

const prices = [
  ['gpt-6.3-astra', '8', '40', '0.4', '10'],
  ['gpt-6.2-astra', '8', '40', '0.4', '10'],
  ['gpt-6.2-sol', '2', '10', '0.1', '2.5'],
  ['gpt-6.1-sol', '2', '10', '0.1', '2.5'],
  ['gpt-6.1-terra', '1', '5', '0.05', '1.25'],
  ['gpt-6-astra', '10', '50', '1', '12.5'],
  ['gpt-6-sol', '2', '10', '0.2', '2.5'],
  ['gpt-6-luna', '0.1', '0.5', '0.01', '0.125'],
  ['gpt-5.6-sol', '5', '30', '0.5', '6.25'],
  ['gpt-5.6-terra', '2.5', '15', '0.25', '3.125'],
  ['gpt-5.6-luna', '1', '6', '0.1', '1.25'],
  ['gpt-5.5', '5', '30', '0.5', '5'],
] as const;

describe('routing model defaults', () => {
  it.each(prices)('matches %s prefixes and builds both complete rate tables', (key, ...amounts) => {
    const model = newModel(`  ${key.toUpperCase()}-snapshot  `);
    expect(model).toMatchObject({ context_window: 1050000, max_output_tokens: 128000,
      profile: { max_effort: key === 'gpt-5.5' ? 'xhigh' : 'max' } });
    const rates = ['input', 'output', 'cache_read', 'cache_write'].map((dimension, i) =>
      ({ dimension, per: '1000000', amount: amounts[i]! }));
    expect(model.pricing).toEqual({ currency: 'USD', meter_scheme: 'auto', meter_scheme_version: 1, rates,
      tiering: { sum: ['input', 'cache_read', 'cache_write'], bands: [{ from: '272001', rates: rates.map((rate) =>
        ({ ...rate, amount: String(Number(rate.amount) * (rate.dimension === 'output' ? 1.5 : 2)) })) }] } });
    expect(pricingForKey(key)).toEqual(model.pricing);
    expect(pricingForKey(key).tiering).not.toBe(model.pricing.tiering);
  });

  it('does not infer a price from a substring or reinterpret a saved model', () => {
    expect(newModel('other-gpt-5.6-luna')).toEqual({ key: 'other-gpt-5.6-luna', enabled: true, pricing: defaultPricing() });
    const catalog = { ...emptyCatalog(), models: [{ ...newModel(), key: 'gpt-5.6-luna' }] };
    expect(parseCatalog(formatRouting(catalog))).toEqual(catalog);
  });

  it('updates untouched defaults, preserving custom rates, tiers, limits and model metadata', () => {
    const catalog = { ...emptyCatalog(), models: [newModel('model-1')] };
    const terra = renameModel(catalog, 0, 'gpt-5.6-terra-local');
    const luna = renameModel(terra, 0, 'gpt-5.6-luna');
    expect(luna.models[0]).toEqual(newModel('gpt-5.6-luna'));
    const model = luna.models[0]!;
    const pricing = setBaseRate(model.pricing, 'output', '7.5');
    const custom = { ...model, pricing, context_window: 400000, profile: { max_effort: 'high', tags: ['text'] } };
    expect(renameModel({ ...catalog, models: [custom] }, 0, 'gpt-5.5').models[0]).toEqual({ ...custom, key: 'gpt-5.5' });
    expect(renameModel(luna, 0, 'gpt-5.5').models[0]?.profile?.max_effort).toBe('xhigh');
  });

  it('keeps aliases usable when switching a default image model to a token model', () => {
    const model = newModel('gpt-image-2');
    const catalog = { ...emptyCatalog(), models: [model], requests: [{ key: 'alias', price_model: model.key, layers: [newLayer(model.key)] }] };
    const next = renameModel(catalog, 0, 'gpt-5.6-terra');
    expect(next.requests[0]?.layers[0]?.routes[0]?.protocol).toBeUndefined();
    expect(catalogIssue(next)).toBe('');
  });
});
