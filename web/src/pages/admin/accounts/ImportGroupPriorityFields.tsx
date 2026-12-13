import { Input } from '@heroui/react';
import { useTranslation } from 'react-i18next';
import { validPool } from '../../../shared/utils/credentialPool';
import { ACCOUNT_PRIORITY_MAX, ACCOUNT_PRIORITY_MIN } from './accountDefaults';
import type { ImportGroupPriority } from './importConfigDsl';
import styles from './ImportConfigModal.module.css';

export function ImportGroupPriorityFields({ id, name, pool, onPoolChange, priority, onChange }: {
  id: number;
  name: string;
  pool: string;
  onPoolChange: (pool: string) => void;
  priority?: ImportGroupPriority;
  onChange: (next?: ImportGroupPriority) => void;
}) {
  const { t } = useTranslation();
  const mode = priority?.mode ?? 'default';
  const modes = [
    ['default', t('accounts.import_priority_default')],
    ['fixed', t('accounts.import_priority_fixed')],
    ['sequence', t('accounts.priority_sequence')],
  ] as const;
  const numberField = (label: string, value: number | undefined, update: (n: number) => void, placeholder?: number) => (
    <label className={styles.labeledControl}>
      <span className="text-xs text-text-secondary">{label}</span>
      <Input type="number" step={1} aria-label={label} className="w-full"
        placeholder={placeholder?.toString()} value={Number.isFinite(value) ? value : ''}
        onChange={(event) => update(event.target.valueAsNumber)} />
    </label>
  );
  return (
    <fieldset className={styles.priority} aria-label={`${name} #${id}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="truncate text-sm font-medium">{name} <span className="text-xs text-text-tertiary">#{id}</span></span>
        <label className="flex min-w-0 items-center gap-2 text-xs text-text-secondary">
          <span className="shrink-0">{t('accounts.group_pool')}</span>
          <Input className="w-36" aria-label={t('accounts.group_pool')} title={t('accounts.group_pool_hint')}
            placeholder="default" value={pool} onChange={(event) => onPoolChange(event.target.value)}
            aria-invalid={!!pool && !validPool(pool)} />
        </label>
        <div className="flex flex-wrap gap-3 text-xs">
          {modes.map(([key, label]) => (
            <label className="flex cursor-pointer items-center gap-1" key={key}>
              <input type="radio" className="accent-accent" name={`priority-${id}`} checked={mode === key}
                onChange={() => {
                  if (key === 'default') onChange();
                  else if (key === 'fixed') onChange({ group_id: id, mode: key, value: 1000 });
                  else onChange({ group_id: id, mode: key, initial: 1000, step: -1, group_size: 5 });
                }} />
              {label}
            </label>
          ))}
        </div>
      </div>
      {pool && !validPool(pool) && <p className="text-xs text-danger">{t('accounts.group_pool_hint')}</p>}
      {priority?.mode === 'fixed' && (
        <div className="flex flex-wrap items-end gap-2">
          {numberField(t('accounts.priority'), priority.value, (value) => onChange({ ...priority, value }))}
          <p className="pb-2 text-xs text-text-tertiary">{t('accounts.group_priority_hint')}</p>
        </div>
      )}
      {priority?.mode === 'sequence' && <>
        <div className={styles.sequence}>
          {numberField(t('accounts.priority_sequence_initial'), priority.initial, (initial) => onChange({ ...priority, initial }))}
          {numberField(t('accounts.priority_sequence_step'), priority.step, (step) => onChange({ ...priority, step }))}
          {numberField(t('accounts.priority_sequence_group_size'), priority.group_size, (group_size) => onChange({ ...priority, group_size }))}
          {numberField(t('accounts.import_priority_min'), priority.min, (min) => onChange({ ...priority, min: Number.isNaN(min) ? undefined : min }), ACCOUNT_PRIORITY_MIN)}
          {numberField(t('accounts.import_priority_max'), priority.max, (max) => onChange({ ...priority, max: Number.isNaN(max) ? undefined : max }), ACCOUNT_PRIORITY_MAX)}
        </div>
        <p className="text-xs text-text-tertiary">{t('accounts.import_priority_sequence_hint')}</p>
      </>}
    </fieldset>
  );
}
