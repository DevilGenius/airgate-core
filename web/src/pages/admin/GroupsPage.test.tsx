import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import '../../i18n';
import { groupsApi } from '../../shared/api/groups';
import type { GroupOverviewResp } from '../../shared/types';
import GroupsPage from './GroupsPage';

vi.mock('../../shared/hooks/useMediaQuery', () => ({ useMediaQuery: () => false }));
vi.mock('./groups/RoutingConfigEditor', () => ({
  RoutingConfigEditor: ({ onClose }: { onClose: () => void }) => <button onClick={onClose}>关闭路由配置</button>,
}));

it('shows routing next to the name and refreshes bindings when the editor closes', async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const group: GroupOverviewResp = {
    id: 1, name: '开发测试', subscription_type: 'standard', rate_multiplier: 1, is_exclusive: false,
    status_visible: true, priority: 0, created_at: '', updated_at: '',
    account_active: 0, account_error: 0, account_disabled: 0, account_total: 0,
    capacity_used: 0, capacity_total: 0, today_cost: 0, total_cost: 0,
    routing_bundle_id: 0, routing_bundle_title: '',
  };
  const title = '编程模型 · 多渠道自动回退策略';
  const page = { total: 1, page: 1, page_size: 20 };
  vi.spyOn(groupsApi, 'overview')
    .mockResolvedValueOnce({ ...page, list: [group] })
    .mockResolvedValue({ ...page, list: [{ ...group, routing_bundle_id: 28, routing_bundle_title: title }] });
  render(<QueryClientProvider client={client}><GroupsPage /></QueryClientProvider>);

  const row = await screen.findByRole('row', { name: /开发测试/ });
  expect(screen.getAllByRole('columnheader').slice(0, 3).map((cell) => cell.textContent))
    .toEqual(['名称', '全局路由', '订阅类型']);
  expect(within(row).getAllByRole('cell')[0]).toHaveTextContent(/^#1\s*开发测试$/);
  const routing = within(row).getAllByRole('cell')[1]!;
  expect(routing).toHaveTextContent('未绑定');
  expect(routing).not.toHaveTextContent('无法路由生成请求');
  expect(within(routing).getByTitle('无法路由生成请求')).toBeInTheDocument();

  await user.click(screen.getByRole('button', { name: '全局路由配置' }));
  await user.click(screen.getByRole('button', { name: '关闭路由配置' }));
  const detail = await screen.findByTitle(`${title} · #28`);
  expect(detail).toHaveTextContent('已绑定');
  expect(detail).toHaveTextContent(title);
  expect(detail).toHaveTextContent('#28');
  expect(screen.queryByText('无法路由生成请求')).not.toBeInTheDocument();
});
