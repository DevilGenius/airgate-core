import { renderHook } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useLogoUrl } from './SiteSettingsProvider';

const image = (key: string) => `data:image/png;base64,${btoa(key.repeat(3200))}`;

afterEach(() => vi.unstubAllGlobals());

it('shares a committed logo with previews and releases only unused object URLs', () => {
  let id = 0;
  const createObjectURL = vi.fn(() => `blob:test-${++id}`);
  const revokeObjectURL = vi.fn();
  vi.stubGlobal('URL', { createObjectURL, revokeObjectURL });
  const saved = renderHook(() => useLogoUrl(image('a')));
  const preview = renderHook(useLogoUrl, { initialProps: image('a') });
  expect(preview.result.current).toBe(saved.result.current);
  expect(createObjectURL).toHaveBeenCalledTimes(1);
  for (const key of 'bcdefghijk') preview.rerender(image(key));
  preview.unmount();
  expect(revokeObjectURL).not.toHaveBeenCalledWith(saved.result.current);
  expect(revokeObjectURL).toHaveBeenCalledTimes(10);
  saved.unmount();
  expect(revokeObjectURL).toHaveBeenLastCalledWith('blob:test-1');
});

it('leaves external, small and malformed logo URLs untouched', () => {
  const external = '/assets/logo.png';
  const logo = renderHook(useLogoUrl, { initialProps: external });
  expect(logo.result.current).toBe(external);
  for (const raw of ['data:image/png;base64,AA==', `data:image/png;base64,${'!'.repeat(4096)}`, '']) {
    logo.rerender(raw);
    expect(logo.result.current).toBe(raw);
  }
  logo.unmount();
});
