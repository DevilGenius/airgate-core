import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN } from './accountDefaults';
import styles from './AccountPriorityCell.module.css';

export function AccountPriorityCell({ name, priority, defaultPriority, weight, unavailable, onSave }: {
  name: string;
  priority: number | null;
  defaultPriority?: number;
  weight: number;
  unavailable?: string;
  onSave: (priority: number | null) => Promise<boolean>;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<{ input: string; badInput?: boolean } | null>(null);
  const [saving, setSaving] = useState(false);
  const editor = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  const inFlight = useRef(false);
  const editing = draft !== null;
  const isOverride = defaultPriority !== undefined;
  const value = draft?.input === '' ? null : Number(draft?.input);
  const valid = editing && !draft.badInput && (value === null ? isOverride
    : Number.isInteger(value) && value >= ACCOUNT_PRIORITY_MIN && value <= ACCOUNT_PRIORITY_MAX);
  const label = t(isOverride ? 'accounts.edit_group_priority' : 'accounts.edit_default_priority', { name });
  const hint = t(isOverride ? 'accounts.group_priority_hint' : 'accounts.priority_hint');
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

  const weightLabel = t('accounts.scheduling_weight_value', { weight });
  const inherited = priority === null && unavailable === undefined ? t('accounts.priority_inherited') : null;
  const weightLine = (
    <span className={styles.weight} title={inherited ? `${weightLabel} · ${inherited}` : weightLabel}>
      {weightLabel}{inherited && <span className={styles.inherited}>{inherited}</span>}
    </span>
  );

  return (
    <div className={styles.cell}>
      {unavailable !== undefined ? (
        <div className={styles.content}>
          <span className={styles.unavailable} title={unavailable} aria-label={unavailable}>—</span>
          {weightLine}
        </div>
      ) : editing ? (
        <div className={styles.content}>
          <input ref={editor} className={styles.input} type="number" step={1} enterKeyHint="done"
            min={ACCOUNT_PRIORITY_MIN} max={ACCOUNT_PRIORITY_MAX} value={draft.input} readOnly={saving}
            aria-label={label} aria-invalid={!valid} aria-busy={saving} aria-description={editHint} title={`${hint} ${editHint}`}
            placeholder={isOverride ? String(defaultPriority) : undefined}
            onChange={({ currentTarget }) => setDraft({ input: currentTarget.value, badInput: currentTarget.validity.badInput })}
            onBlur={() => void commit(false)}
            onKeyDown={(event) => {
              if (event.key !== 'Enter' && event.key !== 'Escape') return;
              event.preventDefault();
              event.stopPropagation();
              if (event.key === 'Enter') void commit(true);
              else if (!inFlight.current) closeEditor(true);
            }} />
          {weightLine}
        </div>
      ) : (
        <button type="button" ref={trigger} className={`${styles.content} ${styles.trigger}`}
          aria-label={label} title={isOverride ? hint : t('accounts.default_priority_scope')}
          onClick={() => setDraft({ input: String(priority ?? '') })}>
          <span className={styles.number}>{priority ?? defaultPriority}</span>
          {weightLine}
        </button>
      )}
    </div>
  );
}
