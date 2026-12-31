import { startTransition, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { flushSync } from 'react-dom';

interface TableRowWindowOptions {
  rowCount: number;
  /** Row height in CSS pixels at the default 16px root font size. */
  getRowHeight: (index: number) => number;
  disabled?: boolean;
  batchSize?: number;
}

type Gap = { start: number; end: number; height: string };
const THRESHOLD = 30;
const OVERSCAN = 320;

/** Index of the first row whose bottom is strictly below the offset. */
export function findRowIndexAtOffset(offsets: ArrayLike<number>, target: number): number {
  let lo = 0;
  let hi = offsets.length - 1;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid + 1]! <= target) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

export function computeInitialRowCount(
  offsets: ArrayLike<number>, scrollTop: number, viewportHeight: number, overscan: number,
): number {
  return Math.min(offsets.length - 1, findRowIndexAtOffset(offsets, scrollTop + viewportHeight + overscan) + 1);
}

/**
 * Grow-only mounting for bounded pages. A scrollbar jump fills the destination
 * first, not every skipped row. Already mounted rows keep their keys and state.
 * Once complete there are no spacers, scroll handlers or background updates.
 */
export function useTableRowWindow({ rowCount, getRowHeight, disabled, batchSize = 8 }: TableRowWindowOptions) {
  const containerRef = useRef<HTMLTableSectionElement>(null);
  const [mounted, setMounted] = useState<ReadonlySet<number>>(() => new Set());
  const active = !disabled && rowCount > THRESHOLD && typeof window !== 'undefined';
  const offsets = useMemo(() => {
    if (!active) return null;
    const result = new Float64Array(rowCount + 1);
    for (let i = 0; i < rowCount; i++) result[i + 1] = result[i]! + getRowHeight(i);
    return result;
  }, [active, getRowHeight, rowCount]);

  // Re-evaluate after cold loading instead of permanently caching a zero viewport.
  const first = useMemo(() => offsets
    ? computeInitialRowCount(offsets, 0, window.innerHeight, OVERSCAN)
    : rowCount, [offsets, rowCount]);
  const { slots, gaps } = useMemo(() => {
    const slots: (number | Gap)[] = [];
    const gaps: Gap[] = [];
    for (let i = 0; i < rowCount;) {
      if (!offsets || i < first || mounted.has(i)) {
        slots.push(i++);
        continue;
      }
      const start = i;
      while (i < rowCount && !mounted.has(i)) i++;
      // Match the rem-based row rules even at non-default font sizes.
      const gap = { start, end: i, height: `${(offsets[i]! - offsets[start]!) / 16}rem` };
      gaps.push(gap);
      slots.push(gap);
    }
    return { slots, gaps };
  }, [first, mounted, offsets, rowCount]);

  const pending = gaps.length > 0;
  const gapsRef = useRef(gaps);
  useLayoutEffect(() => {
    gapsRef.current = gaps;
  }, [gaps]);

  // Keep a single subscription across background batches. Re-measuring the body
  // on every append would force layout immediately after React inserted rows.
  useLayoutEffect(() => {
    const body = containerRef.current;
    if (!body || !offsets || !pending) return;
    const scroller = body.closest<HTMLElement>('.ag-main-scroll');
    if (!scroller) {
      setMounted(new Set(Array.from({ length: rowCount }, (_, i) => i)));
      return;
    }
    const coverViewport = (scrolling: boolean) => {
      const rect = body.getBoundingClientRect();
      const viewport = scroller.getBoundingClientRect();
      const scale = rect.height > 0 ? offsets[rowCount]! / rect.height : 1;
      const top = (viewport.top - rect.top) * scale;
      const bottom = top + (viewport.height || window.innerHeight) * scale;
      const start = findRowIndexAtOffset(offsets, top - 80);
      const end = Math.min(rowCount, findRowIndexAtOffset(offsets, bottom + 80) + 1);
      if (!gapsRef.current.some(gap => gap.start < end && gap.end > start)) return;
      const grow = () => setMounted(prev => includeRows(prev, first, start, end));
      // Only the native scroll event may require a same-frame commit. Layout
      // effects already run before paint, and background batches stay interruptible.
      if (scrolling) flushSync(grow);
      else grow();
    };
    const onScroll = () => coverViewport(true);
    const onResize = () => coverViewport(false);
    if (scroller.scrollTop > 0) coverViewport(false);
    scroller.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', onResize);
    return () => {
      scroller.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', onResize);
    };
  }, [first, offsets, pending, rowCount]);

  useEffect(() => {
    const gap = gaps[0];
    if (!gap) return;
    const frame = requestAnimationFrame(() => {
      const end = Math.min(gap.end, gap.start + batchSize);
      startTransition(() => setMounted(prev => includeRows(prev, first, gap.start, end)));
    });
    return () => cancelAnimationFrame(frame);
  }, [batchSize, first, gaps]);

  return { containerRef, slots };
}

function includeRows(previous: ReadonlySet<number>, first: number, start: number, end: number) {
  const next = new Set(previous);
  // Keep the initial prefix too: expanding rows or resizing can lower `first`.
  for (let i = 0; i < first; i++) next.add(i);
  for (let i = start; i < end; i++) next.add(i);
  return next;
}
