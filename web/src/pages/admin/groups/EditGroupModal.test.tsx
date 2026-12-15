import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { GroupFormModal } from './EditGroupModal';
import type { GroupResp } from '../../../shared/types';

vi.mock('@heroui/react', async () => import('../../../test/herouiMock'));
vi.mock('@tanstack/react-query', () => ({ useQuery: () => ({ data: undefined, isLoading: false }) }));
vi.mock('../../../shared/components/DialogTriggerShim', () => ({ DialogTriggerShim: () => null }));
vi.mock('react-i18next', () => ({
  initReactI18next: { init: () => {}, type: '3rdParty' },
  useTranslation: () => ({ t: (key: string) => key }),
}));

function mount() {
  const onSubmit = vi.fn();
  const group: GroupResp = {
    id: 18, name: 'Group', rate_multiplier: 1,
    is_exclusive: false, status_visible: true, subscription_type: 'standard', priority: 0,
    created_at: '2026-09-28T00:00:00Z', updated_at: '2026-09-28T00:00:00Z',
    plugin_settings: { openai: { basispoints: 'true', existing_setting: 'keep', image_price_1k: '0.04', basispoints_standard_key_billing: 'true' } },
  };
  render(<GroupFormModal open title="Edit group" group={group} onClose={vi.fn()} onSubmit={onSubmit} loading={false} />);
  return onSubmit;
}

describe('Group configuration boundaries', () => {
  it('submits the group priority independently of member priorities', () => {
    const onSubmit = mount();
    const input = screen.getByRole('spinbutton', { name: 'groups.priority' });
    expect(input).toHaveValue(0);
    fireEvent.change(input, { target: { value: '-15' } });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ priority: -15 }));
  });

  it('shows independent plugin settings without a group platform', () => {
    const onSubmit = mount();
    expect(screen.queryByText('groups.platform')).not.toBeInTheDocument();
    expect(screen.getByText('groups.claude_code_only')).toBeInTheDocument();
    expect(screen.queryByText('groups.openai_basispoints')).not.toBeInTheDocument();
    expect(screen.getByText('groups.openai_images_api')).toBeInTheDocument();
    expect(screen.queryByText('groups.account_type_model_policies')).not.toBeInTheDocument();
    expect(screen.queryByText('groups.image_pricing')).not.toBeInTheDocument();
    expect(screen.queryByText('groups.openai_basispoints_standard_key_billing')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledOnce();
    const payload = onSubmit.mock.calls[0]?.[0];
    expect(payload).toBeDefined();
    for (const key of ['platform', 'model_routing', 'dispatch_dsl', 'model_policy', 'account_type_model_policies']) {
      expect(payload).not.toHaveProperty(key);
    }
    expect(payload.plugin_settings.openai).not.toHaveProperty('basispoints');
    expect(payload.plugin_settings.openai).not.toHaveProperty('image_price_1k');
    expect(payload.plugin_settings.openai).not.toHaveProperty('basispoints_standard_key_billing');
    expect(payload.plugin_settings.openai.existing_setting).toBe('keep');
  });

  it('saves group restrictions without enabling tools or changing Images API', () => {
    const onSubmit = mount();
    fireEvent.click(screen.getByText(/groups.tool_policies ·/));
    fireEvent.change(screen.getByLabelText('web_search'), { target: { value: 'deny' } });
    fireEvent.change(screen.getByLabelText('image_generation'), { target: { value: 'strip' } });
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      operation_policies: { 'tools.strip.image_generation': true, 'tools.deny.web_search': true },
    }));
  });

  it('keeps image permissions independent of transport settings', () => {
    const onSubmit = mount();
    fireEvent.click(screen.getByText('groups.openai_images_api'));
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      operation_policies: { 'images.generate': true, 'images.edit': true },
      plugin_settings: { claude: { claude_code_only: 'false' }, openai: { existing_setting: 'keep' } },
    }));
  });
});
