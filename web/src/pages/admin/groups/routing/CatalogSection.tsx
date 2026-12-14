import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Button, SearchField } from '@heroui/react';
import { ChevronRight, Trash2, X } from 'lucide-react';
import type { RoutingCatalog, RoutingRequest } from '../../../../shared/api/routing';
import { mapRoutes, modelOrder, removeModel, routesOf } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { useRoutingConfirmation } from './Confirmation';
import { replaceAt } from './Fields';

const titles = { models: '实际模型', requests: '请求模型', contracts: '模型路由接口' };
export type Collection = keyof typeof titles;

export interface CatalogPanelProps {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled: boolean;
  picker: ReactNode;
  selectedIndex: number;
  onSelect: (index: number) => void;
}

// The sidebar and the editor both address the original arrays, not their
// filtered or sorted positions. Requests and orchestration share one cursor.
export function useCatalogSelection(catalog: RoutingCatalog) {
  const [selected, setSelected] = useState<Partial<Record<Collection, number>>>({});
  const [pickerOpen, setPickerOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const pickerID = useId();
  const models = useMemo(() => modelOrder(catalog.models), [catalog.models]);
  const requests = useMemo(() => modelOrder(catalog.requests), [catalog.requests]);
  const order = { models, requests, contracts: undefined };
  function select(collection: Collection, index: number) {
    setSelected((current) => ({ ...current, [collection]: index }));
  }
  function indexOf(collection: Collection) {
    return Math.min(selected[collection] ?? order[collection]?.[0] ?? 0, Math.max(0, catalog[collection].length - 1));
  }
  function reset() {
    setSelected({});
    setPickerOpen(false);
  }
  return { order, selected, select, indexOf, reset, pickerOpen, setPickerOpen, trigger, pickerID };
}

export type CatalogSelection = ReturnType<typeof useCatalogSelection>;

export function requestSummary(request: RoutingRequest) {
  if (!request.layers.length) return '尚未配置线路，请点击「编排线路」添加。';
  const active = request.layers.map(({ routes }) => routes.filter((route) => !route.disabled).length).filter(Boolean);
  if (!active.length) return '无启用线路';
  const count = active.reduce((sum, n) => sum + n, 0);
  return `${count} 条启用线路` + (active.length < count ? ` · ${active.length} 个顺位` : '');
}

interface Entry {
  key: string;
  title?: string;
  summary: string;
  inactive?: boolean;
  status?: 'active' | 'inactive';
  linkedCount?: number;
}

function modelEnabledMap(catalog: RoutingCatalog) {
  return new Map(catalog.models.map((item) => [item.key, item.enabled]));
}

function isRequestActive(request: RoutingRequest, enabledModels: Map<string, boolean>) {
  return routesOf(request).some((route) => !route.disabled && enabledModels.get(route.model) !== false);
}

function itemStatus(catalog: RoutingCatalog, collection: Collection, index: number): 'active' | 'inactive' | undefined {
  if (collection === 'models') {
    const model = catalog.models[index];
    return model ? (model.enabled ? 'active' : 'inactive') : undefined;
  }
  if (collection === 'requests') {
    const request = catalog.requests[index];
    return request ? (isRequestActive(request, modelEnabledMap(catalog)) ? 'active' : 'inactive') : undefined;
  }
  return undefined;
}

function catalogEntries(catalog: RoutingCatalog, collection: Collection): Entry[] {
  if (collection === 'requests') {
    const enabledModels = modelEnabledMap(catalog);
    return catalog.requests.map((item) => {
      const active = isRequestActive(item, enabledModels);
      return { key: item.key, summary: requestSummary(item), inactive: !active, status: active ? 'active' : 'inactive' };
    });
  }
  const counts = new Map<string, number>();
  if (collection === 'contracts') {
    for (const { contract } of catalog.requests) {
      if (contract) counts.set(contract, (counts.get(contract) ?? 0) + 1);
    }
    return catalog.contracts.map(({ key }) => {
      const linkedCount = counts.get(key) ?? 0;
      return { key, summary: `${linkedCount} 个请求引用`, linkedCount };
    });
  }
  for (const request of catalog.requests) {
    for (const { model } of routesOf(request)) counts.set(model, (counts.get(model) ?? 0) + 1);
  }
  return catalog.models.map((item) => ({
    key: item.key, title: item.display_name, inactive: !item.enabled, status: item.enabled ? 'active' : 'inactive',
    summary: `${counts.get(item.key) ?? 0} 条线路${item.enabled ? '' : ' · 已停用'}`,
  }));
}

export function CatalogTrigger({ catalog, collection, selection, disabled }: {
  catalog: RoutingCatalog;
  collection: Collection;
  selection: CatalogSelection;
  disabled: boolean;
}) {
  const index = selection.indexOf(collection);
  const item = catalog[collection][index];
  if (!item) return null;
  const name = (collection === 'models' && catalog.models[index]?.display_name) || item.key || '未命名';
  const status = itemStatus(catalog, collection, index);
  return <button type="button" ref={selection.trigger} className={styles.catalogTrigger} disabled={disabled}
    data-status={status}
    aria-label={`选择${titles[collection]}`} title={`选择${titles[collection]} · ${name}${status === 'inactive' ? '（未启用）' : ''}`}
    aria-expanded={selection.pickerOpen} aria-controls={selection.pickerOpen ? selection.pickerID : undefined}
    onClick={() => selection.setPickerOpen(!selection.pickerOpen)}>
    {status && <span className={styles.catalogStatusDot} aria-hidden="true" />}
    <span className={styles.catalogTriggerLabel}>{name}</span>
    <ChevronRight size={14} aria-hidden="true" />
  </button>;
}

export function CatalogSidebar({ catalog, collection, selection, disabled, paused, onChange }: {
  catalog: RoutingCatalog;
  collection: Collection;
  selection: CatalogSelection;
  disabled?: boolean;
  paused?: boolean;
  onChange?: (next: RoutingCatalog) => void;
}) {
  const confirm = useRoutingConfirmation();
  const title = titles[collection];
  const selectedIndex = selection.indexOf(collection);
  const entries = useMemo(() => catalogEntries(catalog, collection), [catalog, collection]);
  const [filter, setFilter] = useState('');
  const panel = useRef<HTMLElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const selectedItem = useRef<HTMLLIElement>(null);
  const { trigger, setPickerOpen } = selection;
  function dismiss() {
    setPickerOpen(false);
    trigger.current?.focus({ preventScroll: true });
  }
  function toggleModel(index: number, enabled: boolean) {
    if (!onChange || disabled) return;
    const model = catalog.models[index];
    if (!model) return;
    onChange({
      ...catalog,
      models: replaceAt(catalog.models, index, { ...model, enabled }),
      requests: enabled ? catalog.requests : catalog.requests.map((request) =>
        mapRoutes(request, (r) => r.model === model.key ? { ...r, disabled: true } : r),
      ),
    });
  }
  function removeItem(index: number) {
    if (!onChange || disabled) return;
    const adjustSelection = () => {
      const current = selection.selected[collection];
      if (current !== undefined && index < current) selection.select(collection, current - 1);
    };
    if (collection === 'models') {
      const model = catalog.models[index];
      if (!model) return;
      confirm({
        title: '删除实际模型？',
        message: `将删除「${model.key}」及其线路和仅路由到该模型的请求名。其他请求会移除此路由目标，引用的售价将保留为自定义售价。`,
        confirmLabel: '删除模型',
        onConfirm: () => {
          adjustSelection();
          onChange(removeModel(catalog, index));
        },
      });
      return;
    }
    if (collection === 'requests') {
      const request = catalog.requests[index];
      if (!request) return;
      confirm({
        title: '移除请求名？',
        message: `将移除「${request.key}」和它的全部编排，不影响其他请求名。`,
        confirmLabel: '移除请求名',
        onConfirm: () => {
          adjustSelection();
          onChange({ ...catalog, requests: catalog.requests.filter((_, i) => i !== index) });
        },
      });
      return;
    }
    const contract = catalog.contracts[index];
    if (!contract) return;
    confirm({
      title: '删除模型路由接口？',
      message: `将删除未被引用的接口「${contract.key}」。`,
      confirmLabel: '删除接口',
      onConfirm: () => {
        adjustSelection();
        onChange({ ...catalog, contracts: catalog.contracts.filter((_, i) => i !== index) });
      },
    });
  }
  useLayoutEffect(() => {
    search.current?.focus({ preventScroll: true });
    selectedItem.current?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, []);
  useEffect(() => {
    if (paused) return;
    function outside(event: Event) {
      const target = event.target;
      if (target instanceof Element && target.closest('[role="alertdialog"], [data-slot="alert-dialog-backdrop"]')) return;
      if (target instanceof Node && !panel.current?.contains(target) && !trigger.current?.contains(target)) setPickerOpen(false);
    }
    document.addEventListener('pointerdown', outside, true);
    document.addEventListener('focusin', outside, true);
    return () => {
      document.removeEventListener('pointerdown', outside, true);
      document.removeEventListener('focusin', outside, true);
    };
  }, [paused, trigger, setPickerOpen]);
  const term = filter.trim().toLowerCase();
  const visible = (selection.order[collection] ?? entries.map((_, index) => index)).filter((index) => {
    if (!term) return true;
    const entry = entries[index]!;
    return `${entry.key} ${entry.title ?? ''} ${entry.summary}`.toLowerCase().includes(term);
  });
  const singleLine = collection !== 'contracts';
  return (
    <section ref={panel} id={selection.pickerID} className={styles.catalogNav} aria-label={`选择${title}`}
      onKeyDownCapture={(event) => {
        if (event.key !== 'Escape') return;
        event.preventDefault();
        event.stopPropagation();
        dismiss();
      }}>
      <div className={styles.catalogSearchBar}>
        <SearchField fullWidth className={styles.catalogSearch} aria-label={`搜索${title}`} value={filter} onChange={setFilter}>
          <SearchField.Group className={styles.catalogSearchGroup}>
            <SearchField.SearchIcon />
            <SearchField.Input ref={search} placeholder={`搜索${title}（${entries.length}）`} />
            {filter && <SearchField.ClearButton aria-label="清空搜索" />}
          </SearchField.Group>
        </SearchField>
        <Button isIconOnly size="sm" variant="ghost" aria-label="关闭选择框" onPress={dismiss}><X size={16} /></Button>
      </div>
      <ul className={styles.catalogList} aria-label={`${title}列表`}>
        {visible.map((index) => {
          const entry = entries[index]!;
          const name = entry.title || entry.key || '未命名';
          const details = singleLine ? [name, entry.key !== name && entry.key, entry.summary].filter(Boolean).join(' · ') : undefined;
          const locked = collection === 'contracts' && (entry.linkedCount ?? 0) > 0;
          const removeAction = collection === 'models' ? '删除模型' : collection === 'requests' ? '移除请求名' : '删除接口';
          const removeHint = locked ? '先解除请求引用，才能删除接口。' : removeAction;
          return (
            <li key={index} className={styles.catalogRow} data-selected={index === selectedIndex}
              data-has-status={entry.status ? 'true' : undefined}
              ref={index === selectedIndex ? selectedItem : undefined} title={details}>
              {collection === 'models' && onChange && !disabled ? (
                <button type="button" role="switch" className={styles.catalogStatusToggle}
                  data-status={entry.status} aria-checked={!entry.inactive}
                  aria-label={entry.inactive ? `启用模型 ${entry.key || name}` : `停用模型 ${entry.key || name}`}
                  title={entry.inactive ? '点击启用模型' : '点击停用模型'}
                  onClick={() => toggleModel(index, !!entry.inactive)}>
                  <span className={styles.catalogStatusDot} aria-hidden="true" />
                </button>
              ) : entry.status ? (
                <span className={styles.catalogStatusStatic} data-status={entry.status} aria-hidden="true">
                  <span className={styles.catalogStatusDot} />
                </span>
              ) : null}
              <Button variant="ghost" className={styles.catalogItem} aria-pressed={index === selectedIndex}
                data-single-line={singleLine || undefined} aria-label={details}
                data-status={entry.status} data-inactive={entry.inactive || undefined}
                onPress={() => { selection.select(collection, index); dismiss(); }}>
                <strong>{name}</strong>
                {!singleLine && <span className={styles.catalogMeta}>
                  {entry.title && entry.title !== entry.key && <code>{entry.key}</code>}
                  <small>{entry.summary}</small>
                </span>}
              </Button>
              {onChange && !disabled && (
                <div className={styles.catalogRowActions}>
                  <span className={styles.catalogItemAction} title={removeHint}>
                    <Button isIconOnly size="sm" variant="ghost" className={styles.catalogRemoveIcon}
                      aria-label={`${removeAction} ${entry.key || name}`} isDisabled={locked}
                      onPress={() => removeItem(index)}>
                      <Trash2 aria-hidden="true" size={14} />
                    </Button>
                  </span>
                </div>
              )}
            </li>
          );
        })}
        {!visible.length && <li className={styles.hint}>没有匹配项。</li>}
      </ul>
    </section>
  );
}

export function CatalogSection({ title, description, count, picker, actions, empty, footer, children }: {
  picker: ReactNode;
  title: string;
  description: string;
  count: number;
  actions?: ReactNode;
  empty: string;
  footer?: ReactNode;
  children: ReactNode;
}) {
  const body = !count ? <p className={styles.empty}>{empty}</p> : (
    <div className={styles.catalogDetail}>{children}</div>
  );
  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <div className={styles.catalogHeading}>
            <h3>{title} <span className={styles.badge}>{count}</span></h3>
            {picker}
          </div>
          <p className={styles.hint}>{description}</p>
        </div>
        {actions}
      </div>
      {footer ? <div className={styles.catalogFlow}>{body}{footer}</div> : body}
    </section>
  );
}
