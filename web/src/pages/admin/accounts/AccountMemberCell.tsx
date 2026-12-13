import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN } from './accountDefaults';
import { validPool } from '../../../shared/utils/credentialPool';
import styles from './AccountMemberCell.module.css';

export function AccountMemberCell({ name, field, current, onSave }: {
  name: string;
  field: 'priority' | 'pool';
  current: string | number;
  onSave: (patch: { pool: string } | { priority: number }) => Promise<boolean>;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<{ input: string; badInput?: boolean } | null>(null);
  const [saving, setSaving] = useState(false);
  const editor = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  const inFlight = useRef(false);
  const editing = draft !== null;
  const isPool = field === 'pool';
  const text = draft?.input.trim() ?? '';
  const value = Number(text);
  const valid = isPool ? validPool(text) : editing && !draft.badInput && text !== '' && Number.isInteger(value) && value >= ACCOUNT_PRIORITY_MIN && value <= ACCOUNT_PRIORITY_MAX;
  const label = t(isPool ? 'accounts.edit_group_pool' : 'accounts.edit_group_priority', { name });
  const hint = t(isPool ? 'accounts.group_pool_hint' : 'accounts.group_priority_hint');
  const editHint = t('accounts.priority_inline_hint');

  useEffect(() => {
    if (editing) editor.current?.focus({ preventScroll: true });
    else if (restoreFocus.current) {
      trigger.current?.focus({ preventScroll: true });
      restoreFocus.current = false;
    }
  }, [editing]);

  function closeEditor(restore: boolean) {
    restoreFocus.current = restore;
    setDraft(null);
  }

  async function commit(fromKeyboard: boolean) {
    if (inFlight.current || (fromKeyboard && !valid)) return;
    if (!valid || (isPool ? text : value) === current) {
      closeEditor(fromKeyboard);
      return;
    }
    inFlight.current = true;
    setSaving(true);
    try {
      if (await onSave(isPool ? { pool: text } : { priority: value })) closeEditor(fromKeyboard && editor.current === document.activeElement);
    } finally {
      inFlight.current = false;
      setSaving(false);
    }
  }

  return (
    <div className={styles.cell}>
      {editing ? (
        <div className={styles.content}>
          <input ref={editor} className={styles.input} enterKeyHint="done"
            {...(isPool ? { type: 'text', spellCheck: false, autoComplete: 'off' }
              : { type: 'number', step: 1, min: ACCOUNT_PRIORITY_MIN, max: ACCOUNT_PRIORITY_MAX })}
            value={draft.input} readOnly={saving}
            aria-label={label} aria-invalid={!valid} aria-busy={saving} aria-description={editHint} title={`${hint} ${editHint}`}
            onChange={({ currentTarget }) => setDraft({ input: currentTarget.value, badInput: currentTarget.validity.badInput })}
            onBlur={() => void commit(false)}
            onKeyDown={(event) => {
              if (event.key !== 'Enter' && event.key !== 'Escape') return;
              event.preventDefault();
              event.stopPropagation();
              if (event.key === 'Enter') void commit(true);
              else if (!inFlight.current) closeEditor(true);
            }} />
        </div>
      ) : (
        <button type="button" ref={trigger} className={`${styles.content} ${styles.trigger}`}
          aria-label={label} title={isPool ? `${current} · ${hint}` : hint}
          onClick={() => setDraft({ input: String(current) })}>
          <span className={styles.value}>{current}</span>
        </button>
      )}
    </div>
  );
}
