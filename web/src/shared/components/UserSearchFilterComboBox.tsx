import { memo, type RefObject } from 'react';
import { usersApi } from '../api/users';
import { queryKeys } from '../queryKeys';
import type { UserResp } from '../types';
import { RemoteSearchFilterComboBox } from './RemoteSearchFilterComboBox';

interface UserSearchFilterComboBoxProps {
  anchorRef?: RefObject<HTMLElement | null>;
  ariaLabel: string;
  emptyPrompt: string;
  loadingLabel?: string;
  noDataLabel: string;
  onSelectionChange: (value: string, label: string) => void;
  placeholder: string;
  selectedKey?: string | null;
  selectedLabel?: string;
}

function buildUserQueryKey(keyword: string) {
  return queryKeys.users('remote-search', keyword);
}

function mapUserToOption(user: UserResp) {
  return {
    id: String(user.id),
    label: user.username || user.email,
    description: user.username ? user.email : undefined,
    textValue: `${user.username || ''} ${user.email}`,
  };
}

function queryUserItems(keyword: string, signal: AbortSignal) {
  return usersApi.list({ page: 1, page_size: 20, keyword }, { signal }).then((data) => data.list ?? []);
}

export const UserSearchFilterComboBox = memo(function UserSearchFilterComboBox(props: UserSearchFilterComboBoxProps) {
  return (
    <RemoteSearchFilterComboBox
      {...props}
      buildQueryKey={buildUserQueryKey}
      mapItemToOption={mapUserToOption}
      queryItems={queryUserItems}
    />
  );
});
