import {fireEvent,render,screen} from '@testing-library/react';
import {describe,it,expect,vi} from 'vitest';
import {DraftsPanel,routingConfigRows} from './DraftsPanel';
import {GroupsPanel} from './GroupsPanel';
const published={id:12,revision:1,state:'published',title:'Complete Bundle',base_bundle_id:null,updated_at:''};
describe('bundle selection',()=>{
 it('lists complete bundles and protects published content',()=>{
  const onLoad=vi.fn();
  const onPublish=vi.fn();
  const onCopy=vi.fn();
  const onRemove=vi.fn();
  render(<DraftsPanel dirty={false} onRemove={onRemove} onCopy={onCopy} onPublish={onPublish} rows={routingConfigRows([{...published,id:13,state:'draft'}],[published])} bindings={[{group_id:1,bundle_id:12,revision:1}]} busy={false} onLoad={onLoad} onRefresh={vi.fn()} onNew={vi.fn()}/>);
  const publish = screen.getByRole('button', { name: '发布「Complete Bundle」 #13' });
  expect(screen.queryByRole('button', { name: '发布「Complete Bundle」 #12' })).not.toBeInTheDocument();
  fireEvent.click(publish);
  expect(onPublish).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 13 }));
  fireEvent.click(screen.getByRole('button', { name: '复制为草稿 #12' }));
  expect(onCopy).toHaveBeenCalledWith(published);
  fireEvent.click(screen.getByRole('button', { name: '复制为草稿 #13' }));
  expect(onCopy).toHaveBeenCalledWith(expect.objectContaining({ id: 13 }));
  expect(onLoad).not.toHaveBeenCalled();
  expect(screen.getByText(/已发布 · 使用中/)).toBeInTheDocument();
  expect(screen.getByRole('button',{name:'删除配置 #12'})).toBeDisabled();
  fireEvent.click(screen.getByRole('button',{name:'删除配置 #13'}));
  expect(onRemove).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 13 }));
  expect(onLoad).not.toHaveBeenCalled();
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#12/}).closest('article')).toHaveAttribute('data-state','active');
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#13/}).closest('article')).toHaveAttribute('data-state','draft');
  fireEvent.click(screen.getByRole('button',{name:/Complete Bundle\s*#12/}));expect(onLoad).toHaveBeenCalledWith(published);
 });
 it('allows unbinding but not a new binding when validation failed',()=>{
  render(<GroupsPanel bundleID={12} groups={[{id:1,name:'Assigned'},{id:2,name:'Other'}]}
   bindings={[{group_id:1,bundle_id:12,revision:1}]} bundles={[{...published,validation_status:'failed'}]} onBind={vi.fn()}/>);
  expect(screen.getByRole('checkbox',{name:/Assigned/})).toBeEnabled();
  expect(screen.getByRole('checkbox',{name:/Other/})).toBeDisabled();
 });
 it('saves a binding change when the group card is toggled',()=>{
  const onBind=vi.fn();render(<GroupsPanel bundleID={published.id} groups={[{id:1,name:'Group'}]}
   bindings={[{group_id:1,bundle_id:12,revision:1}]} bundles={[published]} onBind={onBind}/>);
  const group = screen.getByRole('checkbox', {name:/Group/});
  expect(group).toBeChecked();
  fireEvent.click(group);
  expect(onBind).toHaveBeenCalledExactlyOnceWith([{group_id:1,action:'unbind'}]);
 });
});
