import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import DashboardPage from './DashboardPage';

const { stats, trend, filters } = vi.hoisted(() => ({
  stats: vi.fn(async () => null),
  trend: vi.fn(async () => ({ token_trend: [], top_api_keys: [], model_distribution: [] })),
  filters: vi.fn(() => null),
}));
vi.mock('../shared/api/dashboard', () => ({ dashboardApi: { stats, trend } }));
vi.mock('@heroui/react', async () => ({ ...await import('../test/herouiMock'), Skeleton: () => null }));
vi.mock('react-i18next', () => ({
  initReactI18next: { init: () => {}, type: '3rdParty' },
  useTranslation: () => ({ t: (key: string) => key }),
}));
vi.mock('../shared/components/UserSearchFilterComboBox', () => ({ UserSearchFilterComboBox: filters }));
vi.mock('../shared/components/SimpleSelect', () => ({ SimpleSelect: () => null }));
vi.mock('../shared/components/RefreshControl', () => ({
  RefreshControl: ({ onRefresh }: { onRefresh: () => void }) => <button onClick={onRefresh}>refresh</button>,
}));

it('isolates range changes from stats and refreshes only the active queries', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const { unmount } = render(<QueryClientProvider client={client}><DashboardPage /></QueryClientProvider>);
  await screen.findByRole('tab', { name: 'dashboard.model_distribution' });
  expect(trend).toHaveBeenCalledWith({ range: 'today', granularity: 'hour' });
  fireEvent.click(screen.getByRole('tab', { name: 'dashboard.range_7d' }));
  await waitFor(() => expect(trend).toHaveBeenCalledTimes(2));
  filters.mockClear();
  fireEvent.click(screen.getByRole('tab', { name: 'dashboard.range_30d' }));
  await waitFor(() => expect(trend).toHaveBeenCalledTimes(3));
  expect(stats).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByText('refresh'));
  await waitFor(() => expect(trend).toHaveBeenCalledTimes(4));
  expect(trend).toHaveBeenLastCalledWith({ range: '30d', granularity: 'day' });
  expect(stats).toHaveBeenCalledTimes(2);
  expect(filters).not.toHaveBeenCalled();
  unmount();
  client.clear();
});
