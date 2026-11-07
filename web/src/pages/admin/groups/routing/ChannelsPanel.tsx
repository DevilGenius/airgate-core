import { useRoutingConfirmation } from './Confirmation';
import { Button } from '@heroui/react';
import { Plus, Trash2 } from 'lucide-react';
import type { RoutingCatalog, RoutingChannel } from '../../../../shared/api/routing';
import { newChannel, removeChannel, renameChannel, uniqueKey } from '../routingEditor';
import styles from '../RoutingConfigModal.module.css';
import { Field, KeyField, Select, TextInput, replaceAt } from './Fields';

const protocolOptions = ['chat', 'responses', 'messages', 'bps'];

interface Props {
  catalog: RoutingCatalog;
  platforms: string[];
  platformName: (platform: string) => string;
  onChange: (next: RoutingCatalog) => void;
  disabled?: boolean;
}

export function ChannelsPanel({ catalog, platforms, platformName, onChange, disabled }: Props) {
  const confirm = useRoutingConfirmation();
  const update = (index: number, patch: Partial<RoutingChannel>) => {
    const channel = catalog.channels[index];
    if (!channel) return;
    onChange({ ...catalog, channels: replaceAt(catalog.channels, index, { ...channel, ...patch }) });
  };
  const platformOptions = [...new Set([...platforms, ...catalog.channels.map(channel => channel.platform)])]
    .map(platform => ({ value: platform, label: platformName(platform) }));

  return (
    <section className={styles.section}>
      <div className={styles.sectionHead}>
        <div>
          <h3>渠道执行条件</h3>
          <p className={styles.hint}>
            渠道只定义平台、执行模板及协议限制；账号由使用此配置的分组授权，调度器从分组当前绑定账号中选择。
          </p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          isDisabled={disabled}
          onPress={() => onChange({
            ...catalog,
            channels: [...catalog.channels, { ...newChannel(platforms[0] ?? 'openai'), key: uniqueKey('channel', catalog.channels.map(channel => channel.key)) }],
          })}
        >
          <Plus className="h-3.5 w-3.5" /> 添加渠道
        </Button>
      </div>

      {catalog.channels.length === 0 ? <p className={styles.empty}>还没有渠道。每条执行线路都需要一个渠道。</p> : null}

      {catalog.channels.map((channel, index) => (
        <article key={`${channel.key}-${index}`} className={styles.card}>
          <div className={styles.row}>
            <TextInput
              value={channel.display_name ?? ''}
              placeholder={`${platformName(channel.platform)} 渠道（名称可选）`}
              disabled={disabled}
              onChange={display_name => update(index, { display_name })}
            />
            <Select
              ariaLabel="渠道平台"
              value={channel.platform}
              disabled={disabled}
              onChange={platform => update(index, { platform })}
              options={platformOptions}
            />
            <div className={styles.grow} />
            <Button
              variant="ghost"
              size="sm"
              aria-label={`删除渠道 ${channel.display_name || channel.key}`}
              isDisabled={disabled}
              onPress={() => {
                confirm({title: '确认删除？', message: `删除渠道「${channel.key}」？使用它的线路会一并删除。`, onConfirm: () => {
                onChange(removeChannel(catalog, index));
                }});
              }}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </div>

          {!channel.enabled ? <p className={styles.hint}>此渠道已在 DSL 中禁用；需要使用时请在 DSL 中启用。</p> : null}
          <div className={styles.channelFields}>
            <Field label="内部标识" hint="自动生成，供线路引用">
              <KeyField value={channel.key} ariaLabel="渠道键" placeholder="渠道键" disabled={disabled} onCommit={next => onChange(renameChannel(catalog, index, next))} />
            </Field>
            <Field label="执行模板" hint="模板决定凭证类型">
              <TextInput value={channel.execution_template ?? ''} disabled={disabled} onChange={execution_template => update(index, { execution_template })} />
            </Field>
            <Field label="允许协议" hint="不勾选表示不限制">
              <div className={styles.protocolChecks}>
                {protocolOptions.map(protocol => {
                  const checked = channel.allowed_protocols?.includes(protocol) ?? false;
                  return <label key={protocol} className={styles.protocolCheck}><input type="checkbox" checked={checked} disabled={disabled} onChange={event => {
                    const current = channel.allowed_protocols ?? [];
                    const next = event.target.checked ? [...new Set([...current, protocol])] : current.filter(item => item !== protocol);
                    update(index, { allowed_protocols: next.length ? next : undefined });
                  }} />{protocol}</label>;
                })}
              </div>
            </Field>
          </div>
          {channel.endpoint_config || channel.capability_overrides ? <p className={styles.hint}>该渠道还有 endpoint_config / capability_overrides，保存时原样保留。</p> : null}
        </article>
      ))}
    </section>
  );
}
