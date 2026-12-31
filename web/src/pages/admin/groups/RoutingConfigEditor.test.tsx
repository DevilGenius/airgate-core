import type { ReactNode } from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { RoutingConfigEditor } from './RoutingConfigEditor';
import { emptyCatalog, formatRouting, newLayer, newModel } from './routingEditor';
import { groupsApi } from '../../../shared/api/groups';
import { routingApi, type RoutingDraft, type RoutingDraftSummary } from '../../../shared/api/routing';

// JSDOM does not implement the Web Animations query used by the tab indicator.
Object.defineProperty(Element.prototype, 'getAnimations', { configurable: true, value: () => [] });

vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({ children, footer }: { children: ReactNode; footer: ReactNode }) => <div>{children}{footer}</div>,
}));
vi.mock('../../../shared/hooks/usePlatforms', () => ({ usePlatforms: () => ({ platforms: [], platformName: (name: string) => name }) }));
vi.mock('../../../shared/api/groups', () => ({ groupsApi: { listAll: vi.fn().mockResolvedValue([]) } }));
vi.mock('../../../shared/api/accounts', () => ({ accountsApi: { list: vi.fn().mockResolvedValue({ list: [], total: 0 }) } }));
vi.mock('../../../shared/api/routing', () => ({ routingApi: {
  pools: vi.fn().mockResolvedValue({ items: [] }),
  drafts: vi.fn().mockResolvedValue({ items: [] }),
  bundles: vi.fn().mockResolvedValue({ items: [], next_before: 0 }),
  bindings: vi.fn().mockResolvedValue({ items: [] }),
  bundle: vi.fn(),
  draft: vi.fn(),
  preview: vi.fn().mockResolvedValue({ candidates: [] }),
  removeBundle: vi.fn().mockResolvedValue({ id: 22, deleted: true }),
  create: vi.fn(async (base_bundle_id: number | null, title: string, _payload: unknown, revision = 0) => ({ id: 30, base_bundle_id, title, revision, draft_version: 1, state: 'draft' })),
  save: vi.fn(async ({ id, title, base_bundle_id, revision, draft_version }: RoutingDraft) => ({ id, title, base_bundle_id, revision, draft_version: draft_version! + 1, state: 'draft' })),
  publish: vi.fn().mockResolvedValue({ state: 'published', bundle_id: 30, event_id: 1, revision: 1 }),
  replace: vi.fn(),
  saveBindings: vi.fn(),
} }));

function publishedConfig(id: number, title: string): RoutingDraftSummary {
  return { id, title, revision: 1, state: 'published', base_bundle_id: null, updated_at: '' };
}

function step(label: string) {
  return within(screen.getByRole('navigation', { name: '编写步骤' })).getByRole('button', { name: new RegExp(`步：${label}$`) });
}

function openPicker(name: string) {
  const button = screen.getByRole('button', { name: `选择${name}`, expanded: false });
  fireEvent.click(button);
  return button;
}

async function openJSON() {
  render(<RoutingConfigEditor onClose={vi.fn()} />);
  await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
  fireEvent.click(screen.getByRole('button', { name: '新建配置' }));
  fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
  return screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' });
}

async function selectOption(user: ReturnType<typeof userEvent.setup>, trigger: HTMLElement, name: string) {
  await user.click(trigger);
  await user.click(await screen.findByRole('option', { name }));
}

describe('routing editor steps', () => {
  it('edits tool actions and decimal prices independently from token cards', async () => {
    const user = userEvent.setup();
    const input = await openJSON();
    fireEvent.change(input, { target: { value: formatRouting(emptyCatalog()) } });
    fireEvent.click(step('工具策略'));
    const table = within(screen.getByRole('table', { name: '工具策略' }));
    expect(table.getAllByRole('columnheader').map((cell) => cell.textContent)).toEqual([
      '工具', '处理策略', '售价（USD）', '默认成本（USD）', '计费单位',
    ]);
    const search = within(table.getByRole('row', { name: /web_search/ }));
    expect(search.getByRole('textbox', { name: '联网搜索售价' })).toHaveValue('0');
    expect(search.getByRole('textbox', { name: '联网搜索默认成本' })).toHaveValue('0');
    expect(search.getByRole('textbox', { name: '联网搜索每多少次' })).toHaveValue('1');
    await user.click(search.getByRole('button', { name: /联网搜索处理策略$/ }));
    expect((await screen.findAllByRole('option')).map((option) => option.textContent)).toEqual(['计费', '移除工具', '拒绝请求']);
    await user.keyboard('{Escape}');
    fireEvent.change(search.getByRole('textbox', { name: '联网搜索售价' }), { target: { value: '10' } });
    fireEvent.change(search.getByRole('textbox', { name: '联网搜索默认成本' }), { target: { value: '0' } });
    fireEvent.change(search.getByRole('textbox', { name: '联网搜索每多少次' }), { target: { value: '1000' } });
    await selectOption(user, screen.getByRole('button', { name: /图片生成处理策略$/ }), '拒绝请求');
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const dsl = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Bundle DSL（JSON）' });
    expect(JSON.parse(dsl.value).tool_policies).toEqual({
      web_search: { action: 'bill', price: '10', cost: '0', per: '1000' }, image_generation: { action: 'deny' },
    });
  });
  it('uses zero-priced billing for free tools without changing implicit defaults', async () => {
    const user = userEvent.setup();
    const input = await openJSON();
    fireEvent.change(input, { target: { value: formatRouting(emptyCatalog()) } });
    fireEvent.click(step('工具策略'));
    const table = within(screen.getByRole('table', { name: '工具策略' }));
    const image = within(table.getByRole('row', { name: /image_generation/ }));
    expect(image.getByRole('button', { name: /图片生成处理策略$/ })).toHaveTextContent('移除工具');
    expect(image.queryByRole('textbox')).not.toBeInTheDocument();
    await selectOption(user, image.getByRole('button', { name: /图片生成处理策略$/ }), '计费');
    expect(image.getByRole('textbox', { name: '图片生成售价' })).toHaveValue('0');
    fireEvent.change(image.getByRole('textbox', { name: '图片生成默认成本' }), { target: { value: '0.03' } });
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const dsl = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Bundle DSL（JSON）' });
    expect(JSON.parse(dsl.value).tool_policies).toEqual({
      image_generation: { action: 'bill', price: '0', cost: '0.03', per: '1' },
    });
  });

  it('shows inherited tool rates read-only until the request overrides billing', async () => {
    const user = userEvent.setup();
    const input = await openJSON();
    const catalog = emptyCatalog();
    catalog.models = [{ ...newModel(), key: 'model' }];
    catalog.requests = [{ key: 'model', layers: [newLayer('model')] }];
    catalog.tool_policies = { image_generation: { action: 'bill', price: '0.05', cost: '0.02', per: '1' } };
    fireEvent.change(input, { target: { value: formatRouting(catalog) } });
    fireEvent.click(step('请求模型'));
    await user.click(screen.getByRole('button', { name: /请求工具策略/ }));
    const table = within(await screen.findByRole('table', { name: '请求工具策略' }));
    const search = within(table.getByRole('row', { name: /web_search/ }));
    expect(search.getByRole('button', { name: /联网搜索处理策略$/ })).toHaveTextContent('继承 · 计费');
    expect(search.queryByRole('textbox')).not.toBeInTheDocument();
    expect(search.getAllByText('0')).toHaveLength(2);
    const image = within(table.getByRole('row', { name: /image_generation/ }));
    expect(image.getByText('0.05')).toBeInTheDocument();
    expect(image.getByText('0.02')).toBeInTheDocument();
    expect(image.getByText('每 1 张')).toBeInTheDocument();
    expect(image.queryByRole('textbox')).not.toBeInTheDocument();
    await selectOption(user, image.getByRole('button', { name: /图片生成处理策略$/ }), '计费');
    expect(image.getByRole('textbox', { name: '图片生成售价' })).toHaveValue('0.05');
    await selectOption(user, image.getByRole('button', { name: /图片生成处理策略$/ }), '继承 · 计费');
    expect(image.queryByRole('textbox')).not.toBeInTheDocument();
    expect(image.getByText('0.05')).toBeInTheDocument();
  });

  it('marks a failed publication red, keeps it editable and clears the error on recovery', async () => {
    const item = publishedConfig(22, 'Mapped');
    vi.mocked(routingApi.bundles)
      .mockResolvedValueOnce({ items: [{ ...item, validation_status: 'failed', validation_error: 'missing price for output' }], next_before: 0 })
      .mockResolvedValueOnce({ items: [{ ...item, validation_status: 'passed' }], next_before: 0 });
    vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: [{ group_id: 1, bundle_id: 22, revision: 2 }] });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...item, catalog: emptyCatalog() });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('missing price for output');
    expect(screen.getByRole('button', { name: /Mapped.*#22 · 未通过/ }).closest('article')).toHaveAttribute('data-state', 'failed');
    expect(screen.getByText('未通过', { selector: 'span' })).toHaveAttribute('data-state', 'failed');
    expect(screen.queryByText(/已发布 · 使用中/)).not.toBeInTheDocument();
    const title = screen.getByRole('textbox', { name: '配置名称' });
    fireEvent.change(title, { target: { value: 'Local edit' } });
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
    expect(title).toHaveValue('Local edit');
    expect(screen.getByRole('button', { name: '保存到服务器' })).toBeEnabled();
  });

  it('requires HeroUI confirmation before deleting a configuration', async () => {
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [{ id: 22, state: 'published', title: 'Delete me', revision: 1, base_bundle_id: null, updated_at: '' }], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), ...publishedConfig(22, 'Delete me') });
    const nativeConfirm = vi.spyOn(window, 'confirm');
    vi.mocked(routingApi.removeBundle).mockClear();
    try {
      render(<RoutingConfigEditor onClose={vi.fn()} />);
      const row = await screen.findByRole('button', { name: /Delete me.*#22/ });
      await waitFor(() => expect(row).toBeEnabled());
      const sidebar = within(screen.getByRole('complementary', { name: '配置和草稿' }));
      const remove = sidebar.getByRole('button', { name: '删除配置 #22' });
      expect(remove).toBeEnabled();
      fireEvent.click(remove);
      expect(await screen.findByRole('alertdialog')).toHaveTextContent('删除配置 #22');
      expect(routingApi.removeBundle).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: '取消' }));
      expect(routingApi.removeBundle).not.toHaveBeenCalled();
      fireEvent.click(remove);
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
  it('keeps the name empty until saving and separates publishing from copy and delete', async () => {
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
    const name = screen.getByRole('textbox', { name: '配置名称' });
    expect(name).toHaveValue('');
    fireEvent.click(screen.getByRole('button', { name: '新建配置' }));
    expect(name).toHaveValue('');
    const workspace = screen.getByRole('region', { name: '配置内容' });
    expect(within(workspace).queryByText('新配置')).not.toBeInTheDocument();
    expect(within(workspace).queryByRole('button', { name: /复制为草稿/ })).not.toBeInTheDocument();
    const sidebar = screen.getByRole('complementary', { name: '配置和草稿' });
    expect(within(sidebar).getByRole('button', { name: '复制为草稿' })).toBeDisabled();
    expect(within(workspace).queryByRole('button', { name: /^发布/ })).not.toBeInTheDocument();
    const header = name.closest('header')!;
    expect(within(header).getByRole('button', { name: '图形化', pressed: true })).toBeInTheDocument();
    expect(within(header).getByRole('button', { name: 'DSL', pressed: false })).toBeInTheDocument();
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    fireEvent.click(screen.getByRole('button', { name: '保存到服务器' }));
    await waitFor(() => expect((name as HTMLInputElement).value).toMatch(/^配置-\d{8}-\d{6}$/));
    expect(routingApi.create).toHaveBeenCalledExactlyOnceWith(null, (name as HTMLInputElement).value, { ...emptyCatalog(), bundle_id: 0 });
    expect(routingApi.save).not.toHaveBeenCalled();
    expect(within(sidebar).getByText('未发布')).toBeInTheDocument();
    expect(within(sidebar).queryByText(/^修订 /)).not.toBeInTheDocument();
  });

  it('skips formatting-only saves and never assigns a revision to a saved draft', async () => {
    const json = await openJSON();
    const name = screen.getByRole('textbox', { name: '配置名称' });
    const save = screen.getByRole('button', { name: '保存到服务器' });
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    vi.mocked(routingApi.drafts).mockClear();
    fireEvent.change(name, { target: { value: '  Main  ' } });
    fireEvent.click(save);
    await screen.findByText('未发布');
    expect(routingApi.create).toHaveBeenCalledExactlyOnceWith(null, 'Main', expect.any(Object));
    fireEvent.change(name, { target: { value: 'Edit' } });
    expect(save).toBeEnabled();
    fireEvent.change(name, { target: { value: 'Main' } });
    expect(save).toBeDisabled();
    fireEvent.change(json, { target: { value: JSON.stringify({ ...emptyCatalog(), bundle_id: 0 }) } });
    expect(save).toBeDisabled();
    expect(routingApi.save).not.toHaveBeenCalled();
    fireEvent.change(name, { target: { value: 'Next' } });
    fireEvent.click(save);
    await screen.findByText('草稿已保存');
    expect(screen.queryByText(/^修订 /)).not.toBeInTheDocument();
    expect(routingApi.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 30, title: 'Next', revision: 0, draft_version: 1 }), expect.any(Object));
    expect(routingApi.drafts).not.toHaveBeenCalled();
  });
  it.each([false, true])('allows deleting published bundles only when unused (in use: %s)', async (inUse) => {
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [{ id: 22, state: 'published', title: 'Published', revision: 1, base_bundle_id: null, updated_at: '' }], next_before: 0 });
    vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: inUse ? [{ group_id: 1, bundle_id: 22, revision: 1 }] : [] });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), ...publishedConfig(22, 'Published') });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const row = await screen.findByRole('button', { name: /Published.*#22/ });
    await waitFor(() => expect(row).toBeEnabled());
    await waitFor(() => expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Published'));
    await waitFor(() => expect(screen.getByRole('button', { name: '关闭' })).toBeEnabled());
    if (inUse) {
      expect(screen.getByRole('button', { name: '删除配置 #22' })).toBeDisabled();
      expect(screen.getByTitle('1 个分组使用中')).toHaveTextContent('1 个分组');
    } else {
      expect(screen.getByRole('button', { name: '删除配置 #22' })).toBeEnabled();
    }
    expect(screen.getByRole('button', { name: '保存到服务器' })).toBeDisabled();
    expect(screen.queryByRole('button', { name: '发布更新' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '发布' })).not.toBeInTheDocument();
  });
  it('returns to each authoring step and preserves JSON changes', async () => {
    const editor = await openJSON();
    expect(screen.getByRole('complementary', { name: '配置和草稿' })).toBeInTheDocument();
    const catalog = emptyCatalog();
    catalog.requests = [{ key: 'edited-in-json', layers: [newLayer('target')] }];
    fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
    for (const name of ['模型路由接口', '实际模型', '线路编排', '请求模型']) {
      fireEvent.click(step(name));
      expect(screen.queryByRole('textbox', { name: 'Bundle DSL（JSON）' })).not.toBeInTheDocument();
      expect(step(name)).toHaveAttribute('aria-current', 'step');
    }
    expect(screen.getByRole('complementary', { name: '配置和草稿' })).toBeInTheDocument();
    expect(screen.getByDisplayValue('edited-in-json')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    expect(JSON.parse((screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement).value).requests[0].key).toBe('edited-in-json');
  });

  it('opens the picker over drafts only on demand and dismisses without closing the editor', async () => {
    const editor = await openJSON();
    const aside = within(screen.getByRole('complementary', { name: '配置和草稿' }));
    const drafts = aside.getByRole('button', { name: '新建配置' });
    fireEvent.change(editor, { target: { value: formatRouting({ ...emptyCatalog(),
      models: [{ ...newModel(), key: 'one' }], requests: [{ key: 'request', layers: [newLayer('one')] }],
    }) } });
    fireEvent.click(step('实际模型'));
    expect(aside.queryByRole('searchbox')).not.toBeInTheDocument();
    const trigger = openPicker('实际模型');
    const search = aside.getByRole('searchbox', { name: '搜索实际模型' });
    expect(search).toHaveFocus();
    expect(drafts.closest('[inert]')).not.toBeNull();
    expect(trigger).toHaveAttribute('aria-expanded', 'true');
    fireEvent.keyDown(search, { key: 'Escape' });
    expect(trigger).toHaveFocus();
    expect(aside.queryByRole('searchbox')).not.toBeInTheDocument();
    expect(aside.getByRole('button', { name: '新建配置' })).toBe(drafts);
    fireEvent.click(step('模型路由接口'));
    expect(screen.queryByRole('button', { name: '选择模型路由接口' })).not.toBeInTheDocument();
    fireEvent.click(step('请求模型'));
    openPicker('请求模型');
    fireEvent.pointerDown(screen.getByRole('textbox', { name: '配置名称' }));
    expect(aside.queryByRole('searchbox')).not.toBeInTheDocument();
    fireEvent.click(step('线路编排'));
    openPicker('请求模型');
    fireEvent.click(aside.getByRole('button', { name: '关闭选择框' }));
    expect(aside.queryByRole('searchbox')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    expect(screen.queryByRole('button', { name: '选择请求模型' })).not.toBeInTheDocument();
    expect(drafts).toBeVisible();
  });

  it('orders requests and actual models by descending natural ID without reordering the DSL or fallback chain', async () => {
    const editor = await openJSON();
    const catalog = emptyCatalog();
    catalog.models = [
      { ...newModel(), key: 'gpt-6.10', display_name: 'A' },
      { ...newModel(), key: 'gpt-6.2', display_name: 'Z' },
      { ...newModel(), key: 'gpt-6.3', display_name: 'B' },
    ];
    catalog.requests = [
      { key: 'gpt-6.3', layers: ['gpt-6.3'].map(newLayer) },
      { key: 'gpt-6.10', layers: ['gpt-6.10'].map(newLayer) },
      { key: 'gpt-6.2', layers: ['gpt-6.10', 'gpt-6.3', 'gpt-6.2'].map(newLayer) },
    ];
    fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
    fireEvent.click(step('请求模型'));
    const sidebar = within(screen.getByRole('complementary', { name: '配置和草稿' }));
    openPicker('请求模型');
    const requests = within(sidebar.getByRole('list', { name: '请求模型列表' })).getAllByRole('button')
      .filter((item) => item.hasAttribute('aria-pressed'));
    expect(requests.map((item) => item.textContent)).toEqual(['gpt-6.10', 'gpt-6.3', 'gpt-6.2']);
    expect(requests[0]).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(requests[2]!);
    expect(sidebar.queryByRole('list', { name: '请求模型列表' })).not.toBeInTheDocument();
    fireEvent.click(step('线路编排'));
    expect(openPicker('请求模型')).toHaveTextContent('gpt-6.2');
    expect(sidebar.getByRole('searchbox', { name: '搜索请求模型' })).toBeInTheDocument();
    expect(sidebar.getByRole('button', { name: /^gpt-6\.2/, pressed: true })).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: / 实际模型$/ })[0]!).toHaveTextContent('gpt-6.10');
    fireEvent.click(step('请求模型'));
    openPicker('请求模型');
    fireEvent.click(screen.getByRole('button', { name: /^gpt-6\.3/ }));
    expect(screen.getByRole('textbox', { name: '请求名' })).toHaveValue('gpt-6.3');
    fireEvent.click(step('实际模型'));
    openPicker('实际模型');
    const models = within(sidebar.getByRole('list', { name: '实际模型列表' })).getAllByRole('button')
      .filter((item) => item.hasAttribute('aria-pressed'));
    expect(models.map((item) => item.textContent)).toEqual(['A', 'B', 'Z']);
    expect(models[0]).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(models[1]!);
    expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue('gpt-6.3');
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    expect(screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' })).toHaveValue(formatRouting(catalog));
  });

  it('shows a single model label and keeps the full ID and line count searchable and available on hover', async () => {
    const editor = await openJSON();
    const catalog = emptyCatalog();
    catalog.models = [
      { ...newModel(), key: 'short' },
      { ...newModel(), key: 'gpt-image-2.6-sunburst', display_name: 'GPT Image 2.6 Sunburst' },
    ];
    fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
    fireEvent.click(step('实际模型'));
    openPicker('实际模型');
    fireEvent.change(screen.getByRole('searchbox', { name: '搜索实际模型' }), { target: { value: '2.6-sunburst' } });
    const list = within(screen.getByRole('list', { name: '实际模型列表' }));
    const item = list.getByRole('button', { name: /^GPT Image 2\.6 Sunburst/ });
    expect(item.textContent).toBe('GPT Image 2.6 Sunburst');
    expect(list.getByRole('listitem')).toHaveAttribute('title', 'GPT Image 2.6 Sunburst · gpt-image-2.6-sunburst · 0 条线路');
    expect(item).toHaveAttribute('data-single-line', 'true');
    expect(list.getByRole('button', { name: '删除模型 gpt-image-2.6-sunburst' })).toBeVisible();
    fireEvent.click(item);
    expect(item).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '选择实际模型', expanded: false })).toHaveTextContent('GPT Image 2.6 Sunburst');
    expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue('gpt-image-2.6-sunburst');
  });

  it('keeps invalid JSON visible rather than discarding edits', async () => {
    const editor = await openJSON();
    fireEvent.change(editor, { target: { value: '{ invalid' } });
    fireEvent.click(step('实际模型'));
    expect(screen.getByRole('alert')).toHaveTextContent('请先修正 DSL');
    expect(editor).toHaveValue('{ invalid');
    expect(screen.getByRole('button', { name: 'DSL' })).toHaveAttribute('aria-pressed', 'true');
  });

  it('guides a new config through model, line, alias and preview', async () => {
    vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Production' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
    expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
    fireEvent.click(step('线路编排'));
    expect(screen.queryByRole('region', { name: '分组绑定' })).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: '路由预览' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '前往添加请求模型' }));
    expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
    fireEvent.click(screen.getByRole('button', { name: '分组绑定' }));
    expect(screen.getByRole('region', { name: '分组绑定' })).toHaveFocus();
    expect(screen.getByRole('button', { name: '添加请求模型' })).toBeVisible();
    expect(screen.queryByRole('button', { name: '移除请求名' })).toBeNull();
    fireEvent.click(step('模型路由接口'));
    fireEvent.click(screen.getByRole('button', { name: '添加模型路由接口' }));
    expect(screen.queryByRole('button', { name: '删除接口' })).toBeNull();
    openPicker('模型路由接口');
    fireEvent.click(screen.getByRole('button', { name: '删除接口 interface-1' }));
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: '删除接口' }));
    expect(screen.queryByRole('button', { name: '选择模型路由接口' })).toBeNull();
    fireEvent.click(step('实际模型'));
    expect(step('实际模型')).toHaveAttribute('aria-current', 'step');
    expect(screen.queryByRole('button', { name: '删除模型' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '添加模型' }));
    expect(screen.queryByRole('button', { name: '删除模型' })).toBeNull();
    const key = screen.getByRole('textbox', { name: '模型 ID' });
    fireEvent.change(key, { target: { value: 'coding-upstream' } });
    fireEvent.blur(key);
    expect(screen.getByText('USD · 自动计量')).toBeInTheDocument();
    const user = userEvent.setup();
    expect(screen.getByRole('button', { name: /高级计价设置/ })).toHaveAttribute('aria-expanded', 'true');
    const meter = await screen.findByRole('button', { name: /计量方案$/ });
    expect(meter).toHaveTextContent('自动');
    await selectOption(user, meter, 'Claude Messages');
    expect(screen.getByText('USD · claude.messages.tokens v1')).toBeInTheDocument();
    await selectOption(user, meter, '自动');
    expect(screen.getByText('USD · 自动计量')).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: '计量方案' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '能力与用量限制' })).toHaveAttribute('aria-expanded', 'true');
    expect(await screen.findByTitle('不限制')).toHaveTextContent('不限制');
    expect(screen.queryByRole('button', { name: '添加线路' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '添加请求别名' }));
    expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
    expect(screen.queryByRole('button', { name: '移除请求名' })).toBeNull();
    expect(screen.getByRole('textbox', { name: '请求名' })).toHaveValue('coding-upstream');
    expect(screen.getByRole('button', { name: /售价来源$/ })).toHaveTextContent('同名模型 · coding-upstream');
    fireEvent.click(screen.getByRole('button', { name: '编排线路' }));
    expect(step('线路编排')).toHaveAttribute('aria-current', 'step');
    const table = within(screen.getByRole('table', { name: 'coding-upstream 线路编排' }));
    expect(table.getAllByRole('columnheader').map((header) => header.textContent)).toEqual(['顺位', '启用', '凭证池', '实际模型', '平台', '执行模板', '协议 / 成本', '操作']);
    expect(table.queryByRole('textbox', { name: '上游模型' })).not.toBeInTheDocument();
    fireEvent.click(table.getByRole('button', { name: '高级设置', expanded: false }));
    expect(screen.getByRole('textbox', { name: '上游模型' })).toHaveAttribute('placeholder', 'coding-upstream');
    const protocol = screen.getByPlaceholderText('自动桥接');
    expect(protocol).toHaveAccessibleName('出站协议');
    await user.click(within(protocol.parentElement!).getByRole('button'));
    const chat = await screen.findByRole('option', { name: /Chat Completions/ });
    for (const name of [/Responses/, /Anthropic Messages/, /Gemini/, /BPS/]) {
      expect(screen.getByRole('option', { name })).toBeInTheDocument();
    }
    await user.click(chat);
    expect(protocol).toHaveValue('chat');
    await user.clear(protocol);
    expect(screen.queryByRole('textbox', { name: /Base URL/ })).not.toBeInTheDocument();
    expect(table.queryByRole('button', { name: /添加同级线路|顺位 1 操作/ })).not.toBeInTheDocument();
    expect(table.getByRole('cell', { name: /^顺位 1：/ }).querySelector('[draggable]')).toBeNull();
    await user.click(table.getByRole('button', { name: '复制线路' }));
    expect(table.getAllByRole('combobox', { name: '凭证池' })).toHaveLength(2);
    expect(table.getAllByRole('button', { name: '高级设置', expanded: true })).toHaveLength(1);
    expect(table.getAllByRole('textbox', { name: '上游模型' })).toHaveLength(1);
    fireEvent.click(table.getByRole('button', { name: '高级设置', expanded: true }));
    expect(table.getAllByRole('row')).toHaveLength(3); // Header and two routes sharing a rank.
    expect(table.getAllByRole('cell', { name: /^顺位 1：/ })).toHaveLength(2);
    expect(screen.getByText('已分配 1 / 3 次')).toBeInTheDocument();
    expect(table.getAllByRole('checkbox', { name: '启用' })).toHaveLength(2);
    expect(screen.queryByRole('textbox', { name: '请求名' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: / 实际模型$/ })[0]!).toHaveTextContent('coding-upstream');
    fireEvent.click(screen.getByRole('button', { name: '预览此请求' }));
    expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
    const preview = screen.getByRole('region', { name: '路由预览' });
    expect(preview).toHaveFocus();
    expect(within(preview).queryByRole('button', { name: /请求模型$/ })).not.toBeInTheDocument();
    expect(within(preview).queryByRole('button', { name: '预览候选' })).not.toBeInTheDocument();
    expect(await within(preview).findByText('无合格凭证')).toBeInTheDocument();
    expect(vi.mocked(routingApi.preview).mock.lastCall?.[3]).toBe('coding-upstream');
    const request = vi.mocked(routingApi.preview).mock.lastCall?.[1]?.requests[0];
    expect(request?.layers[0]?.routes).toHaveLength(2);
    expect(request?.layers[0]?.routes[0]).toMatchObject({ platform: 'openai', model: 'coding-upstream', pool: 'default' });
  });

  it('removes a rank and its budget only when its last route is deleted', async () => {
    const editor = await openJSON();
    const primary = newLayer('primary');
    primary.max_attempts = 2;
    primary.routes.push(...newLayer('peer').routes);
    const fallback = newLayer('fallback');
    fireEvent.change(editor, { target: { value: formatRouting({ ...emptyCatalog(),
      models: ['primary', 'peer', 'fallback'].map((key) => ({ ...newModel(), key })),
      requests: [{ key: 'coding', layers: [primary, fallback] }],
    }) } });
    fireEvent.click(step('线路编排'));
    const table = within(screen.getByRole('table', { name: 'coding 线路编排' }));
    async function deleteFirst() {
      fireEvent.click(table.getAllByRole('button', { name: '删除线路' })[0]!);
      const dialog = within(await screen.findByRole('alertdialog'));
      fireEvent.click(dialog.getByRole('button', { name: '删除线路' }));
    }
    await deleteFirst();
    expect(screen.getByText('已分配 3 / 3 次')).toBeInTheDocument();
    expect(table.getAllByRole('button', { name: / 实际模型$/ })[0]).toHaveTextContent('peer');
    await deleteFirst();
    expect(screen.getByText('已分配 1 / 3 次')).toBeInTheDocument();
    expect(table.getByRole('cell', { name: /顺位 1：.*fallback$/ })).toBeInTheDocument();
    expect(table.getByRole('button', { name: /增加顺位：.*fallback$/ })).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const text = screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement;
    expect(JSON.parse(text.value).requests[0].layers).toEqual([fallback]);
  });

  it('merges rank 1 into rank 2 immediately and only allows splitting a shared last rank', async () => {
    const editor = await openJSON();
    const first = newLayer('first');
    const second = { ...newLayer('second'), max_attempts: 3 };
    fireEvent.change(editor, { target: { value: formatRouting({ ...emptyCatalog(),
      models: ['first', 'second'].map((key) => ({ ...newModel(), key })), requests: [{ key: 'coding', layers: [first, second] }],
    }) } });
    fireEvent.click(step('线路编排'));
    const table = within(screen.getByRole('table', { name: 'coding 线路编排' }));
    const increaseFirst = table.getByRole('button', { name: /增加顺位：.*first$/ });
    const increaseSecond = table.getByRole('button', { name: /增加顺位：.*second$/ });
    expect(increaseSecond).toBeDisabled();
    fireEvent.click(increaseFirst);
    expect(table.getAllByRole('cell', { name: /^顺位 1：/ })).toHaveLength(2);
    expect(screen.getByRole('spinbutton', { name: '顺位 1 最多尝试' })).toHaveValue(3);
    expect(screen.queryByRole('spinbutton', { name: '顺位 2 最多尝试' })).not.toBeInTheDocument();
    expect(screen.getByText('已分配 3 / 3 次')).toBeInTheDocument();
    expect(increaseSecond).toBeEnabled();
    fireEvent.click(increaseSecond);
    expect(table.getByRole('cell', { name: /顺位 2：.*second$/ })).toBeInTheDocument();
    expect(increaseSecond).toBeDisabled();
    expect(screen.getByRole('spinbutton', { name: '顺位 2 最多尝试' })).toHaveValue(1);
  });

  it('changes 2 to 1 without swapping the first route, and writes one shared DSL layer', async () => {
    const editor = await openJSON();
    const first = { ...newLayer('first'), max_attempts: 2 };
    const second = newLayer('second');
    fireEvent.change(editor, { target: { value: formatRouting({ ...emptyCatalog(),
      models: ['first', 'second'].map((key) => ({ ...newModel(), key })), requests: [{ key: 'coding', layers: [first, second] }],
    }) } });
    fireEvent.click(step('线路编排'));
    const table = within(screen.getByRole('table', { name: 'coding 线路编排' }));
    const ranks = () => table.getAllByRole('cell', { name: /^顺位 / }).map((cell) => cell.textContent);
    expect(ranks()).toEqual(['1', '2']);
    fireEvent.click(table.getByRole('button', { name: /减小顺位：.*second$/ }));
    expect(ranks()).toEqual(['1', '1']);
    expect(screen.getByText('已分配 2 / 3 次')).toBeInTheDocument();
    expect(screen.queryByRole('spinbutton', { name: '顺位 2 最多尝试' })).not.toBeInTheDocument();
    fireEvent.click(table.getByRole('button', { name: /增加顺位：.*first$/ }));
    expect(ranks()).toEqual(['1', '2']);
    expect(table.getAllByRole('cell', { name: /^顺位 / })[0]).toHaveAccessibleName(/顺位 1：.*second$/);
    expect(table.getAllByRole('cell', { name: /^顺位 / })[1]).toHaveAccessibleName(/顺位 2：.*first$/);
    fireEvent.click(table.getByRole('button', { name: /减小顺位：.*first$/ }));
    expect(ranks()).toEqual(['1', '1']);
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const text = screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement;
    expect(JSON.parse(text.value).requests[0].layers).toEqual([{ max_attempts: 2, routes: [...first.routes, ...second.routes] }]);
  });

  it('moves only the selected peer while keeping price and interface independent', async () => {
    const user = userEvent.setup();
    const editor = await openJSON();
    const catalog = emptyCatalog();
    catalog.models = ['primary', 'backup', 'tertiary'].map((key) => ({ ...newModel(), key }));
    catalog.contracts = [{ key: 'qualified', cognition_passed: true }];
    const backup = newLayer('backup');
    backup.routes.push(...newLayer('tertiary').routes);
    catalog.requests = [
      { key: 'other', layers: ['primary'].map(newLayer) },
      { key: 'coding', contract: 'qualified', layers: [newLayer('primary'), backup] },
    ];
    fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
    fireEvent.click(step('请求模型'));
    expect(screen.getAllByRole('textbox', { name: '请求名' })).toHaveLength(1);
    openPicker('请求模型');
    fireEvent.change(screen.getByRole('searchbox', { name: '搜索请求模型' }), { target: { value: 'coding' } });
    expect(screen.queryByRole('button', { name: /^other/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^coding/ }));
    const priceSource = screen.getByRole('button', { name: /售价来源$/ });
    expect(priceSource).toHaveTextContent('请选择售价来源');
    await selectOption(user, priceSource, 'primary');
    fireEvent.click(within(step('线路编排')).getByText('2'));
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    fireEvent.click(screen.getByRole('button', { name: '图形化' }));
    expect(step('线路编排')).toHaveAttribute('aria-current', 'step');
    expect(screen.getByRole('heading', { name: 'coding' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /减小顺位：.*tertiary$/ }));
    expect(screen.getByText(/售价：primary/)).toBeInTheDocument();
    const first = screen.getAllByRole('button', { name: / 实际模型$/ })[0]!;
    expect(first).toHaveTextContent('primary');
    expect(screen.getByRole('cell', { name: /顺位 1：.*tertiary$/ })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: /顺位 2：.*backup$/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /减小顺位：.*tertiary$/ })).toBeDisabled();
    expect(screen.queryByRole('button', { name: '删除整个顺位 1' })).not.toBeInTheDocument();
    expect(first).toHaveTextContent('primary');
    fireEvent.click(step('请求模型'));
    expect(screen.getByRole('textbox', { name: '请求名' })).toHaveValue('coding');
    await selectOption(user, screen.getByRole('button', { name: /售价来源$/ }), '自定义售价');
    expect(screen.getByText('请求售价')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /高级计价设置/ })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.queryByRole('button', { name: /添加回退模型$/ })).not.toBeInTheDocument();
    const routeInterface = screen.getByRole('button', { name: / 模型路由接口$/ });
    await selectOption(user, routeInterface, '无额外条件');
    expect(routeInterface).toHaveTextContent('无额外条件');
    fireEvent.click(step('线路编排'));
    expect(screen.getByRole('cell', { name: /顺位 1：.*tertiary$/ })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: /顺位 2：.*backup$/ })).toBeInTheDocument();
  });

  it('keeps expanded fields attached to an ID-less row when sharing and leaving ranks', async () => {
    const editor = await openJSON();
    const [primary, peer, last] = ['primary', 'peer', 'last'].map((model) => ({ ...newLayer(model).routes[0]!, id: undefined }));
    const layers = [{ max_attempts: 2, routes: [primary, peer] }, { max_attempts: 3, routes: [last] }];
    fireEvent.change(editor, { target: { value: formatRouting({ ...emptyCatalog(),
      models: ['primary', 'peer', 'last'].map((key) => ({ ...newModel(), key })), requests: [{ key: 'coding', layers }],
    }) } });
    fireEvent.click(step('线路编排'));
    const table = within(screen.getByRole('table', { name: 'coding 线路编排' }));
    fireEvent.click(table.getAllByRole('button', { name: '高级设置' })[1]!);
    const upstream = table.getByRole('textbox', { name: '上游模型' });
    fireEvent.change(upstream, { target: { value: 'peer-alias' } });
    const increase = table.getByRole('button', { name: /增加顺位：.*peer$/ });
    fireEvent.click(increase);
    expect(table.getByRole('cell', { name: /顺位 1：.*primary$/ })).toBeInTheDocument();
    expect(table.getByRole('cell', { name: /顺位 2：.*peer$/ })).toBeInTheDocument();
    expect(table.getByRole('textbox', { name: '上游模型' })).toBe(upstream);
    fireEvent.click(increase);
    expect(table.getAllByRole('cell', { name: /^顺位 / }).map((cell) => cell.textContent)).toEqual(['1', '2', '3']);
    expect(table.getByRole('cell', { name: /顺位 3：.*peer$/ })).toBeInTheDocument();
    expect(table.getByRole('textbox', { name: '上游模型' })).toBe(upstream);
    expect(upstream).toHaveValue('peer-alias');
    expect(screen.getByRole('spinbutton', { name: '顺位 2 最多尝试' })).toHaveValue(3);
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const text = screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement;
    expect(JSON.parse(text.value).requests[0].layers).toEqual([
      { max_attempts: 2, routes: [primary] },
      { max_attempts: 3, routes: [last] },
      { max_attempts: 1, routes: [{ ...peer, upstream_model: 'peer-alias' }] },
    ]);
  });

  it('saves and publishes only after confirmation, then shows the config as published', async () => {
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    vi.mocked(routingApi.publish).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const sidebar = screen.getByRole('complementary', { name: '配置和草稿' });
    const publish = within(sidebar).getByRole('button', { name: /^发布「/ });
    expect(screen.queryByRole('button', { name: '发布' })).not.toBeInTheDocument();
    await waitFor(() => expect(publish).toBeEnabled());
    fireEvent.change(screen.getByRole('textbox', { name: '配置名称' }), { target: { value: 'Routing for production' } });
    fireEvent.click(publish);
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('不会自动变更分组绑定');
    expect(routingApi.create).not.toHaveBeenCalled();
    expect(routingApi.save).not.toHaveBeenCalled();
    expect(routingApi.publish).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '确认发布' }));
    await waitFor(() => expect(routingApi.publish).toHaveBeenCalledWith(expect.objectContaining({ id: 30, revision: 0, draft_version: 1 }), expect.any(String)));
    expect(await screen.findByText(/配置 #30 已发布/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('textbox', { name: '配置名称' })).toBeEnabled());
    expect(within(sidebar).queryByRole('button', { name: /^发布「/ })).not.toBeInTheDocument();
    expect(routingApi.create).toHaveBeenCalledExactlyOnceWith(null, 'Routing for production', expect.any(Object));
    expect(routingApi.save).not.toHaveBeenCalled();
  });

  it('publishes an edited draft as revision one without another save', async () => {
    const draft = { ...publishedConfig(30, 'Ready'), state: 'draft', revision: 0, draft_version: 2 };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [], next_before: 0 })
      .mockResolvedValueOnce({ items: [publishedConfig(30, 'Ready')], next_before: 0 });
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [draft] });
    vi.mocked(routingApi.draft).mockResolvedValueOnce({ ...draft, payload: emptyCatalog() });
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    vi.mocked(routingApi.publish).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const publish = await screen.findByRole('button', { name: '发布「Ready」 #30' });
    await waitFor(() => expect(publish).toBeEnabled());
    fireEvent.click(publish);
    fireEvent.click(await screen.findByRole('button', { name: '确认发布' }));
    await screen.findByText(/配置 #30 已发布/);
    expect(await screen.findByText('修订 1')).toBeInTheDocument();
    expect(routingApi.publish).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 30, revision: 0, draft_version: 2 }), expect.any(String));
    expect(routingApi.create).not.toHaveBeenCalled();
    expect(routingApi.save).not.toHaveBeenCalled();
  });

  it('keeps the saved draft version in the sidebar for retry after a failed publication', async () => {
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.publish).mockClear().mockRejectedValueOnce(new Error('publish failed'));
    vi.mocked(routingApi.save).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const sidebar = within(screen.getByRole('complementary', { name: '配置和草稿' }));
    await waitFor(() => expect(sidebar.getByRole('button', { name: /^发布「/ })).toBeEnabled());
    fireEvent.change(screen.getByRole('textbox', { name: '配置名称' }), { target: { value: 'Retry' } });
    fireEvent.click(sidebar.getByRole('button', { name: '发布「Retry」' }));
    fireEvent.click(await screen.findByRole('button', { name: '确认发布' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('publish failed');
    fireEvent.click(sidebar.getByRole('button', { name: '发布「Retry」 #30' }));
    fireEvent.click(await screen.findByRole('button', { name: '确认发布' }));
    await screen.findByText(/配置 #30 已发布/);
    const calls = vi.mocked(routingApi.publish).mock.calls;
    expect(calls).toHaveLength(2);
    expect(calls[0]?.[0]).toMatchObject({ revision: 0, draft_version: 1 });
    expect(calls[1]).toEqual(calls[0]);
    expect(routingApi.create).toHaveBeenCalledTimes(1);
    expect(routingApi.save).not.toHaveBeenCalled();
  });

  it('deletes only the targeted sidebar row without losing unsaved work', async () => {
    const active = publishedConfig(12, 'Active');
    const other = { ...publishedConfig(11, 'Other draft'), state: 'draft' };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [active], next_before: 0 })
      .mockResolvedValueOnce({ items: [active], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...active, catalog: emptyCatalog() });
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [other] });
    vi.mocked(routingApi.removeBundle).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Active.*#12/, pressed: true });
    const name = screen.getByRole('textbox', { name: '配置名称' });
    fireEvent.change(name, { target: { value: 'Keep this' } });
    const sidebar = within(screen.getByRole('complementary', { name: '配置和草稿' }));
    expect(sidebar.getByRole('button', { name: '放弃修改' })).toBeEnabled();
    expect(sidebar.queryByRole('button', { name: '删除配置 #12' })).toBeNull();
    fireEvent.click(sidebar.getByRole('button', { name: '删除配置 #11' }));
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('#11「Other draft」');
    fireEvent.click(screen.getByRole('button', { name: '删除配置' }));
    await screen.findByText('配置 #11 已删除');
    expect(routingApi.removeBundle).toHaveBeenCalledExactlyOnceWith(11);
    expect(name).toHaveValue('Keep this');
  });

  it('protects local edits before copying another sidebar row and creates only a local draft', async () => {
    const active = publishedConfig(12, 'Active');
    const source = publishedConfig(11, 'Source');
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [active, source], next_before: 0 });
    vi.mocked(routingApi.bundle).mockClear()
      .mockResolvedValueOnce({ ...active, catalog: emptyCatalog() })
      .mockResolvedValueOnce({ ...source, catalog: { ...emptyCatalog(), models: [{ ...newModel(), key: 'source-model' }] } });
    vi.mocked(routingApi.create).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Active.*#12/, pressed: true });
    const name = screen.getByRole('textbox', { name: '配置名称' });
    fireEvent.change(name, { target: { value: 'Unsaved' } });
    const copy = screen.getByRole('button', { name: '复制为草稿 #11' });
    fireEvent.click(copy);
    fireEvent.click(await screen.findByRole('button', { name: '继续编辑' }));
    expect(name).toHaveValue('Unsaved');
    expect(routingApi.bundle).toHaveBeenCalledTimes(1);
    fireEvent.click(copy);
    fireEvent.click(await screen.findByRole('button', { name: '放弃并继续' }));
    await waitFor(() => expect(name).toHaveValue('Source 副本'));
    fireEvent.click(step('实际模型'));
    expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue('source-model');
    expect(routingApi.create).not.toHaveBeenCalled();
  });

  it('publishes a different server draft without touching the open DSL or saving it', async () => {
    const selected = publishedConfig(12, 'Active');
    const other = { ...publishedConfig(11, 'Next'), state: 'draft', revision: 0, draft_version: 7 };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [selected], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...selected, catalog: emptyCatalog() });
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [other] });
    vi.mocked(routingApi.publish).mockClear();
    vi.mocked(routingApi.save).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Active.*#12/, pressed: true });
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const editor = screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' });
    fireEvent.change(editor, { target: { value: '{ unfinished' } });
    fireEvent.click(screen.getByRole('button', { name: '发布「Next」 #11' }));
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('将发布服务器草稿 #11，');
    fireEvent.click(screen.getByRole('button', { name: '确认发布' }));
    await waitFor(() => expect(routingApi.publish).toHaveBeenCalledExactlyOnceWith(other, expect.any(String)));
    expect(routingApi.save).not.toHaveBeenCalled();
    expect(editor).toHaveValue('{ unfinished');
    expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Active');
  });

  it('loads the first configuration in the sidebar without prioritizing a bound version', async () => {
    const first = { ...publishedConfig(31, 'First draft'), state: 'draft' };
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [first] });
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [publishedConfig(22, 'Bound version')], next_before: 0 });
    vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: [{ group_id: 1, bundle_id: 22, revision: 1 }] });
    vi.mocked(routingApi.draft).mockResolvedValueOnce({ ...first, payload: { ...emptyCatalog(), models: [{ ...newModel(), key: 'loaded-model' }] } });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    const sidebar = screen.getByRole('complementary', { name: '配置和草稿' });
    expect(await within(sidebar).findByRole('button', { name: /First draft.*#31/, pressed: true })).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('First draft');
    const steps = within(screen.getByRole('navigation', { name: '编写步骤' })).getAllByRole('button');
    expect(steps).toHaveLength(5);
    ['请求模型', '线路编排', '工具策略', '模型路由接口', '实际模型'].forEach((label, index) => {
      expect(steps[index]).toHaveAccessibleName(`第 ${index + 1} 步：${label}`);
    });
    expect(steps[0]).toHaveAttribute('aria-current', 'step');
    expect(screen.getByText('1 个模型')).toBeInTheDocument();
  });

  it('clears the unsaved marker when an initially absent display name is cleared again', async () => {
    const original = publishedConfig(22, 'Original bundle');
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [original], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...original, catalog: { ...emptyCatalog(), models: [newModel('model-a')] } });
    const onClose = vi.fn();
    render(<RoutingConfigEditor onClose={onClose} />);
    await screen.findByRole('button', { name: /Original bundle.*#22/, pressed: true });
    fireEvent.click(step('实际模型'));
    const name = screen.getByRole('textbox', { name: /^显示名称/ });
    fireEvent.change(name, { target: { value: 'Temporary' } });
    expect(screen.getByTitle('有未保存的修改')).toBeInTheDocument();
    fireEvent.change(name, { target: { value: '' } });
    expect(screen.queryByTitle('有未保存的修改')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '保存到服务器' })).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: '关闭' }));
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('edits a published model in memory and discards the temporary draft when reopened', async () => {
    const original = publishedConfig(22, 'Original bundle');
    const model = { ...newModel(), key: 'model-a', display_name: 'Original model' };
    const response = { ...original, catalog: { ...emptyCatalog(), models: [model] } };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [original], next_before: 0 })
      .mockResolvedValueOnce({ items: [original], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce(response).mockResolvedValueOnce(response);
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    const storageWrite = vi.spyOn(Storage.prototype, 'setItem');
    const onClose = vi.fn();
    try {
      const open = render(<RoutingConfigEditor onClose={onClose} />);
      await screen.findByRole('button', { name: /Original bundle.*#22/, pressed: true });
      fireEvent.click(step('实际模型'));
      fireEvent.change(screen.getByRole('textbox', { name: /^显示名称/ }), { target: { value: 'Temporary model' } });
      expect(screen.getByText('保存为草稿，不影响已绑定分组')).toBeInTheDocument();
      expect(routingApi.create).not.toHaveBeenCalled();
      expect(routingApi.save).not.toHaveBeenCalled();
      expect(storageWrite).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: '关闭' }));
      fireEvent.click(await screen.findByRole('button', { name: '放弃并关闭' }));
      expect(onClose).toHaveBeenCalledOnce();
      open.unmount();

      render(<RoutingConfigEditor onClose={onClose} />);
      await screen.findByRole('button', { name: /Original bundle.*#22/, pressed: true });
      fireEvent.click(step('实际模型'));
      expect(screen.getByRole('textbox', { name: /^显示名称/ })).toHaveValue('Original model');
    } finally {
      storageWrite.mockRestore();
    }
  });

  it('saves an update draft without publishing until sidebar confirmation, then retains the bound ID', async () => {
    const original = { ...publishedConfig(22, 'Original bundle'), revision: 3 };
    const updated = { ...original, title: 'Final version', revision: 4 };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [original], next_before: 0 })
      .mockResolvedValueOnce({ items: [updated], next_before: 0 });
    const bindings = { items: [{ group_id: 1, bundle_id: 22, revision: 1 }] };
    vi.mocked(routingApi.bindings).mockResolvedValueOnce(bindings).mockResolvedValueOnce(bindings);
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), ...original });
    vi.mocked(routingApi.replace).mockClear();
    vi.mocked(routingApi.publish).mockClear().mockResolvedValueOnce({ state: 'published', bundle_id: 22, revision: 4, event_id: 2 });
    vi.mocked(routingApi.create).mockClear().mockRejectedValueOnce(new Error('save failed'));
    vi.mocked(routingApi.save).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Original bundle.*#22/, pressed: true });
    const name = screen.getByRole('textbox', { name: '配置名称' });
    const save = screen.getByRole('button', { name: '保存到服务器' });
    expect(save).toBeDisabled();
    fireEvent.change(name, { target: { value: 'Next version' } });
    expect(screen.getByRole('button', { name: '放弃修改' })).toBeEnabled();
    fireEvent.click(save);
    expect(await screen.findByRole('alert')).toHaveTextContent('save failed');
    expect(name).toHaveValue('Next version');
    fireEvent.click(save);
    await screen.findByText('草稿已保存');
    expect(routingApi.create).toHaveBeenLastCalledWith(22, 'Next version', expect.any(Object), 3);
    expect(screen.getByText('修订 3')).toBeInTheDocument();
    const sidebar = within(screen.getByRole('complementary', { name: '配置和草稿' }));
    expect(sidebar.getAllByRole('article')).toHaveLength(1);
    expect(sidebar.getByTitle('有未发布的草稿')).toBeInTheDocument();
    expect(sidebar.getByRole('button', { name: /Original bundle.*#22.*1 个分组/, pressed: true })).toBeInTheDocument();
    expect(sidebar.queryByText(/#30/)).not.toBeInTheDocument();
    fireEvent.change(name, { target: { value: 'Final version' } });
    fireEvent.click(save);
    await screen.findByText('草稿已保存');
    expect(routingApi.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 30, draft_version: 1 }), expect.any(Object));
    expect(routingApi.replace).not.toHaveBeenCalled();
    expect(routingApi.publish).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '发布「Final version」 #22' }));
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('将更新配置 #22');
    fireEvent.click(screen.getByRole('button', { name: '确认发布' }));
    await screen.findByRole('button', { name: /Final version.*#22/, pressed: true });
    expect(routingApi.publish).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 30, draft_version: 2 }), expect.any(String));
    expect(screen.getByText('修订 4')).toBeInTheDocument();
    expect(sidebar.queryByTitle('有未发布的草稿')).not.toBeInTheDocument();
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    fireEvent.click(screen.getByRole('button', { name: '复制为草稿 #22' }));
    await waitFor(() => expect(screen.getByRole('button', { name: '保存到服务器' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: '保存到服务器' }));
    await waitFor(() => expect(routingApi.create).toHaveBeenCalledExactlyOnceWith(22, 'Final version 副本', expect.any(Object)));
    expect(routingApi.save).not.toHaveBeenCalled();
    expect(await screen.findByText('未发布')).toBeInTheDocument();
    expect(sidebar.getAllByRole('article')).toHaveLength(2);
  });

  it('clears an identical update draft and reports the retained revision', async () => {
    const original = publishedConfig(22, 'Main');
    const draft = { ...original, id: 30, state: 'draft', base_bundle_id: 22, draft_version: 2 };
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [draft] }).mockResolvedValueOnce({ items: [] });
    vi.mocked(routingApi.draft).mockResolvedValueOnce({ ...draft, payload: emptyCatalog() });
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [original], next_before: 0 })
      .mockResolvedValueOnce({ items: [original], next_before: 0 });
    vi.mocked(routingApi.publish).mockResolvedValueOnce({ state: 'published', bundle_id: 22, revision: 1, event_id: 0 });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: '发布「Main」 #22' }));
    fireEvent.click(await screen.findByRole('button', { name: '确认发布' }));
    await screen.findByText('配置 #22 已发布，内容未变化，沿用修订 1');
    expect(screen.queryByTitle('有未发布的草稿')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '保存到服务器' })).toBeDisabled();
  });

  it('opens the saved update on the original card and discards only the draft', async () => {
    const original = publishedConfig(22, 'Original');
    const draft = { ...publishedConfig(30, 'Pending'), state: 'draft', base_bundle_id: 22, draft_version: 2 };
    const other = publishedConfig(24, 'Other');
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [draft] });
    vi.mocked(routingApi.draft).mockResolvedValueOnce({ ...draft, payload: emptyCatalog() });
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [other, original], next_before: 0 })
      .mockResolvedValueOnce({ items: [other, original], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...other, catalog: emptyCatalog() })
      .mockResolvedValueOnce({ ...original, catalog: emptyCatalog() });
    vi.mocked(routingApi.removeBundle).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Other.*#24/, pressed: true });
    fireEvent.click(screen.getByRole('button', { name: /Original.*#22/, pressed: false }));
    await screen.findByRole('button', { name: /Original.*#22/, pressed: true });
    const name = screen.getByRole('textbox', { name: '配置名称' });
    expect(name).toHaveValue('Pending');
    expect(screen.getByTitle('有未发布的草稿')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '放弃草稿 #22' }));
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('已发布版本和分组绑定不变');
    fireEvent.click(screen.getByRole('button', { name: '放弃草稿' }));
    await screen.findByText('已放弃草稿');
    expect(routingApi.removeBundle).toHaveBeenCalledExactlyOnceWith(30);
    expect(screen.queryByTitle('有未发布的草稿')).not.toBeInTheDocument();
    expect(name).toHaveValue('Original');
    expect(screen.getByRole('button', { name: /Original.*#22/, pressed: true })).toBeInTheDocument();
  });

  it('reloads the open published bundle when its saved update is confirmed from the sidebar', async () => {
    const original = publishedConfig(22, 'Original');
    const draft = { ...publishedConfig(30, 'Pending'), state: 'draft', base_bundle_id: 22, draft_version: 2 };
    const updated = { ...original, title: draft.title, revision: 2 };
    vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [] }).mockResolvedValueOnce({ items: [draft] });
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [original], next_before: 0 })
      .mockResolvedValueOnce({ items: [original], next_before: 0 })
      .mockResolvedValueOnce({ items: [updated], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...original, catalog: emptyCatalog() })
      .mockResolvedValueOnce({ ...updated, catalog: emptyCatalog() });
    vi.mocked(routingApi.publish).mockClear().mockResolvedValueOnce({ state: 'published', bundle_id: 22, revision: 2, event_id: 2 });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Original.*#22/, pressed: true });
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    const publish = await screen.findByRole('button', { name: '发布「Pending」 #22' });
    const name = screen.getByRole('textbox', { name: '配置名称' });
    fireEvent.change(name, { target: { value: 'Unsaved' } });
    fireEvent.click(publish);
    expect(await screen.findByRole('alert')).toHaveTextContent('请先保存或放弃');
    expect(routingApi.publish).not.toHaveBeenCalled();
    fireEvent.change(name, { target: { value: 'Original' } });
    fireEvent.click(publish);
    fireEvent.click(await screen.findByRole('button', { name: '确认发布' }));
    await screen.findByText('配置 #22 已发布');
    expect(name).toHaveValue('Pending');
    expect(screen.getByRole('button', { name: '保存到服务器' })).toBeDisabled();
  });

  it('fills model limits and tiered prices on ID commit and saves the preset in the DSL', async () => {
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
    fireEvent.click(step('实际模型'));
    fireEvent.click(screen.getByRole('button', { name: '添加模型' }));
    const key = screen.getByRole('textbox', { name: '模型 ID' });
    fireEvent.change(key, { target: { value: ' GPT-5.6-Terra-Local ' } });
    fireEvent.blur(key);
    expect(screen.getByRole('textbox', { name: '输入' })).toHaveValue('2.5');
    expect(screen.getByRole('textbox', { name: '缓存写入' })).toHaveValue('3.125');
    expect(screen.getByRole('spinbutton', { name: '上下文窗口' })).toHaveValue(1050000);
    expect(screen.getByRole('spinbutton', { name: '最大输出 tokens' })).toHaveValue(128000);
    expect(screen.getByRole('button', { name: / 推理上限$/ })).toHaveTextContent('max');
    fireEvent.click(screen.getByRole('button', { name: '按图片计费' }));
    fireEvent.click(screen.getByRole('button', { name: '按 Token 计费' }));
    expect(screen.getByRole('textbox', { name: '输出' })).toHaveValue('15');
    fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
    const text = screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement;
    expect(JSON.parse(text.value).models).toEqual([newModel('gpt-5.6-terra-local')]);
  });

  it('switches image pricing back to blank token rates without confirmation', async () => {
    const json = await openJSON();
    fireEvent.change(json, { target: { value: formatRouting({ ...emptyCatalog(), models: [newModel('gpt-image-2')] }) } });
    fireEvent.click(step('实际模型'));
    fireEvent.change(screen.getByRole('textbox', { name: '输出图片单价' }), { target: { value: '0.06' } });
    fireEvent.click(screen.getByRole('button', { name: '按 Token 计费' }));
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '按 Token 计费', pressed: true })).toBeVisible();
    expect(screen.getByRole('textbox', { name: '输入' })).toHaveValue('');
    expect(screen.getByRole('textbox', { name: '输出' })).toHaveValue('');
  });

  it('defaults a new gpt-image model to per-image pricing and creates an Images alias', async () => {
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('button', { name: '新建配置' })).toBeEnabled());
    fireEvent.click(step('实际模型'));
    fireEvent.click(screen.getByRole('button', { name: '添加模型' }));
    const key = screen.getByRole('textbox', { name: '模型 ID' });
    fireEvent.change(key, { target: { value: 'gpt-image-2.5-sunburst' } });
    fireEvent.blur(key);
    expect(screen.getByRole('button', { name: '按图片计费', pressed: true })).toBeVisible();
    const amount = screen.getByRole('textbox', { name: '输出图片单价' });
    expect(amount).toHaveValue('0.05');
    fireEvent.change(amount, { target: { value: '0.06' } });
    fireEvent.click(screen.getByRole('button', { name: '按图片计费' }));
    expect(amount).toHaveValue('0.06');
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '添加请求别名' }));
    fireEvent.click(screen.getByRole('button', { name: '编排线路' }));
    fireEvent.click(screen.getByRole('button', { name: '高级设置' }));
    expect(screen.getByRole('combobox', { name: '出站协议' })).toHaveValue('images');
  });

  it('defaults Images when selecting a gpt-image model and allows a manual protocol override', async () => {
    const user = userEvent.setup();
    const json = await openJSON();
    fireEvent.change(json, { target: { value: formatRouting({ ...emptyCatalog(), models: [newModel('text'), newModel('GPT-Image-2')],
      requests: [{ key: 'alias', layers: [newLayer('text')] }] }) } });
    fireEvent.click(step('线路编排'));
    fireEvent.click(screen.getByRole('button', { name: '高级设置' }));
    const protocol = screen.getByRole('combobox', { name: '出站协议' });
    const model = screen.getByRole('button', { name: / 实际模型$/ });
    await selectOption(user, model, 'GPT-Image-2');
    expect(protocol).toHaveValue('images');
    await selectOption(user, model, 'text');
    expect(protocol).toHaveValue('');
    fireEvent.change(protocol, { target: { value: 'bps' } });
    await selectOption(user, model, 'GPT-Image-2');
    expect(protocol).toHaveValue('bps');
    expect(screen.queryByRole('button', { name: '使用图片协议' })).not.toBeInTheDocument();
  });

  it('switches an existing image alias without confirmation and previews both native image paths', async () => {
    const user = userEvent.setup();
    const bundle = publishedConfig(17, 'Image routes');
    const model = { ...newModel(), key: 'gpt-image-2.5-sunburst' };
    model.pricing.meter_scheme = 'openai.api.tokens';
    model.pricing.rates[0]!.amount = '7.5';
    const request = { key: 'gpt-image-2.5', price_model: model.key, layers: [newLayer(model.key)] };
    delete request.layers[0]!.routes[0]!.protocol; // Saved before the editor supplied an Images default.
    const catalog = { ...emptyCatalog(), models: [model], requests: [request] };
    vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 18, name: 'Max' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [bundle], next_before: 0 });
    vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...bundle, catalog });
    vi.mocked(routingApi.create).mockClear();
    vi.mocked(routingApi.save).mockClear();
    vi.mocked(routingApi.preview).mockClear();
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Image routes.*#17/, pressed: true });
    fireEvent.click(screen.getByRole('button', { name: '编辑模型价' }));
    expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue(model.key);
    expect(screen.getByRole('textbox', { name: '输入' })).toHaveValue('7.5');
    fireEvent.click(screen.getByRole('button', { name: '按图片计费' }));
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
    const price = screen.getByRole('textbox', { name: '输出图片单价' });
    expect(price).toHaveValue('0.05');
    fireEvent.change(price, { target: { value: '0.04' } });
    fireEvent.click(step('线路编排'));
    expect(screen.queryByText(/当前成本按图片计费/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '使用图片协议' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '高级设置' })).toHaveTextContent('Images');
    fireEvent.click(screen.getByRole('button', { name: '高级设置' }));
    expect(screen.getByRole('combobox', { name: '出站协议' })).toHaveValue('images');
    fireEvent.click(screen.getByRole('button', { name: '预览此请求' }));
    await waitFor(() => expect(routingApi.preview).toHaveBeenLastCalledWith(0, expect.any(Object), 18, request.key,
      '/v1/images/generations', '', expect.any(AbortSignal)));
    await selectOption(user, screen.getByRole('button', { name: /入站协议$/ }), '图片编辑');
    await waitFor(() => expect(routingApi.preview).toHaveBeenLastCalledWith(0, expect.any(Object), 18, request.key,
      '/v1/images/edits', '', expect.any(AbortSignal)));
    fireEvent.click(screen.getByRole('button', { name: '保存到服务器' }));
    await waitFor(() => expect(routingApi.create).toHaveBeenCalledOnce());
    const saved = vi.mocked(routingApi.create).mock.calls[0]![2];
    expect(saved.models[0]?.pricing).toEqual({ currency: 'USD', meter_scheme: 'openai.images.outputs', meter_scheme_version: 1,
      rates: [{ dimension: 'output_images', amount: '0.04', per: '1' }] });
    expect(saved.requests[0]).toMatchObject({ key: request.key, price_model: model.key });
    expect(saved.requests[0]?.layers[0]?.routes[0]).toEqual({ ...request.layers[0]!.routes[0], protocol: 'images' });
  });

  it('previews the sidebar catalog regardless of group binding and shows the credential and zero priority', async () => {
    const user = userEvent.setup();
    vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Production' }, { id: 2, name: 'Sandbox' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
    vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: [{ group_id: 1, bundle_id: 12, revision: 1 }] });
    const selected = publishedConfig(20, 'Selected catalog');
    const catalog = { ...emptyCatalog(), bundle_id: 0, requests: [{ key: 'coding', layers: ['actual-model'].map(newLayer) }] };
    vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [selected, publishedConfig(12, 'Bound catalog')], next_before: 0 });
    vi.mocked(routingApi.bundle).mockClear().mockResolvedValueOnce({ ...selected, catalog });
    const primary = {
      model: 'actual-model', pool: 'responses-team', route_id: 'r1', layer_attempts: 2, platform: 'openai', account_id: 42,
      account_name: 'Team upstream', credential_type: 'oauth', upstream_protocol: 'responses', effort: 'high', layer: 0, priority: 0,
    };
    let finishFirst!: (value: { candidates: []; reason: string }) => void;
    vi.mocked(routingApi.preview).mockClear()
      .mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }))
      .mockResolvedValueOnce({ charge_price: 'model:retail', charge_meter: 'openai.api.tokens', candidates: [{ ...primary, cost_meter: 'openai.api.tokens' }, {
      ...primary, cost_meter: 'claude.messages.tokens', model: 'backup-model', pool: 'responses-backup', route_id: 'r2', account_id: 43,
      account_name: 'Backup upstream', layer: 1, priority: 5,
    }] }).mockResolvedValueOnce({ candidates: [], reason: '没有符合要求的凭证' });
    render(<RoutingConfigEditor onClose={vi.fn()} />);
    await screen.findByRole('button', { name: /Selected catalog.*#20/, pressed: true });
    expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
    const previewSection = screen.getByRole('region', { name: '路由预览' });
    expect(screen.getByRole('region', { name: '分组绑定' }).nextElementSibling).toBe(previewSection);
    const preview = within(previewSection);
    expect(preview.queryByRole('heading', { name: '路由预览' })).not.toBeInTheDocument();
    const groupSelect = preview.getByRole('button', { name: /凭证分组$/ });
    await waitFor(() => expect(groupSelect).toHaveTextContent('分组：Production'));
    expect(within(groupSelect).getByText('已绑定')).toHaveAttribute('data-bound', 'true');
    await user.click(groupSelect);
    const sandbox = await screen.findByRole('option', { name: /Sandbox\s*未绑定/ });
    expect(within(sandbox).getByText('未绑定')).toHaveAttribute('data-bound', 'false');
    expect(screen.getByRole('option', { name: /^分组：Production\s*已绑定$/ })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(preview.queryByRole('button', { name: /配置来源/ })).not.toBeInTheDocument();
    expect(preview.queryByRole('button', { name: /请求模型$/ })).not.toBeInTheDocument();
    expect(preview.queryByRole('button', { name: '预览候选' })).not.toBeInTheDocument();
    await waitFor(() => expect(routingApi.preview).toHaveBeenCalledExactlyOnceWith(0, catalog, 1, 'coding', '/v1/responses', '', expect.any(AbortSignal)));
    const signal = vi.mocked(routingApi.preview).mock.calls[0]![6]!;
    expect(preview.getByText('正在预览…')).toBeInTheDocument();
    expect(preview.queryByRole('textbox', { name: /自定义入口路径/ })).not.toBeInTheDocument();
    await selectOption(user, preview.getByRole('button', { name: /入站协议$/ }), '自定义入口…');
    expect(signal.aborted).toBe(true);
    const custom = preview.getByRole('textbox', { name: /自定义入口路径/ });
    fireEvent.change(custom, { target: { value: 'invalid' } });
    const result = within(preview.getByRole('region', { name: '预览结果' }));
    const candidateTable = result.getByRole('grid', { name: '预览候选' });
    const table = within(candidateTable);
    expect(table.getByText('暂无预览结果')).toBeInTheDocument();
    fireEvent.change(custom, { target: { value: '/res' } });
    fireEvent.change(custom, { target: { value: '/responses' } });
    expect(await table.findByText('首选层')).toBeInTheDocument();
    expect(preview.queryByText(/售价来源：|售价计量：/)).not.toBeInTheDocument();
    expect(table.getByText('成本：claude.messages.tokens')).toBeInTheDocument();
    expect(routingApi.preview).toHaveBeenCalledTimes(2);
    await act(async () => finishFirst({ candidates: [], reason: '过期结果' }));
    expect(table.queryByText('过期结果')).not.toBeInTheDocument();
    expect(result.queryByText(/候选结果|预览不代表实际命中|条候选/)).not.toBeInTheDocument();
    expect(candidateTable.querySelectorAll('thead tr')).toHaveLength(1);
    expect(candidateTable.querySelectorAll('tbody')).toHaveLength(1);
    expect(table.getAllByRole('row')).toHaveLength(3);
    expect(table.getByText('回退 1')).toBeInTheDocument();
    const row = within(table.getByText('actual-model').closest('tr')!);
    expect(row.getByText('Team upstream')).toBeInTheDocument();
    expect(row.getByText('openai')).toBeInTheDocument();
    expect(row.getByText('responses-team → responses · high')).toBeInTheDocument();
    expect(row.getByText('#42 · oauth')).toBeInTheDocument();
    expect(row.getByText('0')).toBeInTheDocument();
    expect(row.getByTitle('actual-model · 首选层 · openai')).toBeInTheDocument();
    expect(row.getByTitle('Team upstream · #42 · oauth')).toBeInTheDocument();
    expect(routingApi.bundle).toHaveBeenCalledExactlyOnceWith(20);
    expect(routingApi.preview).toHaveBeenCalledWith(0, catalog, 1, 'coding', '/responses', '', expect.any(AbortSignal));
    const effort = preview.getByRole('button', { name: /推理档位$/ });
    await selectOption(user, effort, '推理：high');
    expect(await table.findByText('没有符合要求的凭证')).toBeInTheDocument();
    expect(table.queryByText('Team upstream')).not.toBeInTheDocument();
    expect(routingApi.preview).toHaveBeenLastCalledWith(0, catalog, 1, 'coding', '/responses', 'high', expect.any(AbortSignal));
    expect(result.getByRole('grid', { name: '预览候选' })).toBe(candidateTable);
  });
});

it('saves binding changes directly from cards without saving the Bundle draft', async () => {
  const user = userEvent.setup();
  const otherTitle = 'Other bundle with a name longer than the group card';
  vi.mocked(groupsApi.listAll).mockClear();
  vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Move group' },
    { id: 2, name: 'Add group' }, { id: 3, name: 'Remove group' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
  vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [{ ...publishedConfig(11, 'Unpublished draft'), state: 'draft' }] });
  vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [publishedConfig(12, 'Published bundle'), publishedConfig(10, otherTitle)], next_before: 0 });
  vi.mocked(routingApi.bindings).mockResolvedValueOnce({ items: [
    { group_id: 1, bundle_id: 10, revision: 5 }, { group_id: 3, bundle_id: 12, revision: 2 },
  ] });
  vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), ...publishedConfig(12, 'Published bundle') });
  const ready = { snapshot_loaded: true, generation_ingress_attached: true };
  vi.mocked(routingApi.saveBindings).mockClear()
    .mockResolvedValueOnce({ ...ready, items: [{ group_id: 1, bundle_id: 12, revision: 6 }] })
    .mockResolvedValueOnce({ ...ready, items: [{ group_id: 2, bundle_id: 12, revision: 1 }] })
    .mockResolvedValueOnce({ ...ready, items: [{ group_id: 3, bundle_id: 0, revision: 3 }] });
  vi.mocked(routingApi.save).mockClear();
  vi.mocked(routingApi.publish).mockClear();
  render(<RoutingConfigEditor onClose={vi.fn()} />);
  await screen.findByRole('button', { name: /Published bundle.*#12/, pressed: true });
  expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
  expect(screen.queryByRole('heading', { name: '已发布配置概览' })).not.toBeInTheDocument();
  fireEvent.change(screen.getByRole('textbox', { name: '配置名称' }), { target: { value: 'Unsaved working copy' } });
  const bindings = within(screen.getByRole('region', { name: '分组绑定' }));
  expect(bindings.getByRole('heading', { name: '分组绑定' })).toBeInTheDocument();
  expect(bindings.queryByRole('searchbox')).not.toBeInTheDocument();
  expect(bindings.queryByRole('button', { name: '保存绑定' })).not.toBeInTheDocument();
  const cards = within(await bindings.findByRole('list', { name: '可绑定分组' }));
  expect(cards.queryByRole('button', { name: '凭证优先级' })).not.toBeInTheDocument();
  const moving = cards.getByRole('checkbox', { name: /^#1 Move group/ });
  const adding = cards.getByRole('checkbox', { name: /^#2 Add group/ });
  const removing = cards.getByRole('checkbox', { name: /^#3 Remove group/ });
  const movingStatus = cards.getByTitle(`${otherTitle} · #10`);
  const addingStatus = cards.getByTitle('未绑定');
  expect(movingStatus).toHaveTextContent(`${otherTitle} · #10`);
  expect(moving).not.toBeChecked();
  expect(removing).toBeChecked();
  await user.click(cards.getByText('Move group'));
  await waitFor(() => expect(moving).toBeChecked());
  fireEvent.click(adding);
  await waitFor(() => expect(adding).toBeChecked());
  fireEvent.click(removing);
  await waitFor(() => expect(removing).not.toBeChecked());
  expect(vi.mocked(routingApi.saveBindings).mock.calls).toEqual([
    [12, [{ group_id: 1, action: 'bind' }]],
    [12, [{ group_id: 2, action: 'bind' }]],
    [12, [{ group_id: 3, action: 'unbind' }]],
  ]);
  expect(moving).toBeChecked();
  expect(moving).toHaveAccessibleName('#1 Move group，已绑定 Published bundle · #12');
  expect(movingStatus).toHaveTextContent('Published bundle · #12');
  expect(addingStatus).toHaveTextContent('Published bundle · #12');
  expect(cards.queryByText(/当前 Bundle：/)).not.toBeInTheDocument();
  expect(adding).toBeChecked();
  expect(removing).not.toBeChecked();
  expect(routingApi.save).not.toHaveBeenCalled();
  expect(routingApi.publish).not.toHaveBeenCalled();
  expect(screen.getByRole('button', { name: /Published bundle.*2 个分组/ })).toBeInTheDocument();
  expect(bindings.queryByRole('button', { name: '保存到服务器' })).not.toBeInTheDocument();
  expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Unsaved working copy');

  const preview = within(screen.getByRole('region', { name: '路由预览' }));
  expect(preview.getByRole('button', { name: /凭证分组$/ })).toHaveTextContent('分组：Move group');
  expect(groupsApi.listAll).toHaveBeenCalledTimes(1);
  expect(screen.getByRole('textbox', { name: '配置名称' })).toHaveValue('Unsaved working copy');
});

it('refreshes the overview bindings for the selected Bundle and does not offer bindings for drafts', async () => {
  const draft = { ...publishedConfig(11, 'Work in progress'), state: 'draft' };
  vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Group' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
  vi.mocked(routingApi.drafts).mockResolvedValueOnce({ items: [draft] });
  vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [publishedConfig(12, 'Published bundle')], next_before: 0 });
  vi.mocked(routingApi.bundle).mockResolvedValueOnce({ catalog: emptyCatalog(), ...publishedConfig(12, 'Published bundle') });
  vi.mocked(routingApi.draft).mockResolvedValueOnce({ ...draft, payload: emptyCatalog() });
  render(<RoutingConfigEditor onClose={vi.fn()} />);
  await screen.findByRole('button', { name: /Published bundle.*#12/, pressed: true });
  const bindings = within(screen.getByRole('region', { name: '分组绑定' }));
  expect(await bindings.findByRole('checkbox', { name: /Group/ })).toBeInTheDocument();
  fireEvent.click(step('线路编排'));
  fireEvent.click(screen.getByRole('button', { name: /Work in progress.*#11/, pressed: false }));
  await screen.findByRole('button', { name: /Work in progress.*#11/, pressed: true });
  expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
  expect(within(screen.getByRole('region', { name: '分组绑定' })).queryByRole('checkbox')).not.toBeInTheDocument();
});

it('guides an empty request to step two before previewing or applying it', async () => {
  const bundle = publishedConfig(27, 'Routing');
  const catalog = { ...emptyCatalog(), models: [{ ...newModel(), key: 'gpt-5.6' }] };
  vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Team' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
  vi.mocked(routingApi.bundles).mockResolvedValueOnce({ items: [bundle], next_before: 0 });
  vi.mocked(routingApi.bundle).mockResolvedValueOnce({ ...bundle, catalog });
  vi.mocked(routingApi.preview).mockClear();
  vi.mocked(routingApi.replace).mockClear();
  render(<RoutingConfigEditor onClose={vi.fn()} />);
  await screen.findByRole('button', { name: /Routing.*#27/, pressed: true });
  fireEvent.click(step('请求模型'));
  fireEvent.click(screen.getByRole('button', { name: '添加请求模型' }));
  const name = screen.getByRole('textbox', { name: '请求名' });
  fireEvent.change(name, { target: { value: 'gpt-5.6' } });
  fireEvent.blur(name);
  fireEvent.click(screen.getByRole('button', { name: '保存到服务器' }));
  await screen.findByText('草稿已保存');
  fireEvent.click(screen.getByRole('button', { name: '发布「Routing」 #27' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('请求模型「gpt-5.6」尚未配置线路');
  expect(routingApi.replace).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: '预览此请求' }));
  expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
  const preview = screen.getByRole('region', { name: '路由预览' });
  expect(preview).toHaveFocus();
  expect(preview).toHaveTextContent('至少添加一条线路');
  expect(routingApi.preview).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: '编排线路' }));
  expect(step('线路编排')).toHaveAttribute('aria-current', 'step');
  fireEvent.click(screen.getByRole('button', { name: '添加线路' }));
  fireEvent.click(screen.getByRole('button', { name: '预览此请求' }));
  expect(step('请求模型')).toHaveAttribute('aria-current', 'step');
  await waitFor(() => expect(routingApi.preview).toHaveBeenCalledExactlyOnceWith(0, expect.any(Object), 1,
    'gpt-5.6', '/v1/responses', '', expect.any(AbortSignal)));
});

it('manages global and per-layer attempt budgets together in one unified panel', async () => {
  const editor = await openJSON();
  const catalog = emptyCatalog();
  catalog.models = ['primary', 'backup'].map((key) => ({ ...newModel(), key }));
  catalog.requests = [{ key: 'coding', layers: [] }];
  fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
  fireEvent.click(step('线路编排'));
  expect(screen.queryByRole('button', { name: '添加顺位' })).not.toBeInTheDocument();
  const add = screen.getByRole('button', { name: '添加线路' });
  fireEvent.click(add);
  fireEvent.click(add);

  const budget = within(screen.getByRole('region', { name: '重试与尝试预算' }));
  expect(budget.getByText('已分配 2 / 3 次')).toBeInTheDocument();
  expect(budget.queryByText('重试预算')).not.toBeInTheDocument();
  expect(budget.queryByText('整份配置共享')).not.toBeInTheDocument();
  expect(budget.queryByRole('status')).not.toBeInTheDocument();

  const table = within(screen.getByRole('table', { name: 'coding 线路编排' }));
  expect(table.queryByRole('button', { name: /最多尝试$/ })).not.toBeInTheDocument();
  expect(table.getAllByRole('row')).toHaveLength(3);
  expect(table.getByRole('cell', { name: /^顺位 1：/ })).toBeInTheDocument();
  expect(table.getByRole('cell', { name: /^顺位 2：/ })).toBeInTheDocument();

  const inputs = budget.getAllByRole('spinbutton');
  expect(inputs).toHaveLength(3);
  for (const input of inputs) {
    expect(input).toHaveAttribute('data-show-stepper', 'true');
    expect(input).toHaveAttribute('min', '1');
    expect(input).toHaveAttribute('max', '32');
    expect(input).toHaveAttribute('step', '1');
  }
  const layer1Input = budget.getByRole('spinbutton', { name: '顺位 1 最多尝试' });
  fireEvent.change(layer1Input, { target: { value: '3' } });
  expect(budget.getByText('已分配 4 / 3 次')).toBeInTheDocument();
  expect(budget.getByRole('status')).toHaveTextContent('总上限为 3 次，当前各顺位之和为 4 次');
  expect(layer1Input).toHaveValue(3);

  const totalInput = budget.getByRole('spinbutton', { name: '总尝试上限' });
  fireEvent.change(totalInput, { target: { value: '5' } });
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
  expect(budget.getByText('已分配 4 / 5 次')).toBeInTheDocument();
  expect(budget.queryByRole('status')).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'DSL' }));
  const parsed = JSON.parse((screen.getByRole('textbox', { name: 'Bundle DSL（JSON）' }) as HTMLTextAreaElement).value);
  expect(parsed.policy_snapshot.max_attempts).toBe(5);
  expect(parsed.requests[0].layers.map((l: { max_attempts: number }) => l.max_attempts)).toEqual([3, 1]);
});

it('follows the selected request model in preview without remounting the form or blanking results during refresh', async () => {
  vi.mocked(groupsApi.listAll).mockResolvedValueOnce([{ id: 1, name: 'Production' }] as Awaited<ReturnType<typeof groupsApi.listAll>>);
  const betaCandidate = {
    model: 'beta', pool: 'default', route_id: 'r-beta', layer_attempts: 1, platform: 'openai', account_id: 1,
    account_name: 'Beta upstream', credential_type: 'api_key', upstream_protocol: 'responses', effort: '', layer: 0, priority: 1,
  };
  const alphaCandidate = {
    model: 'alpha', pool: 'default', route_id: 'r-alpha', layer_attempts: 1, platform: 'openai', account_id: 2,
    account_name: 'Alpha upstream', credential_type: 'api_key', upstream_protocol: 'responses', effort: '', layer: 0, priority: 1,
  };
  let finishAlpha!: (value: { charge_price: string; candidates: typeof alphaCandidate[] }) => void;
  vi.mocked(routingApi.preview).mockClear()
    .mockResolvedValueOnce({ charge_price: 'model:beta', candidates: [betaCandidate] })
    .mockImplementationOnce(() => new Promise((resolve) => { finishAlpha = resolve; }));
  const editor = await openJSON();
  const catalog = emptyCatalog();
  catalog.models = ['alpha', 'beta'].map((key) => ({ ...newModel(), key }));
  catalog.requests = [
    { key: 'alpha', layers: [newLayer('alpha')] },
    { key: 'beta', layers: [newLayer('beta')] },
  ];
  fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
  fireEvent.click(step('请求模型'));
  const previewSection = screen.getByRole('region', { name: '路由预览' });
  const preview = within(previewSection);
  expect(preview.queryByRole('button', { name: /请求模型$/ })).not.toBeInTheDocument();
  expect(await preview.findByText('Beta upstream')).toBeInTheDocument();
  expect(routingApi.preview).toHaveBeenLastCalledWith(0, expect.any(Object), 1, 'beta', '/v1/responses', '', expect.any(AbortSignal));

  const picker = openPicker('请求模型');
  expect(picker).toHaveTextContent('beta');
  fireEvent.click(screen.getByRole('button', { name: /^alpha/ }));
  expect(screen.getByRole('button', { name: '选择请求模型' })).toBe(picker);
  expect(picker).toHaveTextContent('alpha');
  expect(screen.getByRole('textbox', { name: '请求名' })).toHaveValue('alpha');
  // Previous preview rows stay visible while the new request is in flight.
  await waitFor(() => expect(routingApi.preview).toHaveBeenLastCalledWith(0, expect.any(Object), 1, 'alpha', '/v1/responses', '', expect.any(AbortSignal)));
  expect(preview.getByText('Beta upstream')).toBeInTheDocument();
  expect(preview.queryByText('正在预览…')).not.toBeInTheDocument();

  await act(async () => finishAlpha({ charge_price: 'model:alpha', candidates: [alphaCandidate] }));
  expect(await preview.findByText('Alpha upstream')).toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: '预览此请求' }));
  expect(previewSection).toHaveFocus();
});

it('shows active and inactive status indicators on model triggers and sidebar picker items', async () => {
  const editor = await openJSON();
  const catalog = emptyCatalog();
  catalog.models = [
    { ...newModel(), key: 'active-model', enabled: true },
    { ...newModel(), key: 'paused-model', enabled: false },
  ];
  catalog.requests = [
    { key: 'serving-req', layers: [newLayer('active-model')] },
    { key: 'idle-req', layers: [] },
  ];
  fireEvent.change(editor, { target: { value: formatRouting(catalog) } });

  fireEvent.click(step('请求模型'));
  const reqTrigger = openPicker('请求模型');
  expect(reqTrigger).toHaveAttribute('data-status', 'active');
  const reqList = within(screen.getByRole('list', { name: '请求模型列表' }));
  expect(reqList.getByRole('button', { name: /^serving-req/ })).toHaveAttribute('data-status', 'active');
  const idleReq = reqList.getByRole('button', { name: /^idle-req/ });
  expect(idleReq).toHaveAttribute('data-status', 'inactive');
  expect(idleReq).toHaveAttribute('data-inactive', 'true');
  fireEvent.click(idleReq);
  expect(screen.getByRole('button', { name: '选择请求模型', expanded: false })).toHaveAttribute('data-status', 'inactive');

  fireEvent.click(step('实际模型'));
  const modelTrigger = openPicker('实际模型');
  expect(modelTrigger).toHaveAttribute('data-status', 'inactive');
  const modelList = within(screen.getByRole('list', { name: '实际模型列表' }));
  const pausedModel = modelList.getByRole('button', { name: /^paused-model/ });
  expect(pausedModel).toHaveAttribute('data-status', 'inactive');
  expect(pausedModel).toHaveAttribute('data-inactive', 'true');
  const activeModel = modelList.getByRole('button', { name: /^active-model/ });
  expect(activeModel).toHaveAttribute('data-status', 'active');
  fireEvent.click(activeModel);
  expect(screen.getByRole('button', { name: '选择实际模型', expanded: false })).toHaveAttribute('data-status', 'active');

  openPicker('实际模型');
  fireEvent.click(screen.getByRole('button', { name: '删除模型 paused-model' }));
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: '删除模型' }));
  expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue('active-model');
  expect(screen.queryByRole('button', { name: '删除模型 paused-model' })).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: '删除模型 active-model' })).toBeVisible();
  expect(screen.queryByRole('checkbox', { name: '启用模型' })).not.toBeInTheDocument();

  const toggle = screen.getByRole('switch', { name: '停用模型 active-model' });
  expect(toggle).toBeChecked();
  fireEvent.click(toggle);
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
  expect(screen.getByRole('switch', { name: '启用模型 active-model' })).not.toBeChecked();
  expect(screen.getByRole('button', { name: '选择实际模型', expanded: true })).toHaveAttribute('data-status', 'inactive');
  fireEvent.click(screen.getByRole('switch', { name: '启用模型 active-model' }));
  expect(screen.getByRole('switch', { name: '停用模型 active-model' })).toBeChecked();
  expect(screen.getByRole('button', { name: '选择实际模型', expanded: true })).toHaveAttribute('data-status', 'active');
});

it('duplicates the selected actual model from the button to the left of add model', async () => {
  const editor = await openJSON();
  const catalog = emptyCatalog();
  catalog.models = [{
    ...newModel(),
    key: 'gpt-6.1-sol',
    display_name: 'GPT 6.1 Sol',
    context_window: 256000,
    profile: { series: 'gpt', edition: '6.1', max_effort: 'high', tags: ['tools'] },
    pricing: {
      currency: 'USD',
      meter_scheme: 'auto',
      meter_scheme_version: 1,
      rates: [
        { dimension: 'input', amount: '2.5', per: '1000000' },
        { dimension: 'output', amount: '10', per: '1000000' },
      ],
    },
  }];
  fireEvent.change(editor, { target: { value: formatRouting(catalog) } });
  fireEvent.click(step('实际模型'));
  const actions = within(screen.getByRole('group', { name: '实际模型操作' }));
  const buttons = actions.getAllByRole('button');
  expect(buttons.map((button) => button.textContent?.trim())).toEqual(['复制模型', '添加模型']);
  fireEvent.click(buttons[0]!);
  expect(screen.getByRole('textbox', { name: '模型 ID' })).toHaveValue('gpt-6.1-sol-1');
  expect(screen.getByRole('textbox', { name: /^显示名称/ })).toHaveValue('GPT 6.1 Sol 副本');
  expect(screen.getByRole('textbox', { name: /^输入/ })).toHaveValue('2.5');
  expect(screen.getByRole('spinbutton', { name: '上下文窗口' })).toHaveValue(256000);
});
