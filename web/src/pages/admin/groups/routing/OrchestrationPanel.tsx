import type { ReactNode } from 'react';
import { Button } from '@heroui/react';
import { ArrowLeft, ArrowUpRight } from 'lucide-react';
import { priceModel } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { BatchLayers } from './BatchLayers';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { LayersPanel } from './LayersPanel';
import { replaceAt } from './Fields';

export function OrchestrationPanel({ catalog, picker, modelOrder, onChange, disabled, selectedIndex, onOpenRequests, onPreview, onShowBindings, footer, platforms, platformName }: CatalogPanelProps & {
  modelOrder: number[];
  platforms: string[];
  platformName: (platform: string) => string;
  onOpenRequests: () => void;
  onPreview: () => void;
  onShowBindings: () => void;
  footer: ReactNode;
}) {
  const request = catalog.requests[selectedIndex];
  const policy = catalog.policy_snapshot as { max_attempts?: number; max_repairs?: number } | undefined;

  function changeLimit(limit: number) {
    const repairs = policy?.max_repairs ?? 1;
    onChange({ ...catalog, policy_snapshot: { ...policy, max_attempts: limit, max_repairs: Math.min(repairs, limit - 1) } });
  }

  return <CatalogSection picker={picker} title="线路编排与绑定" description="为当前请求编排线路，数字越小越优先，同顺位共享尝试次数。"
    footer={footer}
    count={catalog.requests.length}
    actions={<div className={styles.row}>
      <Button size="sm" variant="ghost" isDisabled={disabled} onPress={onOpenRequests}>
        <ArrowLeft aria-hidden="true" size={14} />{request ? '编辑请求模型' : '前往添加请求模型'}
      </Button>
      <Button size="sm" variant="ghost" isDisabled={disabled} onPress={onShowBindings}>分组绑定</Button>
      {request && <Button size="sm" variant="secondary" isDisabled={disabled} onPress={onPreview}>
        预览此请求 <ArrowUpRight aria-hidden="true" size={14} />
      </Button>}
    </div>}
    empty="还没有请求模型。请先在「请求模型」中添加请求名，或从实际模型添加别名。">
    {request && <>
      <LayersPanel request={request} requests={catalog.requests} models={modelOrder.map((index) => catalog.models[index]!)}
        platforms={platforms} platformName={platformName} disabled={disabled} maxAttempts={policy?.max_attempts ?? 3}
        priceSource={request.pricing ? '自定义' : priceModel(request) ?? '未设置'} onLimitChange={changeLimit}
        onChange={(layers) => onChange({ ...catalog, requests: replaceAt(catalog.requests, selectedIndex, { ...request, layers }) })} />
      {!disabled && <BatchLayers key={request.key} catalog={catalog} source={request} onChange={onChange} />}
    </>}
  </CatalogSection>;
}
