import { Button } from '@heroui/react';
import { ArrowUpRight, Trash2 } from 'lucide-react';
import type { RoutingContract } from '../../../../shared/api/routing';
import { uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { EffortInput, Field, KeyField, NumberInput, TagsInput, TextInput, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

export function ContractsPanel({ catalog, onChange, disabled, selectedIndex, onSelect, onOpenRequest }: CatalogPanelProps & {
  onOpenRequest: (index: number) => void;
}) {
  const confirm = useRoutingConfirmation();
  const contract = catalog.contracts[selectedIndex];
  const linked = contract ? catalog.requests.flatMap((request, index) => request.contract === contract.key ? [{ key: request.key, index }] : []) : [];
  const counts = new Map<string, number>();
  for (const request of catalog.requests) {
    if (request.contract) counts.set(request.contract, (counts.get(request.contract) ?? 0) + 1);
  }

  function update(patch: Partial<RoutingContract>) {
    if (contract) onChange({ ...catalog, contracts: replaceAt(catalog.contracts, selectedIndex, { ...contract, ...patch }) });
  }

  return (
    <CatalogSection title="模型路由接口" description="把复用的资格条件集中定义，供请求模型引用。它不会创建新的 HTTP 入口。"
      entries={catalog.contracts.map((item) => ({ key: item.key, summary: `${counts.get(item.key) ?? 0} 个请求引用` }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加模型路由接口" onAdd={disabled ? undefined : () => {
        const key = uniqueKey('interface', catalog.contracts.map((item) => item.key));
        onChange({ ...catalog, contracts: [...catalog.contracts, { key }] });
        onSelect(catalog.contracts.length);
      }} empty="还没有模型路由接口。直接使用实际模型的请求，不必额外添加接口。">
      {contract && <>
        <section className={styles.card}>
          <div><h4>模型条件</h4><p className={styles.hint}>已填写的条件必须全部满足。只登记限额不会主动改写客户端指定的更高推理要求。</p></div>
          <div className={styles.formGrid}>
            <Field label="接口标识"><KeyField value={contract.key} ariaLabel="接口标识" disabled={disabled}
              taken={catalog.contracts.map((item) => item.key)} onCommit={(key) => onChange({
                ...catalog,
                contracts: replaceAt(catalog.contracts, selectedIndex, { ...contract, key }),
                requests: catalog.requests.map((request) => request.contract === contract.key ? { ...request, contract: key } : request),
              })} /></Field>
            <Field label="最低推理档位"><EffortInput value={contract.min_effort} emptyLabel="不限" disabled={disabled} onChange={(min_effort) => update({ min_effort })} /></Field>
            <Field label="模型系列"><TextInput value={contract.series ?? ''} disabled={disabled} onChange={(series) => update({ series })} /></Field>
            <Field label="模型版本"><TextInput value={contract.edition ?? ''} disabled={disabled} onChange={(edition) => update({ edition })} /></Field>
            <Field label="必需标签"><TagsInput value={contract.tags} disabled={disabled} onChange={(tags) => update({ tags })} /></Field>
          </div>
        </section>
        <section className={styles.card}>
          <div><h4>线路与凭证条件</h4><p className={styles.hint}>管理员核验与账号降智检测是两项独立条件。</p></div>
          <Toggle label="仅允许核验过的线路和凭证" checked={!!contract.verified} disabled={disabled} onChange={(verified) => update({ verified })} />
          <Toggle label="账号必须已通过降智检测" checked={!!contract.cognition_passed} disabled={disabled} onChange={(cognition_passed) => update({ cognition_passed })} />
          <Field label="最低成功率（%）" hint="按账号和上游模型统计，当前 30 分钟桶满 10 次有效请求后生效">
            <NumberInput value={contract.min_success_rate ? Number((contract.min_success_rate * 100).toFixed(6)) : undefined}
              disabled={disabled} placeholder="不限" onChange={(value) => {
                if (!value) update({ min_success_rate: undefined });
                else if (value > 0 && value <= 100) update({ min_success_rate: value / 100 });
              }} />
          </Field>
          {!contract.min_success_rate && !contract.series && !contract.edition && !contract.min_effort && !contract.tags?.length && !contract.verified && !contract.cognition_passed && (
            <p className={styles.hint}>至少设置一项条件，才能发布此接口。</p>
          )}
        </section>
        <section className={styles.card}>
          <h4>引用此接口的请求</h4>
          {linked.length ? <div className={styles.row}>
            {linked.map((item) => <Button key={item.index} size="sm" variant="ghost" onPress={() => onOpenRequest(item.index)}>
              {item.key} <ArrowUpRight aria-hidden="true" size={14} />
            </Button>)}
          </div> : <p className={styles.hint}>暂无请求引用。可在请求模型的路由目标中选择此接口。</p>}
        </section>
        {!disabled && <div className={styles.detailActions}>
          {!!linked.length && <p className={styles.hint}>先解除请求引用，才能删除接口。</p>}
          <Button size="sm" variant="ghost" isDisabled={!!linked.length} onPress={() => confirm({
            title: '删除模型路由接口？', message: `将删除未被引用的接口「${contract.key}」。`, confirmLabel: '删除接口',
            onConfirm: () => onChange({ ...catalog, contracts: catalog.contracts.filter((_, index) => index !== selectedIndex) }),
          })}><Trash2 aria-hidden="true" size={16} /> 删除接口</Button>
        </div>}
      </>}
    </CatalogSection>
  );
}
