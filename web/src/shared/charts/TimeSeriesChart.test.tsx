import { Profiler, StrictMode } from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TimeSeriesChart } from './TimeSeriesChart';
import type { TimeSeriesModel } from './timeSeries';

let width = 640;
let height = 248;
let onResize: (() => void) | null = null;
const resizeDisconnect = vi.fn();

const sampleModel: TimeSeriesModel = {
  times: ['2026-08-16 10:00', '2026-08-16 11:00', '2026-08-16 12:00'],
  axes: [{}, { max: 100, format: (v) => `${v}%` }],
  series: [
    { key: 'input', label: 'Input', color: '#10b981', values: [100, 300, 200], area: true },
    { key: 'ratio', label: 'Ratio', color: '#c084fc', values: [25, 50, 75], axis: 1, dashed: true, format: (v) => `${v}%` },
  ],
};

beforeEach(() => {
  vi.clearAllMocks();
  width = 640;
  height = 248;
  onResize = null;
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => width);
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(() => height);
  vi.stubGlobal('ResizeObserver', class {
    constructor(cb: () => void) { onResize = cb; }
    observe() {}
    disconnect() { resizeDisconnect(); }
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('TimeSeriesChart native SVG renderer', () => {
  it('waits for non-zero container size, then renders axes, lines, area gradients, and cleans up on unmount', () => {
    width = 0;
    const { container, unmount } = render(<TimeSeriesChart model={sampleModel} label="Token Trend" />);
    expect(screen.getByRole('img', { name: 'Token Trend' })).toBeInTheDocument();
    expect(container.querySelector('svg')).toBeNull();

    width = 640;
    act(() => { onResize?.(); });
    expect(container.querySelector('svg')).toBeInTheDocument();
    expect(container.querySelector('[data-chart-series="input"] path')).toBeInTheDocument();
    expect(container.querySelector('[data-chart-series="ratio"] path')).toHaveAttribute('stroke-dasharray', '4 4');
    expect(container.querySelectorAll('linearGradient')).toHaveLength(1);

    unmount();
    expect(resizeDisconnect).toHaveBeenCalledTimes(1);
  });

  it('toggles series visibility via legend, preserves state across data refreshes, and prunes removed series', () => {
    const { container, rerender } = render(<TimeSeriesChart model={sampleModel} label="Trend" />);
    const inputLegend = screen.getByRole('button', { name: 'Input' });
    expect(inputLegend).toHaveAttribute('aria-pressed', 'true');
    expect(container.querySelector('[data-chart-series="input"]')).toBeInTheDocument();

    fireEvent.click(inputLegend);
    expect(inputLegend).toHaveAttribute('aria-pressed', 'false');
    expect(container.querySelector('[data-chart-series="input"]')).toBeNull();

    // Refresh data with same series keys -> hidden state preserved.
    rerender(
      <TimeSeriesChart
        model={{
          ...sampleModel,
          series: [
            { ...sampleModel.series[0]!, values: [200, 400, 300] },
            sampleModel.series[1]!,
          ],
        }}
        label="Trend"
      />,
    );
    expect(screen.getByRole('button', { name: 'Input' })).toHaveAttribute('aria-pressed', 'false');
    expect(container.querySelector('[data-chart-series="input"]')).toBeNull();

    // Remove input series then bring it back -> stale hidden state was pruned.
    rerender(<TimeSeriesChart model={{ ...sampleModel, series: [sampleModel.series[1]!] }} label="Trend" />);
    rerender(<TimeSeriesChart model={sampleModel} label="Trend" />);
    expect(screen.getByRole('button', { name: 'Input' })).toHaveAttribute('aria-pressed', 'true');
    expect(container.querySelector('[data-chart-series="input"]')).toBeInTheDocument();
  });

  it('updates crosshair and tooltip directly on pointer move and hides on leave', () => {
    const { container } = render(<TimeSeriesChart model={sampleModel} label="Trend" />);
    const root = screen.getByRole('img', { name: 'Trend' });
    const svg = container.querySelector('svg')!;
    const tooltip = container.querySelector<HTMLDivElement>('[data-chart-tooltip]')!;

    vi.spyOn(root, 'getBoundingClientRect').mockReturnValue({
      x: 0, y: 0, left: 0, top: 0, right: 640, bottom: 248, width: 640, height: 248, toJSON: () => ({}),
    });

    expect(tooltip.style.visibility).toBe('hidden');

    fireEvent.pointerEnter(svg, { clientX: 320, clientY: 120 });
    fireEvent.pointerMove(svg, { clientX: 320, clientY: 120 });
    expect(tooltip.style.visibility).toBe('visible');
    expect(tooltip.textContent).toContain('2026-08-16 11:00');
    expect(tooltip.textContent).toContain('300');
    expect(tooltip.textContent).toContain('50%');

    fireEvent.pointerLeave(svg);
    expect(tooltip.style.visibility).toBe('hidden');
  });

  it('highlights without a React commit and clears emphasis when the focused series disappears', () => {
    const commit = vi.fn();
    const chart = (model: TimeSeriesModel) => (
      <Profiler id="chart" onRender={commit}><TimeSeriesChart model={model} label="Trend" /></Profiler>
    );
    const { container, rerender } = render(chart(sampleModel));
    const ratio = screen.getByRole('button', { name: 'Ratio' });
    const line = container.querySelector<SVGGElement>('[data-chart-series="input"]')!;
    const area = container.querySelector<SVGPathElement>('[data-chart-area="input"]')!;
    commit.mockClear();
    fireEvent.pointerEnter(ratio);
    expect(line.style.opacity).toBe('0.22');
    expect(area.style.opacity).toBe('0.2');
    fireEvent.pointerLeave(ratio);
    expect(line.style.opacity).toBe('');
    fireEvent.pointerEnter(ratio);
    expect(commit).not.toHaveBeenCalled();
    rerender(chart({ ...sampleModel, series: [sampleModel.series[0]!] }));
    expect(line.style.opacity).toBe('');
    expect(area.style.opacity).toBe('');
  });

  it('reuses tooltip cells across buckets and refreshes values under a stationary pointer', () => {
    const { container, rerender } = render(<TimeSeriesChart model={sampleModel} label="Trend" />);
    const svg = container.querySelector('svg')!;
    const tooltip = container.querySelector<HTMLElement>('[data-chart-tooltip]')!;
    const widthRead = vi.spyOn(tooltip, 'offsetWidth', 'get');
    const heightRead = vi.spyOn(tooltip, 'offsetHeight', 'get');
    fireEvent.pointerMove(svg, { clientX: 48, clientY: 100 });
    const grid = tooltip.children[1];
    expect(tooltip.textContent).toContain('100');
    fireEvent.pointerMove(svg, { clientX: 320, clientY: 100 });
    expect(tooltip.children[1]).toBe(grid);
    expect(tooltip.textContent).toContain('300');
    const updated = { ...sampleModel, series: [{ ...sampleModel.series[0]!, values: [100, 456, 200] }] };
    rerender(<TimeSeriesChart model={updated} label="Trend" />);
    expect(tooltip.textContent).toContain('456');
    expect(tooltip.textContent).not.toContain('Ratio');
    expect(widthRead).not.toHaveBeenCalled();
    expect(heightRead).not.toHaveBeenCalled();
  });

  it('renders cleanly under StrictMode', () => {
    const { container } = render(
      <StrictMode>
        <TimeSeriesChart model={sampleModel} label="Strict Trend" />
      </StrictMode>,
    );
    expect(container.querySelectorAll('svg')).toHaveLength(1);
  });
});
