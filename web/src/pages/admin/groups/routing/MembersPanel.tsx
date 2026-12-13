import { useEffect, useState } from 'react';
import { Button, Checkbox } from '@heroui/react';
import { ChevronLeft, ChevronRight, Info } from 'lucide-react';
import { routingApi, type GroupMember } from '../../../../shared/api/routing';
import { validPool } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { Field, NumberInput, Select, TextInput } from './Fields';
import type { GroupOption, RoutingGroupList } from './types';

const pageSize = 50;
const batchLimit = 4096;

export function MembersPanel({ groupList, onRetry }: { groupList?: RoutingGroupList; onRetry: () => void }) {
  const [selection, setSelection] = useState<number>();
  const groups = groupList?.items ?? [];
  const group = groups.find((item) => item.id === selection) ?? groups[0];
  if (!groupList) return <p>正在读取分组…</p>;
  if (groupList.error) return <Button size="sm" variant="secondary" onPress={onRetry}>重新读取分组</Button>;
  if (!group) return <p>请先创建分组并授权凭证。</p>;
  return <MemberList key={group.id} groupID={group.id} groups={groups} onGroupChange={setSelection} />;
}

function MemberList({ groupID, groups, onGroupChange }: {
  groupID: number;
  groups: GroupOption[];
  onGroupChange: (id: number) => void;
}) {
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
  const [showHelp, setShowHelp] = useState(false);
  useEffect(() => {
    let active = true;
    void routingApi.groupMembers(groupID).then(({ items }) => { if (active) setMembers(items); })
      .catch((e) => { if (active) setError(String(e)); });
    return () => { active = false; };
  }, [groupID, revision]);
  const keyword = filter.trim().toLowerCase();
  const filtered = members?.filter((m) => `${m.id} ${m.name} ${m.platform} ${m.type} ${m.pool}`.toLowerCase().includes(keyword)) ?? [];
  const rows = filtered.slice(page * pageSize, (page + 1) * pageSize);
  const pages = Math.ceil(filtered.length / pageSize);
  const pageSelected = rows.filter((item) => selected.has(item.id)).length;
  const valid = (!pool || validPool(pool)) && (priority === undefined || (Number.isInteger(priority) && Math.abs(priority) <= 99999));
  const canSave = !busy && valid && selected.size > 0 && selected.size <= batchLimit && (!!pool || priority !== undefined);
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
    if (!canSave) return;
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
  return <section className={styles.memberPanel} aria-label="分组凭证池">
    <div className={`${styles.card} ${styles.memberToolbarCard}`}>
      <div className={styles.memberToolbar}>
        <Field label="编辑分组"><Select disabled={busy} value={String(groupID)} options={groups.map((g) => ({ value: String(g.id), label: `${g.name} (#${g.id})` }))}
          onChange={(id) => onGroupChange(Number(id))} /></Field>
        <Field label="筛选凭证"><TextInput value={filter} placeholder="名称、ID、平台、类型或凭证池" disabled={busy}
          onChange={(v) => { setFilter(v); setPage(0); setSelected(new Set()); }} /></Field>
        <Field label="凭证池"><TextInput disabled={busy} value={pool} placeholder="不修改" onChange={setPool} /></Field>
        <Field label="优先级"><NumberInput disabled={busy} value={priority} placeholder="不修改" onChange={setPriority} /></Field>
        <Button size="sm" variant="primary" isDisabled={!canSave} onPress={() => void save()}>保存所选 ({selected.size})</Button>
      </div>
      <div className={styles.memberActions}>
        <Button size="sm" variant="ghost" isDisabled={busy || !filtered.length || filtered.length > batchLimit} onPress={() => select(filtered, true)}>选择筛选结果 ({filtered.length})</Button>
        <Button size="sm" variant="ghost" isDisabled={busy || !selected.size} onPress={() => setSelected(new Set())}>清空选择</Button>
        <Button size="sm" variant="ghost" aria-label="仅当前分组 · 保存即生效" aria-expanded={showHelp} onPress={() => setShowHelp(!showHelp)}>
          <Info aria-hidden="true" size={14} /><span>仅当前分组 · 保存即生效</span>
        </Button>
        {pages > 1 && <div className={styles.memberPages}>
          <Button size="sm" isIconOnly variant="ghost" aria-label="上一页" isDisabled={busy || !page} onPress={() => setPage(page - 1)}><ChevronLeft size={15} /></Button>
          {page + 1} / {pages}
          <Button size="sm" isIconOnly variant="ghost" aria-label="下一页" isDisabled={busy || page + 1 >= pages} onPress={() => setPage(page + 1)}><ChevronRight size={15} /></Button>
        </div>}
      </div>
      {showHelp && <p className={styles.hint}>每个凭证在本组只属于一个池，留空的字段不修改。设置与左侧配置无关，无需发布。同一顺位内优先级越大越优先，同级按健康状态和并发占用率选择，条件相同则随机分配。</p>}
    </div>
    {!valid && <p role="alert" className={styles.error}>池名需为 1–64 位小写字母、数字或 . _ -，首位为字母或数字；优先级为 ±99999 内整数。</p>}
    {selected.size > batchLimit && <p role="alert" className={styles.error}>一次最多保存 {batchLimit} 个成员。</p>}
    {notice && <p role="status">{notice}</p>}
    {error && <p role="alert" className={styles.error}>{error} <Button size="sm" variant="secondary" onPress={() => { setError(''); setSelected(new Set()); setRevision((n) => n + 1); }}>刷新</Button></p>}
    <div className={styles.memberScroll} key={page}>
      <table className={styles.memberTable} aria-label="分组凭证">
        <thead><tr>
          <th scope="col">
            <Checkbox aria-label="选择本页" isDisabled={busy || !rows.length} isSelected={!!rows.length && pageSelected === rows.length}
              isIndeterminate={pageSelected > 0 && pageSelected < rows.length} onChange={(checked) => select(rows, checked)}>
              <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>凭证</Checkbox.Content>
            </Checkbox>
          </th>
          <th scope="col">平台</th><th scope="col">类型</th><th scope="col">凭证池</th><th scope="col">优先级</th>
        </tr></thead>
        <tbody>
          {!error && !rows.length && <tr><td colSpan={5} className={styles.memberEmpty}>{members ? '无匹配成员' : '正在加载…'}</td></tr>}
          {rows.map((m) => <tr key={m.id} data-selected={selected.has(m.id)}>
            <td title={`#${m.id} ${m.name}`}>
              <Checkbox className={styles.memberCheck} aria-label={`#${m.id} ${m.name}`} isDisabled={busy} isSelected={selected.has(m.id)} onChange={(v) => select([m], v)}>
                <Checkbox.Content className={styles.memberIdentity}>
                  <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                  <span className={styles.memberName}><small>#{m.id}</small> {m.name}
                    <small className={styles.memberMeta}>{m.platform} · {m.type}</small>
                  </span>
                </Checkbox.Content>
              </Checkbox>
            </td>
            <td title={m.platform}>{m.platform}</td>
            <td title={m.type}>{m.type}</td>
            <td title={m.pool}>{m.pool}</td>
            <td>{m.priority}</td>
          </tr>)}
        </tbody>
      </table>
    </div>
  </section>;
}
