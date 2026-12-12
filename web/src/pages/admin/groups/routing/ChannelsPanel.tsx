import { Button } from '@heroui/react';
import { ArrowUpRight, Trash2 } from 'lucide-react';
import type { RoutingChannel } from '../../../../shared/api/routing';
import { newChannel, removeChannel, renameChannel, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { CatalogSection, type CatalogPanelProps } from './CatalogSection';
import { Field, KeyField, Select, SuggestedInput, TextInput, replaceAt } from './Fields';
import { useRoutingConfirmation } from './Confirmation';

const templates = [{ value: 'api_key', label: 'API Key' }, { value: 'oauth', label: 'OAuth' }, { value: 'session_key', label: 'Session Key' }];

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

  const add = (oauth = false) => {
    const keys = catalog.channels.map((item) => item.key);
    const key = oauth && !keys.includes('openai-oauth') ? 'openai-oauth' : uniqueKey('channel', keys);
    const next = oauth
      ? { ...newChannel('openai'), key, execution_template: 'oauth', display_name: 'OpenAI OAuth' }
      : { ...newChannel(platforms[0] ?? 'openai'), key };
    onChange({ ...catalog, channels: [...catalog.channels, next] });
    onSelect(catalog.channels.length);
  };
  const hasOpenAIOAuth = catalog.channels.some((item) => item.platform === 'openai' && item.execution_template === 'oauth');

  function update(patch: Partial<RoutingChannel>) {
    if (!channel) return;
    const invalidatesVerification = patch.platform !== undefined || patch.execution_template !== undefined || 'endpoint_config' in patch;
    onChange({
      ...catalog,
      channels: replaceAt(catalog.channels, selectedIndex, { ...channel, ...patch }),
      targets: invalidatesVerification ? catalog.targets.map((target) => target.channel_key === channel.key ? { ...target, verified: false } : target) : catalog.targets,
    });
  }

  return (
    <CatalogSection title="共享渠道" description="OAuth 按平台共用分组账号池；API Key 按平台与 Base URL 区分渠道。模型线路可复用渠道。"
      entries={catalog.channels.map((item) => ({ key: item.key, title: item.display_name, inactive: !item.enabled,
        summary: `${platformName(item.platform)} · ${templates.find((t) => t.value === item.execution_template)?.label ?? item.execution_template}${item.execution_template === 'api_key' ? ` · ${item.endpoint_config?.endpoint || '官方'}` : ''}${item.enabled ? '' : ' · 已停用'}` }))}
      selectedIndex={selectedIndex} onSelect={onSelect} addLabel="添加渠道" onAdd={disabled ? undefined : () => add()}
      shortcut={!hasOpenAIOAuth && !disabled ? { label: '添加 OpenAI OAuth', onPress: () => add(true) } : undefined}
      empty="可一键添加 OpenAI OAuth，或添加 API Key 渠道。然后在实际模型里添加执行线路。">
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
            <Field label="平台"><Select value={channel.platform} options={platformOptions} disabled={disabled} onChange={(platform) => update({ platform, endpoint_config: undefined })} /></Field>
            <Field label="执行模板" hint="由平台插件提供">
              <SuggestedInput value={channel.execution_template} options={templates} disabled={disabled}
                onChange={(execution_template) => update({ execution_template, endpoint_config: undefined })} />
            </Field>
          </div>
          {channel.execution_template === 'api_key' ? (
            <Field label="渠道 Base URL" hint="留空仅匹配官方地址；自定义地址须与凭证一致">
              <TextInput value={channel.endpoint_config?.endpoint ?? ''} disabled={disabled} placeholder="https://api.example.com/v1"
                onChange={(endpoint) => update({ endpoint_config: endpoint.trim() ? { endpoint: endpoint.trim() } : undefined })} />
            </Field>
          ) : <p className={styles.hint}>自动使用分组内匹配该平台和模板的凭证，无需登记账号。{channel.endpoint_config?.endpoint && '已在高级 JSON 中指定执行端点。'}</p>}
          <p className={styles.hint}>Chat、Responses、Messages 自动桥接，优先使用同协议。BPS 等特殊协议只在线路上指定。</p>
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
