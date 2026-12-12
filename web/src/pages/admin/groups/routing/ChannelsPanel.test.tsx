import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { emptyCatalog, newChannel } from '../routingEditor';
import { ChannelsPanel } from './ChannelsPanel';

const panelProps = {
  platforms: ['openai'], platformName: () => 'OpenAI', disabled: false,
  selectedIndex: 0, onSelect: vi.fn(), onOpenModel: vi.fn(),
};

describe('channel editor', () => {
  it('adds an enabled channel with an automatic unique key and no enable checkbox', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'channel' }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} {...panelProps} onChange={onChange} />);
    expect(screen.queryByRole('checkbox', { name: /启用/ })).not.toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: '渠道标识' })).toHaveValue('channel');
    fireEvent.click(screen.getByRole('button', { name: '添加渠道' }));
    const next = onChange.mock.calls[0]?.[0];
    expect(next.channels).toHaveLength(2);
    expect(next.channels[1].enabled).toBe(true);
    expect(next.channels[1].key).toBeTruthy();
    expect(next.channels[1].key).not.toBe('channel');
    expect(panelProps.onSelect).toHaveBeenCalledWith(1);
  });

  it('creates one shared OpenAI OAuth pool without account IDs or protocols', () => {
    const onChange = vi.fn();
    const { rerender } = render(<ChannelsPanel catalog={emptyCatalog()} {...panelProps} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: '添加 OpenAI OAuth' }));
    const next = onChange.mock.lastCall?.[0];
    expect(next.channels).toEqual([{ key: 'openai-oauth', display_name: 'OpenAI OAuth', platform: 'openai', execution_template: 'oauth', enabled: true }]);
    rerender(<ChannelsPanel catalog={next} {...panelProps} onChange={onChange} />);
    expect(screen.queryByRole('button', { name: '添加 OpenAI OAuth' })).not.toBeInTheDocument();
  });

  it('isolates API key pools by address without protocol switches', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'api' }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} {...panelProps} onChange={onChange} />);
    expect(screen.queryByRole('checkbox', { name: 'responses' })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('textbox', { name: '渠道 Base URL' }), { target: { value: 'https://relay.example/v1' } });
    expect(onChange.mock.calls[0]?.[0].channels[0].endpoint_config).toEqual({ endpoint: 'https://relay.example/v1' });
  });

  it('selects a known execution template without restricting custom template names', async () => {
    const user = userEvent.setup();
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'api' }];
    const onChange = vi.fn();
    const { rerender } = render(<ChannelsPanel catalog={catalog} {...panelProps} onChange={onChange} />);
    await user.click(screen.getByRole('button', { name: /查看建议/ }));
    await user.click(await screen.findByRole('option', { name: 'OAuth' }));
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({
      channels: [expect.objectContaining({ execution_template: 'oauth' })],
    }));
    rerender(<ChannelsPanel catalog={onChange.mock.lastCall?.[0]} {...panelProps} onChange={onChange} />);
    const template = screen.getByRole('combobox', { name: '执行模板' });
    expect(screen.queryByRole('textbox', { name: '渠道 Base URL' })).not.toBeInTheDocument();
    expect(template).toHaveValue('oauth');
    fireEvent.change(template, { target: { value: 'plugin-custom-template' } });
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({
      channels: [expect.objectContaining({ execution_template: 'plugin-custom-template' })],
    }));
  });

  it('preserves explicit DSL disablement while editing the name', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'oauth', enabled: false }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} {...panelProps} onChange={onChange} />);
    expect(screen.getByText(/此渠道已在 DSL 中禁用/)).toBeTruthy();
    fireEvent.change(screen.getByRole('textbox', { name: '显示名称' }), { target: { value: '主要渠道' } });
    expect(onChange.mock.calls[0]?.[0].channels[0]).toMatchObject({ display_name: '主要渠道', enabled: false });
  });
});
