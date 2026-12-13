import { useEffect, useMemo, useRef, useState } from 'react';
import { TextArea } from '@heroui/react';
import { ChevronRight, GitBranch } from 'lucide-react';
import type { RoutingBinding, RoutingBindingChange, RoutingCatalog, RoutingDraftSummary } from '../../../../shared/api/routing';
import { modelOrder, newLayer, routesOf, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { ContractsPanel } from './ContractsPanel';
import { GroupsPanel } from './GroupsPanel';
import { MembersPanel } from './MembersPanel';
import { ModelsPanel } from './ModelsPanel';
import { OrchestrationPanel } from './OrchestrationPanel';
import { PreviewPanel } from './PreviewPanel';
import { RequestsPanel } from './RequestsPanel';
import type { RoutingGroupList } from './types';

const steps = [
  { key: 'models', label: '实际模型', hint: '登记模型与成本' },
  { key: 'members', label: '分组凭证池', hint: '分配池与优先级' },
  { key: 'contracts', label: '模型路由接口', hint: '筛选条件 · 可选' },
  { key: 'requests', label: '请求模型', hint: '设置请求名与售价' },
  { key: 'layers', label: '顺位编排', hint: '安排线路与回退' },
  { key: 'overview', label: '预览与绑定', hint: '核对候选与分组' },
] as const;
export type RoutingView = typeof steps[number]['key'];
type Collection = 'models' | 'requests' | 'contracts';

interface WorkspaceProps {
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

export function RoutingWorkspace({ catalog, bindings, bundles, bindingBundleID, groupList, onRetryGroups, onBind, view, dsl, onNavigate, onChange, busy, text, onTextChange, platforms, platformName }: WorkspaceProps) {
  const [selected, setSelected] = useState<Partial<Record<Collection, number>>>({});
  const models = useMemo(() => modelOrder(catalog.models), [catalog.models]);
  const requests = useMemo(() => modelOrder(catalog.requests), [catalog.requests]);
  const [previewModel, setPreviewModel] = useState('');
  const previewSection = useRef<HTMLElement>(null);
  const jumpToPreview = useRef(false);

  useEffect(() => {
    if (view === 'overview' && jumpToPreview.current) {
      jumpToPreview.current = false;
      previewSection.current?.focus();
    }
  }, [view]);

  function select(collection: Collection, index: number) {
    setSelected((current) => ({ ...current, [collection]: index }));
  }

  function open(collection: Collection, index?: number) {
    if (index !== undefined) select(collection, index);
    onNavigate(collection);
  }

  function preview(model: string) {
    setPreviewModel(model);
    jumpToPreview.current = true;
    onNavigate('overview');
  }

  function addAlias(model: string) {
    const keys = new Set(catalog.requests.map((item) => item.key));
    const key = keys.has(model) ? uniqueKey(model, keys) : model;
    onChange({ ...catalog, requests: [...catalog.requests, { key, price_model: key === model ? undefined : model, layers: [newLayer(model)] }] });
    open('requests', catalog.requests.length);
  }

  function panelProps(collection: Collection) {
    const order = collection === 'models' ? models : collection === 'requests' ? requests : undefined;
    const selectedIndex = Math.min(selected[collection] ?? order?.[0] ?? 0, Math.max(0, catalog[collection].length - 1));
    return {
      catalog, disabled: busy, selectedIndex, order,
      onChange: (next: RoutingCatalog) => {
        // Pin the first selection before a rename can move it down the list.
        if (order && selected[collection] === undefined) select(collection, selectedIndex);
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
        <div key={view} className={view === 'overview' ? styles.overview : styles.editorScroll}>
          {view === 'models' && <ModelsPanel {...panelProps('models')}
            onOpenRequest={(index) => open('requests', index)} onAddAlias={addAlias} />}
          {view === 'members' && <MembersPanel groupList={groupList} onRetry={onRetryGroups} />}
          {view === 'contracts' && <ContractsPanel {...panelProps('contracts')} onOpenRequest={(index) => open('requests', index)} />}
          {view === 'requests' && <RequestsPanel {...panelProps('requests')} modelOrder={models}
            onManageContracts={(index) => open('contracts', index)} onOpenModels={() => open('models')}
            onArrange={() => onNavigate('layers')} onPreview={preview} />}
          {view === 'layers' && <OrchestrationPanel {...panelProps('requests')} modelOrder={models}
            platforms={platforms} platformName={platformName} onOpenRequests={() => open('requests')} onPreview={preview} />}
          {view === 'overview' && <>
            <section className={styles.card} aria-label="分组绑定">
              <h3 className={styles.bindingTitle}>分组绑定</h3>
              {bindingBundleID === null ? <p className={styles.hint}>草稿可直接预览。点击左侧配置旁的发布图标，发布后即可绑定分组。</p>
                : groupList && !groupList.error && <GroupsPanel bundleID={bindingBundleID} groups={groupList.items} bindings={bindings} bundles={bundles}
                  disabled={busy} onBind={onBind} />}
            </section>
            <section ref={previewSection} tabIndex={-1} aria-label="路由预览" className={styles.previewCard}>
              <PreviewPanel catalog={catalog} requestOrder={requests} groupList={groupList} onRetryGroups={onRetryGroups} initialModel={previewModel} />
            </section>
          </>}
        </div>
      )}
    </div>
  );
}
