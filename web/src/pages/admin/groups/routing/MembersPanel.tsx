import { useEffect, useState } from 'react';
import { Button } from '@heroui/react';
import { routingApi, type GroupMember } from '../../../../shared/api/routing';
import { validPool } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { Field, NumberInput, Select, TextInput, Toggle } from './Fields';
import type { RoutingGroupList } from './types';

const pageSize = 50;

export function MembersPanel({ groupList, onRetry }: { groupList?: RoutingGroupList; onRetry: () => void }) {
  const [selection, setSelection] = useState<number>();
  const groups = groupList?.items ?? [];
  const group = groups.find((item) => item.id === selection) ?? groups[0];
  if (!groupList) return <p>正在读取分组…</p>;
  if (groupList.error) return <Button onPress={onRetry}>重新读取分组</Button>;
  if (!group) return <p>请先创建分组并授权凭证。</p>;
  return <section className={styles.card}>
    <h4>分组凭证池</h4>
    <p className={styles.hint}>调度属性属于分组成员，与左侧配置无关。保存后立即生效，不需要发布。每个成员在此分组只属于一个池。</p>
    <Field label="编辑分组"><Select value={String(group.id)} options={groups.map((g) => ({ value: String(g.id), label: `${g.name} (#${g.id})` }))}
      onChange={(id) => setSelection(Number(id))} /></Field>
    <MemberList key={group.id} groupID={group.id} />
  </section>;
}

function MemberList({ groupID }: { groupID: number }) {
  const [members, setMembers] = useState<GroupMember[]>();
  const [filter, setFilter] = useState('');
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState(new Set<number>());
  const [pool, setPool] = useState('');
  const [priority, setPriority] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');
  useEffect(() => {
    let active = true;
    void routingApi.groupMembers(groupID).then(({ items }) => { if (active) setMembers(items); })
      .catch((e) => { if (active) setError(String(e)); });
    return () => { active = false; };
  }, [groupID, revision]);
  const keyword = filter.trim().toLowerCase();
  const filtered = members?.filter((m) => `${m.id} ${m.name} ${m.platform} ${m.type} ${m.pool}`.toLowerCase().includes(keyword)) ?? [];
  const rows = filtered.slice(page * pageSize, (page + 1) * pageSize);
  const valid = (!pool || validPool(pool)) && (priority === undefined || (Number.isInteger(priority) && Math.abs(priority) <= 99999));
  function select(items: GroupMember[], checked: boolean) {
    const next = new Set(selected);
    for (const item of items) {
      if (checked) next.add(item.id);
      else next.delete(item.id);
    }
    setSelected(next);
    setNotice('');
  }
  async function save() {
    if (busy || !valid || !selected.size || selected.size > 4096) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const changes = [...selected].map((account_id) => ({ account_id, pool: pool || undefined, priority }));
      const { snapshot_loaded } = await routingApi.saveGroupMembers(groupID, changes);
      setNotice(snapshot_loaded ? `已更新 ${changes.length} 个分组成员` : '已保存，节点快照尚未刷新。');
      setSelected(new Set());
      setPool('');
      setPriority(undefined);
      setPage(0);
      setMembers(undefined);
      setRevision((n) => n + 1);
    } catch (e) { setError(String(e)); } finally { setBusy(false); }
  }
  return <>
    <Field label="筛选凭证"><TextInput value={filter} placeholder="名称、ID、平台、类型或凭证池" disabled={busy}
      onChange={(v) => { setFilter(v); setPage(0); setSelected(new Set()); }} /></Field>
    <div className={styles.formGrid}>
      <Field label="凭证池"><TextInput disabled={busy} value={pool} placeholder="不修改" onChange={setPool} /></Field>
      <Field label="优先级"><NumberInput disabled={busy} value={priority} placeholder="不修改" onChange={setPriority} /></Field>
    </div>
    <p className={styles.hint}>同一顺位内优先级越大越优先，同级按健康状态和并发占用率选择，条件相同则随机分配。留空的字段保持不变。</p>
    {!valid && <p className={styles.error}>池名需为 1–64 位小写字母、数字或 . _ -，首位为字母或数字；优先级为 ±99999 内整数。</p>}
    <div className={styles.row}>
      <Button size="sm" variant="secondary" isDisabled={busy || !rows.length} onPress={() => select(rows, !rows.every((item) => selected.has(item.id)))}>选择 / 取消本页</Button>
      <Button size="sm" variant="ghost" isDisabled={busy || !filtered.length || filtered.length > 4096} onPress={() => select(filtered, true)}>选择筛选结果 ({filtered.length})</Button>
      <Button size="sm" variant="ghost" isDisabled={busy || !selected.size} onPress={() => setSelected(new Set())}>清空选择</Button>
      <Button size="sm" isDisabled={busy || !valid || !selected.size || selected.size > 4096 || (!pool && priority === undefined)} onPress={() => void save()}>保存所选 ({selected.size})</Button>
    </div>
    {notice && <p role="status">{notice}</p>}
    {error && <p role="alert" className={styles.error}>{error} <Button size="sm" onPress={() => { setError(''); setSelected(new Set()); setRevision((n) => n + 1); }}>刷新</Button></p>}
    {!error && !rows.length && <p className={styles.hint}>{members ? '无匹配成员' : '正在加载…'}</p>}
    {rows.map((m) => <div className={styles.sectionHead} key={m.id}>
      <Toggle label={`#${m.id} ${m.name} · ${m.platform} / ${m.type}`} disabled={busy} checked={selected.has(m.id)} onChange={(v) => select([m], v)} />
      <span className={styles.hint}>{m.pool} · 优先级 {m.priority}</span>
    </div>)}
    {filtered.length > pageSize && <div className={styles.row}>
      <Button size="sm" isDisabled={busy || !page} onPress={() => setPage(page - 1)}>上一页</Button>
      {page + 1} / {Math.ceil(filtered.length / pageSize)}
      <Button size="sm" isDisabled={busy || (page + 1) * pageSize >= filtered.length} onPress={() => setPage(page + 1)}>下一页</Button>
    </div>}
  </>;
}
