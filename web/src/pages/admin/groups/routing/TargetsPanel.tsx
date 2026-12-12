import { useState } from 'react';
import { Button } from '@heroui/react';
import { ChevronDown, Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingModel, RoutingTarget } from '../../../../shared/api/routing';
import { newTarget, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { EffortInput, Field, PriceFields, Select, SuggestedInput, TextInput, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

const templates = [{ value: 'api_key', label: 'API Key' }, { value: 'oauth', label: 'OAuth' }, { value: 'session_key', label: 'Session Key' }];

export function TargetsPanel({ model, catalog, onChange, disabled, platforms, platformName }: {
  model: RoutingModel;
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled: boolean;
  platforms: string[];
  platformName: (platform: string) => string;
}) {
  const confirm = useRoutingConfirmation();
  const [collapsed, setCollapsed] = useState<string[]>([]);
  const targets = catalog.targets.flatMap((target, index) => target.model_key === model.key ? [{ target, index }] : []);
  const platformOptions = [...new Set([...platforms, ...targets.map(({ target }) => target.platform), 'openai'])]
    .filter(Boolean).map((value) => ({ value, label: platformName(value) }));
  const hasOpenAIOAuth = targets.some(({ target }) => target.platform === 'openai' && target.execution_template === 'oauth' && target.upstream_model === model.key);
  function add(oauth = false) {
    const target = {
      ...newTarget(oauth ? 'openai' : platforms[0] ?? 'openai', oauth ? 'oauth' : 'api_key'),
      key: uniqueKey('line', catalog.targets.map((item) => item.key)),
      model_key: model.key,
      upstream_model: model.key,
      enabled: model.enabled,
    };
    onChange({ ...catalog, targets: [...catalog.targets, target] });
    setCollapsed((keys) => keys.filter((key) => key !== target.key));
  }
  return (
    <section className={styles.card}>
      <div className={styles.sectionHead}>
        <h4>执行线路 <span className={styles.badge}>{targets.length}</span></h4>
        {!disabled && <div className={styles.row}>
          {!hasOpenAIOAuth && <Button variant="ghost" size="sm" isDisabled={!model.key} onPress={() => add(true)}>+ OpenAI OAuth</Button>}
          <Button variant="secondary" size="sm" isDisabled={!model.key} onPress={() => add()}><Plus aria-hidden="true" size={16} /> 添加线路</Button>
        </div>}
      </div>
      {!targets.length && <p className={styles.empty}>请添加执行线路</p>}
      {targets.map(({ target, index }) => {
        const template = templates.find((item) => item.value === target.execution_template)?.label ?? target.execution_template;
        const update = (patch: Partial<RoutingTarget>) =>
          onChange({ ...catalog, targets: replaceAt(catalog.targets, index, { ...target, ...patch }) });
        const identity = `${platformName(target.platform)} · ${template}`;
        const detail = `${target.upstream_model || '未设置上游模型'} · ${target.key}`;
        const protocolLabel = target.protocol && target.protocol !== 'auto' ? target.protocol : '自动桥接';
        const expanded = !collapsed.includes(target.key);
        return (
          <article key={target.key} className={styles.routeLine}>
            <Button variant="ghost" className={styles.lineSummary} aria-expanded={expanded}
              onPress={() => setCollapsed((keys) => expanded ? [...keys, target.key] : keys.filter((key) => key !== target.key))}>
              <span className={styles.lineIdentity} title={`${identity} · ${detail}`}><strong>{identity}</strong><small>{detail}</small></span>
              <span className={styles.badge} title={protocolLabel}>{protocolLabel}</span>
              {!target.enabled && <span className={styles.badge}>已停用</span>}
              <ChevronDown aria-hidden="true" size={16} />
            </Button>
            {expanded && <div className={styles.lineBody}>
              <div className={styles.formGrid}>
                <Field label="平台"><Select value={target.platform} options={platformOptions} disabled={disabled}
                  onChange={(platform) => update({ platform, protocol: undefined, verified: false })} /></Field>
                <Field label="执行模板"><SuggestedInput value={target.execution_template} options={templates} disabled={disabled}
                  onChange={(execution_template) => update({ execution_template, protocol: undefined, verified: false })} /></Field>
                <Field label="上游模型"><TextInput value={target.upstream_model} disabled={disabled} onChange={(upstream_model) => update({ upstream_model, verified: false })} /></Field>
                <Field label="出站协议">
                  <SuggestedInput value={target.protocol === 'auto' ? '' : target.protocol ?? ''} placeholder="自动桥接" disabled={disabled}
                    options={[{ value: 'bps', label: 'BPS' }]} onChange={(protocol) => update({ protocol: protocol || undefined, verified: false })} />
                </Field>
                <Field label="推理上限"><EffortInput value={target.max_effort} emptyLabel="继承模型" disabled={disabled}
                  onChange={(max_effort) => update({ max_effort, verified: false })} /></Field>
              </div>
              <div className={styles.row}>
                <Toggle checked={target.enabled} label="启用" disabled={disabled || (!target.enabled && !model.enabled)} onChange={(enabled) => update({ enabled })} />
                <Toggle checked={!!target.verified} label="模型与档位已核验" disabled={disabled} onChange={(verified) => update({ verified })} />
              </div>
              {target.actual_pricing && <PriceFields label="上游成本价" pricing={target.actual_pricing} disabled={disabled} onChange={(actual_pricing) => update({ actual_pricing })} />}
              <div className={styles.row}>
                {!target.actual_pricing && <p className={styles.hint}>成本同实际模型价</p>}
                {!disabled && <>
                  <Button variant="ghost" size="sm" onPress={() => update({ actual_pricing: target.actual_pricing ? undefined : model.pricing })}>
                    {target.actual_pricing ? '恢复默认' : '自定义成本'}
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
