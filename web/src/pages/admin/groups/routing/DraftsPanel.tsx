import { Button } from '@heroui/react';
import type { RoutingBinding, RoutingDraftSummary } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';
interface Props {drafts:RoutingDraftSummary[];bundles:RoutingDraftSummary[];bindings:RoutingBinding[];currentId?:number;busy?:boolean;onLoad:(id:number)=>void;onRefresh:()=>void;onNew:()=>void;}
export function DraftsPanel({drafts,bundles,bindings,currentId,busy,onLoad,onRefresh,onNew}:Props){
 const rows=[...drafts,...bundles].sort((a,b)=>b.id-a.id);
 return <>
  <div className={styles.sidebarHeader}><strong>配置与草稿</strong><Button size="sm" variant="ghost" isDisabled={busy} onPress={onRefresh}>刷新</Button></div>
  <div className={styles.sidebarList}>
   {rows.length===0&&<p className={styles.empty}>{busy?'正在加载…':'暂无配置，点击下方新建。'}</p>}
   {rows.map(item=>{
    const editable=item.state==='draft';const count=bindings.filter(b=>b.bundle_id===item.id).length;
    return <article key={item.id} className={styles.sidebarItem} data-selected={item.id===currentId} data-state={editable?'draft':count?'active':'published'}>
     <button type="button" className={styles.sidebarSelect} disabled={busy} aria-pressed={item.id===currentId} onClick={()=>onLoad(item.id)}>
      <strong>{item.title||'未命名配置'}</strong>
      <span>#{item.id} · {editable?'草稿':count?'已发布 · 使用中':'已发布'}</span>
      <span>修订 {item.revision}{count?` · ${count} 个分组`:''}</span>
     </button>
    </article>;
   })}
  </div>
  <div className={styles.sidebarFooter}><Button variant="secondary" isDisabled={busy} onPress={onNew}>新建配置</Button></div>
 </>;
}
