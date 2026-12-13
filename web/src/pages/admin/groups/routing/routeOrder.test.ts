import { describe, expect, it } from 'vitest';
import { newLayer, newRoute } from '../routingEditor';
import { canStep, maxRanks, maxRoutesPerRank, stepRoute } from './routeOrder';

describe('per-route ranks', () => {
  it('compacts ranks in both directions and keeps the target budget and table order', () => {
    const first = { ...newLayer('first'), max_attempts: 3 };
    const second = newLayer('second');
    const third = newLayer('third');
    const layers = [first, second, third];
    const routes = layers.flatMap((layer) => layer.routes);
    const order = routes.indexOf.bind(routes);
    expect(stepRoute(layers, 0, routes[0]!, 1, order)).toEqual([
      { max_attempts: 1, routes: routes.slice(0, 2) }, third,
    ]);
    expect(stepRoute(layers, 1, routes[1]!, -1, order)).toEqual([
      { max_attempts: 3, routes: routes.slice(0, 2) }, third,
    ]);
    expect(layers.map((layer) => layer.routes.length)).toEqual([1, 1, 1]);
  });

  it('only extends the last rank when it has another route to keep it occupied', () => {
    const first = newLayer('first');
    const route = newRoute('peer');
    const last = { max_attempts: 4, routes: [newRoute('last'), route] };
    const layers = [first, last];
    expect(canStep(layers, 1, 1)).toBe(true);
    const split = stepRoute(layers, 1, route, 1, () => 0);
    expect(split).toEqual([first, { max_attempts: 4, routes: [last.routes[0]] }, { max_attempts: 1, routes: [route] }]);
    expect(canStep(split, 2, 1)).toBe(false);
    expect(stepRoute(split, 2, route, 1, () => 0)).toBe(split);
    expect(canStep([first], 0, 1)).toBe(false);
    expect(canStep(Array.from({ length: maxRanks }, () => last), maxRanks - 1, 1)).toBe(false);
  });

  it('rejects a full destination, moving above the first rank and stale routes', () => {
    const first = newLayer('first');
    const full = { max_attempts: 1, routes: Array.from({ length: maxRoutesPerRank }, () => newRoute('full')) };
    const layers = [first, full];
    expect(canStep(layers, 0, -1)).toBe(false);
    expect(canStep(layers, 0, 1)).toBe(false);
    expect(stepRoute(layers, 0, first.routes[0]!, 1, () => 0)).toBe(layers);
    expect(stepRoute(layers, 1, newRoute('stale'), -1, () => 0)).toBe(layers);
  });
});
