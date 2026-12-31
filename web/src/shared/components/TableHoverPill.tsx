import { useEffect, useRef } from 'react';
import { MenuHoverPillEngine, type MenuPillTarget } from '../ui/menuHoverPill';

/** One sliding highlight per scroll wrapper, independent of the row render cycle. */
export function TableHoverPill() {
  const pillRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const pill = pillRef.current;
    const wrapper = pill?.parentElement;
    if (!pill || !wrapper) return;

    const engine = new MenuHoverPillEngine();
    const motion = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    let target: MenuPillTarget = { active: false };
    let cell: HTMLElement | null = null;
    let sequence = 0;
    let frame = 0;
    let width = 1;
    let height = 1;

    const paint = (now: number) => {
      frame = 0;
      const { rect, opacity, visible, animating } = engine.step(now, target, motion?.matches ?? false);
      if (pill.hidden === visible) pill.hidden = !visible;
      if (visible) {
        pill.style.transform = `translate3d(${rect.x}px,${rect.y}px,0) scale(${rect.width / width},${rect.height / height})`;
        pill.style.opacity = String(opacity);
      }
      if (animating) frame = requestAnimationFrame(paint);
    };

    const moveTo = (next: HTMLElement | null) => {
      if (next === cell) return;
      cell = next;
      target = { active: false };
      if (next) {
        const box = next.getBoundingClientRect();
        const host = wrapper.getBoundingClientRect();
        // Measure only on cell changes. Resize the base box once and animate
        // differing column widths / expanded row heights using scale instead.
        const nextWidth = Math.max(1, box.width);
        // Cover the cell background, leaving its dividing border untouched.
        const nextHeight = next.clientHeight || Math.max(1, box.height);
        const x = box.left - host.left - wrapper.clientLeft + wrapper.scrollLeft;
        const y = box.top - host.top - wrapper.clientTop + wrapper.scrollTop + next.clientTop;
        if (width !== nextWidth) pill.style.width = `${nextWidth}px`;
        if (height !== nextHeight) pill.style.height = `${nextHeight}px`;
        width = nextWidth;
        height = nextHeight;
        target = { active: true, key: String(++sequence), rect: { x, y, width, height } };
      }
      if (frame) cancelAnimationFrame(frame);
      paint(performance.now());
    };

    const track = (event: PointerEvent) => {
      if (event.pointerType === 'touch' || !(event.target instanceof Element)) return;
      if (cell?.contains(event.target)) return;
      moveTo(event.target.closest<HTMLElement>('td[data-cell-hover]'));
    };
    const leave = () => moveTo(null);
    const reset = () => {
      if (!cell && !frame) return;
      if (frame) cancelAnimationFrame(frame);
      frame = 0;
      cell = null;
      target = { active: false };
      engine.reset();
      pill.hidden = true;
    };
    wrapper.addEventListener('pointerover', track);
    wrapper.addEventListener('pointermove', track);
    wrapper.addEventListener('pointerleave', leave);
    wrapper.addEventListener('pointercancel', reset);
    wrapper.addEventListener('scroll', reset);
    const scroller = wrapper.closest('.ag-main-scroll');
    scroller?.addEventListener('scroll', reset);
    window.addEventListener('resize', reset);
    return () => {
      reset();
      wrapper.removeEventListener('pointerover', track);
      wrapper.removeEventListener('pointermove', track);
      wrapper.removeEventListener('pointerleave', leave);
      wrapper.removeEventListener('pointercancel', reset);
      wrapper.removeEventListener('scroll', reset);
      scroller?.removeEventListener('scroll', reset);
      window.removeEventListener('resize', reset);
    };
  }, []);
  return <div ref={pillRef} className="ag-table-hover-pill" aria-hidden="true" hidden />;
}
