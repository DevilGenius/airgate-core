import { createElement } from 'react';
import { act, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { computeInitialRowCount, findRowIndexAtOffset, useTableRowWindow } from './useTableRowWindow';

const height = (i: number) => i % 5 === 0 ? 96 : 48;
const frames = new Map<number, FrameRequestCallback>();
let frameId = 0;

function Table({ count, disabled = false }: { count: number; disabled?: boolean }) {
  const { containerRef, slots } = useTableRowWindow({
    rowCount: count, getRowHeight: height, disabled, batchSize: 5,
  });
  const indices = slots.filter(slot => typeof slot === 'number');
  return createElement('div', { className: 'ag-main-scroll' },
    createElement('table', null, createElement('tbody', {
      ref: containerRef, 'data-indices': indices.join(','), 'data-gaps': slots.length - indices.length,
    })), String(indices.length));
}

beforeEach(() => {
  vi.stubGlobal('innerHeight', 800);
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
    frames.set(++frameId, cb);
    return frameId;
  });
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id));
});

afterEach(() => {
  frames.clear();
  vi.unstubAllGlobals();
});

function advanceFrame() {
  const pending = [...frames.values()];
  frames.clear();
  act(() => pending.forEach(cb => cb(0)));
}

describe('progressive table rows', () => {
  it('covers exact boundaries, variable heights and the last row', () => {
    const offsets = new Float64Array([0, 48, 144, 192, 288, 336]);
    expect(findRowIndexAtOffset(offsets, 47)).toBe(0);
    expect(findRowIndexAtOffset(offsets, 48)).toBe(1);
    expect(findRowIndexAtOffset(offsets, 144)).toBe(2);
    expect(computeInitialRowCount(offsets, 0, 120, 30)).toBe(3);
    expect(computeInitialRowCount(offsets, 310, 120, 30)).toBe(5);
  });

  it('activates after cold loading, appends small batches and stops when complete', () => {
    const { container, rerender } = render(createElement(Table, { count: 0, disabled: true }));
    rerender(createElement(Table, { count: 100 }));
    const first = Number(container.textContent);
    expect(first).toBeGreaterThan(10);
    expect(first).toBeLessThan(30);
    advanceFrame();
    expect(Number(container.textContent)).toBe(first + 5);
    for (let i = 0; i < 20; i++) advanceFrame();
    expect(container.textContent).toBe('100');
    expect(frames.size).toBe(0);
    expect(container.querySelector('tbody')).toHaveAttribute('data-gaps', '0');
  });

  it('covers an immediate drag before the next frame and never drops rows on reversal', () => {
    const { container, rerender } = render(createElement(Table, { count: 100 }));
    const scroller = container.firstElementChild!;
    const body = container.querySelector('tbody')!;
    vi.spyOn(body, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, -scroller.scrollTop, 800, 5760));
    const indices = () => body.dataset.indices!.split(',').map(Number);
    const initial = indices();
    fireEvent.scroll(scroller, { target: { scrollTop: 4960 } });
    expect(indices()).toContain(99);
    expect(indices().length).toBeLessThan(50);
    fireEvent.scroll(scroller, { target: { scrollTop: 2800 } });
    expect(indices()).toEqual(expect.arrayContaining([48, 49, 60, 61, 99, ...initial]));
    const mid = indices();
    fireEvent.scroll(scroller, { target: { scrollTop: 0 } });
    expect(indices()).toEqual(mid);
    advanceFrame();
    rerender(createElement(Table, { count: 100 }));
    expect(indices()).toEqual(expect.arrayContaining(mid));
    for (let i = 0; i < 20; i++) advanceFrame();
    expect(container.textContent).toBe('100');
    expect(frames.size).toBe(0);
  });

  it('skips mobile and small lists and cancels work when the dataset shrinks', () => {
    const { container, rerender } = render(createElement(Table, { count: 100, disabled: true }));
    expect(container.textContent).toBe('100');
    expect(frames.size).toBe(0);
    rerender(createElement(Table, { count: 100 }));
    expect(frames.size).toBe(1);
    rerender(createElement(Table, { count: 20 }));
    expect(container.textContent).toBe('20');
    expect(frames.size).toBe(0);
  });
});
