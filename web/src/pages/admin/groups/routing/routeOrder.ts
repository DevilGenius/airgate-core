import type { RouteLayer, RoutingRoute } from '../../../../shared/api/routing';

export const maxRanks = 32;
export const maxRoutesPerRank = 128;

export function canStep(layers: RouteLayer[], index: number, delta: -1 | 1) {
  const source = layers[index];
  const next = index + delta;
  if (!source?.routes.length || next < 0 || next >= maxRanks) return false;
  const target = layers[next];
  // Only a shared last rank can split without leaving a gap.
  return target ? target.routes.length < maxRoutesPerRank : next === layers.length && source.routes.length > 1;
}

export function stepRoute(layers: RouteLayer[], index: number, route: RoutingRoute, delta: -1 | 1, rowOrder: (route: RoutingRoute) => number) {
  const source = layers[index];
  if (!source?.routes.includes(route) || !canStep(layers, index, delta)) return layers;
  const next = [...layers];
  const target = layers[index + delta];
  // Merge before removing the source so the target keeps its own attempt budget.
  next[index + delta] = target
    ? { ...target, routes: [...target.routes, route].sort((a, b) => rowOrder(a) - rowOrder(b)) }
    : { max_attempts: 1, routes: [route] };
  if (source.routes.length === 1) next.splice(index, 1);
  else next[index] = { ...source, routes: source.routes.filter((item) => item !== route) };
  return next;
}
