import { useRoutingConfirmation } from './Confirmation';
import { Fragment, useState } from 'react';
import { Button } from '@heroui/react';
import { ChevronDown, ChevronRight, Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingModel } from '../../../../shared/api/routing';
import { baseRate, conditionalRateCount, newModel, priceDimensions, removeModel, renameModel, setBaseRate } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { KeyField, NumberInput, TextInput } from './Fields';

interface Props {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled?: boolean;
}

export function ModelsPanel({ catalog, onChange, disabled }: Props) {
  const confirm = useRoutingConfirmation();
  const [expanded, setExpanded] = useState<number | null>(null);

  const update = (index: number, patch: Partial<RoutingModel>) => {
    const model = catalog.models[index];
    if (!model) return;
    const models = catalog.models.slice();
    models[index] = { ...model, ...patch };
    onChange({ ...catalog, models });
  };

  const updatePrice = (index: number, dimension: string, amount: string) => {
    const model = catalog.models[index];
    if (!model) return;
    update(index, { pricing: setBaseRate(model.pricing, dimension, amount) });
  };

  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <h3>模型与价格</h3>
          <p className={styles.hint}>
            一行一个模型，价格属于模型自身。模型可以先只建在这里，不接入任何路由方案；等在线路和方案里接入时，构建会再做严格编译。
          </p>
        </div>
        <span className={styles.badge}>{catalog.models.length} 个模型</span>
      </div>

      <div className={styles.tableWrap}>
        <table className={styles.table}>
          <thead>
            <tr>
              <th>模型 ID</th>
              <th>显示名</th>
              <th>上下文</th>
              <th>最大输出</th>
              <th>输入 $/1M</th>
              <th>输出 $/1M</th>
              <th>缓存读 $/1M</th>
              <th>缓存写 $/1M</th>
              <th>启用</th>
              <th>可请求</th>
              <th aria-label="操作" />
            </tr>
          </thead>
          <tbody>
            {catalog.models.length === 0 ? (
              <tr>
                <td colSpan={11} className={styles.empty}>
                  还没有模型。点击下面的“添加模型”新增一行。
                </td>
              </tr>
            ) : null}
            {catalog.models.map((model, index) => {
              const open = expanded === index;
              return (
                <Fragment key={`${model.key}-${index}`}>
                  <tr className={styles.modelRow}>
                    <td>
                      <KeyField
                        value={model.key}
                        ariaLabel="模型 ID"
                        placeholder="gpt-4o"
                        disabled={disabled}
                        onCommit={next => onChange(renameModel(catalog, index, next))}
                      />
                    </td>
                    <td>
                      <TextInput
                        value={model.display_name ?? ''}
                        placeholder="可选"
                        disabled={disabled}
                        onChange={display_name => update(index, { display_name })}
                      />
                    </td>
                    <td>
                      <NumberInput
                        value={model.context_window}
                        placeholder="128000"
                        disabled={disabled}
                        onChange={context_window => update(index, { context_window })}
                      />
                    </td>
                    <td>
                      <NumberInput
                        value={model.max_output_tokens}
                        placeholder="16384"
                        disabled={disabled}
                        onChange={max_output_tokens => update(index, { max_output_tokens })}
                      />
                    </td>
                    {priceDimensions.map(dimension => (
                      <td key={dimension.id}>
                        <TextInput
                          value={baseRate(model.pricing, dimension.id)?.amount ?? ''}
                          placeholder="0"
                          mono
                          disabled={disabled}
                          onChange={amount => updatePrice(index, dimension.id, amount)}
                        />
                      </td>
                    ))}
                    <td className={styles.center}>
                      <input
                        type="checkbox"
                        aria-label={`${model.key || '模型'} 启用`}
                        checked={model.enabled}
                        disabled={disabled}
                        onChange={event => update(index, { enabled: event.target.checked })}
                      />
                    </td>
                    <td className={styles.center}>
                      <input
                        type="checkbox"
                        aria-label={`${model.key || '模型'} 可请求`}
                        checked={model.requestable}
                        disabled={disabled}
                        onChange={event => update(index, { requestable: event.target.checked })}
                      />
                    </td>
                    <td>
                      <div className={styles.tableActions}>
                        <Button
                          variant="ghost"
                          size="sm"
                          isDisabled={disabled}
                          aria-label="价格高级设置"
                          onPress={() => setExpanded(open ? null : index)}
                        >
                          {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          isDisabled={disabled}
                          aria-label="删除模型"
                          onPress={() => {
                            confirm({title: '确认删除？', message: `删除模型「${model.key || '未命名'}」？它的线路和规则引用会一并清理。`, onConfirm: () => {
                            setExpanded(null);
                            onChange(removeModel(catalog, index));
                            }});
                          }}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </td>
                  </tr>
                  {open ? (
                    <tr key={`${model.key}-${index}-advanced`} className={styles.advancedRow}>
                      <td colSpan={11}>
                        <div className={styles.inline}>
                          <label className={styles.field}>
                            <span>货币</span>
                            <TextInput
                              value={model.pricing.currency}
                              mono
                              disabled={disabled}
                              onChange={currency => update(index, { pricing: { ...model.pricing, currency } })}
                            />
                          </label>
                          <label className={styles.field}>
                            <span>计量方案</span>
                            <TextInput
                              value={model.pricing.meter_scheme}
                              mono
                              disabled={disabled}
                              onChange={meter_scheme => update(index, { pricing: { ...model.pricing, meter_scheme } })}
                            />
                          </label>
                          <label className={styles.field}>
                            <span>方案版本</span>
                            <NumberInput
                              value={model.pricing.meter_scheme_version}
                              disabled={disabled}
                              onChange={version => update(index, { pricing: { ...model.pricing, meter_scheme_version: version ?? 1 } })}
                            />
                          </label>
                          <p className={styles.hint}>
                            分档价 {model.pricing.tiering ? '已设置' : '未设置'}
                            {conditionalRateCount(model.pricing) > 0
                              ? ` · 有 ${conditionalRateCount(model.pricing)} 条条件价，需在“高级 JSON”中维护`
                              : ''}
                          </p>
                        </div>
                      </td>
                    </tr>
                  ) : null}
                </Fragment>
              );
            })}
            <tr>
              <td colSpan={11}>
                <Button
                  variant="secondary"
                  size="sm"
                  isDisabled={disabled}
                  onPress={() => {
                    setExpanded(catalog.models.length);
                    onChange({ ...catalog, models: [...catalog.models, newModel()] });
                  }}
                >
                  <Plus className="h-3.5 w-3.5" /> 添加模型
                </Button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  );
}
