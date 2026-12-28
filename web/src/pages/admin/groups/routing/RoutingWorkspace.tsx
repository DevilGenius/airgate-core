import { useEffect, useMemo, useRef, useState } from 'react';
import { TextArea } from '@heroui/react';
import { ChevronRight, GitBranch } from 'lucide-react';
import type { RoutingBinding, RoutingBindingChange, RoutingCatalog, RoutingDraftSummary } from '../../../../shared/api/routing';
import { routesOf, uniqueKey } from '../routingEditor';
import { layerForModel } from './imageRouting';
import styles from '../RoutingConfigModal.module.css';
import { CatalogTrigger, type CatalogSelection, type Collection } from './CatalogSection';
import { ToolPolicyPanel } from './ToolPolicyPanel';
import { ContractsPanel } from './ContractsPanel';
import { GroupsPanel } from './GroupsPanel';
import { ModelsPanel } from './ModelsPanel';
import { OrchestrationPanel } from './OrchestrationPanel';
import { PreviewPanel } from './PreviewPanel';
import { RequestsPanel } from './RequestsPanel';
import type { RoutingGroupList } from './types';

const steps = [
  { key: 'requests', label: '请求模型', hint: '请求名、分组绑定与预览' },
  { key: 'layers', label: '线路编排', hint: '设置顺位与重试' },
  { key: 'tools', label: '工具策略', hint: '计费、移除或拒绝' },
  { key: 'contracts', label: '模型路由接口', hint: '筛选条件 · 可选' },
  { key: 'models', label: '实际模型', hint: '登记模型与成本' },
] as const;
export type RoutingView = typeof steps[number]['key'];
export const firstRoutingView = steps[0].key;

interface WorkspaceProps {
  selection: CatalogSelection;
  catalog: RoutingCatalog;
  bindings: RoutingBinding[];
  bundles: RoutingDraftSummary[];
  bindingBundleID: number | null;
  groupList?: RoutingGroupList;
  onRetryGroups: () => void;
  onBind: (changes: RoutingBindingChange[]) => void;
  view: RoutingView;
  dsl: boolean;
  onNavigate: (view: RoutingView) => void;
  onChange: (catalog: RoutingCatalog) => void;
  busy: boolean;
  text: string;
  onTextChange: (text: string) => void;
  platforms: string[];
  platformName: (platform: string) => string;
}

function WritingSteps({ view, dsl, busy, onNavigate, catalog }: Pick<WorkspaceProps, 'view' | 'dsl' | 'busy' | 'onNavigate' | 'catalog'>) {
  const activeLines = useMemo(() => catalog.requests.reduce((total, item) =>
    total + routesOf(item).filter((route) => !route.disabled).length, 0), [catalog.requests]);
  const counts: Partial<Record<RoutingView, string>> = {};
  if (catalog.tool_policies) counts.tools = `${Object.keys(catalog.tool_policies).length} 条策略`;
  if (catalog.models.length) counts.models = `${catalog.models.length} 个模型`;
  if (catalog.contracts.length) counts.contracts = `${catalog.contracts.length} 个接口`;
  if (catalog.requests.length) {
    counts.requests = `${catalog.requests.length} 个请求名`;
    counts.layers = `${activeLines} 条启用线路`;
  }
  return <nav aria-label="编写步骤" className={styles.steps}>
    <ol>
      {steps.map(({ key, label, hint }, i) => (
        <li key={key}>
          <button type="button" aria-current={!dsl && view === key ? 'step' : undefined} disabled={busy}
            aria-label={`第 ${i + 1} 步：${label}`} onClick={() => onNavigate(key)}>
            <span className={styles.stepNumber}>{i + 1}</span>
            <span className={styles.stepText}>
              <strong>{label}{key === 'layers' && <GitBranch aria-hidden="true" size={14} />}</strong>
              <small>{dsl ? hint : counts[key] ?? hint}</small>
            </span>
          </button>
          {i < steps.length - 1 && <ChevronRight aria-hidden="true" size={14} />}
        </li>
      ))}
    </ol>
  </nav>;
}

export function RoutingWorkspace({ catalog, selection, bindings, bundles, bindingBundleID, groupList, onRetryGroups, onBind, view, dsl, onNavigate, onChange, busy, text, onTextChange, platforms, platformName }: WorkspaceProps) {
  const { order: { models }, selected, select } = selection;
  const activeRequestKey = catalog.requests[selection.indexOf('requests')]?.key ?? '';
  const [previewFocusSeq, setPreviewFocusSeq] = useState(0);
  const bindingSection = useRef<HTMLElement>(null);
  const previewSection = useRef<HTMLElement>(null);
  const jumpToPreview = useRef(false);

  useEffect(() => {
    if (view === 'requests' && jumpToPreview.current) {
      jumpToPreview.current = false;
      previewSection.current?.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' });
      previewSection.current?.focus();
    }
  }, [view, previewFocusSeq]);

  function open(collection: Collection, index?: number) {
    if (index !== undefined) select(collection, index);
    onNavigate(collection);
  }

  function preview() {
    setPreviewFocusSeq((seq) => seq + 1);
    jumpToPreview.current = true;
    onNavigate('requests');
  }

  function addAlias(model: string) {
    const keys = new Set(catalog.requests.map((item) => item.key));
    const key = keys.has(model) ? uniqueKey(model, keys) : model;
    onChange({ ...catalog, requests: [...catalog.requests, { key, price_model: key === model ? undefined : model, layers: [layerForModel(model, catalog.models)] }] });
    open('requests', catalog.requests.length);
  }

  function panelProps(collection: Collection) {
    const selectedIndex = selection.indexOf(collection);
    return {
      catalog, disabled: busy, selectedIndex,
      picker: <CatalogTrigger catalog={catalog} collection={collection} selection={selection} disabled={busy} />,
      onChange: (next: RoutingCatalog) => {
        // Pin the first selection before a rename can move it down the list.
        if (selection.order[collection] && selected[collection] === undefined) select(collection, selectedIndex);
        onChange(next);
      },
      onSelect: (index: number) => select(collection, index),
    };
  }

  return (
    <div className={styles.workspace}>
      <WritingSteps view={view} dsl={dsl} busy={busy} catalog={catalog} onNavigate={onNavigate} />
      {dsl ? <label className={styles.editorDSL}>
        <strong>Bundle DSL（JSON）</strong>
        <p className={styles.hint}>编辑整份配置。点击图形化或任一步骤时会校验 DSL，格式错误时保留原文。</p>
        <TextArea fullWidth className={styles.dslInput} value={text} spellCheck={false} aria-label="Bundle DSL（JSON）" readOnly={busy} onChange={(event) => onTextChange(event.target.value)} />
      </label> : (
        <div key={view} className={styles.editorScroll}>
          {view === 'requests' && <RequestsPanel {...panelProps('requests')} modelOrder={models}
            onManageContracts={(index) => open('contracts', index)} onOpenModels={(index) => open('models', index)}
            onArrange={() => onNavigate('layers')} onPreview={preview}
            onShowBindings={() => {
              bindingSection.current?.scrollIntoView({ behavior: 'smooth', block: 'start' });
              bindingSection.current?.focus({ preventScroll: true });
            }}
            footer={<>
              <section ref={bindingSection} tabIndex={-1} className={styles.card} aria-label="分组绑定">
                <h3 className={styles.bindingTitle}>分组绑定</h3>
                {bindingBundleID === null ? <p className={styles.hint}>草稿可直接预览。点击左侧配置旁的发布图标，发布后即可绑定分组。</p>
                  : groupList && !groupList.error && <>
                    <p className={styles.hint}>绑定整份已发布配置，不限于当前请求模型。勾选或取消后立即保存。</p>
                    <GroupsPanel bundleID={bindingBundleID} groups={groupList.items} bindings={bindings} bundles={bundles}
                      disabled={busy} onBind={onBind} />
                  </>}
              </section>
              <section ref={previewSection} tabIndex={-1} aria-label="路由预览" className={styles.previewCard}>
                <PreviewPanel catalog={catalog} model={activeRequestKey} groupList={groupList} bindings={bindings} bundles={bundles} onRetryGroups={onRetryGroups} />
              </section>
            </>} />}
          {view === 'layers' && <OrchestrationPanel {...panelProps('requests')} modelOrder={models}
            platforms={platforms} platformName={platformName} onOpenRequests={() => open('requests')} onPreview={preview} />}
          {view === 'tools' && <ToolPolicyPanel value={catalog.tool_policies} disabled={busy}
            onChange={(tool_policies) => onChange({ ...catalog, tool_policies })} />}
          {view === 'contracts' && <ContractsPanel {...panelProps('contracts')} onOpenRequest={(index) => open('requests', index)} />}
          {view === 'models' && <ModelsPanel {...panelProps('models')}
            onOpenRequest={(index) => open('requests', index)} onAddAlias={addAlias} />}
        </div>
      )}
    </div>
  );
}
