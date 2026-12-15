import { Calendar, DateField, DatePicker, Description, Label } from '@heroui/react';
import type { DateValue } from '@internationalized/date';
import { parseDate } from '@internationalized/date';
import { memo, useCallback, useMemo, type ReactNode } from 'react';
import { X } from 'lucide-react';

interface CommonDatePickerProps {
  allowClear?: boolean;
  className?: string;
  clearLabel?: string;
  description?: string;
  hideLabel?: boolean;
  isRequired?: boolean;
  label: string;
  maxValue?: string;
  minValue?: string;
  name?: string;
  onChange: (value: string) => void;
  prefix?: ReactNode;
  value?: string;
}

function cx(...classes: Array<string | false | null | undefined>) {
  return classes.filter(Boolean).join(' ');
}

function toDateValue(value?: string): DateValue | null {
  if (!value) return null;
  try {
    return parseDate(value);
  } catch {
    return null;
  }
}

export const CommonDatePicker = memo(function CommonDatePicker({
  allowClear = false,
  className = 'w-full',
  clearLabel = 'Clear',
  description,
  hideLabel,
  isRequired,
  label,
  maxValue,
  minValue,
  name,
  onChange,
  prefix,
  value,
}: CommonDatePickerProps) {
  const dateValue = useMemo(() => toDateValue(value), [value]);
  const parsedMinValue = useMemo(() => toDateValue(minValue) ?? undefined, [minValue]);
  const parsedMaxValue = useMemo(() => toDateValue(maxValue) ?? undefined, [maxValue]);
  const handleChange = useCallback(
    (nextValue: DateValue | null) => onChange(nextValue?.toString() ?? ''),
    [onChange],
  );
  const handleClear = useCallback(() => onChange(''), [onChange]);

  return (
    <DatePicker
      aria-label={hideLabel ? label : undefined}
      className={cx('ag-common-date-picker', className)}
      isRequired={isRequired}
      maxValue={parsedMaxValue}
      minValue={parsedMinValue}
      name={name}
      value={dateValue}
      onChange={handleChange}
    >
      <Label className={cx('ag-common-date-picker-label', hideLabel ? 'sr-only' : null)}>{label}</Label>
      <DateField.Group className="ag-common-date-picker-group" fullWidth>
        {prefix ? (
          <DateField.Prefix className="ag-common-date-picker-prefix">
            {prefix}
          </DateField.Prefix>
        ) : null}
        <DateField.Input className="ag-common-date-picker-input">
          {(segment) => <DateField.Segment segment={segment} />}
        </DateField.Input>
        <DateField.Suffix className="ag-common-date-picker-suffix">
          {allowClear && dateValue ? (
            <button
              aria-label={clearLabel}
              className="ag-common-date-picker-clear"
              type="button"
              onClick={handleClear}
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          ) : (
            <DatePicker.Trigger className="ag-common-date-picker-trigger">
              <DatePicker.TriggerIndicator />
            </DatePicker.Trigger>
          )}
        </DateField.Suffix>
      </DateField.Group>
      {description ? <Description>{description}</Description> : null}
      <DatePicker.Popover className="ag-common-date-picker-popover">
        <Calendar aria-label={label}>
          <Calendar.Header>
            <Calendar.YearPickerTrigger>
              <Calendar.YearPickerTriggerHeading />
              <Calendar.YearPickerTriggerIndicator />
            </Calendar.YearPickerTrigger>
            <Calendar.NavButton slot="previous" />
            <Calendar.NavButton slot="next" />
          </Calendar.Header>
          <Calendar.Grid>
            <Calendar.GridHeader>
              {(day) => <Calendar.HeaderCell>{day}</Calendar.HeaderCell>}
            </Calendar.GridHeader>
            <Calendar.GridBody>
              {(date) => <Calendar.Cell date={date} />}
            </Calendar.GridBody>
          </Calendar.Grid>
          <Calendar.YearPickerGrid>
            <Calendar.YearPickerGridBody>
              {({ year }) => <Calendar.YearPickerCell year={year} />}
            </Calendar.YearPickerGridBody>
          </Calendar.YearPickerGrid>
        </Calendar>
      </DatePicker.Popover>
    </DatePicker>
  );
});
