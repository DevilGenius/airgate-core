import { Button } from '@heroui/react';
import { ArrowLeft, ArrowUpRight } from 'lucide-react';
import { priceModel, routesOf } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { BatchLayers } from './BatchLayers';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { useRoutingConfirmation } from './Confirmation';
import { LayersPanel } from './LayersPanel';
import { replaceAt } from './Fields';

export function OrchestrationPanel({ catalog, order, modelOrder, onChange, disabled, selectedIndex, onSelect, onOpenRequests, onPreview, platforms, platformName }: CatalogPanelProps & {
  modelOrder: number[];
  platforms: string[];
  platformName: (platform: string) => string;
  onOpenRequests: () => void;
  onPreview: (model: string) => void;
}) {
  const confirm = useRoutingConfirmation();
  const request = catalog.requests[selectedIndex];
  const policy = catalog.policy_snapshot as { max_attempts?: number; max_repairs?: number } | undefined;

  function changeLimit(limit: number) {
    const repairs = policy?.max_repairs ?? 1;
    confirm({
      title: '调整全局尝试上限？',
      message: `此配置下所有请求将最多尝试 ${limit} 次。${repairs >= limit ? `续接上限同时降至 ${limit - 1} 次。` : ''}`,
      confirmLabel: '调整上限',
      onConfirm: () => onChange({ ...catalog, policy_snapshot: { ...policy, max_attempts: limit, max_repairs: Math.min(repairs, limit - 1) } }),
    });
  }

  return <CatalogSection title="顺位编排" description="按顺位依次回退，同一顺位内按凭证优先级、健康状态和负载分配。"
    order={order} entries={catalog.requests.map((item) => ({
      key: item.key, summary: `${item.layers.length} 个顺位 · ${routesOf(item).filter((route) => !route.disabled).length} 条启用线路`,
    }))}
    selectedIndex={selectedIndex} onSelect={onSelect}
    actions={<div className={styles.row}>
      <Button size="sm" variant="ghost" isDisabled={disabled} onPress={onOpenRequests}>
        <ArrowLeft aria-hidden="true" size={14} />{request ? '编辑请求模型' : '前往添加请求模型'}
      </Button>
      {request && <Button size="sm" variant="secondary" isDisabled={disabled} onPress={() => onPreview(request.key)}>
        预览此请求 <ArrowUpRight aria-hidden="true" size={14} />
      </Button>}
    </div>}
    empty="还没有请求模型。请先在上一步添加请求名，或从实际模型添加别名。">
    {request && <>
      <LayersPanel request={request} requests={catalog.requests} models={modelOrder.map((index) => catalog.models[index]!)}
        platforms={platforms} platformName={platformName} disabled={disabled} maxAttempts={policy?.max_attempts ?? 3}
        priceSource={request.pricing ? '自定义' : priceModel(request) ?? '未设置'} onLimitChange={changeLimit}
        onChange={(layers) => onChange({ ...catalog, requests: replaceAt(catalog.requests, selectedIndex, { ...request, layers }) })} />
      {!disabled && <BatchLayers catalog={catalog} source={request} onChange={onChange} />}
    </>}
  </CatalogSection>;
}
