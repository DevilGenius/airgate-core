import { Button } from '@heroui/react';
import type { RoutingBinding, RoutingDraftSummary } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';

export function routingConfigRows(drafts: RoutingDraftSummary[], bundles: RoutingDraftSummary[]) {
  return [...drafts, ...bundles].sort((left, right) => right.id - left.id);
}

export function DraftsPanel({ rows, bindings, currentId, busy, onLoad, onRefresh, onNew }: {
  rows: RoutingDraftSummary[];
  bindings: RoutingBinding[];
  currentId?: number;
  busy: boolean;
  onLoad: (row: RoutingDraftSummary) => void;
  onRefresh: () => void;
  onNew: () => void;
}) {
  return <>
    <div className={styles.sidebarHeader}><strong>配置与草稿</strong><Button size="sm" variant="ghost" isDisabled={busy} onPress={onRefresh}>刷新</Button></div>
    <div className={styles.sidebarList}>
      {!rows.length && <p className={styles.empty}>{busy ? '正在加载…' : '暂无配置，点击下方新建。'}</p>}
      {rows.map((item) => {
        const editable = item.state === 'draft';
        const failed = !editable && item.validation_status === 'failed';
        const pending = !editable && item.validation_status === 'pending';
        const count = bindings.filter((binding) => binding.bundle_id === item.id).length;
        const state = editable ? 'draft' : failed ? 'failed' : pending ? 'pending' : count ? 'active' : 'published';
        const label = editable ? '服务器草稿' : failed ? '未通过' : pending ? '待校验' : count ? '已发布 · 使用中' : '已发布';
        return <article key={item.id} className={styles.sidebarItem} data-selected={item.id === currentId} data-state={state} title={failed ? item.validation_error : undefined}>
          <Button variant="ghost" className={styles.sidebarSelect} isDisabled={busy} aria-pressed={item.id === currentId} onPress={() => onLoad(item)}>
            <strong>{item.title || '未命名配置'}</strong>
            <span>#{item.id} · {label}</span>
            <span>修订 {item.revision}{count ? ` · ${count} 个分组` : ''}</span>
          </Button>
        </article>;
      })}
    </div>
    <div className={styles.sidebarFooter}><Button variant="secondary" isDisabled={busy} onPress={onNew}>新建配置</Button></div>
  </>;
}
