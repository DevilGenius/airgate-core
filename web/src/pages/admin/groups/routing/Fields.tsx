import { useEffect, useState, type ChangeEvent, type ReactNode } from 'react';
import type { RoutingPricing } from '../../../../shared/api/routing';
import { baseRate, canonicalKey, conditionalRateCount, priceDimensions, setBaseRate } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';

export function replaceAt<T>(rows: T[], index: number, next: T): T[] {
  return rows.map((row, i) => (i === index ? next : row));
}

export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className={styles.field}>
      <span>
        {label}
        {hint ? <small className={styles.hint}> {hint}</small> : null}
      </span>
      {children}
    </div>
  );
}

export function TextInput({ value, onChange, placeholder, disabled, mono }: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  mono?: boolean;
}) {
  return (
    <input
      type="text"
      className={mono ? styles.mono : undefined}
      value={value}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event: ChangeEvent<HTMLInputElement>) => onChange(event.target.value)}
    />
  );
}

/** Key inputs commit on blur so renaming cascades once, not on every keystroke. */
export function KeyField({ value, onCommit, placeholder, disabled, ariaLabel }: {
  value: string;
  onCommit: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel: string;
}) {
  const [draft, setDraft] = useState(value);
  useEffect(() => setDraft(value), [value]);
  return (
    <input
      type="text"
      aria-label={ariaLabel}
      className={styles.mono}
      value={draft}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event: ChangeEvent<HTMLInputElement>) => setDraft(event.target.value)}
      onBlur={() => {
        const next = canonicalKey(draft);
        if (!next) {
          setDraft(value);
          return;
        }
        if (next === value) {
          setDraft(value);
          return;
        }
        onCommit(next);
      }}
      onKeyDown={event => {
        if (event.key === 'Enter') event.currentTarget.blur();
      }}
    />
  );
}

export function NumberInput({ value, onChange, placeholder, disabled }: {
  value: number | undefined;
  onChange: (value: number | undefined) => void;
  placeholder?: string;
  disabled?: boolean;
}) {
  return (
    <input
      type="number"
      value={value ?? ''}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event: ChangeEvent<HTMLInputElement>) => {
        const raw = event.target.value;
        if (raw === '') {
          onChange(undefined);
          return;
        }
        const next = Number(raw);
        onChange(Number.isFinite(next) ? next : undefined);
      }}
    />
  );
}

export function Toggle({ checked, onChange, label, disabled }: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <label className={styles.inline}>
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(event: ChangeEvent<HTMLInputElement>) => onChange(event.target.checked)} />
      {label}
    </label>
  );
}

export interface SelectOption {
  value: string;
  label: string;
}

export function Select({ value, onChange, options, placeholder, disabled, ariaLabel, className }: {
  value: string;
  onChange: (value: string) => void;
  options: SelectOption[];
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
  className?: string;
}) {
  return (
    <select
      aria-label={ariaLabel}
      className={className}
      value={value}
      disabled={disabled}
      onChange={(event: ChangeEvent<HTMLSelectElement>) => onChange(event.target.value)}
    >
      {placeholder ? <option value="">{placeholder}</option> : null}
      {options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
  );
}

export function PriceFields({ pricing, onChange, disabled }: {
  pricing: RoutingPricing;
  onChange: (next: RoutingPricing) => void;
  disabled?: boolean;
}) {
  const per = baseRate(pricing, 'input')?.per ?? '1000000';
  const parsed = Number(per);
  const perLabel = Number.isFinite(parsed) && parsed > 0 ? parsed.toLocaleString('en-US') : per;
  const conditional = conditionalRateCount(pricing);
  return (
    <div className={styles.priceBlock}>
      <div className={styles.priceHead}>
        <strong>价格</strong>
        <span className={styles.hint}>{pricing.currency} / {perLabel} tokens · {pricing.meter_scheme} v{pricing.meter_scheme_version}</span>
      </div>
      <div className={styles.priceGrid}>
        {priceDimensions.map(dimension => (
          <label key={dimension.id} className={styles.priceCell}>
            <span>{dimension.label}</span>
            <input
              inputMode="decimal"
              value={baseRate(pricing, dimension.id)?.amount ?? ''}
              placeholder="0"
              disabled={disabled}
              onChange={(event: ChangeEvent<HTMLInputElement>) => onChange(setBaseRate(pricing, dimension.id, event.target.value))}
            />
          </label>
        ))}
      </div>
      <details className={styles.details}>
        <summary>
          计量契约
          {conditional > 0 ? ` · ${conditional} 条条件价` : ''}
          {pricing.tiering ? ' · 阶梯价' : ''}
        </summary>
        <div className={styles.grid3}>
          <Field label="货币">
            <TextInput value={pricing.currency} disabled={disabled} onChange={currency => onChange({ ...pricing, currency })} />
          </Field>
          <Field label="计量方案">
            <TextInput value={pricing.meter_scheme} disabled={disabled} onChange={meter_scheme => onChange({ ...pricing, meter_scheme })} />
          </Field>
          <Field label="版本">
            <NumberInput value={pricing.meter_scheme_version} disabled={disabled} onChange={version => onChange({ ...pricing, meter_scheme_version: version ?? 1 })} />
          </Field>
        </div>
        <p className={styles.hint}>这里只改四条基础价；带 service_tier 的条件价和长上下文阶梯价会在保存时原样保留，需要时到“高级 JSON”里维护。</p>
      </details>
    </div>
  );
}
