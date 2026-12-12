import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { EditAccountModal } from './EditAccountModal';
import { BulkEditAccountModal } from './BulkEditAccountModal';
import { getBulkEditInitialValues } from './bulkEditSupport';
import type { AccountResp, CredentialSchemaResp } from '../../../shared/types';

vi.mock('@heroui/react', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@heroui/react')>();
  return {
    ...await import('../../../test/herouiMock'),
    ComboBox: actual.ComboBox,
    ListBox: actual.ListBox,
    Input: actual.Input,
  };
});

vi.mock('react-i18next', () => ({
  initReactI18next: {
    init: () => {},
    type: '3rdParty',
  },
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key,
  }),
}));

vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({
    children,
    footer,
    state,
    title,
  }: {
    children: React.ReactNode;
    footer: React.ReactNode;
    state: { isOpen?: boolean };
    title: string;
  }) => (state.isOpen === false ? null : (
    <div aria-label={title} role="dialog">
      <h2>{title}</h2>
      {children}
      <footer>{footer}</footer>
    </div>
  )),
}));

vi.mock('../../../shared/components/NativeSwitch', () => ({
  NativeSwitch: ({
    isDisabled,
    isSelected,
    label,
    onChange,
  }: {
    isDisabled?: boolean;
    isSelected: boolean;
    label?: React.ReactNode;
    onChange: (checked: boolean) => void;
  }) => (
    <label>
      {label}
      <input
        role="switch"
        disabled={isDisabled}
        checked={isSelected}
        type="checkbox"
        onChange={(event) => onChange(event.currentTarget.checked)}
      />
    </label>
  ),
}));

vi.mock('../../../shared/components/SimpleSelect', () => ({
  SimpleSelect: ({
    ariaLabel,
    items,
    onSelectionChange,
    selectedKey,
  }: {
    ariaLabel: string;
    items: Array<{ key: string; label: React.ReactNode }>;
    onSelectionChange: (key: string) => void;
    selectedKey?: string | number | null;
  }) => (
    <select
      aria-label={ariaLabel}
      value={selectedKey == null ? '' : String(selectedKey)}
      onChange={(event) => onSelectionChange(event.currentTarget.value)}
    >
      {items.map((item) => (
        <option key={item.key} value={item.key}>{item.label}</option>
      ))}
    </select>
  ),
}));

vi.mock('../../../shared/hooks/usePlatforms', () => ({
  usePlatforms: () => ({
    platformName: (platform: string) => `Platform ${platform}`,
  }),
}));

vi.mock('./accountUtils', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./accountUtils')>();
  return {
    ...actual,
    createPluginOAuthBridge: vi.fn(() => undefined),
    usePluginAccountForm: vi.fn(() => ({
      Form: null,
      loaded: true,
      pluginId: '',
    })),
  };
});

const credentialSchema: CredentialSchemaResp = {
  account_types: [
    {
      description: 'API key account',
      fields: [
        { key: 'api_key', label: 'API Key', placeholder: 'sk-...', required: true, type: 'password' },
      ],
      key: 'apikey',
      label: 'API Key',
    },
    {
      description: 'OAuth account',
      fields: [
        { key: 'access_token', label: 'Access Token', placeholder: 'token', required: true, type: 'password' },
      ],
      key: 'oauth',
      label: 'OAuth',
    },
  ],
  fields: [],
};

vi.mock('@tanstack/react-query', () => ({
  useQuery: vi.fn(({ queryKey }: { queryKey: readonly unknown[] }) => {
    if (queryKey[0] === 'credentials-schema') return { data: credentialSchema };
    if (queryKey[0] === 'groups-all') return { data: { list: [], total: 0 } };
    if (queryKey[0] === 'proxies-all') return { data: { list: [], total: 0 } };
    return { data: undefined };
  }),
}));

function account(overrides: Partial<AccountResp> = {}): AccountResp {
  return {
    created_at: '2026-08-04T00:00:00Z',
    credentials: { api_key: 'sk-existing' },
    scheduling_weight: 100, current_concurrency: 0,
    email: null,
    extra: {},
    group_ids: [],
    id: 1,
    max_concurrency: 5,
    model_policy: {},
    name: 'Primary Account',
    platform: 'openai',
    priority: 0,
    rate_multiplier: 1,
    state: 'active',
    type: 'apikey',
    updated_at: '2026-08-04T00:00:00Z',
    upstream_is_pool: false,
    ...overrides,
  };
}

function renderModal(item: AccountResp, onSubmit = vi.fn()) {
  render(
    <EditAccountModal
      account={item}
      loading={false}
      open
      onClose={() => {}}
      onSubmit={onSubmit}
    />,
  );
  return onSubmit;
}

describe('EditAccountModal model policy', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('omits provider plan metadata when editing account settings', () => {
    const onSubmit = renderModal(account({
      credentials: { api_key: 'secret', plan_type: 'plus' },
      extra: { plan_type: 'plus', plan_type_locked: true, keep: 'value' },
      state: 'disabled',
    }));
    expect(screen.queryByText('accounts.enable_dispatch')).not.toBeInTheDocument();
    expect(screen.queryByText('accounts.plan_type_locked')).not.toBeInTheDocument();
    expect(screen.queryByText('accounts.plan_type')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('checkbox', { name: '池模式' }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      upstream_is_pool: true, extra: { keep: 'value' }, credentials: { api_key: 'secret' },
    }));
    expect(onSubmit.mock.calls[0]?.[0]).not.toHaveProperty('state');
    expect(onSubmit.mock.calls[0]?.[0]).not.toHaveProperty('plan_type');
  });

  it('shows the existing account model policy', () => {
    renderModal(account({
      model_policy: {
        allow: ['gpt-5.4', 'gpt-5.4-*'],
        deny: ['gpt-5.4-nano'],
      },
    }));

    expect(screen.getByLabelText('accounts.model_allowlist')).toHaveValue('gpt-5.4\ngpt-5.4-*');
    expect(screen.getByLabelText('accounts.model_denylist')).toHaveValue('gpt-5.4-nano');
  });

  it.each(['', 'custom-team-plan', 'plus'])('does not send an OAuth plan (%s) back through credentials', (plan) => {
    const credentials = { access_token: 'sample', plan_type: plan };
    const onSubmit = renderModal(account({ type: 'oauth', credentials }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit.mock.calls[0]?.[0].credentials).toEqual({ access_token: 'sample' });
    expect(credentials.plan_type).toBe(plan);
  });

  it('submits an OAuth account model policy', () => {
    const onSubmit = renderModal(account({
      credentials: { access_token: 'oauth-token' },
      type: 'oauth',
    }));

    fireEvent.change(screen.getByLabelText('accounts.model_allowlist'), {
      target: { value: 'gpt-5.4\n gpt-5.6 ' },
    });
    fireEvent.change(screen.getByLabelText('accounts.model_denylist'), {
      target: { value: 'gpt-5.4-nano' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));

    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      model_policy: {
        allow: ['gpt-5.4', 'gpt-5.6'],
        deny: ['gpt-5.4-nano'],
      },
      type: 'oauth',
    }));
  });

  it('submits an API Key account model policy', () => {
    const onSubmit = renderModal(account());

    fireEvent.change(screen.getByLabelText('accounts.model_allowlist'), {
      target: { value: 'gpt-5.4, gpt-5.4-mini' },
    });
    fireEvent.change(screen.getByLabelText('accounts.model_denylist'), {
      target: { value: 'gpt-5.4-nano\n' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));

    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      model_policy: {
        allow: ['gpt-5.4', 'gpt-5.4-mini'],
        deny: ['gpt-5.4-nano'],
      },
      type: 'apikey',
    }));
  });

  it('submits an empty policy to clear the current model restrictions', () => {
    const onSubmit = renderModal(account({
      model_policy: {
        allow: ['gpt-5.4*'],
        deny: ['gpt-5.4-nano'],
      },
    }));

    fireEvent.change(screen.getByLabelText('accounts.model_allowlist'), {
      target: { value: '' },
    });
    fireEvent.change(screen.getByLabelText('accounts.model_denylist'), {
      target: { value: '' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));

    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      model_policy: {},
    }));
  });
});

describe('BulkEditAccountModal scheduling controls', () => {
  it('does not submit changes when only the scheduling group is enabled', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} onClose={() => {}} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' }));
    const save = screen.getByRole('button', { name: 'common.save' });
    expect(save).toBeDisabled();
    fireEvent.click(save);
    expect(onSubmit).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.scheduling_weight' }));
    fireEvent.click(save);
    expect(onSubmit).toHaveBeenCalledWith({ scheduling_weight: 100 });
  });

  it.each([
    ['accounts.message_lock', { extra: { msg_lock_enabled: true } }],
    ['accounts.upstream_is_pool', { upstream_is_pool: true }],
  ])('preserves mixed account states when editing only %s', (switchName, expectedPatch) => {
    const initial = getBulkEditInitialValues([
      account({ id: 1, state: 'active' }),
      account({ id: 2, state: 'disabled' }),
    ], [1, 2]);
    expect(initial.dispatchEnabled).toBeUndefined();
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false}
      initialDispatchEnabled={initial.dispatchEnabled}
      initialPoolMode={initial.poolMode}
      initialMessageLockEnabled={initial.messageLockEnabled}
      onClose={() => {}} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' }));
    fireEvent.click(screen.getByRole('switch', { name: switchName }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledExactlyOnceWith(expectedPatch);
    expect(onSubmit.mock.calls[0]?.[0]).not.toHaveProperty('state');
  });

  it('submits active only after explicitly switching Enable on', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} initialDispatchEnabled={false}
      onClose={() => {}} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' }));
    expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
    fireEvent.click(screen.getByRole('switch', { name: 'accounts.dispatch_enabled' }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledExactlyOnceWith({ state: 'active' });
  });

  it('has no plan editor or lock and only patches edited fields', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} initialPoolMode onClose={() => {}} onSubmit={onSubmit} />);
    expect(screen.getAllByRole('switch')).toHaveLength(3);
    expect(screen.queryByText('accounts.plan_type_label')).not.toBeInTheDocument();
    expect(screen.queryByText('accounts.plan_type_locked')).not.toBeInTheDocument();
    expect(screen.queryByText('accounts.rate_multiplier')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' }));
    fireEvent.click(screen.getByRole('switch', { name: 'accounts.upstream_is_pool' }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith({ upstream_is_pool: false });
  });

  it('disables all switches until scheduling options are enabled', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} onClose={() => {}} onSubmit={onSubmit} />);
    for (const control of screen.getAllByRole('switch')) expect(control).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' }));
    for (const control of screen.getAllByRole('switch')) expect(control).toBeEnabled();
    fireEvent.click(screen.getByRole('switch', { name: 'accounts.dispatch_enabled' }));
    fireEvent.click(screen.getByRole('switch', { name: 'accounts.upstream_is_pool' }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith({ state: 'disabled', upstream_is_pool: true });
  });

  it('excludes all switch edits after dispatch is unchecked', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} onClose={() => {}} onSubmit={onSubmit} />);
    const dispatch = screen.getByRole('checkbox', { name: 'accounts.dispatch_toggle' });
    fireEvent.click(dispatch);
    for (const control of screen.getAllByRole('switch')) fireEvent.click(control);
    fireEvent.click(dispatch);
    for (const control of screen.getAllByRole('switch')) expect(control).toBeDisabled();
    expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.scheduling_weight' }));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith({ scheduling_weight: 100 });
  });
});


describe('account scheduling weight controls', () => {
  it('edits and validates a nonnegative integer weight', () => {
    const onSubmit = renderModal(account({ scheduling_weight: 200 }));
    const weight = screen.getByLabelText('accounts.scheduling_weight');
    expect(weight).toHaveValue(200);
    fireEvent.change(weight, { target: { value: '-1' } });
    expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
    fireEvent.change(weight, { target: { value: '1.5' } });
    expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
    fireEvent.change(weight, { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ scheduling_weight: 0 }));
  });

  it('includes weight only when enabled in bulk edits', () => {
    const onSubmit = vi.fn();
    render(<BulkEditAccountModal open count={2} loading={false} initialSchedulingWeight={250} onClose={() => {}} onSubmit={onSubmit} />);
    const input = screen.getByRole('spinbutton', { name: 'accounts.scheduling_weight' });
    expect(input).toHaveValue(250);
    expect(input).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.scheduling_weight' }));
    fireEvent.change(input, { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith({ scheduling_weight: 0 });
  });
});
