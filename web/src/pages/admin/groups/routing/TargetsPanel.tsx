import { useState } from 'react';
import { Button } from '@heroui/react';
import { ArrowUpRight, ChevronDown, Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingModel, RoutingTarget } from '../../../../shared/api/routing';
import { newTarget, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { EffortInput, Field, PriceFields, Select, TextInput, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

const commonProtocols = ['chat', 'responses', 'messages'];

export function TargetsPanel({ model, catalog, onChange, disabled, onManageChannels }: {
  model: RoutingModel;
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled: boolean;
  onManageChannels: (index?: number) => void;
}) {
  const confirm = useRoutingConfirmation();
  const [open, setOpen] = useState<string>();
  const targets = catalog.targets.flatMap((target, index) => target.model_key === model.key ? [{ target, index }] : []);
  const defaultChannel = catalog.channels.find((channel) => channel.enabled);
  function add() {
    if (!defaultChannel) return;
    const target = {
      ...newTarget(),
      key: uniqueKey('line', catalog.targets.map((item) => item.key)),
      model_key: model.key,
      upstream_model: model.key,
      channel_key: defaultChannel.key,
      enabled: model.enabled,
    };
    onChange({ ...catalog, targets: [...catalog.targets, target] });
    setOpen(target.key);
  }
  return (
    <section className={styles.card}>
      <div className={styles.sectionHead}>
        <div><h4>执行线路 <span className={styles.badge}>{targets.length}</span></h4>
          <p className={styles.hint}>在这里选择渠道和上游模型名。线路不设优先级，选号使用分组凭证优先级。</p></div>
        {!disabled && (defaultChannel ? (
          <Button variant="secondary" size="sm" isDisabled={!model.key} onPress={add}><Plus aria-hidden="true" size={16} /> 添加线路</Button>
        ) : <Button variant="secondary" size="sm" onPress={() => onManageChannels()}>配置渠道 <ArrowUpRight aria-hidden="true" size={14} /></Button>)}
      </div>
      {!targets.length && <p className={styles.empty}>{defaultChannel ? '尚无线路。添加线路后才能执行此模型。' : '添加一条线路前，需要先有一个启用的共享渠道。'}</p>}
      {targets.map(({ target, index }) => {
        const channelIndex = catalog.channels.findIndex((item) => item.key === target.channel_key);
        const channel = catalog.channels[channelIndex];
        const update = (patch: Partial<RoutingTarget>) =>
          onChange({ ...catalog, targets: replaceAt(catalog.targets, index, { ...target, ...patch }) });
        const protocols = [...new Set([...(channel?.allowed_protocols ?? commonProtocols), target.protocol])].filter((protocol) => protocol && protocol !== 'auto');
        const expanded = open === target.key;
        return (
          <article key={index} className={styles.routeLine}>
            <Button variant="ghost" className={styles.lineSummary} aria-expanded={expanded} onPress={() => setOpen(expanded ? undefined : target.key)}>
              <span className={styles.lineIdentity}><strong>{channel?.display_name || channel?.key || '未选择渠道'}</strong><small>{target.upstream_model || '未设置上游模型'} · {target.key}</small></span>
              <span className={styles.badge}>{target.protocol && target.protocol !== 'auto' ? target.protocol : '自动匹配协议'}</span>
              {!target.enabled && <span className={styles.badge}>已停用</span>}
              <ChevronDown aria-hidden="true" size={16} />
            </Button>
            {expanded && <div className={styles.lineBody}>
              <div className={styles.formGrid}>
                <Field label="线路渠道">
                  <Select value={target.channel_key} disabled={disabled} placeholder="选择渠道"
                    options={catalog.channels.map((item) => ({ value: item.key, label: `${item.display_name || item.key}${item.enabled ? '' : '（已停用）'}` }))}
                    onChange={(channel_key) => update({ channel_key, protocol: 'auto', verified: false, enabled: target.enabled && !!catalog.channels.find((item) => item.key === channel_key)?.enabled })} />
                </Field>
                <Field label="上游模型名"><TextInput value={target.upstream_model} disabled={disabled} onChange={(upstream_model) => update({ upstream_model, verified: false })} /></Field>
                <Field label="线路协议"><Select value={target.protocol || 'auto'} disabled={disabled}
                  options={[{ value: 'auto', label: '自动（使用渠道允许的协议）' }, ...protocols.map((protocol) => ({ value: protocol, label: protocol }))]}
                  onChange={(protocol) => update({ protocol, verified: false })} /></Field>
                <Field label="线路推理上限"><EffortInput value={target.max_effort} emptyLabel="未登记" disabled={disabled}
                  onChange={(max_effort) => update({ max_effort, verified: false })} /></Field>
              </div>
              <div className={styles.row}>
                <Toggle checked={target.enabled} label="启用线路" disabled={disabled || (!target.enabled && (!channel?.enabled || !model.enabled))} onChange={(enabled) => update({ enabled })} />
                <Toggle checked={!!target.verified} label="已核验模型与推理档位" disabled={disabled} onChange={(verified) => update({ verified })} />
                {channel && <Button variant="ghost" size="sm" onPress={() => onManageChannels(channelIndex)}>查看渠道 <ArrowUpRight aria-hidden="true" size={14} /></Button>}
              </div>
              {target.actual_pricing && <PriceFields label="上游成本价" pricing={target.actual_pricing} disabled={disabled} onChange={(actual_pricing) => update({ actual_pricing })} />}
              <div className={styles.row}>
                {!target.actual_pricing && <p className={styles.hint}>上游成本价沿用模型售价。</p>}
                {!disabled && <>
                  <Button variant="ghost" size="sm" onPress={() => update({ actual_pricing: target.actual_pricing ? undefined : model.pricing })}>
                    {target.actual_pricing ? '恢复为模型价' : '自定义成本价'}
                  </Button>
                  <Button variant="ghost" size="sm" onPress={() => confirm({
                    title: '删除执行线路？', message: `删除后，「${model.key}」将不再使用线路「${target.key}」。`, confirmLabel: '删除线路',
                    onConfirm: () => onChange({ ...catalog, targets: catalog.targets.filter((_, pos) => pos !== index) }),
                  })}><Trash2 aria-hidden="true" size={16} /> 删除线路</Button>
                </>}
              </div>
            </div>}
          </article>
        );
      })}
    </section>
  );
}
