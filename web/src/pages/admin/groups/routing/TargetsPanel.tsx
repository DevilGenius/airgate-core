import { useRoutingConfirmation } from './Confirmation';
import { Button } from '@heroui/react';
import { Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingTarget } from '../../../../shared/api/routing';
import { defaultPricing, newTarget, removeTarget, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { PriceFields, Select, TextInput, Toggle, replaceAt } from './Fields';

interface Props {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled?: boolean;
}

const protocols = [
  { value: 'auto', label: '自动（跟随渠道/请求）' },
  { value: 'chat', label: 'chat' },
  { value: 'responses', label: 'responses' },
];

export function TargetsPanel({ catalog, onChange, disabled }: Props) {
  const confirm = useRoutingConfirmation();
  const update = (index: number, patch: Partial<RoutingTarget>) => {
    const target = catalog.targets[index];
    if (!target) return;
    onChange({ ...catalog, targets: replaceAt(catalog.targets, index, { ...target, ...patch }) });
  };
  const modelOptions = catalog.models.map(model => ({
    value: model.key,
    label: model.enabled ? model.key : `${model.key}（已停用）`,
  }));
  const channelOptions = catalog.channels.map(channel => ({
    value: channel.key,
    label: channel.enabled ? `${channel.display_name || channel.key}` : `${channel.key}（已停用）`,
  }));

  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <h3>执行线路</h3>
          <p className={styles.hint}>
            一条线路 = 一个模型 × 一个渠道（+ 上游模型名）。规则按这里的顺序尝试线路；同一模型的多条线路就是故障切换顺序。
          </p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          isDisabled={disabled}
          onPress={() => {
            const model = catalog.models.find(item => item.enabled)?.key ?? '';
            const channel = catalog.channels.find(item => item.enabled)?.key ?? '';
            onChange({
              ...catalog,
              targets: [...catalog.targets, {
                ...newTarget(),
                key: uniqueKey('line', catalog.targets.map(target => target.key)),
                model_key: model,
                channel_key: channel,
                upstream_model: model,
              }],
            });
          }}
        >
          <Plus className="h-3.5 w-3.5" /> 添加线路
        </Button>
      </div>

      {catalog.targets.length === 0 ? <p className={styles.empty}>还没有线路。先添加模型和渠道，再建线路。</p> : null}

      {catalog.targets.map((target, index) => {
        const model = catalog.models.find(item => item.key === target.model_key);
        return (
          <article key={`${target.key}-${index}`} className={styles.card}>
            <div className={styles.row}>
              <code className={styles.badge}>{target.key}</code>
              <Select
                ariaLabel="线路模型"
                value={target.model_key}
                disabled={disabled}
                onChange={model_key => update(index, {
                  model_key,
                  upstream_model: !target.upstream_model || target.upstream_model === target.model_key ? model_key : target.upstream_model,
                })}
                options={[{ value: '', label: '选择模型' }, ...modelOptions]}
              />
              <span className={styles.hint}>→</span>
              <Select
                ariaLabel="线路渠道"
                value={target.channel_key}
                disabled={disabled}
                onChange={channel_key => update(index, { channel_key })}
                options={[{ value: '', label: '选择渠道' }, ...channelOptions]}
              />
              <Toggle checked={target.enabled} label="启用" disabled={disabled} onChange={enabled => update(index, { enabled })} />
              <div className={styles.grow} />
              <Button
                variant="ghost"
                size="sm"
                isDisabled={disabled}
                onPress={() => {
                  confirm({title: '确认删除？', message: `删除线路「${target.key}」？规则中对它的引用会一并移除。`, onConfirm: () => {
                  onChange(removeTarget(catalog, target.key));
                  }});
                }}
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            </div>

            <div className={styles.grid4}>
              <label className={styles.field}>
                <span>上游模型名</span>
                <TextInput
                  value={target.upstream_model}
                  placeholder={target.model_key || '例如 gpt-4o-2024-11-20'}
                  disabled={disabled}
                  onChange={upstream_model => update(index, { upstream_model })}
                />
              </label>
              <label className={styles.field}>
                <span>协议</span>
                <Select
                  ariaLabel="线路协议"
                  value={target.protocol || 'auto'}
                  disabled={disabled}
                  onChange={protocol => update(index, { protocol })}
                  options={protocols}
                />
              </label>
            </div>

            {target.actual_pricing ? (
              <>
                <PriceFields
                  pricing={target.actual_pricing}
                  disabled={disabled}
                  onChange={actual_pricing => update(index, { actual_pricing })}
                />
                <Button variant="ghost" size="sm" isDisabled={disabled} onPress={() => update(index, { actual_pricing: undefined })}>
                  恢复为模型价
                </Button>
              </>
            ) : (
              <div className={styles.row}>
                <span className={styles.hint}>
                  成本价 = 模型 {model ? `「${model.key}」` : ''} 的价目（利润按 0 计算）；只有渠道实际结算价不同时才需要覆盖。
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  isDisabled={disabled}
                  onPress={() => {
                    if (model) {
                      update(index, { actual_pricing: { ...model.pricing, rates: model.pricing.rates.map(rate => ({ ...rate })) } });
                    } else {
                      update(index, { actual_pricing: defaultPricing() });
                    }
                  }}
                >
                  自定义成本价
                </Button>
              </div>
            )}
          </article>
        );
      })}
    </section>
  );
}
