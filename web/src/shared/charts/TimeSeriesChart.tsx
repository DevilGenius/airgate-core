import {
  memo,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import {
  buildMonotoneSegments,
  buildSymbolPath,
  chartTimeLabel,
  compactNumber,
  computeNiceTicks,
  createTooltipRenderer,
  pickXAxisTickIndices,
  type PlotPoint,
  type TimeSeriesModel,
  type TrendSeries,
} from './timeSeries';

const LEGEND_HEIGHT = 28;
const PLOT_TOP_PAD = 12;
const SINGLE_LINE_X_LABEL_HEIGHT = 20;
const TWO_LINE_X_LABEL_HEIGHT = 30;
const AXIS_LABEL_FONT_SIZE = 10;
const AXIS_CHAR_WIDTH = 6.2;
const AXIS_SIDE_GAP = 10;
const TOOLTIP_GAP = 14;
const TOOLTIP_EDGE_PAD = 8;

interface AxisScale {
  format: (value: number) => string;
  max: number;
  ticks: number[];
  width: number;
}

interface ComputedSeriesGeometry {
  areaPath: string;
  symbolPath: string;
  color: string;
  dashed: boolean;
  key: string;
  linePath: string;
  points: (PlotPoint | null)[];
}

function estimateAxisWidth(ticks: readonly number[], format: (value: number) => string): number {
  let maxChars = 1;
  for (const tick of ticks) {
    const label = format(tick);
    if (label.length > maxChars) maxChars = label.length;
  }
  return Math.max(24, Math.ceil(maxChars * AXIS_CHAR_WIDTH + AXIS_SIDE_GAP));
}

function sanitizeGradientSuffix(key: string, index: number): string {
  const safe = key.replace(/[^a-zA-Z0-9_-]/g, '_');
  return `${safe || 's'}-${index}`;
}

export const TimeSeriesChart = memo(function TimeSeriesChart({
  model,
  label,
}: {
  model: TimeSeriesModel;
  label: string;
}) {
  const chartId = useId().replace(/:/g, '');
  const containerRef = useRef<HTMLDivElement>(null);
  const legendRef = useRef<HTMLDivElement>(null);
  const crosshairRef = useRef<SVGLineElement>(null);
  const tooltipRef = useRef<HTMLDivElement>(null);
  const dotRefs = useRef<Map<string, SVGCircleElement>>(new Map());
  const hoveredIndexRef = useRef<number>(-1);
  const cachedBoxRef = useRef<{ height: number; left: number; top: number; width: number } | null>(null);
  const renderTipRef = useRef<ReturnType<typeof createTooltipRenderer> | null>(null);
  const pointerRef = useRef<{ x: number; y: number } | null>(null);

  const [size, setSize] = useState<{ width: number; height: number }>({ width: 0, height: 0 });
  const [hiddenKeys, setHiddenKeys] = useState<ReadonlySet<string>>(() => new Set());
  const focusedKeyRef = useRef<string | null>(null);
  const [legendScroll, setLegendScroll] = useState<{ canLeft: boolean; canRight: boolean }>({
    canLeft: false,
    canRight: false,
  });

  // 自动刷新保留图例开关；移除已消失序列，防止筛选切换后状态无限增长。
  useEffect(() => {
    setHiddenKeys((prev) => {
      if (prev.size === 0) return prev;
      const activeKeys = new Set(model.series.map(series => series.key));
      let changed = false;
      const next = new Set<string>();
      for (const key of prev) {
        if (activeKeys.has(key)) next.add(key);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [model.series]);

  useEffect(() => {
    const element = containerRef.current;
    if (!element) return;
    const syncSize = () => {
      const width = element.clientWidth;
      const height = element.clientHeight;
      cachedBoxRef.current = null;
      setSize((prev) => (prev.width === width && prev.height === height ? prev : { width, height }));
    };
    syncSize();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(syncSize);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const syncLegendOverflow = useCallback(() => {
    const el = legendRef.current;
    if (!el) return;
    const canLeft = el.scrollLeft > 1;
    const canRight = el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
    setLegendScroll((prev) => (
      prev.canLeft === canLeft && prev.canRight === canRight ? prev : { canLeft, canRight }
    ));
  }, []);

  useEffect(() => {
    syncLegendOverflow();
  }, [model.series, size.width, syncLegendOverflow]);

  const visibleKeySet = useMemo(() => {
    const set = new Set<string>();
    for (const series of model.series) {
      if (!hiddenKeys.has(series.key)) set.add(series.key);
    }
    return set;
  }, [hiddenKeys, model.series]);

  // 图例扫过只改变路径透明度，不让每次进入/离开重新协调整棵 SVG。
  const highlightSeries = useCallback((key: string | null) => {
    focusedKeyRef.current = key;
    containerRef.current?.querySelectorAll<SVGElement>('[data-chart-series], [data-chart-area]').forEach(node => {
      const dim = key !== null && (node.dataset.chartSeries ?? node.dataset.chartArea) !== key;
      node.style.opacity = dim ? (node.dataset.chartArea != null ? '0.2' : '0.22') : '';
    });
  }, []);

  useLayoutEffect(() => {
    const key = focusedKeyRef.current;
    if (key !== null) highlightSeries(visibleKeySet.has(key) ? key : null);
  }, [highlightSeries, visibleKeySet]);

  const toggleSeries = useCallback((key: string) => {
    setHiddenKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }, []);

  const scrollLegend = useCallback((delta: number) => {
    const el = legendRef.current;
    if (!el) return;
    el.scrollBy({ left: delta, behavior: 'smooth' });
  }, []);

  const svgWidth = size.width;
  const svgHeight = Math.max(0, size.height - LEGEND_HEIGHT);
  const formattedXLabels = useMemo(() => model.times.map(chartTimeLabel), [model.times]);
  const hasTwoLineXLabels = useMemo(
    () => formattedXLabels.some(item => item.includes('\n')),
    [formattedXLabels],
  );

  const layout = useMemo(() => {
    if (svgWidth <= 0 || svgHeight <= 0 || model.times.length === 0) return null;

    const visibleSeries = model.series.filter(series => visibleKeySet.has(series.key));
    const axesDefs = model.axes?.length ? model.axes : [{}];
    const axisScales: AxisScale[] = axesDefs.map((axisDef, axisIndex) => {
      let maxVal = 0;
      for (const series of visibleSeries) {
        if ((series.axis ?? 0) !== axisIndex) continue;
        for (const value of series.values) {
          if (value != null && Number.isFinite(value) && value > maxVal) {
            maxVal = value;
          }
        }
      }
      const format = axisDef.format ?? compactNumber;
      const { max, ticks } = computeNiceTicks(maxVal, axisDef.max, 3);
      return {
        format,
        max,
        ticks,
        width: estimateAxisWidth(ticks, format),
      };
    });

    const hasRightAxis = axisScales.length > 1;
    const padLeft = (axisScales[0]?.width ?? 32) + 4;
    const padRight = hasRightAxis ? (axisScales[1]?.width ?? 36) + 4 : 10;
    const padTop = PLOT_TOP_PAD;
    const padBottom = hasTwoLineXLabels ? TWO_LINE_X_LABEL_HEIGHT : SINGLE_LINE_X_LABEL_HEIGHT;

    const plotWidth = Math.max(1, svgWidth - padLeft - padRight);
    const plotHeight = Math.max(1, svgHeight - padTop - padBottom);
    const baselineY = padTop + plotHeight;
    const count = model.times.length;

    const xCoords: number[] = new Array(count);
    if (count === 1) {
      xCoords[0] = padLeft + plotWidth / 2;
    } else {
      const stepX = plotWidth / (count - 1);
      for (let i = 0; i < count; i += 1) {
        xCoords[i] = padLeft + i * stepX;
      }
    }

    const xTickIndices = pickXAxisTickIndices(count, plotWidth, hasTwoLineXLabels ? 56 : 48);
    const symbolRadius = count === 1 ? 3.5 : 2.5;

    const seriesGeometries: ComputedSeriesGeometry[] = visibleSeries.map((series: TrendSeries) => {
      const axisIndex = series.axis ?? 0;
      const scale = axisScales[axisIndex] ?? axisScales[0]!;
      let nonNullCount = 0;
      const points: (PlotPoint | null)[] = new Array(count);
      for (let i = 0; i < count; i += 1) {
        const value = series.values[i];
        if (value == null || !Number.isFinite(value)) {
          points[i] = null;
          continue;
        }
        nonNullCount += 1;
        const ratio = scale.max > 0 ? Math.min(1, Math.max(0, value / scale.max)) : 0;
        points[i] = {
          x: xCoords[i]!,
          y: baselineY - ratio * plotHeight,
        };
      }

      const { linePath, areaPath, segments } = buildMonotoneSegments(points, 0.25, series.area ? baselineY : undefined);
      return {
        areaPath,
        symbolPath: buildSymbolPath(segments, symbolRadius, nonNullCount <= 12),
        color: series.color,
        dashed: Boolean(series.dashed),
        key: series.key,
        linePath,
        points,
      };
    });

    return {
      axisScales,
      baselineY,
      hasRightAxis,
      padBottom,
      padLeft,
      padRight,
      padTop,
      plotHeight,
      plotWidth,
      seriesGeometries,
      xCoords,
      xTickIndices,
    };
  }, [hasTwoLineXLabels, model.axes, model.series, model.times.length, svgHeight, svgWidth, visibleKeySet]);

  const hideHoverOverlay = useCallback(() => {
    pointerRef.current = null;
    hoveredIndexRef.current = -1;
    const crosshair = crosshairRef.current;
    if (crosshair) crosshair.style.opacity = '0';
    for (const dot of dotRefs.current.values()) {
      dot.style.opacity = '0';
    }
    const tooltip = tooltipRef.current;
    if (tooltip) {
      tooltip.style.opacity = '0';
      tooltip.style.visibility = 'hidden';
    }
  }, []);

  const applyHoverIndex = useCallback((index: number, pointerX: number, pointerY: number) => {
    if (!layout || index < 0 || index >= layout.xCoords.length) {
      hideHoverOverlay();
      return;
    }
    const tooltip = tooltipRef.current;
    if (!tooltip) return;
    if (hoveredIndexRef.current !== index) {
      const x = layout.xCoords[index]!;
      const crosshair = crosshairRef.current;
      if (crosshair) {
        crosshair.style.transform = `translate3d(${x}px, 0, 0)`;
        crosshair.style.opacity = '1';
      }
      for (const series of layout.seriesGeometries) {
        const dot = dotRefs.current.get(series.key);
        if (!dot) continue;
        const point = series.points[index];
        if (point) dot.style.transform = `translate3d(${point.x}px, ${point.y}px, 0)`;
        dot.style.opacity = point ? '1' : '0';
      }
      renderTipRef.current ??= createTooltipRenderer(tooltip, model, visibleKeySet);
      renderTipRef.current(index);
      tooltip.style.visibility = 'visible';
      tooltip.style.opacity = '1';
      hoveredIndexRef.current = index;
    }

    // transform 百分比相对提示框自身尺寸，交给浏览器约束位置，避免写完内容同步读取 offsetWidth/Height。
    const edge = TOOLTIP_EDGE_PAD;
    const x = pointerX < size.width / 2 ? `${Math.round(pointerX + TOOLTIP_GAP)}px` : `${Math.round(pointerX - TOOLTIP_GAP)}px - 100%`;
    const left = `clamp(${edge}px, ${x}, ${size.width - edge}px - 100%)`;
    const top = `clamp(${edge}px, ${Math.round(pointerY)}px - 50%, ${size.height - edge}px - 100%)`;
    tooltip.style.transform = `translate3d(${left}, ${top}, 0)`;
  }, [hideHoverOverlay, layout, model, size.height, size.width, visibleKeySet]);

  const updatePointer = useCallback((clientX: number, clientY: number) => {
    if (!layout || !containerRef.current) {
      hideHoverOverlay();
      return;
    }
    const box = cachedBoxRef.current ??= containerRef.current.getBoundingClientRect();
    const relX = clientX - box.left;
    const relY = clientY - box.top;
    const count = layout.xCoords.length;
    let index = 0;
    if (count > 1) {
      const clampedX = Math.min(layout.padLeft + layout.plotWidth, Math.max(layout.padLeft, relX));
      index = Math.round(((clampedX - layout.padLeft) / layout.plotWidth) * (count - 1));
    }
    applyHoverIndex(index, relX, relY);
  }, [applyHoverIndex, hideHoverOverlay, layout]);

  useLayoutEffect(() => {
    renderTipRef.current = null;
    hoveredIndexRef.current = -1;
    const pointer = pointerRef.current;
    if (pointer) updatePointer(pointer.x, pointer.y);
  }, [updatePointer]);

  const handlePlotPointerMove = useCallback((event: ReactPointerEvent<SVGSVGElement>) => {
    pointerRef.current = { x: event.clientX, y: event.clientY };
    updatePointer(event.clientX, event.clientY);
  }, [updatePointer]);

  const handlePlotPointerLeave = useCallback(() => {
    cachedBoxRef.current = null;
    hideHoverOverlay();
  }, [hideHoverOverlay]);

  const setDotRef = useCallback((key: string, node: SVGCircleElement | null) => {
    if (node) dotRefs.current.set(key, node);
    else dotRefs.current.delete(key);
  }, []);

  return (
    <div
      ref={containerRef}
      role="img"
      aria-label={label}
      className="relative flex h-full min-h-0 w-full min-w-0 flex-col select-none"
      style={{ fontFamily: 'var(--ag-font-sans)' }}
    >
      {/* Legend */}
      <div className="flex h-[28px] shrink-0 items-center gap-1">
        {legendScroll.canLeft ? (
          <button
            type="button"
            aria-label="Scroll legend left"
            className="flex h-5 w-5 shrink-0 items-center justify-center rounded text-text-tertiary transition-colors hover:text-text"
            onClick={() => scrollLegend(-140)}
          >
            <ChevronLeft className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        ) : null}
        <div
          ref={legendRef}
          className="flex min-w-0 flex-1 items-center gap-4 overflow-x-auto hide-scrollbar whitespace-nowrap"
          onScroll={syncLegendOverflow}
        >
          {model.series.map((series) => {
            const hidden = hiddenKeys.has(series.key);
            return (
              <button
                key={series.key}
                type="button"
                aria-pressed={!hidden}
                data-chart-legend-item={series.key}
                className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 border-0 bg-transparent p-0 text-[11px] leading-none transition-opacity"
                style={{
                  color: 'var(--ag-text-tertiary)',
                  opacity: hidden ? 0.36 : 1,
                }}
                onClick={() => toggleSeries(series.key)}
                onPointerEnter={() => { if (!hidden) highlightSeries(series.key); }}
                onPointerLeave={() => highlightSeries(null)}
              >
                <span
                  aria-hidden="true"
                  className="inline-block h-0 w-4 shrink-0"
                  style={{
                    borderTop: `2px ${series.dashed ? 'dashed' : 'solid'} ${series.color}`,
                  }}
                />
                <span>{series.label}</span>
              </button>
            );
          })}
        </div>
        {legendScroll.canRight ? (
          <button
            type="button"
            aria-label="Scroll legend right"
            className="flex h-5 w-5 shrink-0 items-center justify-center rounded text-text-tertiary transition-colors hover:text-text"
            onClick={() => scrollLegend(140)}
          >
            <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        ) : null}
      </div>

      {/* Plot SVG */}
      <div className="relative min-h-0 flex-1">
        {layout ? (
          <svg
            width={svgWidth}
            height={svgHeight}
            viewBox={`0 0 ${svgWidth} ${svgHeight}`}
            className="block h-full w-full overflow-visible"
            onPointerMove={handlePlotPointerMove}
            onPointerLeave={handlePlotPointerLeave}
          >
            <defs>
              {layout.seriesGeometries.map((series, index) => (
                series.areaPath ? (
                  <linearGradient
                    key={series.key}
                    id={`ag-area-${chartId}-${sanitizeGradientSuffix(series.key, index)}`}
                    x1="0"
                    y1="0"
                    x2="0"
                    y2="1"
                  >
                    <stop offset="0%" stopColor={series.color} stopOpacity={0.16} />
                    <stop offset="100%" stopColor={series.color} stopOpacity={0} />
                  </linearGradient>
                ) : null
              ))}
            </defs>

            {/* Horizontal grid lines + Left Y-axis ticks */}
            {layout.axisScales[0]?.ticks.map((tick) => {
              const scale = layout.axisScales[0]!;
              const ratio = scale.max > 0 ? tick / scale.max : 0;
              const y = layout.baselineY - ratio * layout.plotHeight;
              return (
                <g key={`y0-${tick}`}>
                  <line
                    x1={layout.padLeft}
                    y1={y}
                    x2={layout.padLeft + layout.plotWidth}
                    y2={y}
                    stroke="var(--ag-border-subtle)"
                    strokeDasharray="3 3"
                    strokeWidth={1}
                  />
                  <text
                    x={layout.padLeft - 8}
                    y={y}
                    textAnchor="end"
                    dominantBaseline="central"
                    fill="var(--ag-text-tertiary)"
                    fontSize={AXIS_LABEL_FONT_SIZE}
                    style={{ fontVariantNumeric: 'tabular-nums' }}
                  >
                    {scale.format(tick)}
                  </text>
                </g>
              );
            })}

            {/* Right Y-axis ticks (if dual axis) */}
            {layout.hasRightAxis && layout.axisScales[1]?.ticks.map((tick) => {
              const scale = layout.axisScales[1]!;
              const ratio = scale.max > 0 ? tick / scale.max : 0;
              const y = layout.baselineY - ratio * layout.plotHeight;
              return (
                <text
                  key={`y1-${tick}`}
                  x={layout.padLeft + layout.plotWidth + 8}
                  y={y}
                  textAnchor="start"
                  dominantBaseline="central"
                  fill="var(--ag-text-tertiary)"
                  fontSize={AXIS_LABEL_FONT_SIZE}
                  style={{ fontVariantNumeric: 'tabular-nums' }}
                >
                  {scale.format(tick)}
                </text>
              );
            })}

            {/* X-axis labels */}
            {layout.xTickIndices.map((idx) => {
              const x = layout.xCoords[idx]!;
              const lines = (formattedXLabels[idx] ?? '').split('\n');
              const isFirst = idx === 0 && layout.xCoords.length > 1;
              const isLast = idx === layout.xCoords.length - 1 && layout.xCoords.length > 1;
              const anchor = isFirst ? 'start' : isLast ? 'end' : 'middle';
              return (
                <text
                  key={`x-${idx}`}
                  x={x}
                  y={layout.baselineY + 12}
                  textAnchor={anchor}
                  fill="var(--ag-text-tertiary)"
                  fontSize={AXIS_LABEL_FONT_SIZE}
                  style={{ fontVariantNumeric: 'tabular-nums' }}
                >
                  {lines.map((line, lineIdx) => (
                    <tspan key={lineIdx} x={x} dy={lineIdx === 0 ? 0 : 12}>
                      {line}
                    </tspan>
                  ))}
                </text>
              );
            })}

            {/* Area fills */}
            {layout.seriesGeometries.map((series, index) => {
              if (!series.areaPath) return null;
              return (
                <path
                  key={`area-${series.key}`}
                  data-chart-area={series.key}
                  d={series.areaPath}
                  fill={`url(#ag-area-${chartId}-${sanitizeGradientSuffix(series.key, index)})`}
                  style={{ transition: 'opacity 120ms ease' }}
                />
              );
            })}

            {/* Series lines & sparse symbols */}
            {layout.seriesGeometries.map((series) => {
              return (
                <g
                  key={`line-${series.key}`}
                  data-chart-series={series.key}
                  style={{ transition: 'opacity 120ms ease' }}
                >
                  {series.linePath ? (
                    <path
                      d={series.linePath}
                      fill="none"
                      stroke={series.color}
                      strokeWidth={series.dashed ? 1.6 : 2.2}
                      strokeDasharray={series.dashed ? '4 4' : undefined}
                      strokeLinecap="round"
                      strokeLinejoin="round"
                    />
                  ) : null}
                  {series.symbolPath ? (
                    <path
                      data-chart-symbols=""
                      d={series.symbolPath}
                      fill={series.color}
                      stroke="var(--ag-surface)"
                      strokeWidth={1.2}
                    />
                  ) : null}
                </g>
              );
            })}

            {/* Hover crosshair (updated directly via transform for 120Hz zero-rerender tracking) */}
            <line
              ref={crosshairRef}
              x1={0}
              y1={layout.padTop}
              x2={0}
              y2={layout.baselineY}
              stroke="var(--ag-border)"
              strokeDasharray="3 3"
              strokeWidth={1}
              style={{ opacity: 0, pointerEvents: 'none' }}
            />

            {/* Active hover dots (updated directly via transform) */}
            {layout.seriesGeometries.map((series) => (
              <circle
                key={`dot-${series.key}`}
                ref={(node) => setDotRef(series.key, node)}
                cx={0}
                cy={0}
                r={3.5}
                fill={series.color}
                stroke="var(--ag-surface)"
                strokeWidth={1.5}
                style={{ opacity: 0, pointerEvents: 'none' }}
              />
            ))}
          </svg>
        ) : null}
      </div>

      {/* Confined floating tooltip (updated directly via DOM without React re-render) */}
      <div
        ref={tooltipRef}
        data-chart-tooltip=""
        className="pointer-events-none absolute top-0 left-0 z-20"
        style={{
          background: 'var(--ag-surface)',
          color: 'var(--ag-text)',
          fontFamily: 'var(--ag-font-sans)',
          fontSize: '12px',
          padding: '10px 14px',
          borderRadius: '12px',
          boxShadow: '0 6px 24px rgb(0 0 0 / 15%)',
          maxWidth: '100%',
          contain: 'layout style',
          opacity: 0,
          visibility: 'hidden',
          willChange: 'transform',
        }}
      />
    </div>
  );
});
