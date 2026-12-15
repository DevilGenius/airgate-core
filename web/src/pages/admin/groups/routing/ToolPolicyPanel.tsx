import type { ToolPolicies, ToolPolicy } from '../../../../shared/api/routing';
import { meteredTools, toolLabel, toolNames } from '../../../../shared/toolPolicies';
import styles from '../RoutingConfigModal.module.css';
import { Collapsible, Field, Select, TextInput } from './Fields';

const actions = { bill: '计费', strip: '移除工具', deny: '拒绝请求' };
const freeRate = { action: 'bill', price: '0', cost: '0', per: '1' } as const;

// Show implicit defaults without adding policies to the DSL until edited.
function defaultPolicy(name: string): ToolPolicy | undefined {
  if (name === 'image_generation') return { action: 'strip' };
  return meteredTools.includes(name) ? freeRate : undefined;
}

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
  function renderRow(name: string) {
    const base = defaults[name] ?? defaultPolicy(name);
    const policy = value[name] ?? (request ? undefined : base);
    const label = toolLabel[name] ?? name;
    const unit = name === 'image_generation' ? '张' : '次';
    const metered = meteredTools.includes(name);
    const options = Object.entries(actions).filter(([action]) => action !== 'bill' || metered)
      .map(([value, label]) => ({ value, label }));
    if (request) options.unshift({ value: '', label: `继承 · ${base ? actions[base.action] : '允许'}` });
    else if (!metered) options.unshift({ value: '', label: '允许' });
    const inheritedRate = !policy && base?.action === 'bill' ? base : undefined;
    return <tr key={name}>
      <th scope="row">{label}{label !== name && <small>{name}</small>}</th>
      <td>
        <Select ariaLabel={`${label}处理策略`} disabled={disabled} value={policy?.action ?? ''} options={options}
          onChange={(action) => {
            if (action === 'bill') update(name, base?.action === 'bill' ? { ...base } : { ...freeRate });
            else if (action === 'deny' || action === 'strip') update(name, { action });
            else update(name);
          }} />
      </td>
      {policy?.action === 'bill' ? <>
        <td><TextInput ariaLabel={`${label}售价`} inputMode="decimal" disabled={disabled} value={policy.price}
          onChange={(price) => update(name, { ...policy, price })} /></td>
        <td><TextInput ariaLabel={`${label}默认成本`} inputMode="decimal" disabled={disabled} value={policy.cost}
          onChange={(cost) => update(name, { ...policy, cost })} /></td>
        <td><div className={styles.toolUnit}>每<TextInput ariaLabel={`${label}每多少${unit}`} inputMode="numeric" disabled={disabled} value={policy.per}
          onChange={(per) => update(name, { ...policy, per })} />{unit}</div></td>
      </> : <>
        <td>{inheritedRate?.price ?? '—'}</td>
        <td>{inheritedRate?.cost ?? '—'}</td>
        <td>{inheritedRate ? `每 ${inheritedRate.per} ${unit}` : '—'}</td>
      </>}
    </tr>;
  }
  const fields = <>
    <p className={styles.hint}>仅对上游实际完成的调用计费。免费时将售价设为 0，默认成本按实际情况填写，计费单位填正整数。移除工具后可继续对话，拒绝请求会返回 403。</p>
    <div className={styles.toolSheet}>
      <table className={styles.toolTable} aria-label={request ? '请求工具策略' : '工具策略'}>
        <thead><tr>
          <th scope="col">工具</th>
          <th scope="col">处理策略</th>
          <th scope="col">售价（USD）</th>
          <th scope="col">默认成本（USD）</th>
          <th scope="col">计费单位</th>
        </tr></thead>
        <tbody>{names.map(renderRow)}</tbody>
      </table>
    </div>
  </>;
  if (request) return <Collapsible collapsed title={`请求工具策略 · ${Object.keys(value).length} 项覆盖`}>{fields}</Collapsible>;
  return <section className={styles.card}><h3>工具策略</h3>
    <p className={styles.hint}>适用于本配置的所有请求模型。请求模型可单独覆盖，分组只能进一步限制。函数等客户端工具不支持计费，工具策略不影响独立 API。</p>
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
