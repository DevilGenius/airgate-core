import { useEffect, useRef, useState } from 'react';
import { Button, useOverlayState } from '@heroui/react';
import { CommonModal } from '../../../shared/components/CommonModal';
import { groupsApi } from '../../../shared/api/groups';
import { routingApi, type RoutingBinding, type RoutingDraftSummary } from '../../../shared/api/routing';
import { GroupsPanel } from './routing/GroupsPanel';
import type { GroupOption } from './routing/types';
import styles from './RoutingConfigModal.module.css';

export function GroupBindingsModal({ onClose }: { onClose: () => void }) {
  const [groups, setGroups] = useState<GroupOption[]>([]);
  const [bundles, setBundles] = useState<RoutingDraftSummary[]>([]);
  const [bindings, setBindings] = useState<RoutingBinding[]>([]);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const lock = useRef(false);
  const state = useOverlayState({ isOpen: true, onOpenChange: open => { if (!open && !busy) onClose(); } });

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const allGroups: GroupOption[] = [];
        for (let page = 1; ; page++) {
          const batch = await groupsApi.list({ page, page_size: 100 });
          allGroups.push(...batch.list.map(group => ({ id: group.id, name: group.name, platform: group.platform })));
          if (allGroups.length >= batch.total || !batch.list.length) break;
        }
        const published: RoutingDraftSummary[] = [];
        let before: number | undefined;
        do {
          const page = await routingApi.bundles(before);
          published.push(...page.items);
          before = page.next_before || undefined;
        } while (before);
        const links = await routingApi.bindings();
        if (!cancelled) { setGroups(allGroups); setBundles(published); setBindings(links.items); }
      } catch (reason) {
        if (!cancelled) setError(reason instanceof Error ? reason.message : String(reason));
      } finally { if (!cancelled) setBusy(false); }
    })();
    return () => { cancelled = true; };
  }, []);

  async function bind(groupID: number, bundleID: number, revision: number) {
    if (busy || lock.current) return;
    lock.current = true; setBusy(true); setError(''); setNotice('');
    try {
      const result = await routingApi.bind(groupID, bundleID, revision);
      setBindings(previous => [...previous.filter(binding => binding.group_id !== groupID), result]);
      setNotice(result.generation_ingress_attached && result.snapshot_loaded
        ? '分组绑定已更新。'
        : '全局分组绑定已保存；实际生成入口尚未接通或快照未就绪，不能视为线上路由已切换。');
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally { lock.current = false; setBusy(false); }
  }

  return <CommonModal state={state} title="全局分组绑定" size="lg" surface={false}
    description="每个分组只有一份绑定，独立于配置草稿与 Bundle 内部规则。只能选择已发布的完整配置。"
    onCloseTrigger={() => { if (!busy) onClose(); }}
    footer={<Button variant="secondary" isDisabled={busy} onPress={onClose}>关闭</Button>}>
    <div className={styles.root}>
      {busy && <p role="status">处理中…</p>}
      {error && <p role="alert" className={styles.error}>{error}</p>}
      {notice && <p role="status">{notice}</p>}
      <GroupsPanel groups={groups} bundles={bundles} bindings={bindings} disabled={busy}
        onBind={(groupID, bundleID, revision) => void bind(groupID, bundleID, revision)} />
    </div>
  </CommonModal>;
}
