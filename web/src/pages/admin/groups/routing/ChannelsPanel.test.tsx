import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { emptyCatalog, newChannel } from '../routingEditor';
import { ChannelsPanel } from './ChannelsPanel';

describe('channel editor', () => {
  it('adds an enabled channel with an automatic unique key and no enable checkbox', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'channel' }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} platforms={['openai']} platformName={() => 'OpenAI'} onChange={onChange} />);
    expect(screen.queryByRole('checkbox', { name: '启用' })).toBeNull();
    expect(screen.getByLabelText('渠道键')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: '添加渠道' }));
    const next = onChange.mock.calls[0]?.[0];
    expect(next.channels).toHaveLength(2);
    expect(next.channels[1].enabled).toBe(true);
    expect(next.channels[1].key).toBeTruthy();
    expect(next.channels[1].key).not.toBe('channel');
  });

  it('edits allowed protocols with checkboxes', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'api' }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} platforms={['openai']} platformName={() => 'OpenAI'} onChange={onChange} />);
    fireEvent.click(screen.getByRole('checkbox', { name: 'responses' }));
    expect(onChange.mock.calls[0]?.[0].channels[0].allowed_protocols).toEqual(['responses']);
  });

  it('preserves explicit DSL disablement while editing the name', () => {
    const catalog = emptyCatalog();
    catalog.channels = [{ ...newChannel(), key: 'oauth', enabled: false }];
    const onChange = vi.fn();
    render(<ChannelsPanel catalog={catalog} platforms={['openai']} platformName={() => 'OpenAI'} onChange={onChange} />);
    expect(screen.getByText(/此渠道已在 DSL 中禁用/)).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText('OpenAI 渠道（名称可选）'), { target: { value: '主要渠道' } });
    expect(onChange.mock.calls[0]?.[0].channels[0]).toMatchObject({ display_name: '主要渠道', enabled: false });
  });
});
