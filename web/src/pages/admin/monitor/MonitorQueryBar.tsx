import { memo, useEffect, useId, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Search, X } from 'lucide-react';
import { useSmoothSearchInput } from '../../../shared/hooks/useSmoothSearchInput';
import {
  MONITOR_SUGGEST_GROUPS,
  addSearchTerm,
  formatTermLabel,
  parseQueryTerms,
  toggleSearchTerm,
  type MonitorSearchTerm,
} from './monitorSearch';

interface MonitorQueryBarProps {
  terms: readonly MonitorSearchTerm[];
  draft: string;
  matchCount?: number;
  hasMore?: boolean;
  onTermsChange: (next: MonitorSearchTerm[]) => void;
  onDraftChange: (next: string) => void;
  onClear: () => void;
}

export const MonitorQueryBar = memo(function MonitorQueryBar({
  terms,
  draft,
  matchCount,
  hasMore,
  onTermsChange,
  onDraftChange,
  onClear,
}: MonitorQueryBarProps) {
  const { t } = useTranslation();
  const [menuOpen, setMenuOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const suggestionsId = useId();

  // Keep raw keystroke state local to the query bar so typing never re-renders MonitorPage or MonitorTable.
  const { emitSearchChange, inputValue, setInputValue } = useSmoothSearchInput({
    value: draft,
    onSearchChange: onDraftChange,
  });

  const hasActiveFilter = terms.length > 0 || inputValue.trim().length > 0;

  useEffect(() => {
    const onPointerDown = (event: PointerEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
        setMenuOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== '/' || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) return;
      event.preventDefault();
      inputRef.current?.focus();
    };
    document.addEventListener('pointerdown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, []);

  const commitDraft = () => {
    const parsed = parseQueryTerms(inputValue);
    if (parsed.length) {
      let next = [...terms];
      for (const term of parsed) {
        next = addSearchTerm(next, term);
      }
      onTermsChange(next);
    }
    emitSearchChange('');
    setMenuOpen(false);
  };

  const removeTerm = (index: number) => {
    onTermsChange(terms.filter((_, i) => i !== index));
    inputRef.current?.focus({ preventScroll: true });
  };

  const handleClear = () => {
    emitSearchChange('');
    onClear();
    setMenuOpen(false);
    inputRef.current?.focus({ preventScroll: true });
  };

  const handleToggleCondition = (field: string, value: string) => {
    onTermsChange(toggleSearchTerm(terms, { field, value }));
    inputRef.current?.focus({ preventScroll: true });
    setMenuOpen(true);
  };

  const handleSelectField = (field: string) => {
    setInputValue(`${field}:`);
    setMenuOpen(false);
    inputRef.current?.focus({ preventScroll: true });
  };

  const handleSelectExample = (example: string) => {
    onTermsChange(parseQueryTerms(example));
    emitSearchChange('');
    setMenuOpen(false);
    inputRef.current?.focus({ preventScroll: true });
  };

  return (
    <div
      ref={rootRef}
      className="mc-query"
      role="search"
      aria-label={t('monitor.query_aria')}
      onBlur={(event) => {
        if (!rootRef.current?.contains(event.relatedTarget as Node | null)) {
          setMenuOpen(false);
        }
      }}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && !event.nativeEvent.isComposing) {
          setMenuOpen(false);
          inputRef.current?.blur();
        }
      }}
    >
      <div
        className="input-group mc-query-group"
        onClick={(event) => {
          if (!(event.target as HTMLElement).closest('button')) {
            inputRef.current?.focus();
            setMenuOpen(!inputValue);
          }
        }}
      >
        <span className="mc-query-prefix">
          <Search aria-hidden size={15} className="mc-query-icon" />
        </span>
        <div className="mc-query-terms">
          {terms.map((term, index) => {
            const label = formatTermLabel(term);
            return (
              <button
                key={`${label}-${index}`}
                type="button"
                className="mc-query-tag"
                title={t('monitor.query_remove_term', { term: label })}
                aria-label={t('monitor.query_remove_term', { term: label })}
                onClick={() => removeTerm(index)}
              >
                <span>{label}</span>
                <X aria-hidden size={12} />
              </button>
            );
          })}
          <input
            ref={inputRef}
            type="search"
            className="mc-query-input"
            maxLength={128}
            autoComplete="off"
            spellCheck={false}
            value={inputValue}
            aria-label={t('monitor.chain_search')}
            aria-controls={suggestionsId}
            aria-expanded={menuOpen}
            placeholder={terms.length ? t('monitor.query_placeholder_more') : t('monitor.query_placeholder')}
            onFocus={() => setMenuOpen(!inputValue)}
            onChange={(event) => {
              const next = event.target.value;
              setInputValue(next);
              setMenuOpen(false);
            }}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing || event.keyCode === 229) return;
              if (event.key === 'Enter') {
                event.preventDefault();
                commitDraft();
              } else if (event.key === 'Backspace' && !inputValue && terms.length > 0) {
                event.preventDefault();
                onTermsChange(terms.slice(0, -1));
              } else if (event.key === 'ArrowDown' && !inputValue) {
                event.preventDefault();
                setMenuOpen(true);
                requestAnimationFrame(() => {
                  menuRef.current?.querySelector<HTMLButtonElement>('button')?.focus();
                });
              }
            }}
          />
        </div>
        <span className="mc-query-suffix">
          {!hasActiveFilter && <kbd className="mc-query-kbd">/</kbd>}
          {hasActiveFilter && matchCount !== undefined && (
            <span className="mc-query-matches" aria-live="polite">
              {t('monitor.query_matches', { count: matchCount })}{hasMore ? '+' : ''}
            </span>
          )}
          {hasActiveFilter && (
            <button
              type="button"
              className="mc-query-clear"
              aria-label={t('monitor.query_clear')}
              title={t('monitor.query_clear')}
              onClick={handleClear}
            >
              <X aria-hidden size={14} />
            </button>
          )}
        </span>
      </div>

      {menuOpen && (
        <div
          ref={menuRef}
          id={suggestionsId}
          className="mc-suggestions"
          onMouseDown={(event) => {
            if ((event.target as HTMLElement).closest('button')) {
              event.preventDefault();
            }
          }}
        >
          <div className="mc-query-caption">
            <strong>{t('monitor.query_add_condition')}</strong>
            <span>{t('monitor.query_help')}</span>
          </div>
          <div>
            {MONITOR_SUGGEST_GROUPS.map((group) => (
              <div key={group.name} className="mc-suggest-row">
                <span>{group.name}</span>
                <div className="mc-choices">
                  {group.items.map((item) => {
                    if (group.kind === 'field') {
                      return (
                        <button
                          key={item}
                          type="button"
                          className="mc-query-choice"
                          onClick={() => handleSelectField(item)}
                        >
                          {item}:
                        </button>
                      );
                    }
                    if (group.kind === 'example') {
                      return (
                        <button
                          key={item}
                          type="button"
                          className="mc-query-choice mc-query-choice--example"
                          onClick={() => handleSelectExample(item)}
                        >
                          {item}
                        </button>
                      );
                    }
                    const condition = formatTermLabel({ field: group.name, value: item }).toLowerCase();
                    const active = terms.some(term => formatTermLabel(term).toLowerCase() === condition);
                    return (
                      <button
                        key={item}
                        type="button"
                        className="mc-query-choice"
                        aria-pressed={active}
                        onClick={() => handleToggleCondition(group.name, item)}
                      >
                        {item}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
});
