import { describe, expect, it } from 'vitest';
import type { RoutingCatalog, RoutingPricing } from '../../../../shared/api/routing';
import { defaultPricing, emptyCatalog, imagePricing, newLayer, newModel, newRoute, pricingForKey, renameModel, setBaseRate, withDefaultProtocol } from '../routingEditor';
import { catalogIssue, layerForModel, suggestImages } from './imageRouting';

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
  it('defaults new gpt-image* prices without converting configured token prices', () => {
    for (const key of ['gpt-image', 'GPT-Image-2.5-sunburst', 'gpt-image3']) {
      expect(newModel(key).pricing).toEqual(imagePricing());
      expect(pricingForKey(key)).toEqual(imagePricing());
    }
    expect(newModel('my-gpt-image').pricing).toEqual(defaultPricing());
    const model = { ...newModel('model-1'), pricing: defaultPricing('4') };
    const catalog = { ...emptyCatalog(), models: [model] };
    expect(renameModel(catalog, 0, 'gpt-image-2').models[0]?.pricing).toBe(model.pricing);
    const manual = { ...newModel('gpt-image-2'), pricing: defaultPricing('') };
    expect(renameModel({ ...catalog, models: [manual] }, 0, 'gpt-image-3').models[0]?.pricing).toBe(manual.pricing);
  });

  it('defaults Images for per-image prices or gpt-image names without changing token prices', () => {
    const { catalog, price, route } = imageCatalog();
    expect(price).toEqual({ currency: 'USD', meter_scheme: 'openai.images.outputs', meter_scheme_version: 1,
      rates: [{ dimension: 'output_images', amount: '0.025', per: '1' }] });
    expect(route).toMatchObject({ platform: 'openai', execution_template: 'api_key', protocol: 'images' });
    expect(catalogIssue(catalog)).toBe('');
    const text = { ...newModel(), key: 'gpt-image-test' };
    const request = { key: text.key, layers: [layerForModel(text.key, [text])] };
    expect(suggestImages(request)).toBe(true);
    expect(request.layers[0]?.routes[0]?.protocol).toBe('images');
    expect(catalogIssue({ ...emptyCatalog(), requests: [request], models: [text] })).toContain('按图片计费');
  });

  it('only defaults empty protocols on OpenAI API Key routes', () => {
    expect(newRoute('gpt-image-2', 'openai', 'oauth').protocol).toBeUndefined();
    expect(newRoute('gpt-image-2', 'other').protocol).toBeUndefined();
    expect(newRoute('my-gpt-image').protocol).toBeUndefined();
    const route = { ...newRoute('alias'), upstream_model: 'GPT-Image-2' };
    expect(withDefaultProtocol(route).protocol).toBe('images');
    expect(withDefaultProtocol({ ...route, protocol: 'bps' }).protocol).toBe('bps');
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
    request.pricing = setBaseRate(imagePricing(), 'output_images', '');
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
