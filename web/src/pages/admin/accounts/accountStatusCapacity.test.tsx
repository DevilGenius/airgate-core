import { StrictMode, Suspense } from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AccountCapacityStore } from './accountRuntimeStores';
import { AccountCapacityChip, AccountCapacityLiveChip, AccountStatusCell } from './accountStatusCapacity';
import type { AccountResp } from '../../../shared/types';

describe('account family cooldowns', () => {
  it('expires each cooldown while hovered without a server update and stops the clock', () => {
    vi.useFakeTimers();
    try {
      const until = (seconds: number) => new Date(Date.now() + seconds * 1000).toISOString();
      const row: AccountResp = {
        id: 1, name: 'test-account', email: null, state: 'degraded', state_until: until(3),
        platform: 'openai', type: 'oauth', credentials: {}, model_policy: {},
        max_concurrency: 4, current_concurrency: 0, rate_multiplier: 1, upstream_is_pool: false,
        group_ids: [], created_at: '', updated_at: '', extra: { cognition_degraded: false },
        family_cooldowns: [
          { family: 'short', until: until(1), reason: 'transient' },
          { family: 'long', until: until(2), reason: 'transient', duration_ms: 7500 },
          { family: 'other', until: until(4), reason: 'rate_limited' },
        ],
      };
      const { unmount } = render(<AccountStatusCell row={row} />);
      const badge = screen.getByText('家族退避中 2s');
      fireEvent.mouseEnter(badge);
      act(() => vi.advanceTimersByTime(1000));
      const remaining = screen.getByText('家族退避中 1s');
      expect(remaining.title).not.toContain('short');
      expect(remaining.title).toContain('long 7.5s');
      act(() => vi.advanceTimersByTime(1000));
      expect(screen.queryByText(/^家族退避中/)).not.toBeInTheDocument();
      expect(screen.getByText('降级 1s')).toBeInTheDocument();
      act(() => vi.advanceTimersByTime(1000));
      expect(screen.queryByText(/^降级 /)).not.toBeInTheDocument();
      expect(screen.getByText('家族限流')).toBeInTheDocument();
      act(() => vi.advanceTimersByTime(1000));
      expect(screen.queryByText('家族限流')).not.toBeInTheDocument();
      expect(screen.getByTitle('账号降智检测结果')).toBeInTheDocument();
      expect(vi.getTimerCount()).toBe(0);
      unmount();
    } finally {
      vi.useRealTimers();
    }
  });
  it('removes a 7.5s backoff at its deadline even when hovered in the final second', () => {
    vi.useFakeTimers();
    try {
      const row: AccountResp = {
        id: 2, name: 'test-account', email: null, state: 'active',
        platform: 'openai', type: 'oauth', credentials: {}, model_policy: {},
        max_concurrency: 4, current_concurrency: 0, rate_multiplier: 1, upstream_is_pool: false,
        group_ids: [], created_at: '', updated_at: '',
        family_cooldowns: [{ family: 'gpt', until: new Date(Date.now() + 7500).toISOString(), reason: 'transient', duration_ms: 7500 }],
      };
      const { unmount } = render(<StrictMode><AccountStatusCell row={row} /></StrictMode>);
      act(() => vi.advanceTimersByTime(7000));
      fireEvent.mouseEnter(screen.getByText('家族退避中 1s'));
      act(() => vi.advanceTimersByTime(499));
      expect(screen.getByText('家族退避中 1s')).toBeInTheDocument();
      act(() => vi.advanceTimersByTime(1));
      expect(screen.queryByText(/^家族退避中/)).not.toBeInTheDocument();
      expect(vi.getTimerCount()).toBe(0);
      unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it('respects a renewed deadline and catches up when a suspended tab becomes visible', () => {
    vi.useFakeTimers();
    try {
      const row: AccountResp = {
        id: 3, name: 'test-account', email: null, state: 'rate_limited',
        platform: 'openai', type: 'oauth', credentials: {}, model_policy: {},
        max_concurrency: 4, current_concurrency: 0, rate_multiplier: 1, upstream_is_pool: false,
        group_ids: [], created_at: '', updated_at: '', state_until: new Date(Date.now() + 500).toISOString(),
      };
      const { rerender } = render(<AccountStatusCell row={row} />);
      rerender(<AccountStatusCell row={{ ...row, state_until: new Date(Date.now() + 5000).toISOString() }} />);
      act(() => vi.advanceTimersByTime(500));
      expect(screen.getByText(/^限流中 /)).toBeInTheDocument();
      vi.setSystemTime(Date.now() + 6000);
      fireEvent(document, new Event('visibilitychange'));
      expect(screen.queryByText(/^限流中 /)).not.toBeInTheDocument();
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    'model_access_denied (HTTP 400)', 'model_access_denied', 'transient', 'transient (HTTP 503)',
    "HTTP 400: invalid_request_error: The 'gpt-5.5' model is not supported when using Codex with a ChatGPT account.",
    'HTTP 502', 'overloaded', '上游过载', 'gateway timeout', 'deadline exceeded',
  ])(
    'shows %s as family backoff, separate from rate limits', (reason) => {
      const until = new Date(Date.now() + 120000).toISOString();
      const row: AccountResp = {
        id: 1, name: 'test-account', email: null, state: 'active',
        platform: 'openai', type: 'oauth', credentials: {}, model_policy: {},
        max_concurrency: 4, current_concurrency: 0, rate_multiplier: 1, upstream_is_pool: false,
        group_ids: [], created_at: '', updated_at: '',
        family_cooldowns: [{ family: 'gpt-5.5', until, reason }],
      };
      const { rerender } = render(<AccountStatusCell row={row} />);
      const badge = screen.getByText(/^家族退避中 /);
      expect(badge).toHaveStyle({ color: '#06b6d4' });
      expect(badge.title).toContain('gpt-5.5');
      expect(screen.queryByText('家族限流')).not.toBeInTheDocument();
      rerender(<AccountStatusCell row={{ ...row, family_cooldowns: [
        { family: 'gpt-5.5', until, reason: 'rate_limited (HTTP 429)' },
        { family: 'gpt-5.4', until, reason: 'rate_limited (HTTP 400)' },
      ] }} />);
      const limited = screen.getByText('家族限流');
      expect(limited.title).toContain('gpt-5.5');
      expect(limited.title).toContain('gpt-5.4');
      expect(screen.queryByText(/^家族退避中 /)).not.toBeInTheDocument();
    },
  );
});

describe('account cognition status', () => {
  it.each([true, false])('shows detected status %s in the second status row', (degraded) => {
    const row: AccountResp = {
      id: 1, name: 'test-account', email: null,
      platform: 'openai', type: 'oauth', credentials: {}, model_policy: {},
      state: 'degraded', state_until: new Date(Date.now() + 60000).toISOString(),
      extra: { cognition_degraded: degraded },
      max_concurrency: 4, current_concurrency: 0,
      rate_multiplier: 1, upstream_is_pool: false, group_ids: [],
      created_at: '2026-10-01T00:00:00Z', updated_at: '2026-10-01T00:00:00Z',
    };
    const { container, rerender } = render(<AccountStatusCell row={row} />);
    const tag = screen.getByText(degraded ? '降智' : '正常');
    expect(tag).toHaveAttribute('data-degraded', String(degraded));
    expect(tag.parentElement?.parentElement).toBe(container.firstElementChild?.children[1]);
    expect(container.firstElementChild?.children[0]?.textContent).toContain('降级');
    rerender(<AccountStatusCell row={{ ...row, extra: {} }} />);
    expect(screen.queryByTitle('账号降智检测结果')).not.toBeInTheDocument();
  });
});

describe('account capacity animation lifecycle', () => {
  const cancel = vi.fn();
  const animate = vi.fn(() => ({ cancel }));

  beforeEach(() => {
    cancel.mockClear();
    animate.mockClear();
    Object.defineProperty(HTMLElement.prototype, 'animate', {
      configurable: true,
      value: vi.fn(),
      writable: true,
    });
    vi.spyOn(HTMLElement.prototype, 'animate').mockImplementation(animate as unknown as HTMLElement['animate']);
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  });

  it('keeps cached list refreshes and the first live snapshot static', () => {
    const store = new AccountCapacityStore();
    const { rerender } = render(<AccountCapacityLiveChip rowId={1} current={4} max={10} store={store} />);
    rerender(<AccountCapacityLiveChip rowId={1} current={2} max={10} store={store} />);
    expect(screen.getByLabelText('2 / 10')).toHaveAttribute('data-animated', 'false');
    expect(animate).not.toHaveBeenCalled();

    act(() => store.setCount(1, 1));
    expect(screen.getByLabelText('1 / 10')).toBeInTheDocument();
    expect(animate).not.toHaveBeenCalled();
    act(() => store.setCount(1, 3));
    expect(screen.getByLabelText('3 / 10')).toBeInTheDocument();
    expect(animate).toHaveBeenCalledTimes(2);
  });

  it('recognizes readiness even when the first snapshot equals the fallback', () => {
    const store = new AccountCapacityStore();
    render(<AccountCapacityLiveChip rowId={1} current={0} max={10} store={store} />);
    act(() => store.setCount(1, 0));
    expect(animate).not.toHaveBeenCalled();
    act(() => store.setCount(1, 1));
    expect(animate).toHaveBeenCalledTimes(2);
  });

  it('cancels pending animations and does not replay them on navigation back', () => {
    const store = new AccountCapacityStore();
    store.setCount(1, 3);
    const { unmount } = render(<AccountCapacityLiveChip rowId={1} current={4} max={10} store={store} />);
    act(() => store.setCount(1, 2));
    expect(animate).toHaveBeenCalledTimes(2);
    unmount();
    expect(cancel).toHaveBeenCalledTimes(2);
    animate.mockClear();

    const nextStore = new AccountCapacityStore();
    render(<AccountCapacityLiveChip rowId={1} current={4} max={10} store={nextStore} />);
    act(() => nextStore.setCount(1, 2));
    expect(screen.getByLabelText('2 / 10')).toBeInTheDocument();
    expect(animate).not.toHaveBeenCalled();
    act(() => nextStore.setCount(1, 1));
    expect(animate).toHaveBeenCalledTimes(2);
  });

  it('resets the baseline when Suspense hides and restores existing content', () => {
    const pending = new Promise<never>(() => {});
    function Content({ suspended, value }: { suspended: boolean; value: number }) {
      if (suspended) throw pending;
      return <AccountCapacityChip current={value} max={10} />;
    }
    const view = (suspended: boolean, value: number) => (
      <Suspense fallback={<span>Loading</span>}>
        <Content suspended={suspended} value={value} />
      </Suspense>
    );
    const { rerender } = render(view(false, 1));
    rerender(view(false, 2));
    expect(animate).toHaveBeenCalledTimes(2);
    rerender(view(true, 2));
    expect(cancel).toHaveBeenCalledTimes(2);
    animate.mockClear();
    rerender(view(false, 3));
    expect(screen.getByLabelText('3 / 10')).toBeInTheDocument();
    expect(animate).not.toHaveBeenCalled();
    rerender(view(false, 4));
    expect(animate).toHaveBeenCalledTimes(2);
  });

  it('does not animate StrictMode mounting or repeated identical values', () => {
    const view = (value: number) => <StrictMode><AccountCapacityChip current={value} max={10} /></StrictMode>;
    const { rerender } = render(view(1));
    rerender(view(1));
    expect(animate).not.toHaveBeenCalled();
    rerender(view(2));
    expect(animate).toHaveBeenCalledTimes(2);
  });
});
