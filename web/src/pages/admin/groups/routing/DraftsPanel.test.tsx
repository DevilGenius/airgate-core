import {fireEvent,render,screen} from '@testing-library/react';
import {describe,it,expect,vi} from 'vitest';
import {DraftsPanel} from './DraftsPanel';
import {GroupsPanel} from './GroupsPanel';
const published={id:12,revision:1,state:'published',title:'Complete Bundle',base_bundle_id:null,updated_at:''};
describe('bundle selection',()=>{
 it('lists complete bundles and protects published content',()=>{
  const onLoad=vi.fn();render(<DraftsPanel bundles={[published]} drafts={[{...published,id:13,state:'draft'}]} bindings={[{group_id:1,bundle_id:12,revision:1}]} onLoad={onLoad} onRefresh={vi.fn()} onNew={vi.fn()}/>);
  expect(screen.getByText(/已发布 · 使用中/)).toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'删除配置 12'})).not.toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'删除配置 13'})).not.toBeInTheDocument();
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#12/}).closest('article')).toHaveAttribute('data-state','active');
  expect(screen.getByRole('button',{name:/Complete Bundle\s*#13/}).closest('article')).toHaveAttribute('data-state','draft');
  fireEvent.click(screen.getByRole('button',{name:/Complete Bundle\s*#12/}));expect(onLoad).toHaveBeenCalledWith(12);
 });
 it('only binds published bundle IDs, never rules or drafts',()=>{
  const onBind=vi.fn();render(<GroupsPanel groups={[{id:1,name:'Group',platform:'openai'}]} bundles={[published,{...published,id:13,state:'draft'}]} bindings={[]} onBind={onBind}/>);
  expect(screen.getAllByRole('option')).toHaveLength(2);
  fireEvent.change(screen.getByRole('combobox'),{target:{value:'12'}});
  fireEvent.click(screen.getByRole('button',{name:'保存绑定'}));expect(onBind).toHaveBeenCalledWith(1,12,0);
 });
});
