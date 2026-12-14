import { useState } from 'react';
import { Button } from '@heroui/react';
import type { RoutingCatalog, RoutingRequest } from '../../../../shared/api/routing';
import { mapRoutes, routesOf, withDefaultProtocol } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { Toggle } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

// Expand into independent request-local layers now, never a runtime reference.
export function applyLayers(catalog: RoutingCatalog, source: RoutingRequest, keys: Set<string>): RoutingCatalog {
  const remaining = new Set(keys);
  remaining.delete(source.key);
  function layersFor(key: string) {
    return mapRoutes(structuredClone(source), (route) => route.model === source.key
      ? withDefaultProtocol({ ...route, model: key, upstream_model: undefined, actual_pricing: undefined })
      : route).layers;
  }
  const requests = catalog.requests.map((item) => remaining.delete(item.key) ? { ...item, layers: layersFor(item.key) } : item);
  for (const model of catalog.models) {
    if (model.enabled && remaining.has(model.key)) requests.push({ key: model.key, contract: source.contract, layers: layersFor(model.key) });
  }
  return { ...catalog, requests };
}

export function BatchLayers({ catalog, source, onChange }: {
  catalog: RoutingCatalog;
  source: RoutingRequest;
  onChange: (next: RoutingCatalog) => void;
}) {
  const confirm = useRoutingConfirmation();
  const [selected, setSelected] = useState(new Set<string>());
  const [open, setOpen] = useState(false);
  const existing = new Set(catalog.requests.map((r) => r.key));
  const models = catalog.models.filter((m) => m.enabled && m.key !== source.key);
  if (!models.length || !routesOf(source).some((r) => r.model === source.key)) return null;
  const keys = new Set(models.filter((m) => selected.has(m.key)).map((m) => m.key));
  const replacements = [...keys].filter((key) => existing.has(key)).length;
  return <details className={styles.card} onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>批量应用到同名请求</summary>
    {open && <>
      <p className={styles.hint}>仅将实际模型为「{source.key}」的线路替换为所选模型，并清除这些线路的上游别名和自定义成本。其他回退线路原样复制。已有请求保留售价与接口；新请求采用同名售价和当前接口。</p>
      <div className={styles.row}>
        <Button size="sm" variant="ghost" onPress={() => setSelected(new Set(models.map((m) => m.key)))}>全选</Button>
        <Button size="sm" variant="ghost" onPress={() => setSelected(new Set())}>清空</Button>
        <Button size="sm" variant="secondary" isDisabled={!keys.size} onPress={() => confirm({
          title: '批量应用线路编排？', message: `将在当前编辑内容中新建 ${keys.size - replacements} 个请求，并替换 ${replacements} 个已有请求的编排。保存发布后才生效。`, confirmLabel: '应用编排',
          onConfirm: () => { onChange(applyLayers(catalog, source, keys)); setSelected(new Set()); },
        })}>应用到所选 ({keys.size})</Button>
      </div>
      <div className={styles.formGrid}>{models.map(({ key }) => <Toggle key={key} label={`${key} · ${existing.has(key) ? '替换' : '新建'}`} checked={keys.has(key)}
        onChange={(checked) => { const next = new Set(keys); if (checked) next.add(key); else next.delete(key); setSelected(next); }} />)}</div>
    </>}
  </details>;
}
