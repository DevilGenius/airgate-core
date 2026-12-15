import { memo, useCallback, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { APIKeySearchFilterComboBox } from './APIKeySearchFilterComboBox';
import { SearchFilterInput } from './SearchFilterInput';
import { ToolbarMenu, ToolbarMenuItem } from './ToolbarMenu';
import { UserSearchFilterComboBox } from './UserSearchFilterComboBox';

export type UsageSearchField = 'model' | 'account' | 'user' | 'api_key';

interface UsageSearchFilterProps {
  activeField: UsageSearchField;
  accountValue?: string;
  apiKeyScope?: 'admin' | 'user';
  fields: readonly UsageSearchField[];
  modelValue?: string;
  onAccountChange?: (account: string) => void;
  onAPIKeyChange?: (id: string, label: string) => void;
  onFieldChange: (field: UsageSearchField) => void;
  onModelChange: (model: string) => void;
  onUserChange?: (id: string, label: string) => void;
  selectedAPIKey?: string | null;
  selectedAPIKeyLabel?: string;
  selectedUserKey?: string | null;
  selectedUserLabel?: string;
}

const NOOP_STR = () => {};
const NOOP_PAIR = () => {};

export const UsageSearchFilter = memo(function UsageSearchFilter({
  activeField,
  accountValue = '',
  apiKeyScope = 'admin',
  fields,
  modelValue = '',
  onAccountChange = NOOP_STR,
  onAPIKeyChange = NOOP_PAIR,
  onFieldChange,
  onModelChange,
  onUserChange = NOOP_PAIR,
  selectedAPIKey = null,
  selectedAPIKeyLabel = '',
  selectedUserKey = null,
  selectedUserLabel = '',
}: UsageSearchFilterProps) {
  const { t } = useTranslation();
  const boxRef = useRef<HTMLDivElement | null>(null);

  const fieldLabel = useCallback((field: UsageSearchField) => {
    switch (field) {
      case 'model':
        return t('usage.model', '模型');
      case 'account':
        return t('usage.upstream_credential', '凭证');
      case 'user':
        return t('usage.search_user', '用户');
      case 'api_key':
        return t('usage.search_api_key_short', 'Key');
    }
  }, [t]);

  const showSelector = fields.length > 1;

  return (
    <div ref={boxRef} className={`ag-usage-search-box${showSelector ? '' : ' ag-usage-search-box--single'}`}>
      <div className="ag-usage-search-input-slot">
        {activeField === 'model' ? (
          <SearchFilterInput
            key="model"
            ariaLabel={t('usage.model', 'Model')}
            placeholder={t('usage.model_placeholder', '模型名称')}
            value={modelValue}
            onSearchChange={onModelChange}
          />
        ) : activeField === 'account' ? (
          <SearchFilterInput
            key="account"
            ariaLabel={t('usage.upstream_credential', '凭证')}
            placeholder={t('usage.search_credential_placeholder', '搜索凭证名称或邮箱')}
            value={accountValue}
            onSearchChange={onAccountChange}
          />
        ) : activeField === 'user' ? (
          <UserSearchFilterComboBox
            key="user"
            anchorRef={boxRef}
            ariaLabel={t('usage.search_user', '用户')}
            emptyPrompt={t('usage.search_user_placeholder', '输入用户名或邮箱搜索')}
            loadingLabel={t('common.loading')}
            noDataLabel={t('common.no_data')}
            placeholder={t('usage.search_user_placeholder', '输入用户名或邮箱搜索')}
            selectedKey={selectedUserKey}
            selectedLabel={selectedUserLabel}
            onSelectionChange={onUserChange}
          />
        ) : (
          <APIKeySearchFilterComboBox
            key="api_key"
            anchorRef={boxRef}
            ariaLabel={t('usage.search_api_key', 'API-Key')}
            emptyPrompt={t('usage.search_api_key_placeholder', '输入 API Key 名称、前缀或 ID 搜索')}
            loadingLabel={t('common.loading')}
            noDataLabel={t('common.no_data')}
            placeholder={t('usage.search_api_key_placeholder', '输入 API Key 名称、前缀或 ID 搜索')}
            scope={apiKeyScope}
            selectedKey={selectedAPIKey}
            selectedLabel={selectedAPIKeyLabel}
            onSelectionChange={onAPIKeyChange}
          />
        )}
      </div>

      {showSelector ? (
        <ToolbarMenu
          anchorRef={boxRef}
          ariaLabel={t('usage.search_field', '搜索项')}
          className="ag-usage-search-field-trigger"
          label={fieldLabel(activeField)}
          popoverAlign="start"
          rootClassName="ag-usage-search-field-menu"
        >
          {(close) => (
            <>
              {fields.map((field) => (
                <ToolbarMenuItem
                  key={field}
                  isSelected={field === activeField}
                  role="menuitemradio"
                  onSelect={() => {
                    if (field !== activeField) onFieldChange(field);
                    close();
                  }}
                >
                  {fieldLabel(field)}
                </ToolbarMenuItem>
              ))}
            </>
          )}
        </ToolbarMenu>
      ) : null}
    </div>
  );
});
