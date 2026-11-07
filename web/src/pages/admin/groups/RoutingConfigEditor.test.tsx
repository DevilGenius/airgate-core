import type { ReactNode } from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { RoutingConfigEditor } from './RoutingConfigEditor';
import { emptyCatalog, formatRouting } from './routingEditor';
import { GroupBindingsModal } from './GroupBindingsModal';
import { groupsApi } from '../../../shared/api/groups';
import { routingApi } from '../../../shared/api/routing';

// JSDOM does not implement the Web Animations query used by the tab indicator.
Object.defineProperty(Element.prototype, 'getAnimations', { configurable: true, value: () => [] });

vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({ children, footer }: { children: ReactNode; footer: ReactNode }) => <div>{children}{footer}</div>,
}));
vi.mock('../../../shared/hooks/usePlatforms', () => ({ usePlatforms: () => ({ platforms: [], platformName: (name: string) => name }) }));
vi.mock('../../../shared/api/groups', () => ({ groupsApi: { list: vi.fn().mockResolvedValue({ list: [], total: 0 }) } }));
vi.mock('../../../shared/api/accounts', () => ({ accountsApi: { list: vi.fn().mockResolvedValue({ list: [], total: 0 }) } }));
vi.mock('../../../shared/api/routing', () => ({ routingApi: {
  drafts: vi.fn().mockResolvedValue({ items: [] }),
  bundles: vi.fn().mockResolvedValue({ items: [], next_before: 0 }),
  bindings: vi.fn().mockResolvedValue({ items: [] }),
  bundle: vi.fn(),
  removeBundle: vi.fn().mockResolvedValue({ id: 22, deleted: true }),
  create: vi.fn().mockResolvedValue({ id: 30, revision: 1, state: 'draft' }),
  save: vi.fn().mockResolvedValue({ id: 30, revision: 2, state: 'draft' }),
  bind: vi.fn().mockResolvedValue({ group_id: 1, bundle_id: 12, revision: 1, snapshot_loaded: true, generation_ingress_attached: false }),
} }));

async function openJSON() {
  render(<RoutingConfigEditor onClose={vi.fn()} />);
  await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
  fireEvent.click(screen.getByRole('button', { name: '新建配置' }));
  fireEvent.click(screen.getByRole('tab', { name: 'DSL' }));
  return screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' });
}

describe('routing editor tabs', () => {
  it('requires HeroUI confirmation before deleting a configuration', async () => {
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [{ id: 22, state: 'published', title: 'Delete me', revision: 1, base_bundle_id: null, updated_at: '' }], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), state: 'published' });
    const nativeConfirm = vi.spyOn(window, 'confirm');
    vi.mocked(routingApi.removeBundle).mockClear();
    try {
      render(<RoutingConfigEditor onClose={vi.fn()} />);
      const row = await screen.findByRole('button', { name: /Delete me.*#22/ });
      await waitFor(() => expect(row).toBeEnabled());
      fireEvent.click(row);
      await waitFor(() => expect(screen.getByRole('button', { name: '删除' })).toBeEnabled());
      fireEvent.click(screen.getByRole('button', { name: '删除' }));
      expect(await screen.findByRole('alertdialog')).toHaveTextContent('删除配置 #22');
      expect(routingApi.removeBundle).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: '取消' }));
      expect(routingApi.removeBundle).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: '删除' }));
      fireEvent.click(await screen.findByRole('button', { name: '删除配置' }));
      await waitFor(() => expect(routingApi.removeBundle).toHaveBeenCalledWith(22));
      expect(nativeConfirm).not.toHaveBeenCalled();
    } finally { nativeConfirm.mockRestore(); }
  });
  it('uses a HeroUI confirmation to discard changes on close', async () => {
    const onClose = vi.fn();
    const nativeConfirm = vi.spyOn(window, 'confirm');
    try {
      render(<RoutingConfigEditor onClose={onClose} />);
      await waitFor(() => expect(screen.getByRole('button', { name: '关闭' })).toBeEnabled());
      fireEvent.change(screen.getByRole('textbox', { name: '配置名称' }), { target: { value: 'Unsaved' } });
      fireEvent.click(screen.getByRole('button', { name: '关闭' }));
      expect(await screen.findByRole('alertdialog')).toHaveTextContent('放弃未保存的修改？');
      expect(onClose).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: '继续编辑' }));
      expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Unsaved');
      fireEvent.click(screen.getByRole('button', { name: '关闭' }));
      fireEvent.click(await screen.findByRole('button', { name: '放弃并关闭' }));
      expect(onClose).toHaveBeenCalledOnce();
      expect(nativeConfirm).not.toHaveBeenCalled();
    } finally { nativeConfirm.mockRestore(); }
  });
  it('keeps the name empty until saving and places publish before copy', async () => {
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
    const name = screen.getByRole('textbox', { name: '配置名称' });
    expect(name).toHaveValue('');
    fireEvent.click(screen.getByRole('button', { name: '新建配置' }));
    expect(name).toHaveValue('');
    const row = name.parentElement?.parentElement;
    if (!row) throw new Error('Missing name action row');
    expect(within(row).getAllByRole('button').map(button => button.textContent)).toEqual(['发布', '复制', '删除']);
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect((name as HTMLInputElement).value).toMatch(/^配置-\d{8}-\d{6}$/));
    expect(routingApi.save).toHaveBeenCalledWith(expect.objectContaining({ title: expect.stringMatching(/^配置-\d{8}-\d{6}$/) }), expect.any(Object));
  });
  it.each([false, true])('allows deleting published bundles only when unused (in use: %s)', async (inUse) => {
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [{ id: 22, state: 'published', title: 'Published', revision: 1, base_bundle_id: null, updated_at: '' }], next_before: 0 });
    vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: inUse ? [{ group_id: 1, bundle_id: 22, revision: 1 }] : [] });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), state: 'published' });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const row = await screen.findByRole('button', { name: /Published.*#22/ });
    await waitFor(() => expect(row).toBeEnabled());
    fireEvent.click(row);
    await waitFor(() => expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Published'));
    await waitFor(() => expect(screen.getByRole('button', { name: '关闭' })).toBeEnabled());
    if (inUse) expect(screen.getByRole('button', { name: '删除' })).toBeDisabled();
    else expect(screen.getByRole('button', { name: '删除' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '保存草稿' })).toBeDisabled();
  });
  it('returns to each form tab and preserves JSON changes', async () => {
    const editor = await openJSON();
    expect(screen.getByRole('complementary', { name: '配置和草稿' })).toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: '分组绑定' })).not.toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: '模型与价格' })).not.toBeInTheDocument();
    const catalog = emptyCatalog();
    catalog.dsl.rules = [{ id: 'edited-in-json', action: 'deny', when: {} }];
    fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
    fireEvent.click(screen.getByRole('tab', { name: '图形化' }));
    expect(screen.getByRole('complementary', { name: '配置和草稿' })).toBeInTheDocument();
    for (const name of ['模型与价格', '渠道', '线路', '路由规则']) {
      fireEvent.click(screen.getByRole('tab', { name }));
      expect(screen.queryByRole('textbox', { name: 'Bundle DSL（JSON）' })).not.toBeInTheDocument();
      expect(screen.getByRole('tab', { name })).toHaveAttribute('aria-selected', 'true');
    }
    expect(screen.getByText('edited-in-json')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('tab', { name: 'DSL' }));
    expect(JSON.parse((screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement).value).dsl.rules[0].id).toBe('edited-in-json');
  });

  it('keeps invalid JSON visible rather than discarding edits', async () => {
    const editor = await openJSON();
    fireEvent.change(editor, { target: { value: '{ invalid' } });
    fireEvent.click(screen.getByRole('tab', { name: '图形化' }));
    expect(screen.getByRole('alert')).toHaveTextContent('请先修正 DSL');
    expect(editor).toHaveValue('{ invalid');
    expect(screen.getByRole('tab', { name: 'DSL' })).toHaveAttribute('aria-selected', 'true');
  });
});

it('manages group bindings globally without selecting or editing a bundle draft', async () => {
  vi.mocked(groupsApi.list).mockResolvedValueOnce({ list: [{ id: 1, name: 'Group', platform: 'openai' }], total: 1 } as Awaited<ReturnType<typeof groupsApi.list>>);
  vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [{ id: 12, title: 'Published bundle', state: 'published', revision: 1, base_bundle_id: null, updated_at: '' }], next_before: 0 });
  render(<GroupBindingsModal onClose={vi.fn()} />);
  const select = await screen.findByRole('combobox', { name: 'Group 的已发布配置' });
  await waitFor(() => expect(select).toBeEnabled());
  fireEvent.change(select, { target: { value: '12' } });
  fireEvent.click(screen.getByRole('button', { name: '保存绑定' }));
  await waitFor(() => expect(routingApi.bind).toHaveBeenCalledWith(1, 12, 0));
  expect(screen.queryByRole('button', { name: '保存草稿' })).not.toBeInTheDocument();
  expect(screen.queryByRole('tab', { name: 'DSL' })).not.toBeInTheDocument();
});
