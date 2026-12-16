import { memo, useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { SimpleSelect } from '../../../shared/components/SimpleSelect';
import type { AccountFilters } from './accountFilters';

export const AccountGroupFilter = memo(function AccountGroupFilter({
  options,
  group,
  onChange,
  onOpenChange,
}: {
  options: { key: string; label: string }[];
  group: AccountFilters['group'];
  onChange: (group: AccountFilters['group']) => void;
  onOpenChange?: (isOpen: boolean) => void;
}) {
  const { t } = useTranslation();
  const selected = String(group ?? 'all');

  const handleSelectionChange = useCallback((key: string) => {
    const next: AccountFilters['group'] = key === 'all'
      ? null
      : key === 'ungrouped'
        ? 'ungrouped'
        : Number(key);
    if (next !== group) onChange(next);
  }, [group, onChange]);

  return (
    <SimpleSelect
      ariaLabel={t('accounts.group')}
      fullWidth
      items={options}
      selectedKey={selected}
      onOpenChange={onOpenChange}
      onSelectionChange={handleSelectionChange}
    />
  );
});
