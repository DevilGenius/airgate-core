import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Button, SearchField } from '@heroui/react';
import { ChevronDown, Plus, X } from 'lucide-react';
import type { RoutingCatalog, RoutingRequest } from '../../../../shared/api/routing';
import { modelOrder, routesOf } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';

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
}

function catalogEntries(catalog: RoutingCatalog, collection: Collection): Entry[] {
  if (collection === 'requests') {
    return catalog.requests.map((item) => ({ key: item.key, summary: requestSummary(item) }));
  }
  const counts = new Map<string, number>();
  if (collection === 'contracts') {
    for (const { contract } of catalog.requests) {
      if (contract) counts.set(contract, (counts.get(contract) ?? 0) + 1);
    }
    return catalog.contracts.map(({ key }) => ({ key, summary: `${counts.get(key) ?? 0} 个请求引用` }));
  }
  for (const request of catalog.requests) {
    for (const { model } of routesOf(request)) counts.set(model, (counts.get(model) ?? 0) + 1);
  }
  return catalog.models.map((item) => ({
    key: item.key, title: item.display_name, inactive: !item.enabled,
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
  return <button type="button" ref={selection.trigger} className={styles.catalogTrigger} disabled={disabled}
    aria-label={`选择${titles[collection]}`} title={`选择${titles[collection]} · ${name}`}
    aria-expanded={selection.pickerOpen} aria-controls={selection.pickerOpen ? selection.pickerID : undefined}
    onClick={() => selection.setPickerOpen(!selection.pickerOpen)}>
    <span>{name}</span><ChevronDown size={14} aria-hidden="true" />
  </button>;
}

export function CatalogSidebar({ catalog, collection, selection }: {
  catalog: RoutingCatalog;
  collection: Collection;
  selection: CatalogSelection;
}) {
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
  useLayoutEffect(() => {
    search.current?.focus({ preventScroll: true });
    selectedItem.current?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, []);
  useEffect(() => {
    function outside(event: Event) {
      const target = event.target;
      if (target instanceof Node && !panel.current?.contains(target) && !trigger.current?.contains(target)) setPickerOpen(false);
    }
    document.addEventListener('pointerdown', outside, true);
    document.addEventListener('focusin', outside, true);
    return () => {
      document.removeEventListener('pointerdown', outside, true);
      document.removeEventListener('focusin', outside, true);
    };
  }, [trigger, setPickerOpen]);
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
          return (
            <li key={index} ref={index === selectedIndex ? selectedItem : undefined} title={details}>
              <Button variant="ghost" className={styles.catalogItem} aria-pressed={index === selectedIndex}
                data-single-line={singleLine || undefined} aria-label={details}
                data-inactive={entry.inactive || undefined} onPress={() => { selection.select(collection, index); dismiss(); }}>
                <strong>{name}</strong>
                {!singleLine && <span className={styles.catalogMeta}>
                  {entry.title && entry.title !== entry.key && <code>{entry.key}</code>}
                  <small>{entry.summary}</small>
                </span>}
              </Button>
            </li>
          );
        })}
        {!visible.length && <li className={styles.hint}>没有匹配项。</li>}
      </ul>
    </section>
  );
}

export function CatalogSection({ title, description, count, picker, selectedIndex, addLabel, onAdd, actions, empty, children }: {
  picker: ReactNode;
  title: string;
  description: string;
  count: number;
  selectedIndex: number;
  actions?: ReactNode;
  addLabel?: string;
  onAdd?: () => void;
  empty: string;
  children: ReactNode;
}) {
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
        {onAdd && <Button size="sm" variant="secondary" onPress={onAdd}>
          <Plus aria-hidden="true" size={16} /> {addLabel}
        </Button>}
      </div>
      {!count ? <p className={styles.empty}>{empty}</p> : (
        <div className={styles.catalogDetail} key={selectedIndex}>{children}</div>
      )}
    </section>
  );
}
