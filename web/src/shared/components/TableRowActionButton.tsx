import type { ReactNode } from 'react';

export type TableRowActionTone = 'danger' | 'default' | 'info' | 'muted' | 'primary' | 'success' | 'warning';

export function TableRowActionButton({
  ariaBusy = false,
  ariaLabel,
  children,
  isDisabled = false,
  onClick,
  size = 'square',
  title,
  tone = 'default',
}: {
  ariaBusy?: boolean;
  ariaLabel: string;
  children: ReactNode;
  isDisabled?: boolean;
  onClick: () => void;
  size?: 'square' | 'text';
  title?: string;
  tone?: TableRowActionTone;
}) {
  return (
    <button
      type="button"
      aria-busy={ariaBusy || undefined}
      aria-label={ariaLabel}
      className={size === 'text'
        ? 'ag-table-row-native-action ag-table-row-native-action--text'
        : 'ag-table-row-native-action'}
      data-tone={tone}
      disabled={isDisabled}
      title={title ?? ariaLabel}
      onClick={(event) => {
        event.stopPropagation();
        if (isDisabled) return;
        onClick();
      }}
    >
      {children}
    </button>
  );
}
