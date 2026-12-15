import type { ToolPolicies, ToolPolicy } from '../../../../shared/api/routing';
import { meteredTools, toolLabel, toolNames } from '../../../../shared/toolPolicies';
import styles from '../RoutingConfigModal.module.css';
import { Collapsible, Field, Select, TextInput } from './Fields';

const actions = { bill: '计费', strip: '移除工具', deny: '拒绝请求' };

export function ToolPolicyPanel({ value = {}, defaults = {}, request, disabled, onChange }: {
  value?: ToolPolicies;
  defaults?: ToolPolicies;
  request?: boolean;
  disabled?: boolean;
  onChange: (value?: ToolPolicies) => void;
}) {
  function update(name: string, policy?: ToolPolicy) {
    const next = { ...value };
    if (policy) next[name] = policy;
    else delete next[name];
    onChange(Object.keys(next).length ? next : undefined);
  }
  const names = [...new Set([...toolNames, ...Object.keys(defaults), ...Object.keys(value)])];
  const fields = <>
    <p className={styles.hint}>仅对上游实际完成的调用计费，按 USD 填写售价和默认成本（免费填 0）。移除会保留普通对话，拒绝会返回 403。分组可进一步限制，不影响独立 Images API。</p>
    {names.map((name) => {
      const policy = value[name];
      const label = toolLabel[name] ?? name;
      const unit = name === 'image_generation' ? '张' : '次';
      const base = defaults[name];
      const inherited = base ? actions[base.action] : name === 'image_generation' ? '移除工具' : '允许，不加收';
      return <div className={styles.card} key={name}>
        <div className={styles.grid2}>
          <div><strong>{label}</strong><p className={styles.hint}>{name}</p></div>
          <Select ariaLabel={`${label}处理策略`} disabled={disabled} value={policy?.action ?? ''}
            options={[{ value: '', label: `${request ? '继承' : '默认'} · ${inherited}` },
              ...Object.entries(actions).filter(([action]) => action !== 'bill' || meteredTools.includes(name))
                .map(([value, label]) => ({ value, label }))]}
            onChange={(action) => {
              if (action === 'bill') update(name, base?.action === 'bill' ? { ...base } : { action, price: '', cost: '', per: '1' });
              else if (action === 'deny' || action === 'strip') update(name, { action });
              else update(name);
            }} />
        </div>
        {policy?.action === 'bill' && <div className={styles.grid3}>
          <Field label={`${label}售价`} hint="USD"><TextInput inputMode="decimal" disabled={disabled} value={policy.price} onChange={(price) => update(name, { ...policy, price })} /></Field>
          <Field label={`${label}默认成本`} hint="USD"><TextInput inputMode="decimal" disabled={disabled} value={policy.cost} onChange={(cost) => update(name, { ...policy, cost })} /></Field>
          <Field label={`每多少${unit}`} hint="正整数"><TextInput inputMode="decimal" disabled={disabled} value={policy.per} onChange={(per) => update(name, { ...policy, per })} /></Field>
        </div>}
      </div>;
    })}
  </>;
  if (request) return <Collapsible collapsed title={`请求工具策略 · ${Object.keys(value).length} 项覆盖`}>{fields}</Collapsible>;
  return <section className={styles.card}><h3>工具策略</h3>
    <p className={styles.hint}>适用于本 Bundle 的所有请求模型。请求模型可单独覆盖。函数等客户端工具没有服务端执行凭证，只支持移除或拒绝。</p>
    {fields}
  </section>;
}

export function ToolCosts({ value = {}, disabled, onChange }: {
  value?: Record<string, string>;
  disabled?: boolean;
  onChange: (costs?: Record<string, string>) => void;
}) {
  return <Collapsible collapsed title={`工具成本 · ${Object.keys(value).length} 项覆盖`}>
    <p className={styles.hint}>每次或每张的上游成本（USD）。留空继承；线路优先于实际模型，其次使用工具策略中的默认成本。不改变用户售价。</p>
    <div className={styles.grid3}>
      {meteredTools.map((name) => <Field key={name} label={`${toolLabel[name]}成本`} hint={name === 'image_generation' ? 'USD / 张' : 'USD / 次'}>
        <TextInput value={value[name] ?? ''} placeholder="继承" inputMode="decimal" disabled={disabled} onChange={(amount) => {
          const next = { ...value };
          if (amount) next[name] = amount;
          else delete next[name];
          onChange(Object.keys(next).length ? next : undefined);
        }} />
      </Field>)}
    </div>
  </Collapsible>;
}
