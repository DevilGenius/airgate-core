import { Button } from '@heroui/react';
import { CopyPlus, Plus, RefreshCw, Trash2, Undo2, Upload } from 'lucide-react';
import type { RoutingBinding, RoutingDraftSummary } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';

export function routingConfigRows(drafts: RoutingDraftSummary[], bundles: RoutingDraftSummary[]) {
  return [...drafts, ...bundles].sort((left, right) => right.id - left.id);
}

// Only update drafts have a base revision. Copies keep a separate card.
export function sidebarConfigs(rows: RoutingDraftSummary[], currentId?: number) {
  const published = new Set(rows.filter((item) => item.state === 'published').map((item) => item.id));
  const updates = new Map<number, RoutingDraftSummary>();
  const visible = rows.filter((item) => {
    const base = item.base_bundle_id;
    if (item.state !== 'draft' || !item.revision || !base || !published.has(base)) return true;
    // Prefer the open draft, otherwise the newest one for this configuration.
    if (item.id === currentId || !updates.has(base)) updates.set(base, item);
    return false;
  });
  return visible.map((item) => ({ item, update: updates.get(item.id) }));
}

export function DraftsPanel({ rows, bindings, currentId, localTitle, draftTitle, baseBundleID, dirty, busy, onLoad, onRefresh, onNew, onCopy, onPublish, onRemove }: {
  rows: RoutingDraftSummary[];
  bindings: RoutingBinding[];
  currentId?: number;
  localTitle?: string;
  draftTitle?: string;
  baseBundleID?: number | null;
  dirty: boolean;
  busy: boolean;
  onLoad: (row: RoutingDraftSummary) => void;
  onRefresh: () => void;
  onNew: () => void;
  onRemove: (row?: RoutingDraftSummary) => void;
  onCopy: (row?: RoutingDraftSummary) => void;
  onPublish: (row?: RoutingDraftSummary) => void;
}) {
  const counts = new Map<number, number>();
  for (const { bundle_id: id } of bindings) counts.set(id, (counts.get(id) ?? 0) + 1);

  function actions(name: string, item?: RoutingDraftSummary, update?: RoutingDraftSummary) {
    const target = update ?? item;
    const suffix = item ? ` #${item.id}` : '';
    const publishLabel = `发布「${update?.title || name}」${suffix}`;
    const discard = dirty && (!item || currentId === item.id || currentId === target?.id);
    const bound = item && !update && counts.has(item.id);
    const removeLabel = discard ? '放弃修改' : update ? `放弃草稿${suffix}` : `删除配置${suffix}`;
    const removeHint = !discard && bound ? '解除分组绑定后才可删除此配置。' : `${removeLabel}「${name}」`;
    return <div className={styles.sidebarActions}>
      <small>{item ? item.state === 'draft' ? '未发布' : `修订 ${item.revision}` : baseBundleID ? `复制自配置 #${baseBundleID}` : '本地草稿'}</small>
      <span title={`复制「${name}」为草稿`}>
        <Button isIconOnly size="sm" variant="ghost" aria-label={`复制为草稿${suffix}`}
          isDisabled={busy || (!item && !dirty)} onPress={() => onCopy(target)}>
          <CopyPlus aria-hidden="true" size={16} />
        </Button>
      </span>
      {(!target || target.state === 'draft') && <span title={publishLabel}>
        <Button isIconOnly size="sm" variant="ghost" className={styles.publishIcon} aria-label={publishLabel}
          isDisabled={busy} onPress={() => onPublish(target)}><Upload aria-hidden="true" size={16} /></Button>
      </span>}
      <span title={removeHint}>
        <Button isIconOnly size="sm" variant="ghost" className={styles.removeIcon} aria-label={removeLabel}
          isDisabled={busy || (!discard && (!item || bound))} onPress={() => onRemove(discard ? undefined : target)}>
          {discard || update ? <Undo2 aria-hidden="true" size={16} /> : <Trash2 aria-hidden="true" size={16} />}
        </Button>
      </span>
    </div>;
  }

  return <>
    <div className={styles.sidebarHeader}>
      <strong>配置与草稿</strong>
      <Button isIconOnly size="sm" variant="ghost" aria-label="刷新" isDisabled={busy} onPress={onRefresh}>
        <RefreshCw aria-hidden="true" size={15} />
      </Button>
      <Button size="sm" variant="secondary" isDisabled={busy} onPress={onNew}><Plus aria-hidden="true" size={15} />新建配置</Button>
    </div>
    <div className={styles.sidebarList}>
      {localTitle !== undefined && <article className={styles.sidebarItem} data-selected="true" data-state="draft">
        <div className={styles.sidebarSelect}>
          <strong>{localTitle || '未命名配置'}</strong>
          <span>尚未保存</span>
        </div>
        {actions(localTitle || '未命名配置')}
      </article>}
      {!rows.length && localTitle === undefined && <p className={styles.empty}>{busy ? '正在加载…' : '暂无配置'}</p>}
      {sidebarConfigs(rows, currentId).map(({ item, update }) => {
        const selected = currentId !== undefined && (item.id === currentId || update?.id === currentId);
        const editable = item.state === 'draft';
        const marker = update ? '有未发布的草稿' : !editable && selected && dirty ? '有未保存的修改' : undefined;
        const failed = !editable && item.validation_status === 'failed';
        const pending = !editable && item.validation_status === 'pending';
        const count = counts.get(item.id) ?? 0;
        const state = editable ? 'draft' : failed ? 'failed' : pending ? 'pending' : count ? 'active' : 'published';
        const editing = editable && currentId === item.id && draftTitle !== undefined;
        const label = editing ? '未保存修改' : editable ? '服务器草稿' : failed ? '未通过' : pending ? '待校验' : count ? '已发布 · 使用中' : '已发布';
        const name = (editing ? draftTitle : item.title) || '未命名配置';
        return <article key={item.id} className={styles.sidebarItem} data-selected={selected} data-state={state} title={failed ? item.validation_error : undefined}>
          <Button variant="ghost" className={styles.sidebarSelect} isDisabled={busy} aria-pressed={selected} onPress={() => onLoad(update ?? item)}>
            <strong title={name}>{name}</strong>
            {marker && <i className={styles.updateDot} role="img" aria-label={marker} title={marker} />}
            <span title={count ? `${count} 个分组使用中` : undefined}>#{item.id} · {label}{count ? ` · ${count} 个分组` : ''}</span>
          </Button>
          {actions(name, item, update)}
        </article>;
      })}
    </div>
  </>;
}
