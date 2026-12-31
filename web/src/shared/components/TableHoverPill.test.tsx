import { act, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { TableHoverPill } from './TableHoverPill';

function setup() {
  const { container, unmount } = render(
    <div className="ag-main-scroll">
      <div>
        <table><tbody><tr>
          <td data-cell-hover="tokens"><span>Tokens</span></td>
          <td data-cell-hover="cost">Cost</td>
          <td>Other</td>
        </tr></tbody></table>
        <TableHoverPill />
      </div>
    </div>,
  );
  const [tokens, cost, other] = container.querySelectorAll('td');
  const pill = container.querySelector<HTMLElement>('.ag-table-hover-pill')!;
  const measure = vi.spyOn(tokens!, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 50, 220, 40));
  vi.spyOn(cost!, 'getBoundingClientRect').mockReturnValue(new DOMRect(230, 50, 140, 40));
  return { pill, tokens: tokens!, cost: cost!, other: other!, measure, unmount };
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('slides the same pill between cells without measuring on every frame or nested pointer move', () => {
  let frame: FrameRequestCallback;
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => { frame = cb; return 1; });
  const cancel = vi.fn();
  vi.stubGlobal('cancelAnimationFrame', cancel);
  const { pill, tokens, cost, measure, unmount } = setup();
  fireEvent.pointerOver(tokens.firstElementChild!);
  expect(pill.hidden).toBe(false);
  expect(pill.style.transform).toContain('10px,50px');
  fireEvent.pointerMove(tokens);
  act(() => frame(performance.now() + 100));
  expect(measure).toHaveBeenCalledTimes(1);
  fireEvent.pointerOver(cost);
  expect(pill.style.transform).not.toContain('230px,50px');
  act(() => frame(performance.now() + 300));
  expect(pill.style.transform).toContain('230px,50px');
  expect(pill.style.width).toBe('140px');
  expect(pill.style.height).toBe('40px');
  fireEvent.pointerLeave(pill.parentElement!);
  unmount();
  expect(cancel).toHaveBeenCalled();
});

it('respects reduced motion and clears on scroll and non-target columns', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }));
  const { pill, tokens, cost, other } = setup();
  fireEvent.pointerOver(tokens);
  fireEvent.pointerOver(cost);
  expect(pill.style.transform).toContain('230px,50px');
  fireEvent.scroll(pill.closest('.ag-main-scroll')!);
  expect(pill.hidden).toBe(true);
  fireEvent.pointerMove(tokens);
  expect(pill.hidden).toBe(false);
  fireEvent.pointerOver(other);
  expect(pill.hidden).toBe(true);
});
