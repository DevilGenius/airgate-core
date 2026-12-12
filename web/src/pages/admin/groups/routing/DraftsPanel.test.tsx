import {fireEvent,render,screen} from '@testing-library/react';
import {describe,it,expect,vi} from 'vitest';
import {DraftsPanel,routingConfigRows} from './DraftsPanel';
import {GroupsPanel} from './GroupsPanel';
const published={id:12,revision:1,state:'published',title:'Complete Bundle',base_bundle_id:null,updated_at:''};
describe('bundle selection',()=>{
 it('lists complete bundles and protects published content',()=>{
  const onLoad=vi.fn();render(<DraftsPanel rows={routingConfigRows([{...published,id:13,state:'draft'}],[published])} bindings={[{group_id:1,bundle_id:12,revision:1}]} busy={false} onLoad={onLoad} onRefresh={vi.fn()} onNew={vi.fn()}/>);
  expect(screen.getByText(/已发布 · 使用中/)).toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'删除配置 12'})).not.toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'删除配置 13'})).not.toBeInTheDocument();
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#12/}).closest('article')).toHaveAttribute('data-state','active');
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#13/}).closest('article')).toHaveAttribute('data-state','draft');
  fireEvent.click(screen.getByRole('button',{name:/Complete Bundle\s*#12/}));expect(onLoad).toHaveBeenCalledWith(published);
 });
 it('allows unbinding but not a new binding when validation failed',()=>{
  render(<GroupsPanel bundleID={12} groups={[{id:1,name:'Assigned',platform:'openai'},{id:2,name:'Other',platform:'openai'}]}
   bindings={[{group_id:1,bundle_id:12,revision:1}]} bundles={[{...published,validation_status:'failed'}]} platformName={()=>''} onBind={vi.fn()}/>);
  expect(screen.getByRole('checkbox',{name:/Assigned/})).toBeEnabled();
  expect(screen.getByRole('checkbox',{name:/Other/})).toBeDisabled();
 });
 it('saves a binding change when the group card is toggled',()=>{
  const onBind=vi.fn();render(<GroupsPanel bundleID={published.id} groups={[{id:1,name:'Group',platform:'openai'}]}
   bindings={[{group_id:1,bundle_id:12,revision:1}]} bundles={[published]} platformName={()=>'OpenAI'} onBind={onBind}/>);
  const group = screen.getByRole('checkbox', {name:/Group/});
  expect(group).toBeChecked();
  fireEvent.click(group);
  expect(onBind).toHaveBeenCalledExactlyOnceWith([{group_id:1,action:'unbind'}]);
 });
});
