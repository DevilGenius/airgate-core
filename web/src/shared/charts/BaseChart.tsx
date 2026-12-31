import { useEffect, useRef } from 'react';
import { LineChart } from 'echarts/charts';
import { AriaComponent, GridComponent, LegendScrollComponent, TooltipComponent } from 'echarts/components';
import { init, use, type EChartsType } from 'echarts/core';
import { CanvasRenderer } from 'echarts/renderers';
import type { EChartsOption } from 'echarts';

use([LineChart, GridComponent, LegendScrollComponent, TooltipComponent, AriaComponent, CanvasRenderer]);

export interface ChartTheme {
  text: string;
  muted: string;
  surface: string;
  grid: string;
  pointer: string;
  font: string;
  reducedMotion: boolean;
  color: (value: string) => string;
}

let sharedColorCanvasContext: CanvasRenderingContext2D | null | undefined;
let moduleThemeVersion = 0;
let cachedModuleThemeVersion = -1;
let cachedModuleTheme: ChartTheme | null = null;

function invalidateModuleChartTheme() {
  moduleThemeVersion += 1;
  cachedModuleTheme = null;
}

function getColorCanvasContext(): CanvasRenderingContext2D | null {
  if (sharedColorCanvasContext !== undefined) return sharedColorCanvasContext;
  if (typeof document === 'undefined') {
    sharedColorCanvasContext = null;
    return null;
  }
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = 1;
  sharedColorCanvasContext = canvas.getContext('2d', { willReadFrequently: true });
  return sharedColorCanvasContext;
}

// Canvas 不解析 CSS 变量，先通过浏览器解析主题色，再将颜色交给 ECharts。
// 主题解析结果在模块级缓存，跨图表实例与重挂载复用，仅在主题/动效/字体变化时失效。
function readChartTheme(element: HTMLElement): ChartTheme {
  if (cachedModuleTheme && cachedModuleThemeVersion === moduleThemeVersion) {
    return cachedModuleTheme;
  }
  const probe = document.createElement('span');
  probe.style.display = 'none';
  const context = getColorCanvasContext();
  const colors = new Map<string, string>();
  const probeHost = document.body ?? document.documentElement ?? element;
  const color = (value: string) => {
    const cached = colors.get(value);
    if (cached) return cached;
    probe.style.color = value;
    probeHost.appendChild(probe);
    let resolved = getComputedStyle(probe).color;
    probe.remove();
    // 主题包含 OKLCH；转成 RGBA，保证 ZRender 的渐变和强调色计算也能解析。
    if (context) {
      context.clearRect(0, 0, 1, 1);
      context.fillStyle = resolved;
      context.fillRect(0, 0, 1, 1);
      const [red, green, blue, alpha] = context.getImageData(0, 0, 1, 1).data;
      resolved = `rgba(${red}, ${green}, ${blue}, ${(alpha ?? 255) / 255})`;
    }
    colors.set(value, resolved);
    return resolved;
  };
  const style = getComputedStyle(element);
  const theme: ChartTheme = {
    text: color('var(--ag-text)'),
    muted: color('var(--ag-text-tertiary)'),
    surface: color('var(--ag-surface)'),
    grid: color('var(--ag-border-subtle)'),
    pointer: color('var(--ag-border)'),
    font: style.fontFamily,
    reducedMotion: window.matchMedia('(prefers-reduced-motion: reduce)').matches,
    color,
  };
  cachedModuleTheme = theme;
  cachedModuleThemeVersion = moduleThemeVersion;
  return theme;
}

export function BaseChart({ option, label, className = '' }: {
  option: (theme: ChartTheme) => EChartsOption;
  label: string;
  className?: string;
}) {
  const elementRef = useRef<HTMLDivElement>(null);
  const optionRef = useRef(option);
  const refreshRef = useRef<((flags: { option?: boolean; resize?: boolean; theme?: boolean }) => void) | null>(null);

  useEffect(() => {
    optionRef.current = option;
    refreshRef.current?.({ option: true });
  }, [option]);

  useEffect(() => {
    const element = elementRef.current;
    if (!element) return;
    let chart: EChartsType | undefined;
    let frame = 0;
    let disposed = false;
    let selected: Record<string, boolean> = {};
    let optionDirty = true;
    let resizeDirty = true;
    let themeDirty = true;

    const render = () => {
      frame = 0;
      const width = element.clientWidth;
      const height = element.clientHeight;
      if (disposed || width === 0 || height === 0) return;

      const created = !chart;
      if (!chart) {
        chart = init(element, undefined, { renderer: 'canvas', useDirtyRect: true });
        chart.on('legendselectchanged', (event: unknown) => {
          if (event && typeof event === 'object' && 'selected' in event) {
            selected = { ...event.selected as Record<string, boolean> };
          }
        });
      }

      if (created || resizeDirty) {
        chart.resize({ width, height });
        resizeDirty = false;
      }

      if (created || optionDirty || themeDirty) {
        const theme = readChartTheme(element);
        themeDirty = false;
        optionDirty = false;
        const next = optionRef.current(theme);
        const legend = next.legend;
        if (legend && !Array.isArray(legend)) {
          // 自动刷新保留图例开关；移除已消失序列，防止筛选切换后状态无限增长。
          const names = new Set((Array.isArray(next.series) ? next.series : []).map(series => String(series.name)));
          selected = Object.fromEntries(Object.entries(selected).filter(([name]) => names.has(name)));
          next.legend = { ...legend, selected };
        }
        chart.setOption(next, { notMerge: true, lazyUpdate: true });
      }
    };

    const schedule = (flags: { option?: boolean; resize?: boolean; theme?: boolean } = {}) => {
      if (flags.option) optionDirty = true;
      if (flags.resize) resizeDirty = true;
      if (flags.theme) {
        invalidateModuleChartTheme();
        themeDirty = true;
      }
      if (!disposed && !frame) frame = requestAnimationFrame(render);
    };

    refreshRef.current = schedule;
    const resizeObserver = new ResizeObserver(() => schedule({ resize: true }));
    resizeObserver.observe(element);
    const themeObserver = new MutationObserver(() => schedule({ theme: true }));
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'style', 'data-theme'] });
    const themeStyle = document.getElementById('ag-theme-vars');
    if (themeStyle) themeObserver.observe(themeStyle, { childList: true, characterData: true, subtree: true });
    const motion = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onMotionChange = () => schedule({ theme: true });
    motion.addEventListener('change', onMotionChange);
    if (document.fonts && document.fonts.status !== 'loaded') {
      document.fonts.ready.then(() => schedule({ theme: true }));
    }
    schedule({ option: true, resize: true });
    return () => {
      disposed = true;
      refreshRef.current = null;
      cancelAnimationFrame(frame);
      resizeObserver.disconnect();
      themeObserver.disconnect();
      motion.removeEventListener('change', onMotionChange);
      chart?.dispose();
    };
  }, []);

  return <div ref={elementRef} role="img" aria-label={label} className={`h-full min-h-0 w-full min-w-0 ${className}`} />;
}
