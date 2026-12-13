import { useState, type ReactNode } from 'react';
import { Button, SearchField } from '@heroui/react';
import { Plus } from 'lucide-react';
import type { RoutingCatalog } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';

export interface CatalogPanelProps {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled: boolean;
  order?: number[];
  selectedIndex: number;
  onSelect: (index: number) => void;
}

interface Entry {
  key: string;
  title?: string;
  summary: string;
  inactive?: boolean;
}

export function CatalogSection({ title, description, entries, order, singleLine = false, selectedIndex, onSelect, addLabel, onAdd, shortcut, actions, empty, children }: {
  title: string;
  description: string;
  entries: Entry[];
  order?: number[];
  singleLine?: boolean;
  selectedIndex: number;
  onSelect: (index: number) => void;
  actions?: ReactNode;
  addLabel?: string;
  shortcut?: { label: string; onPress: () => void };
  onAdd?: () => void;
  empty: string;
  children: ReactNode;
}) {
  const [filter, setFilter] = useState('');
  const term = filter.trim().toLowerCase();
  const visible = (order ?? entries.map((_, index) => index)).filter((index) => {
    if (!term) return true;
    const entry = entries[index]!;
    return `${entry.key} ${entry.title ?? ''} ${entry.summary}`.toLowerCase().includes(term);
  });

  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <h3>{title} <span className={styles.badge}>{entries.length}</span></h3>
          <p className={styles.hint}>{description}</p>
        </div>
        {actions}
        {onAdd && <div className={styles.row}>
          {shortcut && <Button size="sm" variant="ghost" onPress={() => { setFilter(''); shortcut.onPress(); }}>
            <Plus aria-hidden="true" size={16} /> {shortcut.label}
          </Button>}
          <Button size="sm" variant="secondary" onPress={() => { setFilter(''); onAdd(); }}>
            <Plus aria-hidden="true" size={16} /> {addLabel}
          </Button>
        </div>}
      </div>
      {!entries.length ? <p className={styles.empty}>{empty}</p> : (
        <div className={styles.catalogLayout}>
          <div className={styles.catalogNav}>
            <SearchField fullWidth className={styles.catalogSearch} aria-label={`搜索${title}`} value={filter} onChange={setFilter}>
              <SearchField.Group className={styles.catalogSearchGroup}>
                <SearchField.SearchIcon />
                <SearchField.Input placeholder="搜索名称或标识" />
                {filter && <SearchField.ClearButton aria-label="清空搜索" />}
              </SearchField.Group>
            </SearchField>
            <ul className={styles.catalogList} aria-label={`${title}列表`}>
              {visible.map((index) => {
                const entry = entries[index]!;
                const name = entry.title || entry.key || '未命名';
                const details = singleLine ? [name, entry.key !== name && entry.key, entry.summary].filter(Boolean).join(' · ') : undefined;
                return (
                  <li key={index} title={details}>
                    <Button variant="ghost" className={styles.catalogItem} aria-pressed={index === selectedIndex}
                      data-single-line={singleLine || undefined} aria-label={details}
                      data-inactive={entry.inactive || undefined} onPress={() => onSelect(index)}>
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
          </div>
          <div className={styles.catalogDetail} key={selectedIndex}>{children}</div>
        </div>
      )}
    </section>
  );
}
