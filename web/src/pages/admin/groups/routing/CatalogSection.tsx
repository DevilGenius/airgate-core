import { useState, type ReactNode } from 'react';
import { Button, SearchField } from '@heroui/react';
import { Plus } from 'lucide-react';
import type { RoutingCatalog } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';

export interface CatalogPanelProps {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled: boolean;
  selectedIndex: number;
  onSelect: (index: number) => void;
}

interface Entry {
  key: string;
  title?: string;
  summary: string;
  inactive?: boolean;
}

export function CatalogSection({ title, description, entries, selectedIndex, onSelect, addLabel, onAdd, empty, children }: {
  title: string;
  description: string;
  entries: Entry[];
  selectedIndex: number;
  onSelect: (index: number) => void;
  addLabel: string;
  onAdd?: () => void;
  empty: string;
  children: ReactNode;
}) {
  const [filter, setFilter] = useState('');
  const term = filter.trim().toLowerCase();
  const visible = entries.map((entry, index) => ({ ...entry, index })).filter((entry) =>
    `${entry.key} ${entry.title ?? ''} ${entry.summary}`.toLowerCase().includes(term),
  );

  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <h3>{title} <span className={styles.badge}>{entries.length}</span></h3>
          <p className={styles.hint}>{description}</p>
        </div>
        {onAdd && (
          <Button size="sm" variant="secondary" onPress={() => { setFilter(''); onAdd(); }}>
            <Plus aria-hidden="true" size={16} /> {addLabel}
          </Button>
        )}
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
              {visible.map((entry) => (
                <li key={entry.index}>
                  <Button variant="ghost" className={styles.catalogItem} aria-pressed={entry.index === selectedIndex}
                    data-inactive={entry.inactive || undefined} onPress={() => onSelect(entry.index)}>
                    <strong>{entry.title || entry.key || '未命名'}</strong>
                    <span className={styles.catalogMeta}>
                      {entry.title && entry.title !== entry.key && <code>{entry.key}</code>}
                      <small>{entry.summary}</small>
                    </span>
                  </Button>
                </li>
              ))}
            </ul>
            {!visible.length && <p className={styles.hint}>没有匹配项。</p>}
          </div>
          <div className={styles.catalogDetail} key={selectedIndex}>{children}</div>
        </div>
      )}
    </section>
  );
}
