import { useCallback, useRef, useState } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { SearchFilterComboBox } from './SearchFilterComboBox';
import { SearchFilterInput } from './SearchFilterInput';
import { UsageSearchFilter, type UsageSearchField } from './UsageSearchFilter';

vi.mock('react-i18next', () => ({
  initReactI18next: { init: () => {}, type: '3rdParty' },
  useTranslation: () => ({ t: (_key: string, fallback?: string) => fallback ?? _key }),
}));
vi.mock('@tanstack/react-query', () => ({
  keepPreviousData: (data: unknown) => data,
  useQuery: () => ({ data: [], isFetching: false }),
}));

describe('SearchFilterInput', () => {
  it('renders a native input and focuses without triggering parent re-renders', () => {
    const onSearchChange = vi.fn();
    let parentRenders = 0;

    function Harness() {
      parentRenders += 1;
      const stableChange = useCallback((value: string) => onSearchChange(value), []);
      return (
        <SearchFilterInput
          ariaLabel="Model"
          debounceMs={0}
          placeholder="Search model"
          value=""
          onSearchChange={stableChange}
        />
      );
    }

    render(<Harness />);
    const input = screen.getByRole('textbox', { name: 'Model' });
    expect(input.tagName).toBe('INPUT');
    expect(input).toHaveClass('input', 'input--primary');
    expect(parentRenders).toBe(1);

    fireEvent.pointerDown(input, { button: 0 });
    fireEvent.focus(input);
    expect(parentRenders).toBe(1);

    fireEvent.change(input, { target: { value: 'claude' } });
    expect(input).toHaveValue('claude');
  });
});

describe('SearchFilterComboBox', () => {
  it('mounts the popover lazily on open and selects options without re-rendering parent on focus', () => {
    const onSearchChange = vi.fn();
    const onSelectionChange = vi.fn();
    let parentRenders = 0;

    function Harness() {
      parentRenders += 1;
      const itemsRef = useRef([
        { id: 'api_key:1', label: 'prod-key', description: '#1 · sk-***', textValue: 'prod-key' },
      ]);
      const handleSearch = useCallback((value: string) => onSearchChange(value), []);
      const handleSelect = useCallback((value: string, label: string) => onSelectionChange(value, label), []);
      return (
        <SearchFilterComboBox
          ariaLabel="API Key"
          debounceMs={0}
          emptyPrompt="Type to search"
          items={itemsRef.current}
          noDataLabel="No data"
          placeholder="Search API Key"
          onSearchChange={handleSearch}
          onSelectionChange={handleSelect}
        />
      );
    }

    render(<Harness />);
    const input = screen.getByRole('textbox', { name: 'API Key' });
    expect(input.tagName).toBe('INPUT');
    expect(screen.queryByRole('listbox', { hidden: true })).not.toBeInTheDocument();
    expect(parentRenders).toBe(1);

    fireEvent.pointerDown(input, { button: 0 });
    fireEvent.focus(input);
    expect(screen.getByRole('listbox', { name: 'API Key', hidden: true })).toBeInTheDocument();
    expect(parentRenders).toBe(1);

    fireEvent.click(screen.getByRole('option', { name: /prod-key/, hidden: true }));
    expect(onSelectionChange).toHaveBeenCalledWith('api_key:1', 'prod-key');
    expect(screen.queryByRole('listbox', { hidden: true })).not.toBeInTheDocument();
  });
});

describe('UsageSearchFilter', () => {
  it('switches between searchable fields via dropdown inside one unified box', () => {
    const onFieldChange = vi.fn();
    function Harness() {
      const [field, setField] = useState<UsageSearchField>('model');
      return (
        <UsageSearchFilter
          activeField={field}
          fields={['model', 'account', 'user', 'api_key']}
          onFieldChange={(next) => {
            onFieldChange(next);
            setField(next);
          }}
          onModelChange={() => {}}
        />
      );
    }

    render(<Harness />);
    expect(screen.getByRole('textbox', { name: 'Model' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '搜索项' }));
    fireEvent.click(screen.getByRole('menuitemradio', { name: '凭证', hidden: true }));

    expect(onFieldChange).toHaveBeenCalledWith('account');
    expect(screen.getByRole('textbox', { name: '凭证' })).toBeInTheDocument();
  });
});
