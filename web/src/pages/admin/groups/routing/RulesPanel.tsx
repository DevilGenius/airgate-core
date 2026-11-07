import { Button } from '@heroui/react';
import { useRoutingConfirmation } from './Confirmation';
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingRule, RoutingTarget } from '../../../../shared/api/routing';
import {
  autoRuleTargets,
  newRule,
  ruleTargetRefs,
  setRuleModels,
  setRuleTargets,
} from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { Select, Toggle } from './Fields';

interface Props {
  catalog: RoutingCatalog;
  onChange: (next: RoutingCatalog) => void;
  disabled?: boolean;
}

function targetLabel(target: RoutingTarget): string {
  return `${target.key} · ${target.model_key || '?'} / ${target.channel_key || '?'}`;
}

export function RulesPanel({ catalog, onChange, disabled }: Props) {
  const confirm = useRoutingConfirmation();
  const dsl = catalog.dsl;
  const rules = dsl.rules ?? [];
  const defaultMapped = dsl.defaults?.use_mapped_model ?? false;
  const modelOptions = catalog.models.map(model => ({ value: model.key, label: model.enabled ? model.key : `${model.key}（已停用）` }));

  const updateConfig = (patch: Partial<RoutingCatalog>) => {
    onChange({ ...catalog, ...patch });
  };
  const setRules = (next: RoutingRule[]) => updateConfig({ dsl: { ...dsl, rules: next } });
  const patchRule = (index: number, patch: Partial<RoutingRule>) => {
    setRules(rules.map((rule, i) => (i === index ? { ...rule, ...patch } : rule)));
  };

  const addRule = () => {
    const ids = new Set(rules.map(rule => rule.id));
    let index = rules.length + 1;
    while (ids.has(`rule-${index}`)) index += 1;
    setRules([...rules, newRule(index)]);
  };

  const moveTarget = (ruleIndex: number, rule: RoutingRule, from: number, to: number) => {
    const refs = ruleTargetRefs(rule);
    if (to < 0 || to >= refs.length) return;
    const next = [...refs];
    const [moved] = next.splice(from, 1);
    if (moved === undefined) return;
    next.splice(to, 0, moved);
    patchRule(ruleIndex, setRuleTargets(rule, next));
  };

  return (
    <section className={styles.section}>
      <div className={styles.planBody}>
        <h3>Bundle 路由规则</h3>
        <p className={styles.hint}>本配置包含 {rules.length} 条规则，按顺序匹配，第一条命中即生效。分组绑定整个配置，而非单条规则。</p>
          <div className={styles.row}>
            <span>没有规则匹配时</span>
            <Select
              ariaLabel="未匹配策略"
              value={dsl.unmatched ?? 'reject'}
              disabled={disabled}
              onChange={unmatched => updateConfig({ dsl: { ...dsl, unmatched } })}
              options={[
                { value: 'reject', label: '拒绝请求' },
                { value: 'auto', label: '自动选择线路' },
              ]}
            />
            <span className={styles.hint}>自动模式会为每个未覆盖的模型挑选全部已授权线路。</span>
          </div>

          {rules.length === 0 ? <p className={styles.empty}>还没有规则。加一条规则，把匹配的模型送到线路。</p> : null}

          {rules.map((rule, index) => {
            const deny = rule.action === 'deny';
            const active = rule.enabled !== false;
            const refs = ruleTargetRefs(rule);
            const automatic = rule.targets === undefined;
            const matched = rule.when.models ?? [];
            const advanced = (rule.when.client_protocols?.length ?? 0)
              + (rule.when.methods?.length ?? 0)
              + (rule.when.paths?.length ?? 0)
              + (rule.when.path_prefixes?.length ?? 0)
              + (rule.when.model_prefixes?.length ?? 0)
              + (rule.when.model_suffixes?.length ?? 0);
            const candidates = catalog.targets.filter(target => target.enabled && !refs.includes(target.key));
            return (
              <article key={rule.id} className={styles.ruleCard} data-disabled={!active}>
                <div className={styles.row}>
                  <strong>规则 {index + 1}</strong>
                  <code className={styles.hint}>{rule.id}</code>
                  <div className={styles.grow} />
                  <Toggle checked={active} label="启用" disabled={disabled} onChange={checked => patchRule(index, { enabled: checked })} />
                  <Select
                    ariaLabel="规则动作"
                    value={rule.action ?? 'route'}
                    disabled={disabled}
                    onChange={action => patchRule(index, action === 'deny'
                      ? { action: 'deny', targets: undefined, map_to: undefined, use_mapped_model: undefined }
                      : { action: 'route' })}
                    options={[
                      { value: 'route', label: '路由到线路' },
                      { value: 'deny', label: '拒绝请求' },
                    ]}
                  />
                  <Button variant="ghost" size="sm" isDisabled={disabled} aria-label={`删除规则 ${rule.id}`} onPress={() => confirm({ title: '删除规则？', message: `删除规则「${rule.id}」后，后续规则的匹配结果可能改变。`, onConfirm: () => setRules(rules.filter((_, i) => i !== index)) })}>
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>

                <div className={styles.block}>
                  <span className={styles.label}>匹配模型</span>
                  <p className={styles.hint}>不选表示匹配全部模型；只会路由到启用了“可请求”的模型。</p>
                  <div className={styles.pills}>
                    {catalog.models.map(model => {
                      const checked = matched.includes(model.key);
                      return (
                        <label key={model.key} className={checked ? styles.pillActive : styles.pill}>
                          <input
                            type="checkbox"
                            checked={checked}
                            disabled={disabled}
                            onChange={() => patchRule(index, setRuleModels(rule, checked
                              ? matched.filter(key => key !== model.key)
                              : [...matched, model.key]))}
                          />
                          {model.key || '（未命名模型）'}
                        </label>
                      );
                    })}
                    {catalog.models.length === 0 ? <span className={styles.hint}>先去“模型与价格”添加模型。</span> : null}
                  </div>
                  {advanced > 0 ? <p className={styles.hint}>另有 {advanced} 条协议/路径/前后缀条件，保留在“高级 JSON”中。</p> : null}
                </div>

                {deny ? <p className={styles.hint}>命中后直接返回拒绝，不产生上游调用。</p> : (
                  <>
                    <div className={styles.row}>
                      <span>改写模型</span>
                      <Select
                        ariaLabel="改写模型"
                        value={rule.map_to ?? ''}
                        disabled={disabled}
                        onChange={mapTo => patchRule(index, {
                          map_to: mapTo || undefined,
                          use_mapped_model: mapTo ? (rule.use_mapped_model ?? true) : undefined,
                        })}
                        options={[{ value: '', label: '不改写，使用请求模型' }, ...modelOptions]}
                      />
                      {rule.map_to ? (
                        <Toggle
                          checked={rule.use_mapped_model ?? defaultMapped}
                          label="按改写后的模型计费"
                          disabled={disabled}
                          onChange={checked => patchRule(index, { use_mapped_model: checked })}
                        />
                      ) : null}
                      <span className={styles.hint}>
                        {rule.map_to
                          ? '勾选时按改写模型的价格计费，否则按请求模型计费。'
                          : '需要把 A 模型的请求发到 B 模型时使用改写。'}
                      </span>
                    </div>

                    <div className={styles.block}>
                      <div className={styles.row}>
                        <span className={styles.label}>执行线路</span>
                        <Button
                          variant="ghost"
                          size="sm"
                          isDisabled={disabled}
                          onPress={() => {
                            if (automatic) {
                              const auto = autoRuleTargets(rule, catalog).map(target => target.key);
                              patchRule(index, setRuleTargets(rule, auto.length > 0
                                ? auto
                                : catalog.targets.filter(target => target.enabled).map(target => target.key)));
                            } else {
                              patchRule(index, { targets: undefined });
                            }
                          }}
                        >
                          {automatic ? '改为手动指定' : '改为自动选择'}
                        </Button>
                      </div>
                      {automatic ? (
                        <p className={styles.hint}>
                          自动使用「{rule.map_to || '匹配模型'}」的全部可用线路；保存时会把这些线路加入配置的授权线路。
                        </p>
                      ) : (
                        <>
                          {refs.length === 0 ? <p className={styles.hint}>还没有线路，先从下方添加。</p> : null}
                          {refs.map((ref, refIndex) => {
                            const target = catalog.targets.find(item => item.key === ref);
                            return (
                              <div key={ref} className={styles.listItem}>
                                <span className={styles.badge}>{refIndex === 0 ? '首选' : `候选 ${refIndex + 1}`}</span>
                                <span className={styles.grow}>
                                  {target ? targetLabel(target) : `${ref}（线路已不存在）`}
                                </span>
                                <Button variant="ghost" size="sm" isDisabled={disabled || refIndex === 0} onPress={() => moveTarget(index, rule, refIndex, refIndex - 1)}>
                                  <ArrowUp className="h-3.5 w-3.5" />
                                </Button>
                                <Button variant="ghost" size="sm" isDisabled={disabled || refIndex === refs.length - 1} onPress={() => moveTarget(index, rule, refIndex, refIndex + 1)}>
                                  <ArrowDown className="h-3.5 w-3.5" />
                                </Button>
                                <Button variant="ghost" size="sm" isDisabled={disabled} aria-label={`移除候选线路 ${ref}`} onPress={() => confirm({ title: '移除候选线路？', message: `从规则「${rule.id}」移除候选线路「${ref}」。`, onConfirm: () => patchRule(index, setRuleTargets(rule, refs.filter(item => item !== ref))) })}>
                                  <Trash2 className="h-3.5 w-3.5" />
                                </Button>
                              </div>
                            );
                          })}
                          <Select
                            ariaLabel="添加线路"
                            value=""
                            placeholder="添加线路"
                            disabled={disabled || candidates.length === 0}
                            onChange={ref => {
                              if (ref) patchRule(index, setRuleTargets(rule, [...refs, ref]));
                            }}
                            options={candidates.map(target => ({ value: target.key, label: targetLabel(target) }))}
                          />
                        </>
                      )}
                    </div>
                  </>
                )}
              </article>
            );
          })}

          <Button variant="secondary" size="sm" isDisabled={disabled} onPress={addRule}>
            <Plus className="h-3.5 w-3.5" /> 添加规则
          </Button>
      </div>
    </section>
  );
}
