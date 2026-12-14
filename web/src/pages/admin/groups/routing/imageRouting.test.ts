import { describe, expect, it } from 'vitest';
import type { RoutingCatalog, RoutingPricing } from '../../../../shared/api/routing';
import { defaultPricing, emptyCatalog, newLayer, newModel, setBaseRate } from '../routingEditor';
import { catalogIssue, imagePricing, layerForModel, suggestImages } from './imageRouting';

function imageCatalog() {
  const catalog: RoutingCatalog = emptyCatalog();
  const price = setBaseRate(imagePricing(), 'output_images', '0.025');
  catalog.models = [{ ...newModel(), key: 'art', pricing: price }];
  const layer = layerForModel('art', catalog.models);
  const route = layer.routes[0]!;
  catalog.requests = [{ key: 'alias', price_model: 'art', layers: [layer] }];
  return { catalog, route, request: catalog.requests[0]!, price };
}

describe('image route configuration', () => {
  it('uses the price preset, never the model name, to set new route defaults', () => {
    const { catalog, price, route } = imageCatalog();
    expect(price).toEqual({ currency: 'USD', meter_scheme: 'openai.images.outputs', meter_scheme_version: 1,
      rates: [{ dimension: 'output_images', amount: '0.025', per: '1' }] });
    expect(route).toMatchObject({ platform: 'openai', execution_template: 'api_key', protocol: 'images' });
    expect(catalogIssue(catalog)).toBe('');
    const text = { ...newModel(), key: 'gpt-image-test' };
    const request = { key: text.key, layers: [layerForModel(text.key, [text])] };
    expect(suggestImages(request)).toBe(true);
    expect(request.layers[0]?.routes[0]?.protocol).toBeUndefined();
    expect(catalogIssue({ ...emptyCatalog(), requests: [request], models: [text] })).toBe('');
  });

  it('checks the entire catalog, including fallback protocols, while ignoring disabled routes', () => {
    const { catalog, request, route } = imageCatalog();
    request.layers.push(newLayer('art'));
    expect(catalogIssue(catalog)).toMatch(/alias.*顺位 2.*Images/);
    request.layers[1]!.routes[0]!.disabled = true;
    expect(catalogIssue(catalog)).toBe('');
    route.execution_template = 'oauth';
    expect(catalogIssue(catalog)).toContain('API Key');
  });

  it('checks sale and upstream override separately and does not turn missing prices into free images', () => {
    const { catalog, request, route, price } = imageCatalog();
    delete request.price_model;
    request.pricing = defaultPricing();
    expect(catalogIssue(catalog)).toContain('自定义售价');
    request.pricing = imagePricing();
    expect(catalogIssue(catalog)).toContain('图片单价');
    request.pricing = setBaseRate(request.pricing, 'output_images', '0');
    route.actual_pricing = defaultPricing();
    expect(catalogIssue(catalog)).toContain('自定义成本');
    route.actual_pricing = { ...price, meter_scheme: 'auto' };
    expect(catalogIssue(catalog)).toBe('');
    const custom: RoutingPricing = { ...price, rates: [{ dimension: 'output_images', amount: '3.8', per: '100' }] };
    expect(setBaseRate(custom, 'output_images', '4').rates[0]?.per).toBe('100');
  });
});
