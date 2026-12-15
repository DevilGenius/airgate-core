import { memo, type RefObject } from 'react';
import { apikeysApi } from '../api/apikeys';
import { queryKeys } from '../queryKeys';
import type { APIKeyResp } from '../types';
import { formatAPIKeyHint } from '../utils/format';
import { RemoteSearchFilterComboBox } from './RemoteSearchFilterComboBox';

type APIKeySearchScope = 'admin' | 'user';

interface APIKeySearchFilterComboBoxProps {
  anchorRef?: RefObject<HTMLElement | null>;
  ariaLabel: string;
  emptyPrompt: string;
  loadingLabel?: string;
  noDataLabel: string;
  onSelectionChange: (value: string, label: string) => void;
  placeholder: string;
  scope?: APIKeySearchScope;
  selectedKey?: string | null;
  selectedLabel?: string;
}

function buildAdminAPIKeyQueryKey(keyword: string) {
  return queryKeys.apikeys('admin-remote-search', 'api_key', keyword);
}

function buildUserAPIKeyQueryKey(keyword: string) {
  return queryKeys.userKeys('remote-search', 'api_key', keyword);
}

function mapAPIKeyToOption(key: APIKeyResp) {
  const keyHint = formatAPIKeyHint(key.key_prefix);
  return {
    id: String(key.id),
    label: key.name || keyHint || `#${key.id}`,
    description: [
      `#${key.id}`,
      keyHint,
      key.user_email || (key.user_id ? `User #${key.user_id}` : ''),
    ].filter(Boolean).join(' · '),
    textValue: `${key.name || ''} ${keyHint || ''} ${key.id || ''}`,
  };
}

function queryAdminAPIKeys(keyword: string, signal: AbortSignal) {
  const params = { page: 1, page_size: 20, keyword, search_scope: 'api_key' as const };
  return apikeysApi.adminList(params, { signal }).then((data) => data.list ?? []);
}

function queryUserAPIKeys(keyword: string, signal: AbortSignal) {
  const params = { page: 1, page_size: 20, keyword, search_scope: 'api_key' as const };
  return apikeysApi.list(params, { signal }).then((data) => data.list ?? []);
}

export const APIKeySearchFilterComboBox = memo(function APIKeySearchFilterComboBox({
  scope = 'admin',
  ...props
}: APIKeySearchFilterComboBoxProps) {
  return (
    <RemoteSearchFilterComboBox
      {...props}
      buildQueryKey={scope === 'admin' ? buildAdminAPIKeyQueryKey : buildUserAPIKeyQueryKey}
      mapItemToOption={mapAPIKeyToOption}
      queryItems={scope === 'admin' ? queryAdminAPIKeys : queryUserAPIKeys}
    />
  );
});
