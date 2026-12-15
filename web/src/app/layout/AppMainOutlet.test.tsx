import { useState, type ReactNode } from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AppMainOutlet } from './AppMainOutlet';

let mockOutletContent: ReactNode = null;
let mockPathname = '/admin/usage';

vi.mock('@tanstack/react-router', () => ({
  Outlet: () => mockOutletContent,
  useRouterState: ({ select }: { select: (s: { location: { pathname: string } }) => unknown }) =>
    select({ location: { pathname: mockPathname } }),
}));

describe('AppMainOutlet full-bleed page detection', () => {
  it('keeps data-full-bleed-page unset on normal pages', () => {
    mockPathname = '/admin/usage';
    mockOutletContent = <div>normal usage page</div>;

    render(<AppMainOutlet />);
    const main = screen.getByRole('main');
    expect(main).not.toHaveAttribute('data-full-bleed-page');
  });

  it('sets data-full-bleed-page when a direct full-bleed node mounts', () => {
    mockPathname = '/plugins/playground';
    mockOutletContent = <div data-full-bleed>loading full bleed</div>;

    render(<AppMainOutlet />);
    const main = screen.getByRole('main');
    expect(main).toHaveAttribute('data-full-bleed-page', 'true');
  });

  it('tracks async full-bleed children mounted inside .ag-plugin-scope', async () => {
    mockPathname = '/plugins/studio';

    function AsyncPluginHarness() {
      const [fullBleed, setFullBleed] = useState(false);
      return (
        <div className="ag-plugin-scope">
          <button type="button" onClick={() => setFullBleed((v) => !v)}>toggle</button>
          {fullBleed ? <div data-full-bleed>studio</div> : <div>placeholder</div>}
        </div>
      );
    }

    mockOutletContent = <AsyncPluginHarness />;
    render(<AppMainOutlet />);
    const main = screen.getByRole('main');
    expect(main).not.toHaveAttribute('data-full-bleed-page');

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'toggle' }));
    });
    await waitFor(() => {
      expect(main).toHaveAttribute('data-full-bleed-page', 'true');
    });

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'toggle' }));
    });
    await waitFor(() => {
      expect(main).not.toHaveAttribute('data-full-bleed-page');
    });
  });
});
