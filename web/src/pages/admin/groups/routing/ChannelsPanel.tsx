import { Button } from '@heroui/react';
import { ArrowUpRight, Trash2 } from 'lucide-react';
import type { RoutingChannel } from '../../../../shared/api/routing';
import { newChannel, removeChannel, renameChannel, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Field, KeyField, Select, SuggestedInput, TextInput, Toggle, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

const commonProtocols = ['chat', 'responses', 'messages', 'bps'];
const templates = [{ value: 'api_key', label: 'API Key' }, { value: 'oauth', label: 'OAuth' }];

export function ChannelsPanel({ catalog, platforms, platformName, onChange, disabled, selectedIndex, onSelect, onOpenModel }: CatalogPanelProps & {
  platforms: string[];
  platformName: (platform: string) => string;
  onOpenModel: (index?: number) => void;
}) {
  const confirm = useRoutingConfirmation();
  const channel = catalog.channels[selectedIndex];
  const targets = channel ? catalog.targets.filter((target) => target.channel_key === channel.key) : [];
  const platformOptions = [...new Set([...platforms, ...catalog.channels.map((item) => item.platform), 'openai'])]
    .filter(Boolean).map((platform) => ({ value: platform, label: platformName(platform) }));

  function update(patch: Partial<RoutingChannel>) {
    if (!channel) return;
    const invalidatesVerification = patch.platform !== undefined || patch.execution_template !== undefined || 'allowed_protocols' in patch;
    onChange({
      ...catalog,
      channels: replaceAt(catalog.channels, selectedIndex, { ...channel, ...patch }),
      targets: invalidatesVerification ? catalog.targets.map((target) => target.channel_key === channel.key ? { ...target, verified: false } : target) : catalog.targets,
    });
  }

  return (
    <CatalogSection title="共享渠道" description="渠道决定如何接入平台；哪些账号能使用由分组管理。一个渠道可以被多个模型的线路复用。"
      entries={catalog.channels.map((item) => ({ key: item.key, title: item.display_name, inactive: !item.enabled,
        summary: `${platformName(item.platform)} · ${item.execution_template}${item.enabled ? '' : ' · 已停用'}` }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加渠道" onAdd={disabled ? undefined : () => {
        const key = uniqueKey('channel', catalog.channels.map((item) => item.key));
        onChange({ ...catalog, channels: [...catalog.channels, { ...newChannel(platforms[0] ?? 'openai'), key }] });
        onSelect(catalog.channels.length);
      }} empty="尚无共享渠道。先创建渠道，然后在实际模型里添加执行线路。">
      {channel && <>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <h4>接入设置</h4>
            <span className={styles.badge}>{channel.enabled ? '已启用' : '已停用'}</span>
          </div>
          {!channel.enabled && <p className={styles.hint}>此渠道已在 DSL 中禁用，可在高级 JSON 中恢复。</p>}
          <div className={styles.formGrid}>
            <Field label="显示名称"><TextInput value={channel.display_name ?? ''} disabled={disabled} onChange={(display_name) => update({ display_name })} /></Field>
            <Field label="渠道标识"><KeyField ariaLabel="渠道标识" value={channel.key} disabled={disabled}
              taken={catalog.channels.map((item) => item.key)} onCommit={(key) => onChange(renameChannel(catalog, selectedIndex, key))} /></Field>
            <Field label="平台"><Select value={channel.platform} options={platformOptions} disabled={disabled} onChange={(platform) => update({ platform })} /></Field>
            <Field label="执行模板" hint="由平台插件提供">
              <SuggestedInput value={channel.execution_template} options={templates} disabled={disabled}
                onChange={(execution_template) => update({ execution_template })} />
            </Field>
          </div>
          <fieldset className={styles.choiceGroup} disabled={disabled}>
            <legend>允许协议</legend>
            <p className={styles.hint}>全不勾选时使用模板支持的全部协议；已指定协议的线路仍须符合此限制。</p>
            <div className={styles.row}>
              {[...new Set([...commonProtocols, ...(channel.allowed_protocols ?? [])])].map((protocol) => (
                <Toggle key={protocol} checked={!!channel.allowed_protocols?.includes(protocol)} label={protocol} disabled={disabled} onChange={(checked) => {
                  const current = channel.allowed_protocols ?? [];
                  const next = checked ? [...current, protocol] : current.filter((item) => item !== protocol);
                  update({ allowed_protocols: next.length ? next : undefined });
                }} />
              ))}
            </div>
          </fieldset>
          {Boolean(channel.endpoint_config || channel.capability_overrides) && <p className={styles.hint}>高级端点与能力限制原样保留，可在高级 JSON 中维护。</p>}
        </section>
        <section className={styles.card}>
          <div className={styles.sectionHead}>
            <div><h4>关联模型</h4><p className={styles.hint}>{targets.length} 条线路使用此渠道。</p></div>
            <Button variant="ghost" size="sm" onPress={() => onOpenModel()}>返回实际模型 <ArrowUpRight aria-hidden="true" size={14} /></Button>
          </div>
          {targets.length > 0 && <div className={styles.row}>
            {catalog.models.map((model, index) => targets.some((target) => target.model_key === model.key) && (
              <Button key={index} variant="ghost" size="sm" onPress={() => onOpenModel(index)}>{model.display_name || model.key}</Button>
            ))}
          </div>}
        </section>
        {!disabled && <div className={styles.detailActions}>
          <Button size="sm" variant="ghost" onPress={() => confirm({
            title: '删除共享渠道？', message: `删除「${channel.key}」时将一并移除引用它的 ${targets.length} 条线路。`, confirmLabel: '删除渠道',
            onConfirm: () => onChange(removeChannel(catalog, selectedIndex)),
          })}><Trash2 aria-hidden="true" size={16} /> 删除渠道</Button>
        </div>}
      </>}
    </CatalogSection>
  );
}
