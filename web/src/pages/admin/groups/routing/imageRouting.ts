import type { RoutingCatalog, RoutingModel, RoutingPricing, RoutingRequest, RoutingRoute } from '../../../../shared/api/routing';
import { newLayer, priceModel, routesOf } from '../routingEditor';
import { layerCountError } from './routeOrder';

export const imageMeter = 'openai.images.outputs';
export const imageDimension = 'output_images';
export const imageGenerationPath = '/v1/images/generations';
export const imageEditPath = '/v1/images/edits';

export function imagePricing(): RoutingPricing {
  return {
    currency: 'USD', meter_scheme: imageMeter, meter_scheme_version: 1,
    rates: [{ dimension: imageDimension, amount: '', per: '1' }],
  };
}

function imageRates(price: RoutingPricing) {
  return price.rates.length > 0 && price.rates.every((rate) => rate.dimension === imageDimension);
}

export function isImagePrice(price?: RoutingPricing) {
  return price?.meter_scheme === imageMeter && price.meter_scheme_version === 1 && imageRates(price);
}

// Unlike the client sale, an automatic cost can inherit the endpoint's image meter.
export function isImageCost(price?: RoutingPricing) {
  return isImagePrice(price) || (!!price && (!price.meter_scheme || price.meter_scheme === 'auto') && imageRates(price));
}

export function supportsImages(route: RoutingRoute) {
  return route.platform === 'openai' && route.execution_template === 'api_key';
}

export function layerForModel(key: string, models: RoutingModel[]) {
  const layer = newLayer(key);
  if (isImageCost(models.find((model) => model.key === key)?.pricing)) layer.routes[0]!.protocol = 'images';
  return layer;
}

// A name is a hint for older text-only configurations, never permission to
// change a protocol or price. Only explicit routes select the preview path.
export function suggestImages(request: RoutingRequest) {
  return routesOf(request).some((route) => !route.disabled && supportsImages(route) &&
    (route.protocol === 'images' || /^gpt-image(?:-|$)/i.test(route.upstream_model || route.model)));
}

const decimal = /^(0|[1-9]\d*)(\.\d+)?$/;
function priceIssue(price: RoutingPricing, cost = false) {
  if (!(cost ? isImageCost(price) : isImagePrice(price))) return '请选择「按图片计费」，使用输出图片数量计价。';
  if (price.rates.some(({ amount, per }) => !decimal.test(amount) || !decimal.test(per) || !/[1-9]/.test(per))) {
    return '请填写有效的图片单价（免费请填 0），计价张数必须大于 0。';
  }
  return '';
}

// The server compiles the entire catalog for both preview and publication.
// Resolve sale and cost independently, including alias and per-route overrides.
export function catalogIssue(catalog: RoutingCatalog) {
  const layers = layerCountError(catalog.requests);
  if (layers) return layers;
  const prices = new Map(catalog.models.map((model) => [model.key, model.pricing]));
  for (const [key, price] of prices) {
    if (price.meter_scheme !== imageMeter) continue;
    const issue = priceIssue(price);
    if (issue) return `实际模型「${key}」：${issue}`;
  }
  for (const request of catalog.requests) {
    const source = priceModel(request);
    const sale = request.pricing ?? prices.get(source ?? '');
    for (const [index, layer] of request.layers.entries()) {
      for (const route of layer.routes) {
        if (route.disabled) continue;
        if (route.platform !== 'openai') continue; // Other plugins define their own protocols and meters.
        const cost = route.actual_pricing ?? prices.get(route.model);
        if (route.protocol !== 'images' && sale?.meter_scheme !== imageMeter && !isImageCost(cost)) continue;
        const where = `请求「${request.key}」顺位 ${index + 1} → ${route.model}`;
        if (!supportsImages(route)) return `${where}：OpenAI 图片生成 / 编辑仅支持 API Key 执行模板。`;
        if (route.protocol !== 'images') return `${where}：按图片计费的线路需在「协议 / 成本」中选择图片生成 / 编辑（Images）。`;
        if (!sale) return `${where}：请先为请求选择图片售价来源。`;
        const saleIssue = priceIssue(sale);
        if (saleIssue) return `${where} · ${source ? `售价模型「${source}」` : '自定义售价'}：${saleIssue}`;
        if (!cost) return `${where}：请先选择已登记的实际模型。`;
        const costIssue = priceIssue(cost, true);
        if (costIssue) return `${where} · ${route.actual_pricing ? '自定义成本' : '模型成本'}：${costIssue}`;
      }
    }
  }
  return '';
}
