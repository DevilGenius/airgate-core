import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppSidebar } from './AppSidebar';
import type { MenuSection } from './menuModel';
import type { ShellIdentity } from './useShellIdentity';

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>();
  return {
    ...actual,
    useTranslation: () => ({
      t: (_key: string, fallback?: string | { defaultValue?: string }) =>
        typeof fallback === 'string' ? fallback : fallback?.defaultValue ?? _key,
    }),
  };
});

vi.mock('../providers/SiteSettingsProvider', () => ({
  defaultLogoUrl: '/logo.svg',
  useSiteSettings: () => ({ site_logo: '', site_name: 'AirGate' }),
}));

vi.mock('../routePreloads', () => ({
  preloadRoutePath: vi.fn().mockResolvedValue(undefined),
}));

vi.mock('./useMenuNavigation', () => ({
  useMenuNavigation: () => ({
    activePath: '/',
    navigate: vi.fn(),
  }),
}));

const testSections: MenuSection[] = [
  {
    titleKey: 'nav.overview',
    items: [
      { path: '/', labelKey: 'Dashboard', icon: <svg /> },
      { path: '/admin/monitor', labelKey: 'Monitor', icon: <svg /> },
    ],
  },
  {
    titleKey: 'nav.management',
    items: [
      { path: '/admin/users', labelKey: 'Users', icon: <svg /> },
    ],
  },
];

const testShell: ShellIdentity = {
  balanceText: '$0.00',
  balanceValue: 0,
  displayName: 'Admin',
  isAdmin: false,
  isAPIKeySession: false,
  logout: vi.fn(),
  roleLabel: 'Administrator',
  user: null,
};

function makeRect(x: number, y: number, width: number, height: number): DOMRect {
  return {
    x,
    y,
    left: x,
    top: y,
    right: x + width,
    bottom: y + height,
    width,
    height,
    toJSON: () => ({}),
  };
}

describe('AppSidebar sliding hover pill', () => {
  let nowMs = 0;
  let rafQueue: Array<(ts: number) => void> = [];

  beforeEach(() => {
    vi.useFakeTimers();
    nowMs = 100;
    rafQueue = [];
    vi.spyOn(performance, 'now').mockImplementation(() => nowMs);
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      rafQueue.push(cb);
      return rafQueue.length;
    });
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {
      rafQueue = [];
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  function flushFrames(stepMs: number, count: number) {
    for (let i = 0; i < count; i += 1) {
      nowMs += stepMs;
      const queued = rafQueue.splice(0, rafQueue.length);
      for (const cb of queued) {
        cb(nowMs);
      }
    }
  }

  function renderSidebar(collapsed = false) {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const rendered = render(
      <QueryClientProvider client={queryClient}>
        <AppSidebar
          collapsed={collapsed}
          isMobile={false}
          mobileOpen={false}
          onCollapsedChange={vi.fn()}
          onMobileOpenChange={vi.fn()}
          sections={testSections}
          shell={testShell}
        />
      </QueryClientProvider>,
    );

    const nav = rendered.container.querySelector<HTMLElement>('nav.ag-sidebar-nav')!;
    const list = nav.children[1] as HTMLElement;
    const dashboardLink = screen.getByRole('link', { name: 'Dashboard' });
    const monitorLink = screen.getByRole('link', { name: 'Monitor' });
    const usersLink = screen.getByRole('link', { name: 'Users' });

    vi.spyOn(nav, 'getBoundingClientRect').mockReturnValue(makeRect(0, 80, 260, 600));
    vi.spyOn(list, 'getBoundingClientRect').mockReturnValue(makeRect(12, 80, 236, 200));
    vi.spyOn(dashboardLink, 'getBoundingClientRect').mockReturnValue(makeRect(12, 100, 236, 40));
    vi.spyOn(monitorLink, 'getBoundingClientRect').mockReturnValue(makeRect(12, 144, 236, 40));
    vi.spyOn(usersLink, 'getBoundingClientRect').mockReturnValue(makeRect(12, 227, 236, 40));

    const pill = rendered.container.querySelector<HTMLDivElement>('[data-sidebar-nav-pill]')!;
    return { ...rendered, nav, list, dashboardLink, monitorLink, usersLink, pill };
  }

  it('glides continuously across items including across section headers and fades out on leave', () => {
    const { nav, list, monitorLink, usersLink, pill } = renderSidebar();

    expect(pill.dataset.visible).toBe('false');

    // Hover Monitor (y relative to nav = 144 - 80 = 64).
    act(() => {
      fireEvent.pointerMove(monitorLink, { clientX: 60, clientY: 160, pointerType: 'mouse' });
      flushFrames(20, 4);
    });
    expect(pill.dataset.visible).toBe('true');
    expect(pill.style.transform).toBe('translate3d(12px, 64px, 0)');
    expect(pill.style.opacity).toBe('1');

    // Cross section heading briefly (40ms < grace window): pill stays visible instead of blinking off.
    act(() => {
      fireEvent.pointerMove(list, { clientX: 60, clientY: 205, pointerType: 'mouse' });
      vi.advanceTimersByTime(40);
      nowMs += 40;
    });
    expect(pill.dataset.visible).toBe('true');
    expect(pill.style.opacity).toBe('1');

    // Enter Users (y relative to nav = 227 - 80 = 147): glides from 64px toward 147px immediately.
    act(() => {
      fireEvent.pointerMove(usersLink, { clientX: 60, clientY: 245, pointerType: 'mouse' });
    });
    const match = pill.style.transform.match(/translate3d\(12px,\s*([\d.]+)px,\s*0\)/);
    expect(match).not.toBeNull();
    const midY = Number(match![1]);
    expect(midY).toBeGreaterThan(64);
    expect(midY).toBeLessThan(147);

    // Settle on Users.
    act(() => {
      flushFrames(30, 5);
    });
    expect(pill.style.transform).toBe('translate3d(12px, 147px, 0)');

    // Leave nav: fades out cleanly.
    act(() => {
      fireEvent.pointerLeave(nav, { pointerType: 'mouse' });
      flushFrames(20, 4);
    });
    expect(pill.dataset.visible).toBe('false');
    expect(pill.style.opacity).toBe('0');
  });

  it('ignores touch pointers and resets when collapsing the sidebar', () => {
    const { queryClient, rerender, monitorLink, pill } = (() => {
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      const res = renderSidebar(false);
      return { ...res, queryClient: qc };
    })();

    act(() => {
      fireEvent.pointerMove(monitorLink, { clientX: 60, clientY: 160, pointerType: 'touch' });
    });
    expect(pill.dataset.visible).toBe('false');

    act(() => {
      fireEvent.pointerMove(monitorLink, { clientX: 60, clientY: 160, pointerType: 'mouse' });
      flushFrames(20, 4);
    });
    expect(pill.dataset.visible).toBe('true');

    rerender(
      <QueryClientProvider client={queryClient}>
        <AppSidebar
          collapsed={true}
          isMobile={false}
          mobileOpen={false}
          onCollapsedChange={vi.fn()}
          onMobileOpenChange={vi.fn()}
          sections={testSections}
          shell={testShell}
        />
      </QueryClientProvider>,
    );

    expect(pill.dataset.visible).toBe('false');
    expect(pill.style.opacity).toBe('0');
  });
});
