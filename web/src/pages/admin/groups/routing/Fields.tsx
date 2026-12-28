import { createContext, useContext, useId, useState, type ReactNode } from 'react';
import { Accordion, Checkbox, ComboBox, Input, Label, ListBox, Select as HeroSelect } from '@heroui/react';
import type { RoutingPricing } from '../../../../shared/api/routing';
import { DropdownIndicator } from '../../../../shared/components/DropdownIndicator';
import { baseRate, canonicalKey, conditionalRateCount, defaultPricing, efforts, imageDimension, imageMeter, imagePricing, priceDimensions, setBaseRate, tokenPricingForKey } from '../routingEditor';
import { useRoutingConfirmation } from './Confirmation';
import { isImagePrice } from './imageRouting';
import styles from '../RoutingConfigModal.module.css';

export function replaceAt<T>(rows: T[], index: number, next: T): T[] {
  return rows.map((row, i) => (i === index ? next : row));
}

const FieldLabelContext = createContext<string | undefined>(undefined);

export function Field({ label, hint, className, children }: { label: string; hint?: string; className?: string; children: ReactNode }) {
  const labelId = useId();
  return (
    <div className={className ? `${styles.field} ${className}` : styles.field}>
      <span className={styles.fieldLabel}>
        <span id={labelId}>{label}</span>
        {hint ? <small className={styles.hint}>{hint}</small> : null}
      </span>
      <FieldLabelContext.Provider value={labelId}>{children}</FieldLabelContext.Provider>
    </div>
  );
}

export function TextInput({ value, onChange, placeholder, disabled, inputMode, className, ariaLabel }: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  inputMode?: 'decimal' | 'numeric';
  className?: string;
  ariaLabel?: string;
}) {
  const labelId = useContext(FieldLabelContext);
  const inputClass = [styles.controlInput, inputMode && styles.numericInput, className].filter(Boolean).join(' ');
  return (
    <Input
      fullWidth
      className={inputClass}
      aria-label={ariaLabel}
      aria-labelledby={labelId}
      inputMode={inputMode}
      value={value}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

/** Key inputs commit on blur so renaming cascades once, not on every keystroke. */
export function KeyField({ value, onCommit, placeholder, disabled, ariaLabel, taken = [] }: {
  value: string;
  onCommit: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel: string;
  taken?: string[];
}) {
  const [prevValue, setPrevValue] = useState(value);
  const [draft, setDraft] = useState(value);
  const [error, setError] = useState('');
  if (prevValue !== value) {
    setPrevValue(value);
    setDraft(value);
    setError('');
  }
  return (
    <>
      <Input
        fullWidth
        aria-label={ariaLabel}
        className={`${styles.controlInput} ${styles.mono}`}
        value={draft}
        placeholder={placeholder}
        disabled={disabled}
        aria-invalid={!!error}
        onChange={(event) => { setDraft(event.target.value); setError(''); }}
        onBlur={() => {
          const next = canonicalKey(draft);
          if (!next || next !== value && taken.includes(next)) {
            setDraft(value);
            setError(next ? '标识已存在，未修改。' : '标识不能为空，未修改。');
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
      {error && <small role="alert" className={styles.error}>{error}</small>}
    </>
  );
}

export function TagsInput({ value, onChange, disabled }: {
  value: string[] | undefined;
  onChange: (value: string[]) => void;
  disabled?: boolean;
}) {
  const labelId = useContext(FieldLabelContext);
  const committed = value?.join(', ') ?? '';
  const [prevCommitted, setPrevCommitted] = useState(committed);
  const [text, setText] = useState(committed);
  if (prevCommitted !== committed) {
    setPrevCommitted(committed);
    setText(committed);
  }
  return (
    <Input fullWidth className={styles.controlInput} aria-labelledby={labelId} value={text} disabled={disabled} placeholder="例如 tools, vision"
      onChange={(event) => setText(event.target.value)}
      onBlur={() => {
        const tags = [...new Set(text.toLowerCase().split(/[,，\s]+/).filter(Boolean))];
        const normalized = tags.join(', ');
        setText(normalized);
        if (normalized !== committed) onChange(tags);
      }} />
  );
}

export function EffortInput({ value, onChange, emptyLabel, disabled }: {
  value?: string;
  onChange: (value: string) => void;
  emptyLabel: string;
  disabled?: boolean;
}) {
  return <Select value={value ?? ''} onChange={onChange} disabled={disabled}
    options={efforts.map((effort) => ({ value: effort, label: effort || emptyLabel }))} />;
}

export function NumberInput({ value, onChange, placeholder, disabled, className }: {
  value: number | undefined;
  onChange: (value: number | undefined) => void;
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}) {
  const labelId = useContext(FieldLabelContext);
  const inputClass = [styles.controlInput, styles.numericInput, className].filter(Boolean).join(' ');
  return (
    <Input
      fullWidth
      className={inputClass}
      aria-labelledby={labelId}
      type="number"
      value={value ?? ''}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(event) => {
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

export function Toggle({ checked, onChange, label, disabled, className }: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <Checkbox className={className} isSelected={checked} isDisabled={disabled} onChange={onChange}>
      <Checkbox.Content>
        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
        <Label>{label}</Label>
      </Checkbox.Content>
    </Checkbox>
  );
}

export interface SelectOption {
  value: string;
  label: string;
  labelContent?: ReactNode;
}

export function Select({ value, onChange, options, placeholder, disabled, ariaLabel, className }: {
  value: string;
  onChange: (value: string) => void;
  options: readonly SelectOption[];
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
  className?: string;
}) {
  const labelId = useContext(FieldLabelContext);
  const current = options.find((option) => option.value === value);
  const selected = current ? `value:${value}` : null;
  return (
    <HeroSelect
      fullWidth
      className={className ? `${styles.dropdownField} ${className}` : styles.dropdownField}
      aria-label={ariaLabel}
      aria-labelledby={labelId}
      placeholder={placeholder}
      value={selected}
      isDisabled={disabled || !options.length}
      onChange={(key) => {
        if (key != null) onChange(String(key).slice('value:'.length));
      }}
    >
      <HeroSelect.Trigger className={styles.selectTrigger}>
        <HeroSelect.Value className={styles.selectValue}>
          {({ isPlaceholder, selectedText }) => {
            const text = isPlaceholder ? placeholder ?? '请选择' : selectedText;
            return <span className={styles.selectText} title={text}>{current?.labelContent ?? text}</span>;
          }}
        </HeroSelect.Value>
        <HeroSelect.Indicator><DropdownIndicator /></HeroSelect.Indicator>
      </HeroSelect.Trigger>
      <HeroSelect.Popover className={styles.dropdownPopover} placement="bottom start" offset={4} containerPadding={6}>
        <ListBox className={styles.dropdownList}>
          {options.map((option) => (
            <ListBox.Item key={option.value} id={`value:${option.value}`} textValue={option.label} className={styles.dropdownOption}>
              <span>{option.labelContent ?? option.label}</span><ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </HeroSelect.Popover>
    </HeroSelect>
  );
}

export function SuggestedInput({ value, onChange, options, disabled, placeholder }: {
  value: string;
  onChange: (value: string) => void;
  options: SelectOption[];
  disabled?: boolean;
  placeholder?: string;
}) {
  const labelId = useContext(FieldLabelContext);
  return (
    <ComboBox fullWidth allowsCustomValue className={styles.dropdownField} menuTrigger="manual" aria-labelledby={labelId} isDisabled={disabled}
      inputValue={value} items={options} selectedKey={options.some((option) => option.value === value) ? value : null}
      onInputChange={onChange} onSelectionChange={(key) => { if (key != null && key !== value) onChange(String(key)); }}>
      <ComboBox.InputGroup>
        <Input className={`${styles.controlInput} ${styles.dropdownInput}`} autoComplete="off" placeholder={placeholder} />
        <ComboBox.Trigger aria-label="查看建议"><DropdownIndicator slot="combo-box-trigger-default-icon" /></ComboBox.Trigger>
      </ComboBox.InputGroup>
      <ComboBox.Popover className={styles.dropdownPopover} placement="bottom start" offset={4}>
        <ListBox className={styles.dropdownList}>
          {(option: SelectOption) => (
            <ListBox.Item id={option.value} textValue={option.value} className={styles.dropdownOption}>
              <span>{option.label}</span><ListBox.ItemIndicator />
            </ListBox.Item>
          )}
        </ListBox>
      </ComboBox.Popover>
    </ComboBox>
  );
}

export function Collapsible({ title, children, collapsed = false }: { title: string; children: ReactNode; collapsed?: boolean }) {
  const id = useId();
  return (
    <Accordion hideSeparator defaultExpandedKeys={collapsed ? [] : [id]}>
      <Accordion.Item id={id} className={styles.details}>
        <Accordion.Heading>
          <Accordion.Trigger className={styles.detailsTrigger}>{title}<Accordion.Indicator /></Accordion.Trigger>
        </Accordion.Heading>
        <Accordion.Panel><Accordion.Body className={styles.detailsBody}>{children}</Accordion.Body></Accordion.Panel>
      </Accordion.Item>
    </Accordion>
  );
}

const meterSchemes = [
  { value: 'openai.api.tokens', label: 'OpenAI API', dimension: 'tokens' },
  { value: 'claude.messages.tokens', label: 'Claude Messages', dimension: 'tokens' },
  { value: 'google.gemini.tokens', label: 'Google Gemini', dimension: 'tokens' },
  { value: imageMeter, label: 'OpenAI Images', dimension: imageDimension },
  { value: 'kiro.generation.requests', label: 'Kiro 生成请求', dimension: 'generation_requests' },
  { value: 'kiro.search.requests', label: 'Kiro 搜索请求', dimension: 'search_requests' },
];

export function PriceFields({ modelKey, pricing, onChange, disabled, label = '售价' }: {
  modelKey: string;
  pricing: RoutingPricing;
  onChange: (next: RoutingPricing) => void;
  disabled?: boolean;
  label?: string;
}) {
  const confirm = useRoutingConfirmation();
  const image = isImagePrice(pricing);
  const conditional = conditionalRateCount(pricing);
  const automatic = (pricing.meter_scheme ?? 'auto') === 'auto';
  const tokenRates = pricing.rates.every((rate) => priceDimensions.some(({ id }) => id === rate.dimension));
  const meterOptions = meterSchemes.filter(({ dimension }) => dimension === 'tokens'
    ? tokenRates : !tokenRates && pricing.rates.every(rate => rate.dimension === dimension));
  const dimensions = image ? [{ id: imageDimension, label: '输出图片单价' }]
    : tokenRates ? priceDimensions : [...new Set(pricing.rates.map((rate) => rate.dimension))].map((id) => ({ id, label: id }));

  function switchToTokens() {
    if (tokenRates) return;
    const apply = () => onChange(tokenPricingForKey(modelKey) ?? defaultPricing(''));
    if (image) return apply();
    confirm({
      title: '切换为按 Token 计费？',
      message: `将替换当前${label}的计量方案、单价、条件价和阶梯价。原价格不会换算，请重新填写美元单价。`,
      confirmLabel: '切换计价方式', onConfirm: apply,
    });
  }
  return (
    <div className={styles.priceBlock}>
      <div className={styles.priceHead}>
        <div className={styles.row}>
          <strong>{label}</strong>
          <span className={styles.hint}>{pricing.currency} · {automatic ? '自动计量' : `${pricing.meter_scheme} v${pricing.meter_scheme_version}`}</span>
        </div>
        <div role="group" aria-label={`${label}计价方式`} className={styles.modeSwitch}>
          <button type="button" disabled={disabled} aria-pressed={tokenRates} onClick={switchToTokens}>按 Token 计费</button>
          <button type="button" disabled={disabled} aria-pressed={image} onClick={() => { if (!image) onChange(imagePricing()); }}>按图片计费</button>
        </div>
      </div>
      <div className={styles.priceGrid}>
        {dimensions.map(dimension => {
          const rate = baseRate(pricing, dimension.id);
          const conditionalOnly = !rate && pricing.rates.some((row) => row.dimension === dimension.id && row.when);
          const per = rate?.per ?? (image ? '1' : '1000000');
          const unit = image ? `${pricing.currency} / ${per === '1' ? '' : per}张` : tokenRates ? `/ ${per === '1000000' ? '百万' : per} tokens` : `/ ${per}`;
          return (
            <Field key={dimension.id} label={dimension.label} hint={conditionalOnly ? '按条件计价' : unit}>
              <TextInput inputMode="decimal" value={rate?.amount ?? ''} placeholder={conditionalOnly ? '条件价' : image ? '免费请填 0' : '0'} disabled={disabled || conditionalOnly}
                onChange={(amount) => onChange(setBaseRate(pricing, dimension.id, amount))} />
            </Field>
          );
        })}
        {image && <p className={styles.imagePriceHint}>按实际返回的图片数量计费。请使用 OpenAI API Key 线路，出站协议选择 Images。</p>}
      </div>
      <Collapsible title={`高级计价设置${conditional > 0 ? ` · ${conditional} 条条件价` : ''}${pricing.tiering ? ' · 阶梯价' : ''}`}>
        <div className={styles.priceMetaGrid}>
          <Field label="货币">
            <TextInput value={pricing.currency} disabled={disabled} onChange={currency => onChange({ ...pricing, currency })} />
          </Field>
          <Field label="计量方案">
            <Select value={pricing.meter_scheme ?? 'auto'} disabled={disabled || image}
              placeholder={pricing.meter_scheme}
              options={[{ value: 'auto', label: '自动' }, ...meterOptions]}
              onChange={meter_scheme => onChange({ ...pricing, meter_scheme, meter_scheme_version: 1 })} />
          </Field>
        </div>
        <p className={styles.hint}>{automatic ? '售价按入站协议自动计量，成本按上游平台和执行协议自动计量。' : '手动绑定优先于自动计量。'} 条件价、阶梯价在 DSL 中维护。</p>
      </Collapsible>
    </div>
  );
}
