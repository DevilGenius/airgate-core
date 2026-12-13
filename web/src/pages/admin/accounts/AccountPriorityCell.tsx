import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN } from './accountDefaults';
import styles from './AccountPriorityCell.module.css';

export function AccountPriorityCell({ name, priority, onSave }: {
  name: string;
  priority: number;
  onSave: (priority: number) => Promise<boolean>;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<{ input: string; badInput?: boolean } | null>(null);
  const [saving, setSaving] = useState(false);
  const editor = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  const inFlight = useRef(false);
  const editing = draft !== null;
  const value = Number(draft?.input);
  const valid = editing && !draft.badInput && draft.input !== '' && Number.isInteger(value) && value >= ACCOUNT_PRIORITY_MIN && value <= ACCOUNT_PRIORITY_MAX;
  const label = t('accounts.edit_group_priority', { name });
  const hint = t('accounts.group_priority_hint');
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
    if (!valid || value === priority) {
      closeEditor(fromKeyboard);
      return;
    }
    inFlight.current = true;
    setSaving(true);
    try {
      if (await onSave(value)) closeEditor(fromKeyboard && editor.current === document.activeElement);
    } finally {
      inFlight.current = false;
      setSaving(false);
    }
  }

  return (
    <div className={styles.cell}>
      {editing ? (
        <div className={styles.content}>
          <input ref={editor} className={styles.input} type="number" step={1} enterKeyHint="done"
            min={ACCOUNT_PRIORITY_MIN} max={ACCOUNT_PRIORITY_MAX} value={draft.input} readOnly={saving}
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
          aria-label={label} title={hint}
          onClick={() => setDraft({ input: String(priority ?? '') })}>
          <span className={styles.number}>{priority}</span>
        </button>
      )}
    </div>
  );
}
