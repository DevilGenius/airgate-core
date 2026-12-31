export type ChartValue = number | null;

export interface TrendSeries {
  key: string;
  label: string;
  color: string;
  values: ChartValue[];
  axis?: number;
  dashed?: boolean;
  area?: boolean;
  format?: (value: number) => string;
  costs?: ChartValue[];
}

export interface TrendAxis {
  max?: number;
  format?: (value: number) => string;
}

type TooltipCostTone = 'actual' | 'standard';

export interface TooltipDetail {
  label: string;
  value: string;
  costTone?: TooltipCostTone;
}

export interface TimeSeriesModel {
  times: string[];
  series: TrendSeries[];
  axes?: TrendAxis[];
  sortTooltip?: boolean;
  details?: (index: number) => TooltipDetail[];
}

export interface PlotPoint {
  x: number;
  y: number;
}

export function compactNumber(value: number): string {
  for (const [divisor, suffix] of [[1e9, 'B'], [1e6, 'M'], [1e3, 'K']] as const) {
    if (Math.abs(value) >= divisor) return `${(value / divisor).toFixed(2)}${suffix}`;
  }
  return value.toLocaleString();
}

// 时间桶已经由服务端转换到调用方时区，不能再次按 UTC 解析。
export function chartTimeLabel(value: string): string {
  const [date, time] = value.split(' ');
  const parts = date?.split('-') ?? [];
  const day = parts.length === 3 ? `${parts[1]}/${parts[2]}` : date ?? value;
  return time ? `${day}\n${time.slice(0, 5)}` : day;
}

const numberStyle = 'text-align:right;min-width:4.25rem;font-variant-numeric:tabular-nums;white-space:nowrap';

function tooltipCell(parent: HTMLElement, style = '') {
  const cell = document.createElement('span');
  cell.style.cssText = style;
  parent.append(cell);
  return cell;
}

function amountCell(parent: HTMLElement) {
  const cell = tooltipCell(parent, numberStyle);
  const currency = tooltipCell(cell);
  const number = document.createTextNode('');
  cell.append(number);
  return (value: string, tone?: TooltipCostTone) => {
    const money = tone && value.startsWith('$');
    const sign = money ? '$' : '';
    const color = money ? (tone === 'actual' ? 'text-warning' : 'text-success') : '';
    if (currency.textContent !== sign) currency.textContent = sign;
    if (currency.className !== color) currency.className = color;
    const text = money ? value.slice(1) : value;
    if (number.data !== text) number.data = text;
  };
}

// 每个数据版本首次悬停才创建网格；跨时间桶复用单元格，不解析 HTML 或测量布局。
export function createTooltipRenderer(root: HTMLElement, model: TimeSeriesModel, visible?: ReadonlySet<string>) {
  const series = model.series.filter(item => !visible || visible.has(item.key));
  const moneyColumn = series.some(item => item.costs);
  const title = document.createElement('div');
  title.style.cssText = 'font-weight:600;margin-bottom:6px';
  const grid = document.createElement('div');
  const compact = series.length >= 10;
  grid.style.cssText = `display:grid;grid-template-columns:7px minmax(0,1fr) auto${moneyColumn ? ' auto' : ''};align-items:center;gap:${compact ? 2 : 5}px 10px;line-height:${compact ? 15 : 18}px`;
  const cells = series.map(() => ({
    dot: tooltipCell(grid, 'width:7px;height:7px;border-radius:50%'),
    label: tooltipCell(grid),
    value: tooltipCell(grid, numberStyle),
    cost: moneyColumn ? amountCell(grid) : null,
    item: undefined as TrendSeries | undefined,
  }));
  const footer = document.createElement('div');
  footer.style.cssText = 'border-top:1px solid var(--ag-border);margin-top:6px;padding-top:6px;display:grid;grid-template-columns:1fr auto;gap:4px 12px';
  const extra: { label: HTMLElement; value: ReturnType<typeof amountCell> }[] = [];
  root.replaceChildren(title, grid);
  return (index: number) => {
    if (index < 0 || index >= model.times.length) return false;
    title.textContent = model.times[index]!;
    const rows = model.sortTooltip
      ? series.slice().sort((a, b) => (b.values[index] ?? 0) - (a.values[index] ?? 0))
      : series;
    rows.forEach((item, row) => {
      const cell = cells[row]!;
      if (cell.item !== item) {
        cell.item = item;
        cell.dot.style.backgroundColor = item.color;
        cell.label.textContent = item.label;
      }
      const value = item.values[index];
      const text = value == null ? '-' : (item.format ?? compactNumber)(value);
      if (cell.value.textContent !== text) cell.value.textContent = text;
      const cost = item.costs?.[index];
      cell.cost?.(cost == null ? '-' : '$' + cost.toFixed(2), 'actual');
    });
    const details = model.details?.(index) ?? [];
    if (details.length !== extra.length) {
      footer.replaceChildren();
      extra.length = 0;
      for (let i = 0; i < details.length; i++) extra.push({ label: tooltipCell(footer), value: amountCell(footer) });
      if (details.length) root.append(footer);
      else footer.remove();
    }
    details.forEach((detail, i) => {
      const cell = extra[i]!;
      if (cell.label.textContent !== detail.label) cell.label.textContent = detail.label;
      cell.value(detail.value, detail.costTone);
    });
    return true;
  };
}

/**
 * Computes human-readable Y-axis ticks starting at 0 with roughly `splitCount`
 * intervals (matching ECharts' default nice-number axis scaling).
 */
export function computeNiceTicks(rawMax: number, fixedMax?: number, splitCount = 3): { max: number; ticks: number[] } {
  if (fixedMax != null && Number.isFinite(fixedMax) && fixedMax > 0) {
    if (fixedMax === 100 && splitCount === 3) {
      return { max: 100, ticks: [0, 25, 50, 75, 100] };
    }
    const step = fixedMax / splitCount;
    const ticks: number[] = [];
    for (let i = 0; i <= splitCount; i += 1) {
      ticks.push(Number((step * i).toPrecision(10)));
    }
    return { max: fixedMax, ticks };
  }

  const safeMax = Number.isFinite(rawMax) && rawMax > 0 ? rawMax : 1;
  const roughStep = safeMax / Math.max(1, splitCount);
  const magnitude = 10 ** Math.floor(Math.log10(roughStep));
  const residual = roughStep / magnitude;

  let niceFraction: number;
  if (residual <= 1) niceFraction = 1;
  else if (residual <= 2) niceFraction = 2;
  else if (residual <= 2.5) niceFraction = 2.5;
  else if (residual <= 5) niceFraction = 5;
  else niceFraction = 10;

  const step = niceFraction * magnitude;
  const max = Math.max(step, Math.ceil(safeMax / step) * step);
  const count = Math.round(max / step);
  const ticks: number[] = [];
  for (let i = 0; i <= count; i += 1) {
    ticks.push(Number((step * i).toPrecision(10)));
  }
  return { max: Number(max.toPrecision(10)), ticks };
}

/**
 * Picks non-overlapping X-axis tick indices based on available plot width.
 */
export function pickXAxisTickIndices(count: number, plotWidth: number, minLabelSpacing = 54): number[] {
  if (count <= 0) return [];
  if (count === 1) return [0];
  const maxTicks = Math.max(2, Math.floor(plotWidth / Math.max(24, minLabelSpacing)) + 1);
  if (count <= maxTicks) {
    return Array.from({ length: count }, (_, idx) => idx);
  }
  const step = Math.ceil((count - 1) / (maxTicks - 1));
  const indices: number[] = [];
  for (let idx = 0; idx < count; idx += step) {
    indices.push(idx);
  }
  const last = indices[indices.length - 1] ?? 0;
  if (last !== count - 1 && ((count - 1 - last) / (count - 1)) * plotWidth >= minLabelSpacing * 0.72) {
    indices.push(count - 1);
  }
  return indices;
}

function fmtCoord(value: number): string {
  return Number.isInteger(value) ? String(value) : value.toFixed(2);
}

/**
 * Builds an SVG path for contiguous non-null segments using Fritsch–Carlson
 * monotone cubic Hermite splines (smooth, never overshoots data extrema or 0,
 * matching ECharts' `smooth: 0.25, smoothMonotone: 'x', connectNulls: false`).
 */
export function buildMonotoneSegments(
  points: readonly (PlotPoint | null)[],
  smoothness = 0.25,
  baselineY?: number,
): { linePath: string; areaPath: string; segments: PlotPoint[][] } {
  const segments: PlotPoint[][] = [];
  let current: PlotPoint[] = [];

  for (const point of points) {
    if (point) {
      current.push(point);
    } else if (current.length > 0) {
      segments.push(current);
      current = [];
    }
  }
  if (current.length > 0) segments.push(current);

  const areas: string[] = [];
  const lines: string[] = [];
  for (const seg of segments) {
    if (seg.length < 2) continue;
    const first = seg[0]!;
    const line = buildSegmentPath(seg);
    lines.push(line);
    if (baselineY != null) {
      const last = seg[seg.length - 1]!;
      areas.push(`${line} L${fmtCoord(last.x)} ${fmtCoord(baselineY)} L${fmtCoord(first.x)} ${fmtCoord(baselineY)} Z`);
    }
  }
  return { linePath: lines.join(' '), areaPath: areas.join(' '), segments };

  function buildSegmentPath(seg: PlotPoint[]) {
    const first = seg[0]!;
    const parts: string[] = [];
    parts.push(`M${fmtCoord(first.x)} ${fmtCoord(first.y)}`);
    if (seg.length === 2) {
      const second = seg[1]!;
      parts.push(`L${fmtCoord(second.x)} ${fmtCoord(second.y)}`);
      return parts.join(' ');
    }

    const n = seg.length;
    const dx: number[] = new Array(n - 1);
    const slopes: number[] = new Array(n - 1);
    for (let i = 0; i < n - 1; i += 1) {
      const p0 = seg[i]!;
      const p1 = seg[i + 1]!;
      const d = p1.x - p0.x;
      dx[i] = d;
      slopes[i] = d !== 0 ? (p1.y - p0.y) / d : 0;
    }

    const tangents: number[] = new Array(n);
    tangents[0] = slopes[0] ?? 0;
    tangents[n - 1] = slopes[n - 2] ?? 0;
    for (let i = 1; i < n - 1; i += 1) {
      const sPrev = slopes[i - 1] ?? 0;
      const sNext = slopes[i] ?? 0;
      if (sPrev * sNext <= 0) {
        tangents[i] = 0;
      } else {
        const w1 = 2 * (dx[i] ?? 0) + (dx[i - 1] ?? 0);
        const w2 = (dx[i] ?? 0) + 2 * (dx[i - 1] ?? 0);
        tangents[i] = (w1 + w2) / (w1 / sPrev + w2 / sNext);
      }
    }

    // Clamp tangents to preserve strict monotonicity.
    for (let i = 0; i < n - 1; i += 1) {
      const slope = slopes[i] ?? 0;
      if (slope === 0) {
        tangents[i] = 0;
        tangents[i + 1] = 0;
      } else {
        const alpha = (tangents[i] ?? 0) / slope;
        const beta = (tangents[i + 1] ?? 0) / slope;
        const hypot = Math.hypot(alpha, beta);
        if (hypot > 3) {
          const scale = 3 / hypot;
          tangents[i] = scale * alpha * slope;
          tangents[i + 1] = scale * beta * slope;
        }
      }
    }

    const tension = Math.min(1, Math.max(0, smoothness)) / 0.3333;
    const handleScale = Math.min(1, tension) / 3;
    for (let i = 0; i < n - 1; i += 1) {
      const p0 = seg[i]!;
      const p1 = seg[i + 1]!;
      const stepX = dx[i] ?? 0;
      const c1x = p0.x + stepX * handleScale;
      const c1y = p0.y + (tangents[i] ?? 0) * stepX * handleScale;
      const c2x = p1.x - stepX * handleScale;
      const c2y = p1.y - (tangents[i + 1] ?? 0) * stepX * handleScale;
      parts.push(
        `C${fmtCoord(c1x)} ${fmtCoord(c1y)} ${fmtCoord(c2x)} ${fmtCoord(c2y)} ${fmtCoord(p1.x)} ${fmtCoord(p1.y)}`,
      );
    }
    return parts.join(' ');
  }
}

// 同色标记合成一个路径；密集曲线只绘制两侧断开的孤立点。
export function buildSymbolPath(segments: PlotPoint[][], radius: number, sparse: boolean) {
  const diameter = radius * 2;
  const circle = `a${radius} ${radius} 0 1 0 ${diameter} 0a${radius} ${radius} 0 1 0 -${diameter} 0Z`;
  const parts: string[] = [];
  for (const segment of segments) {
    if (!sparse && segment.length > 1) continue;
    for (const point of segment) parts.push(`M${fmtCoord(point.x - radius)} ${fmtCoord(point.y)}${circle}`);
  }
  return parts.join(' ');
}
