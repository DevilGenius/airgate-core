import { useState } from 'react';
import { Button } from '@heroui/react';
import type { RoutingBinding, RoutingDraftSummary } from '../../../../shared/api/routing';
import type { GroupOption } from './types';
import { Select } from './Fields';
import styles from '../RoutingConfigModal.module.css';
interface Props {groups:GroupOption[];bundles:RoutingDraftSummary[];bindings:RoutingBinding[];disabled?:boolean;onBind:(groupID:number,bundleID:number,revision:number)=>void;}
function BindingRow({group,binding,bundles,disabled,onBind}:{group:GroupOption;binding?:RoutingBinding;bundles:RoutingDraftSummary[];disabled?:boolean;onBind:Props['onBind']}) {
 const [selected,setSelected]=useState(String(binding?.bundle_id??0));
 const published=bundles.filter(b=>b.state==='published');
 const missing=!!binding?.bundle_id&&!published.some(b=>b.id===binding.bundle_id);
 return <div className={styles.listItem}><strong className={styles.grow}>{group.name} <span className={styles.hint}>#{group.id}</span></strong>
 <Select ariaLabel={`${group.name} 的已发布配置`} value={selected} onChange={setSelected} disabled={disabled}
 options={[{value:'0',label:'未绑定'},...(missing?[{value:String(binding.bundle_id),label:`#${binding.bundle_id}（无法读取）`}]:[]),...published.map(b=>({value:String(b.id),label:`${b.title||'未命名配置'} · #${b.id}`}))]}/>
 <Button variant="secondary" isDisabled={disabled||Number(selected)===(binding?.bundle_id??0)} onPress={()=>onBind(group.id,Number(selected),binding?.revision??0)}>保存绑定</Button></div>;
}
export function GroupsPanel({groups,bundles,bindings,disabled,onBind}:Props){
 return <section className={styles.section}><h3>分组绑定已发布配置</h3><p className={styles.hint}>绑定的是完整 Bundle，不是内部规则。发布新配置不会更改已有绑定；未绑定分组不获得新路由权限。</p>
 {groups.map(group=><BindingRow key={`${group.id}:${bindings.find(b=>b.group_id===group.id)?.revision??0}`} group={group} binding={bindings.find(b=>b.group_id===group.id)} bundles={bundles} disabled={disabled} onBind={onBind}/>)}</section>;
}
