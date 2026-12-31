import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { CreateUserModal } from './CreateUserModal';

vi.mock('@heroui/react', async () => import('../../../test/herouiMock'));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('../../../shared/components/DialogTriggerShim', () => ({ DialogTriggerShim: () => null }));
vi.mock('../../../shared/hooks/useClipboard', () => ({ useClipboard: () => vi.fn() }));

it('never submits a fallback while defaults are pending or failed; retry applies the real value', () => {
  const props = { open: true, loading: false, onSubmit: vi.fn(), onClose: vi.fn() };
  const retry = vi.fn();
  const { container, rerender } = render(<CreateUserModal {...props} />);
  fireEvent.change(container.querySelector('[name=email]')!, { target: { value: 'test@example.org' } });
  fireEvent.change(container.querySelector('[name=new-password]')!, { target: { value: 'test-password' } });
  const submit = screen.getByRole('button', { name: 'common.create' });
  expect(submit).toBeDisabled();
  rerender(<CreateUserModal {...props} onRetryDefaults={retry} />);
  expect(submit).toBeDisabled();
  fireEvent.click(screen.getByText('users.retry_concurrency'));
  expect(retry).toHaveBeenCalledOnce();
  rerender(<CreateUserModal {...props} defaultMaxConcurrency={20} />);
  fireEvent.click(submit);
  expect(props.onSubmit).toHaveBeenCalledWith(expect.objectContaining({ max_concurrency: 20, role: 'user' }));
});

it('preserves an explicit override across a late response, including zero', () => {
  const props = { open: true, loading: false, onSubmit: vi.fn(), onClose: vi.fn() };
  const { rerender } = render(<CreateUserModal {...props} />);
  const field = screen.getByRole('spinbutton');
  fireEvent.change(field, { target: { value: '0' } });
  rerender(<CreateUserModal {...props} defaultMaxConcurrency={20} />);
  expect(field).toHaveValue(0);
  expect(screen.getByRole('button', { name: 'common.create' })).toBeEnabled();
  fireEvent.change(field, { target: { value: '' } });
  expect(screen.getByRole('button', { name: 'common.create' })).toBeDisabled();
});
