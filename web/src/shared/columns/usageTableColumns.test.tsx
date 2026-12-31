import { render, renderHook } from '@testing-library/react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import type { UsageLogResp } from '../types';
import { ADMIN_USAGE_DEFAULT_COLUMN_KEYS, useUsageTableColumns, type UsageTableMode } from './usageTableColumns';
import { combineUsageTimingColumns, readUsageColumnSelection } from './usageTimingColumns';
import { UsageRichTooltipProvider } from './usageColumns';

vi.mock('react-i18next', () => ({
  initReactI18next: { init: () => {}, type: '3rdParty' },
  useTranslation: () => ({ t: (key: string) => key }),
}));

function renderEndpoint(mode: UsageTableMode, endpoint: string, protocol?: string) {
  const { result } = renderHook(() => useUsageTableColumns(mode));
  const column = result.current.columns.find((c) => c.key === 'endpoint');
  const row = { endpoint, usage_metadata: protocol ? { 'routing.protocol': protocol } : undefined } as UsageLogResp;
  return renderToStaticMarkup(<>{column?.render(row)}</>);
}

describe('shared usage table modes', () => {
  it.each<UsageTableMode>(['admin', 'user', 'apiKey'])('keeps common order and mode-specific fields for %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const keys = result.current.allColumns.map((column) => column.key);
    const common = ['created_at', 'model', 'first_event_ms', 'first_token_ms', 'duration_ms', 'tps', 'tokens', 'cost', 'stream', 'endpoint', 'client'];
    expect(keys.filter((key) => common.includes(key))).toEqual(common);
    expect(keys.includes('api_key')).toBe(mode !== 'apiKey');
    for (const key of ['user_id', 'account_name', 'ws_dial_ms']) {
      expect(keys.includes(key)).toBe(mode === 'admin');
    }
    if (mode !== 'apiKey') expect(keys.slice(keys.indexOf('created_at'), keys.indexOf('model') + 1)).toEqual(['created_at', 'api_key', 'model']);
    expect(new Set(keys).size).toBe(keys.length);
    expect(result.current.columns.some((column) => column.key === 'first_token_ms')).toBe(false);
    expect(result.current.columns.some((column) => column.key === 'duration_ms')).toBe(true);
  });

  it.each<UsageTableMode>(['admin', 'user', 'apiKey'])('shows the requested model and limits the mapping to admins in %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const model = result.current.columns.find((column) => column.key === 'model');
    const row = { id: 1, platform: 'openai', model: 'qwen3.8-flash-next', usage_metadata: {
      'routing.requested_model': 'gpt-6.2-sol', 'routing.execution_model': 'upstream-private',
    } } as unknown as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{model?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('gpt-6.2-sol');
    expect(html).not.toContain('upstream-private');
    if (mode === 'admin') {
      expect(html).toContain('↳ qwen3.8-flash-next');
      expect(html.indexOf('gpt-6.2-sol')).toBeLessThan(html.indexOf('qwen3.8-flash-next'));
    } else {
      expect(html).not.toContain('qwen3.8-flash-next');
    }
  });

  it.each([undefined, 'gpt-6.2-sol'])('keeps a single line for an unmapped model (request: %s)', (requested) => {
    const { result } = renderHook(() => useUsageTableColumns('admin'));
    const model = result.current.columns.find((column) => column.key === 'model');
    const row = { id: 1, platform: 'openai', model: 'gpt-6.2-sol', usage_metadata: requested ? { 'routing.requested_model': requested } : undefined } as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{model?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('gpt-6.2-sol');
    expect(html).not.toContain('↳');
  });

  it.each([
    ['/v1/responses', 'messages', '/v1/messages'],
    ['/v1/messages', 'responses', '/v1/responses'],
    ['/v1/responses', 'chat', '/v1/chat/completions'],
  ])('shows %s above the executed %s endpoint for admins', (endpoint, protocol, actual) => {
    const html = renderEndpoint('admin', endpoint, protocol);
    expect(html).toContain(endpoint);
    expect(html).toContain(`↳ ${actual}`);
    expect(html.indexOf(endpoint)).toBeLessThan(html.indexOf(`↳ ${actual}`));
  });

  it('keeps the original endpoint typography and shares the model mapping arrow style', () => {
    const { result } = renderHook(() => useUsageTableColumns('admin'));
    const row = {
      id: 1, platform: 'claude', model: 'qwen3.8-flash-next', endpoint: '/v1/responses',
      usage_metadata: { 'routing.requested_model': 'gpt-6.2-sol', 'routing.protocol': 'messages' },
    } as unknown as UsageLogResp;
    const cell = (key: string) => result.current.columns.find((column) => column.key === key)?.render(row);
    const { container } = render(<>{cell('model')}{cell('endpoint')}</>);
    const mappings = container.querySelectorAll('.ag-usage-mapping');
    expect(mappings).toHaveLength(2);
    const model = mappings[0]!.children;
    const endpoint = mappings[1]!.children;
    expect(model[0]!.className).toContain('text-sm font-medium');
    expect(endpoint[0]!.className).toContain('font-mono text-xs leading-tight text-text-secondary');
    expect(endpoint[1]!.className).toBe(model[1]!.className);
  });

  it.each(['messages', 'custom', undefined])('does not infer a mapping for matching or unknown protocols (%s)', (protocol) => {
    const html = renderEndpoint('admin', '/v1/messages', protocol);
    expect(html).toContain('/v1/messages');
    expect(html).not.toContain('↳');
  });

  it.each<UsageTableMode>(['user', 'apiKey'])('only shows the requested endpoint for %s', (mode) => {
    const html = renderEndpoint(mode, '/v1/responses', 'messages');
    expect(html).toContain('/v1/responses');
    expect(html).not.toContain('/v1/messages');
    expect(html).not.toContain('↳');
  });

  it.each<UsageTableMode>(['admin', 'user'])('distinguishes keyless user generation from probes in %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const column = result.current.allColumns.find(c => c.key === 'api_key')!;
    const keyCell = (row: Partial<UsageLogResp>) => renderToStaticMarkup(<>{column.render({ api_key_id: 0, ...row } as UsageLogResp)}</>);
    const metadata: Record<string, string> = { 'routing.billing_state': 'settled' };
    if (mode === 'admin') metadata['routing.host_plugin'] = 'gateway-openai';
    expect(keyCell({ user_id: 1, usage_metadata: metadata })).toContain('usage.balance_only');
    for (const [name, label] of [['创作中心', 'usage.plugin_studio'], ['Studio', 'usage.plugin_studio'], ['AI Chat', 'usage.plugin_chat'], ['Other', 'Other']] as const) {
      metadata['routing.plugin_name'] = name;
      const html = keyCell({ user_id: 1, usage_metadata: metadata });
      expect(html).toContain(`>${label}</span>`);
      expect(html).not.toContain('创作中心');
      expect(html).not.toContain('gateway-openai');
    }
    expect(keyCell({ user_id: 1, usage_metadata: {} })).toContain('usage.no_api_key');
    expect(keyCell({ api_key_id: 5, api_key_name: 'bound-key', usage_metadata: metadata })).toContain('bound-key');
  });

  it('distinguishes virtual payer charges, missing probe prices and intentionally free rates', () => {
    const { result } = renderHook(() => useUsageTableColumns('admin'));
    const render = (key: string, metadata: Record<string, string>, amount = 0) => {
      const column = result.current.allColumns.find(c => c.key === key)!;
      const row = { id: 1, user_id: 0, api_key_id: 0, platform: 'openai', input_tokens: 235, output_tokens: 672,
        cached_input_tokens: 0, cache_creation_tokens: 0, total_cost: amount, actual_cost: amount, billed_cost: amount,
        account_cost: amount, input_price: 0, output_price: 0, cached_input_price: 0, cache_creation_price: 0,
        usage_metadata: { meter_scheme: 'openai.api.tokens', ...metadata } } as unknown as UsageLogResp;
      return renderToStaticMarkup(<UsageRichTooltipProvider>{column.render(row)}</UsageRichTooltipProvider>);
    };
    expect(render('api_key', { 'probe.payer': 'system' })).toContain('usage.system_call');
    expect(render('user_id', { 'probe.payer': 'system' })).toContain('usage.system_payer');
    expect(render('cost', { 'probe.pricing': 'priced' }, 0.02876)).toContain('0.028760');
    expect(render('cost', {})).toContain('usage.unpriced');
    expect(render('cost', { 'probe.pricing': 'unpriced', 'probe.reason': 'conflicting_prices' })).toContain('usage.price_conflict');
    expect(render('cost', { 'probe.pricing': 'priced' })).toContain('0.000000');
    expect(render('cost', { 'probe.pricing': 'provisional' }, 0.01)).toContain('usage.pending_reconciliation');
  });

  it('keeps stored admin selections before merging timing columns', () => {
    const { result } = renderHook(() => useUsageTableColumns('admin'));
    const selected = readUsageColumnSelection({ version: 2, keys: ['created_at', 'first_event_ms', 'cost'] }, ADMIN_USAGE_DEFAULT_COLUMN_KEYS);
    const columns = combineUsageTimingColumns(result.current.allColumns.filter((column) => selected.has(column.key)));
    expect(columns.map((column) => column.key)).toEqual(['created_at', 'first_event_ms', 'cost']);
    expect(columns[1]?.title).toBe('usage.first_event');
    expect(ADMIN_USAGE_DEFAULT_COLUMN_KEYS).toContain('latency');
    expect(ADMIN_USAGE_DEFAULT_COLUMN_KEYS).not.toContain('duration_ms');
  });

  it.each<UsageTableMode>(['admin', 'user', 'apiKey'])('shows pending usage rather than a zero charge for %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const cost = result.current.columns.find((column) => column.key === 'cost');
    const row = { id: 1, platform: 'openai', actual_cost: 0, billed_cost: 0, usage_metadata: { 'routing.billing_state': 'pending_reconciliation' } } as unknown as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{cost?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('usage.pending_reconciliation');
  });

  it.each<UsageTableMode>(['admin', 'user', 'apiKey'])('shows provisional charges alongside reconciliation status for %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const cost = result.current.columns.find((column) => column.key === 'cost');
    const row = { id: 1, platform: 'openai', actual_cost: 0.00618, billed_cost: 0.00309, usage_metadata: { 'routing.billing_state': 'provisional' } } as unknown as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{cost?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('usage.pending_reconciliation');
    expect(html).toContain('0.003090');
    expect(html).not.toContain('0.00618');
  });

  it.each<UsageTableMode>(['admin', 'user'])('shows only key billing even for a free API key in %s', (mode) => {
    const { result } = renderHook(() => useUsageTableColumns(mode));
    const cost = result.current.columns.find((column) => column.key === 'cost');
    const row = { id: 1, platform: 'openai', actual_cost: 0.00618, billed_cost: 0 } as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{cost?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('0.000000');
    expect(html).not.toContain('0.00618');
    expect(html).not.toContain('usage.billed_cost');
  });

  it('preserves API key customer billing instead of account costs', () => {
    const { result } = renderHook(() => useUsageTableColumns('apiKey'));
    const cost = result.current.columns.find((column) => column.key === 'cost');
    const row = { id: 1, platform: 'openai', cost: 1.234567, billed_cost: 9.876543, actual_cost: 8.765432 } as unknown as UsageLogResp;
    const html = renderToStaticMarkup(<UsageRichTooltipProvider>{cost?.render(row)}</UsageRichTooltipProvider>);
    expect(html).toContain('1.234567');
    expect(html).not.toContain('9.876543');
    expect(html).not.toContain('8.765432');
  });
});
