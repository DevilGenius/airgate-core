import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Button, Tabs, TextArea } from '@heroui/react';
import { ArrowRight, Braces, Boxes, GitBranch, ListChecks, Network } from 'lucide-react';
import type { RoutingBinding, RoutingBindingChange, RoutingCatalog, RoutingDraftSummary } from '../../../../shared/api/routing';
import { modelOrder, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { ChannelsPanel } from './ChannelsPanel';
import { ContractsPanel } from './ContractsPanel';
import { GroupsPanel } from './GroupsPanel';
import { ModelsPanel } from './ModelsPanel';
import { PreviewPanel } from './PreviewPanel';
import { RequestsPanel } from './RequestsPanel';
import type { RoutingGroupList } from './types';

type Collection = 'models' | 'requests' | 'contracts' | 'channels';
export type RoutingView = 'overview' | Collection | 'json';

const tabs = [
  { key: 'overview', label: '概览' },
  { key: 'requests', label: '请求模型' },
  { key: 'models', label: '实际模型' },
  { key: 'contracts', label: '模型路由接口' },
  { key: 'channels', label: '共享渠道' },
  { key: 'json', label: '高级 JSON' },
] as const;

function RoutingOverview({ catalog, onNavigate, onPreview, busy, published, bindingsPanel, previewPanel }: {
  catalog: RoutingCatalog;
  onNavigate: (view: RoutingView) => void;
  onPreview: () => void;
  busy: boolean;
  published: boolean;
  bindingsPanel: ReactNode;
  previewPanel: ReactNode;
}) {
  const activeLines = catalog.targets.filter((target) => target.enabled).length;
  const next = !catalog.models.length ? 'models' : !catalog.channels.some((channel) => channel.enabled) ? 'channels'
    : !activeLines ? 'models' : !catalog.requests.length ? 'requests' : null;
  const nextLabel = next ? { models: catalog.models.length ? '配置执行线路' : '添加实际模型', channels: '配置共享渠道', requests: '配置请求模型' }[next] : '预览路由';
  const steps = [
    { key: 'requests', icon: GitBranch, title: '请求模型', count: `${catalog.requests.length} 个请求名`, description: '设置请求名、首选和回退模型。默认跟随渠道选号。' },
    { key: 'models', icon: Boxes, title: '实际模型', count: `${catalog.models.length} 个模型 · ${activeLines} 条启用线路`, description: '管理模型售价和接入线路。从模型详情可直接添加请求别名。' },
    { key: 'contracts', icon: ListChecks, title: '模型路由接口', count: `${catalog.contracts.length} 个接口`, description: '按能力、成功率和降智检测结果筛选上游。' },
    { key: 'channels', icon: Network, title: '共享渠道', count: `${catalog.channels.length} 个渠道`, description: 'OAuth 按平台共享，API Key 按地址分池。三协议自动桥接。' },
  ] as const;
  return (
    <section className={styles.overview}>
      {!published && <div className={styles.overviewIntro}>
        <div>
          <h3>配置概览</h3>
          <p>先配置实际模型与接入线路，再决定客户端能请求哪些名称。</p>
        </div>
        <Button variant="primary" isDisabled={busy} onPress={() => next ? onNavigate(next) : onPreview()}>
          {nextLabel} <ArrowRight aria-hidden="true" size={16} />
        </Button>
      </div>}
      <div className={styles.overviewGrid}>
        {steps.map(({ key, icon: Icon, title, count, description }) => (
          <Button variant="ghost" className={styles.overviewCard} key={key} isDisabled={busy} onPress={() => onNavigate(key)}>
            <span className={styles.overviewIcon}><Icon aria-hidden="true" size={19} /></span>
            <span><strong>{title}</strong><small>{count}</small></span>
            <ArrowRight className={styles.overviewArrow} aria-hidden="true" size={15} />
            <span className={styles.overviewDescription}>{description}</span>
          </Button>
        ))}
      </div>
      <section className={styles.card} aria-label="分组绑定">
        <h3 className={styles.bindingTitle}>分组绑定</h3>
        {bindingsPanel}
      </section>
      {previewPanel}
    </section>
  );
}

export function RoutingWorkspace({ catalog, bindings, bundles, bindingBundleID, groupList, onRetryGroups, onBind, view, onNavigate, onChange, busy, published, text, onTextChange, platforms, platformName }: {
  catalog: RoutingCatalog;
  bindings: RoutingBinding[];
  bundles: RoutingDraftSummary[];
  bindingBundleID: number | null;
  groupList?: RoutingGroupList;
  onRetryGroups: () => void;
  onBind: (changes: RoutingBindingChange[]) => void;
  view: RoutingView;
  onNavigate: (view: RoutingView) => void;
  onChange: (catalog: RoutingCatalog) => void;
  busy: boolean;
  published: boolean;
  text: string;
  onTextChange: (text: string) => void;
  platforms: string[];
  platformName: (platform: string) => string;
}) {
  const [selected, setSelected] = useState<Partial<Record<Collection, number>>>({});
  const models = useMemo(() => modelOrder(catalog.models), [catalog.models]);
  const requests = useMemo(() => modelOrder(catalog.requests), [catalog.requests]);
  const [previewModel, setPreviewModel] = useState('');
  const previewSection = useRef<HTMLElement>(null);
  const jumpToPreview = useRef(false);

  function focusPreview() {
    previewSection.current?.focus();
  }

  useEffect(() => {
    if (view === 'overview' && jumpToPreview.current) {
      jumpToPreview.current = false;
      focusPreview();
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
    onChange({ ...catalog, requests: [...catalog.requests, { key, models: [model] }] });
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
    <Tabs aria-label="配置项" className={styles.workspace} selectedKey={view} isDisabled={busy} onSelectionChange={(key) => onNavigate(key as RoutingView)}>
      <Tabs.ListContainer className={`${styles.workspaceNav} ag-segmented-tabs ag-segmented-tabs-compact`}>
        <Tabs.List>
          {tabs.map((tab) => (
            <Tabs.Tab key={tab.key} id={tab.key}>
              <Tabs.Indicator />
              {tab.key === 'json' && <Braces size={15} aria-hidden="true" />}
              {tab.label}
            </Tabs.Tab>
          ))}
        </Tabs.List>
      </Tabs.ListContainer>
      <Tabs.Panel key={view} id={view} className={view === 'overview' ? styles.overviewPanel : styles.editorScroll}>
        {view === 'overview' && <RoutingOverview catalog={catalog} onNavigate={onNavigate} onPreview={focusPreview}
          busy={busy} published={published} bindingsPanel={bindingBundleID !== null && groupList && !groupList.error ? (
            <GroupsPanel bundleID={bindingBundleID} groups={groupList.items} bindings={bindings} bundles={bundles}
              platformName={platformName} disabled={busy} onBind={onBind} />
          ) : null} previewPanel={(
            <section ref={previewSection} tabIndex={-1} aria-label="路由预览" className={styles.previewCard}>
              <PreviewPanel catalog={catalog} requestOrder={requests} groupList={groupList} onRetryGroups={onRetryGroups} initialModel={previewModel} />
            </section>
          )} />}
        {view === 'models' && <ModelsPanel {...panelProps('models')} onManageChannels={(index) => open('channels', index)}
          onOpenRequest={(index) => open('requests', index)} onAddAlias={addAlias} />}
        {view === 'requests' && <RequestsPanel {...panelProps('requests')} modelOrder={models} onManageContracts={(index) => open('contracts', index)}
          onOpenModels={() => open('models')} onPreview={preview} />}
        {view === 'contracts' && <ContractsPanel {...panelProps('contracts')} onOpenRequest={(index) => open('requests', index)} />}
        {view === 'channels' && <ChannelsPanel {...panelProps('channels')} platforms={platforms} platformName={platformName}
          onOpenModel={(index) => open('models', index)} />}
        {view === 'json' && <label className={styles.editorDSL}>
          <strong>Bundle DSL（JSON）</strong>
          <p className={styles.hint}>用于批量导入或调整高级设置。返回图形界面或保存时会检查 JSON 格式，错误内容不会丢失。</p>
          <TextArea fullWidth className={styles.dslInput} value={text} spellCheck={false} aria-label="Bundle DSL（JSON）" readOnly={busy} onChange={(event) => onTextChange(event.target.value)} />
        </label>}
      </Tabs.Panel>
    </Tabs>
  );
}
