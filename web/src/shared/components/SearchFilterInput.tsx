import { memo } from 'react';
import { Search } from 'lucide-react';
import { REMOTE_SEARCH_DEBOUNCE_MS } from '../constants';
import { useSmoothSearchInput } from '../hooks/useSmoothSearchInput';

interface SearchFilterInputProps {
  ariaLabel: string;
  className?: string;
  debounceMs?: number;
  inputClassName?: string;
  onSearchChange: (value: string) => void;
  placeholder: string;
  value?: string;
}

export const SearchFilterInput = memo(function SearchFilterInput({
  ariaLabel,
  className,
  debounceMs = REMOTE_SEARCH_DEBOUNCE_MS,
  inputClassName = 'pl-9',
  onSearchChange,
  placeholder,
  value = '',
}: SearchFilterInputProps) {
  const { inputValue, setInputValue } = useSmoothSearchInput({
    debounceMs,
    onSearchChange,
    value,
  });

  return (
    <div
      className={['textfield textfield--full-width', className].filter(Boolean).join(' ')}
      data-slot="textfield"
    >
      <div className="relative">
        <Search className="pointer-events-none absolute left-3 top-1/2 z-10 h-4 w-4 -translate-y-1/2 text-text-tertiary" />
        <input
          type="text"
          aria-label={ariaLabel}
          className={['input input--primary', inputClassName].filter(Boolean).join(' ')}
          data-slot="input"
          placeholder={placeholder}
          value={inputValue}
          onChange={(event) => setInputValue(event.target.value)}
        />
      </div>
    </div>
  );
});
