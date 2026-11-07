import { RoutingConfirmationContext, type Confirmation } from './routing/Confirmation';
import { useEffect, useMemo, useRef, useState } from 'react';
import { AlertDialog, Button, Tabs, useOverlayState } from '@heroui/react';
import { CopyPlus, Trash2, Upload } from 'lucide-react';
import { CommonModal } from '../../../shared/components/CommonModal';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { routingApi, type RoutingBinding, type RoutingCatalog, type RoutingDraft, type RoutingDraftSummary } from '../../../shared/api/routing';
import { usePlatforms } from '../../../shared/hooks/usePlatforms';
import { emptyCatalog, formatRouting, parseCatalog, reconcileCatalog, timestampConfigName } from './routingEditor';
import { ChannelsPanel } from './routing/ChannelsPanel';
import { DraftsPanel } from './routing/DraftsPanel';
import { ModelsPanel } from './routing/ModelsPanel';
import { RulesPanel } from './routing/RulesPanel';
import { TargetsPanel } from './routing/TargetsPanel';
import styles from './RoutingConfigModal.module.css';

type Section = 'rules' | 'models' | 'channels' | 'targets';
const sections: Array<{key: Section; label: string}> = [
 {key:'rules',label:'路由规则'},
 {key:'models',label:'模型与价格'}, {key:'channels',label:'渠道'}, {key:'targets',label:'线路'},
];

export function RoutingConfigEditor({onClose}: {onClose: () => void}) {
 const [catalog,setCatalog]=useState<RoutingCatalog>(emptyCatalog);
 const [saved,setSaved]=useState(formatRouting(emptyCatalog()));
 const [text,setText]=useState(saved);
 const [title,setTitle]=useState('');
 const [savedTitle,setSavedTitle]=useState('');
 const [draft,setDraft]=useState<RoutingDraft|null>(null);
 const [source,setSource]=useState<number|null>(null);
 const [drafts,setDrafts]=useState<RoutingDraftSummary[]>([]);
 const [bundles,setBundles]=useState<RoutingDraftSummary[]>([]);
 const [bindings,setBindings]=useState<RoutingBinding[]>([]);
 const [section,setSection]=useState<Section>('rules');
 const [json,setJson]=useState(false);
 const [busy,setBusy]=useState(true);
 const [error,setError]=useState('');
 const [notice,setNotice]=useState('');
 const lock=useRef(false);
 const operation=useRef<{id:number;revision:number;key:string}|null>(null);
 const {platforms,platformName}=usePlatforms();
 const serialized=useMemo(()=>formatRouting(catalog),[catalog]);
 const dirty=(json?text:serialized)!==saved || title!==savedTitle;
 const readOnly=draft?.state==='published';
 const inUse=!!draft && bindings.some(binding=>binding.bundle_id===draft.id);
 const [confirmation,setConfirmation]=useState<Confirmation|null>(null);
 const close=()=>{if(busy)return;if(dirty)setConfirmation({title:'放弃未保存的修改？',message:'当前草稿还有未保存的修改。关闭后这些修改将丢失，已保存的配置不会受影响。',confirmLabel:'放弃并关闭',cancelLabel:'继续编辑',onConfirm:onClose});else onClose();};
 const state=useOverlayState({isOpen:true,onOpenChange:open=>{if(!open)close();}});
 async function refresh() {
  const [list,links]=await Promise.all([routingApi.drafts(),routingApi.bindings()]);
  const published:RoutingDraftSummary[]=[];
  let before: number|undefined;
  do { const page=await routingApi.bundles(before); published.push(...page.items); before=page.next_before||undefined; } while(before);
  setDrafts(list.items);setBundles(published);setBindings(links.items);
 }
 useEffect(()=>{let cancelled=false; void (async()=>{
  try {
   if(!cancelled) await refresh();
  }catch(e){if(!cancelled)setError(String(e));}finally{if(!cancelled)setBusy(false);}
 })();return()=>{cancelled=true;};},[]);
 async function run(action:()=>Promise<void>){if(lock.current||busy)return;lock.current=true;setBusy(true);setError('');setNotice('');try{await action();}catch(e){setError(e instanceof Error?e.message:String(e));}finally{lock.current=false;setBusy(false);}}
 function install(value:RoutingCatalog, selected:RoutingDraft|null, name:string, base:number|null){const next={...value,bundle_id:0};setCatalog(next);setText(formatRouting(next));setSaved(formatRouting(next));setTitle(name);setSavedTitle(name);setDraft(selected);setSource(base);setJson(false);operation.current=null;}
 function selectSection(next: Section) {
  try {
   if (json) setCatalog(parseCatalog(text));
   setJson(false);
   setSection(next);
   setError('');
  } catch (reason) {
   setError(`无法切换表单，请先修正 JSON：${reason instanceof Error ? reason.message : String(reason)}`);
  }
 }
 function confirmLoad(action:()=>void){if(busy)return;if(!dirty){action();return;}setConfirmation({title:'放弃未保存的修改？',message:'继续操作将丢弃当前未保存的修改，已保存的配置不会受影响。',confirmLabel:'放弃并继续',cancelLabel:'继续编辑',onConfirm:action});}
 function load(id:number){confirmLoad(()=>void run(async()=>{
  const row=drafts.find(d=>d.id===id);
  if(row){const d=await routingApi.draft(id);if(!d.payload)throw new Error('草稿内容为空');install(parseCatalog(formatRouting(d.payload)),d,d.title??'',d.base_bundle_id??null);}
  else {const b=await routingApi.bundle(id);install(parseCatalog(formatRouting(b.catalog)),{id,revision:0,state:b.state},bundles.find(b=>b.id===id)?.title??'',id);}
  setSection('rules');
 }));}
 async function persist(){
  const name=title.trim()||timestampConfigName();
  const value=reconcileCatalog(json?parseCatalog(text):catalog);
  let current=draft;
  if(!current||current.state!=='draft')current=await routingApi.create(source,value);
  const updated=await routingApi.save({...current,title:name},value);
  const full={...current,...updated,title:name};
  setDraft(full);setCatalog(value);setText(formatRouting(value));setSaved(formatRouting(value));setTitle(name);setSavedTitle(name);
  await refresh();return full;
 }
 function publish(){void run(async()=>{
  const current=dirty||!draft?await persist():draft;
  if(current.state!=='draft')throw new Error('已发布版本不可重复编辑发布');
  if(!operation.current||operation.current.id!==current.id||operation.current.revision!==current.revision)operation.current={id:current.id,revision:current.revision,key:crypto.randomUUID()};
  await routingApi.publish(current,operation.current.key);
  setDraft({...current,state:'published'});await refresh();setSection('rules');setNotice(`配置 #${current.id} 已发布，可在分组绑定中选择；原分组绑定未改变。`);
 });}
 function switchView(next: boolean) {
  if (next === json) return;
  try {
   if (next) setText(serialized);
   else setCatalog(parseCatalog(text));
   setJson(next);
   setError('');
  } catch (reason) {
   setError(`无法切换图形化，请先修正 DSL：${reason instanceof Error ? reason.message : String(reason)}`);
  }
 }
 return <RoutingConfirmationContext.Provider value={setConfirmation}><CommonModal state={state} title="全局路由配置" size="lg" surface={false} onCloseTrigger={close} bodyClassName={styles.editorBody}
 dialogStyle={{height:'min(920px, calc(100dvh - 2rem))',maxHeight:'calc(100dvh - 2rem)',width:'min(1280px, calc(100vw - 2rem))',maxWidth:'calc(100vw - 2rem)',display:'flex',flexDirection:'column'}}
 footer={<><Button variant="secondary" isDisabled={busy} onPress={close}>关闭</Button>
 <Button variant="primary" isDisabled={busy||readOnly} onPress={()=>void run(async()=>{await persist();setNotice('草稿已保存，分组绑定不受影响。');})}>保存草稿</Button></>}>
 <div className={`${styles.root} ${styles.editorRoot}`}>
  <div className={styles.editorToolbar}>
   <Tabs aria-label="编辑模式" selectedKey={json?'dsl':'form'} isDisabled={busy} onSelectionChange={key=>switchView(key==='dsl')} className="ag-segmented-tabs ag-segmented-tabs-compact">
    <Tabs.List><Tabs.Tab id="form"><Tabs.Indicator/>图形化</Tabs.Tab><Tabs.Tab id="dsl"><Tabs.Indicator/>DSL</Tabs.Tab></Tabs.List>
   </Tabs>
   <p role="status">{busy?'处理中…':draft?`配置 #${draft.id} · ${readOnly?'已发布（只读）':'草稿'} · 修订 ${draft.revision}`:'新配置草稿'}{dirty?' · 未保存':''}</p>
  </div>
  {error&&<p role="alert" className={styles.error}>{error}</p>}{notice&&<p role="status">{notice}</p>}
  <div className={styles.editorLayout}>
   <aside className={styles.editorSidebar} aria-label="配置和草稿">
    <DraftsPanel drafts={drafts} bundles={bundles} bindings={bindings} currentId={draft?.id} busy={busy} onLoad={id=>load(id)} onRefresh={()=>void run(refresh)} onNew={()=>confirmLoad(()=>{install(emptyCatalog(),null,'',null);setSection('rules');})}/>
   </aside>
   <section className={styles.editorMain} aria-label="配置内容">
    <div className={styles.editorNameRow}>
     <label className={styles.editorName}>配置名称<input value={title} placeholder="留空时保存自动生成时间戳名称" disabled={busy||readOnly} onChange={event=>setTitle(event.target.value)}/></label>
     <Button variant="primary" isDisabled={busy||readOnly} onPress={publish}><Upload className="h-4 w-4"/>发布</Button>
     <Button variant="secondary" isDisabled={busy} onPress={()=>{
      try {
       const value=parseCatalog(json?text:serialized);
       install(value,null,`${title.trim()||'未命名配置'} 副本`,readOnly?(draft?.id??null):source);
       setSaved('');
       setNotice('已复制为新草稿，保存后会出现在左侧列表。');
      } catch(reason) {setError(reason instanceof Error?reason.message:String(reason));}
     }}><CopyPlus className="h-4 w-4"/>复制</Button>
     <Button variant="secondary" isDisabled={busy||!draft||inUse} onPress={()=>{
      if(!draft||inUse)return;
      const id=draft.id;
      setConfirmation({title:'删除配置？',message:`删除配置 #${id} 后，配置将不再显示或可供绑定，未保存修改会丢弃，历史审计数据保留。`,confirmLabel:'删除配置',onConfirm:()=>{
       void run(async()=>{await routingApi.removeBundle(id);install(emptyCatalog(),null,'',null);await refresh();setNotice(`配置 #${id} 已删除。`);});
      }});     }}><Trash2 className={`h-4 w-4 ${styles.danger}`}/>删除</Button>
    </div>
    <p className={styles.hint}>发布不会自动改绑分组；已发布配置只读。实际生成入口仍待接通。</p>
    {json?<label className={styles.editorDSL}>Bundle DSL（JSON）<textarea value={text} spellCheck={false} readOnly={busy||readOnly} onChange={event=>setText(event.target.value)}/></label>:<>
     <Tabs aria-label="配置项" selectedKey={section} isDisabled={busy} onSelectionChange={key=>selectSection(key as Section)} className="ag-segmented-tabs ag-segmented-tabs-compact"><Tabs.List>{sections.map(s=><Tabs.Tab key={s.key} id={s.key}><Tabs.Indicator/>{s.label}</Tabs.Tab>)}</Tabs.List></Tabs>
     <div className={styles.editorScroll}>
       <fieldset disabled={busy||readOnly} className={styles.content}>
        {section==='rules'&&<RulesPanel catalog={catalog} onChange={setCatalog} disabled={busy||readOnly}/>}
        {section==='models'&&<ModelsPanel catalog={catalog} onChange={setCatalog} disabled={busy||readOnly}/>}
        {section==='channels'&&<ChannelsPanel catalog={catalog} platforms={platforms} platformName={platformName} onChange={setCatalog} disabled={busy||readOnly}/>}
        {section==='targets'&&<TargetsPanel catalog={catalog} onChange={setCatalog} disabled={busy||readOnly}/>}
       </fieldset>
     </div>
    </>}
   </section>
  </div>
 </div></CommonModal>
 <AlertDialog isOpen={confirmation!==null} onOpenChange={open=>{if(!open)setConfirmation(null);}}>
  <DialogTriggerShim />
  <AlertDialog.Backdrop>
   <AlertDialog.Container placement="center" size="sm">
    <AlertDialog.Dialog className="ag-elevation-modal">
     <AlertDialog.Header>
      <AlertDialog.Icon status="warning" />
      <AlertDialog.Heading>{confirmation?.title}</AlertDialog.Heading>
     </AlertDialog.Header>
     <AlertDialog.Body>{confirmation?.message}</AlertDialog.Body>
     <AlertDialog.Footer>
      <Button variant="secondary" onPress={()=>setConfirmation(null)}>{confirmation?.cancelLabel??'取消'}</Button>
      <Button variant="danger" onPress={()=>{const action=confirmation?.onConfirm;setConfirmation(null);action?.();}}>{confirmation?.confirmLabel??'确认删除'}</Button>
     </AlertDialog.Footer>
    </AlertDialog.Dialog>
   </AlertDialog.Container>
  </AlertDialog.Backdrop>
 </AlertDialog></RoutingConfirmationContext.Provider>;
}
