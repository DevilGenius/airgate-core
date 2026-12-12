import { Checkbox } from '@heroui/react';
import { GitBranch } from 'lucide-react';
import type { RoutingBinding, RoutingBindingChange, RoutingDraftSummary } from '../../../../shared/api/routing';
import type { GroupOption } from './types';
import styles from '../RoutingConfigModal.module.css';

export function GroupsPanel({ bundleID, groups, bindings, bundles, platformName, disabled, onBind }: {
  bundleID: number;
  groups: GroupOption[];
  bindings: RoutingBinding[];
  bundles: RoutingDraftSummary[];
  platformName: (platform: string) => string;
  disabled?: boolean;
  onBind: (changes: RoutingBindingChange[]) => void;
}) {
  const assigned = new Map(bindings.map(({ group_id, bundle_id }) => [group_id, bundle_id]));
  const validation = bundles.find(({ id }) => id === bundleID)?.validation_status;
  const canBind = validation !== 'failed' && validation !== 'pending';
  const titles = new Map(bundles.map(({ id, title }) => [id, title]));
  if (!groups.length) return null;

  return (
    <ul className={styles.bindingGrid} aria-label="可绑定分组">
      {groups.map((group) => {
        const assignedID = assigned.get(group.id) ?? 0;
        const checked = assignedID === bundleID;
        const details = group.platform ? `${platformName(group.platform)} · #${group.id}` : `#${group.id}`;
        const bundleTitle = assignedID ? titles.get(assignedID) || '已发布配置' : '未绑定';
        const bundleLabel = assignedID ? `${bundleTitle} · #${assignedID}` : bundleTitle;
        const locked = disabled || (!checked && !canBind);
        return <li key={group.id} className={styles.bindingCard} data-checked={checked} data-disabled={locked || undefined}>
          <Checkbox className={styles.bindingCheck}
            aria-label={`${group.name} ${details}，${assignedID ? `已绑定 ${bundleLabel}` : bundleLabel}`}
            isSelected={checked} isDisabled={locked}
            onChange={(selected) => onBind([{ group_id: group.id, action: selected ? 'bind' : 'unbind' }])}>
            <Checkbox.Content className={styles.bindingCheckContent}>
              <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
              <span className={styles.bindingCardText}>
                <span className={styles.bindingIdentity}>
                  <strong title={group.name}>{group.name}</strong>
                  <small title={details}>{details}</small>
                </span>
                <small className={styles.bindingBundle} title={bundleLabel}>
                  <GitBranch size={12} aria-hidden="true" />
                  <span>{bundleTitle}</span>
                  {assignedID ? <span className={styles.bindingBundleID}>{` · #${assignedID}`}</span> : null}
                </small>
              </span>
            </Checkbox.Content>
          </Checkbox>
        </li>;
      })}
    </ul>
  );
}
