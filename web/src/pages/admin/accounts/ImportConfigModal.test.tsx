import type { ReactNode } from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ImportConfigModal } from './ImportConfigModal';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock('../../../shared/components/CommonModal', () => ({
  CommonModal: ({ children, footer }: { children: ReactNode; footer: ReactNode }) => (
    <div role="dialog">{children}{footer}</div>
  ),
}));

function renderRule(enabled: boolean) {
  const onSubmit = vi.fn();
  render(<ImportConfigModal open loading={false} groups={[]} proxies={[]} onClose={() => {}} onSubmit={onSubmit}
    dsl={JSON.stringify({ version: 1, rules: [{ name: 'Example', enabled, when: [], set: { model_downgrade_threshold: 0 } }] })} />);
  return onSubmit;
}

it('edits priorities per selected group and removes only the deselected assignment', () => {
  const onSubmit = vi.fn();
  const groups = ['Alpha', 'Beta'].map((name, i) => ({
    id: i + 1, name, rate_multiplier: 1, priority: 55, is_exclusive: false, status_visible: true,
    subscription_type: 'standard' as const, created_at: '', updated_at: '',
  }));
  render(<ImportConfigModal open loading={false} groups={groups} proxies={[]} onClose={() => {}} onSubmit={onSubmit}
    dsl={JSON.stringify({ version: 1, rules: [{ name: 'Example', when: [], set: { model_downgrade_threshold: 0 } }] })} />);
  expect(screen.queryByRole('radio')).toBeNull();
  const toggle = (name: RegExp) => fireEvent.click(screen.getByRole('checkbox', { name }));
  toggle(/Alpha/);
  toggle(/Beta/);
  const first = within(screen.getByRole('group', { name: 'Alpha #1' }));
  const second = within(screen.getByRole('group', { name: 'Beta #2' }));
  const firstPool = first.getByRole('textbox', { name: 'accounts.group_pool' });
  fireEvent.change(firstPool, { target: { value: 'alpha' } });
  const secondPool = second.getByRole('textbox', { name: 'accounts.group_pool' });
  fireEvent.change(secondPool, { target: { value: 'bad*' } });
  expect(screen.getByRole('button', { name: 'common.save' })).toBeDisabled();
  fireEvent.change(secondPool, { target: { value: 'beta' } });
  fireEvent.click(first.getByRole('radio', { name: 'accounts.import_priority_fixed' }));
  fireEvent.change(first.getByRole('spinbutton'), { target: { value: '0' } });
  fireEvent.click(second.getByRole('radio', { name: 'accounts.priority_sequence' }));
  const step = second.getByRole('spinbutton', { name: 'accounts.priority_sequence_step' });
  const save = screen.getByRole('button', { name: 'common.save' });
  fireEvent.change(step, { target: { value: '0' } });
  expect(save).toBeDisabled();
  fireEvent.change(step, { target: { value: '-2' } });
  fireEvent.click(save);
  const saved = (index: number) => JSON.parse(onSubmit.mock.calls[index]![0]).rules[0].set;
  const sequence = { group_id: 2, mode: 'sequence', initial: 1000, step: -2, group_size: 5 };
  expect(saved(0).group_pools).toEqual([{ group_id: 1, pool: 'alpha' }, { group_id: 2, pool: 'beta' }]);
  expect(saved(0).group_priorities).toEqual([{ group_id: 1, mode: 'fixed', value: 0 }, sequence]);
  toggle(/Alpha/);
  fireEvent.click(save);
  expect(saved(1)).toMatchObject({ group_ids: [2], group_pools: [{ group_id: 2, pool: 'beta' }], group_priorities: [sequence] });
  fireEvent.change(secondPool, { target: { value: '' } });
  fireEvent.click(second.getByRole('radio', { name: 'accounts.import_priority_default' }));
  fireEvent.click(save);
  expect(saved(2)).not.toHaveProperty('group_pools');
  expect(saved(2)).not.toHaveProperty('group_priorities');
});

describe('disabled import rules', () => {
  it('can duplicate and delete a disabled rule without enabling it', () => {
    const onSubmit = renderRule(false);
    const duplicate = screen.getByRole('button', { name: 'accounts.import_config_duplicate_rule' });
    expect(duplicate).toBeEnabled();
    fireEvent.click(duplicate);
    expect(screen.getByRole('checkbox', { name: 'accounts.import_config_rule_enabled' })).not.toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    const copied = JSON.parse(onSubmit.mock.calls[0]?.[0] as string);
    expect(copied.rules).toHaveLength(2);
    expect(copied.rules.every((rule: { enabled: boolean }) => rule.enabled === false)).toBe(true);
    const remove = screen.getByRole('button', { name: 'accounts.import_config_delete_rule' });
    expect(remove).toBeEnabled();
    fireEvent.click(remove);
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(JSON.parse(onSubmit.mock.calls[1]?.[0] as string).rules).toEqual([copied.rules[0]]);
  });

  it('keeps validation feedback outside the disabled and inert fields', () => {
    renderRule(true);
    fireEvent.change(screen.getByRole('textbox', { name: 'accounts.import_config_rule_name' }), { target: { value: '' } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'accounts.import_config_rule_enabled' }));
    const alert = screen.getByRole('alert');
    expect(alert).toBeVisible();
    expect(alert.closest('fieldset, [inert], [aria-disabled="true"]')).toBeNull();
    expect(screen.getByRole('textbox', { name: 'accounts.import_config_rule_name' })).toBeDisabled();
  });
});
