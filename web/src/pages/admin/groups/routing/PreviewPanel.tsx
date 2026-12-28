import { useEffect, useMemo, useState } from 'react';
import { Button, Table } from '@heroui/react';
import { Link2, Link2Off } from 'lucide-react';
import { routingApi, type RoutingBinding, type RoutingCatalog } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';
import { efforts, routesOf } from '../routingEditor';
import { Field, Select, TextInput } from './Fields';
import { catalogIssue, imageEditPath, imageGenerationPath } from './imageRouting';
import type { RoutingGroupList } from './types';

const entrypoints = [
  { value: '/v1/responses', label: 'Responses' },
  { value: '/v1/chat/completions', label: 'Chat' },
  { value: '/v1/messages', label: 'Messages' },
  { value: imageGenerationPath, label: '图片生成' },
  { value: imageEditPath, label: '图片编辑' },
  { value: 'custom', label: '自定义入口…' },
];

type Preview = Awaited<ReturnType<typeof routingApi.preview>>;

function PreviewResults({ result, busy, refreshing, emptyText }: {
  result?: Preview;
  busy: boolean;
  refreshing: boolean;
  emptyText: string;
}) {
  const candidates = result?.candidates ?? [];
  return (
    <Table variant="secondary" className={styles.candidateFrame} data-refreshing={refreshing || undefined}>
      <Table.ScrollContainer className={styles.candidateScroller} role="region" aria-label="预览结果" aria-busy={(busy || refreshing) || undefined} aria-live="polite" tabIndex={0}>
        <Table.Content className={styles.candidateTable} aria-label="预览候选">
          <Table.Header>
            <Table.Column isRowHeader>实际模型</Table.Column>
            <Table.Column>凭证池 → 出站协议</Table.Column>
            <Table.Column>上游凭证</Table.Column>
            <Table.Column>有效优先级</Table.Column>
          </Table.Header>
          <Table.Body renderEmptyState={() => (
            <div className={styles.candidateEmpty}>
              {result ? result.reason ?? '无合格凭证' : busy ? '正在预览…' : emptyText}
            </div>
          )}>
          {candidates.map((item) => {
            const layer = item.layer ? `回退 ${item.layer}` : '首选层';
            const outbound = `${item.pool} → ${item.upstream_protocol}${item.effort ? ` · ${item.effort}` : ''}`;
            const credential = `#${item.account_id} · ${item.credential_type}`;
            const id = `${item.layer}:${item.model}:${item.route_id}:${item.account_id}`;
            return (
              <Table.Row key={id} id={id}>
                <Table.Cell><span title={`${item.model} · ${layer} · ${item.platform}`}>
                  <strong>{item.model}</strong><small><span>{layer}</span> · ≤ {item.layer_attempts} 次 · <span>{item.platform}</span></small>
                </span></Table.Cell>
                <Table.Cell><span title={`${item.route_id} · ${outbound}`}>{outbound}{item.cost_meter && <small>成本：{item.cost_meter}</small>}</span></Table.Cell>
                <Table.Cell><span title={`${item.account_name} · ${credential}`}>
                  <strong>{item.account_name}</strong><small>{credential}</small>
                </span></Table.Cell>
                <Table.Cell><span>
                  <strong className={styles.candidatePriority}>{item.priority}</strong>
                </span></Table.Cell>
              </Table.Row>
            );
          })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  );
}

export function PreviewPanel({ catalog, model, groupList, bindings, onRetryGroups }: {
  catalog: RoutingCatalog;
  bindings: RoutingBinding[];
  model: string;
  groupList?: RoutingGroupList;
  onRetryGroups: () => void;
}) {
  const [selectedGroup, setSelectedGroup] = useState(0);
  const request = catalog.requests.find((item) => item.key === model);
  const imageRoute = !!request && routesOf(request).some((route) => !route.disabled && route.protocol === 'images');
  const [selectedPath, setSelectedPath] = useState<{ image: boolean; value: string }>();
  const entrypoint = selectedPath?.image === imageRoute ? selectedPath.value : imageRoute ? imageGenerationPath : '/v1/responses';
  const [customPath, setCustomPath] = useState('');
  const [selectedEffort, setEffort] = useState('');
  const groupOptions = useMemo(() => {
    const assigned = new Set(bindings.filter(({ bundle_id }) => bundle_id > 0).map(({ group_id }) => group_id));
    return (groupList?.items ?? []).map(({ id, name }) => {
      const bound = assigned.has(id);
      const status = bound ? '已绑定' : '未绑定';
      const Icon = bound ? Link2 : Link2Off;
      return {
        value: String(id),
        label: `分组：${name} ${status}`,
        labelContent: (
          <span className={styles.previewGroup}>
            <span className={styles.previewGroupName}>分组：{name}</span>
            <span className={styles.bindingTag} data-bound={bound}>
              <Icon size={13} aria-hidden="true" />{status}
            </span>
          </span>
        ),
      };
    });
  }, [groupList, bindings]);
  const selected = groupOptions.find((item) => item.value === String(selectedGroup)) ?? groupOptions[0];
  const group = Number(selected?.value ?? 0);
  const loadingGroups = !groupList;
  const groupError = groupList?.error;
  const path = entrypoint === 'custom' ? customPath.trim() : entrypoint;

  const imagePath = path === imageGenerationPath || path === imageEditPath;
  const effort = imagePath ? '' : selectedEffort;
  const issue = useMemo(() => catalogIssue(catalog), [catalog]);
  const query = useMemo(() => !issue && group && model && path.startsWith('/')
    ? { catalog, group, model, path, effort } : null, [catalog, group, model, path, effort, issue]);
  const [response, setResponse] = useState<{ query: NonNullable<typeof query>; result?: Preview; error?: string }>();
  const exact = query && response?.query === query ? response : undefined;
  // Keep the previous preview visible while the next query loads to avoid blanking and layout jumps.
  const displayed = query ? (exact ?? (response?.result && response.query.path === path ? response : undefined)) : undefined;
  const pending = !!query && !exact;
  const refreshing = pending && !!displayed?.result;

  useEffect(() => {
    if (!query) return;
    const controller = new AbortController();
    const { signal } = controller;
    const load = async () => {
      try {
        const result = await routingApi.preview(0, query.catalog, query.group, query.model, query.path, query.effort, signal);
        if (!signal.aborted) setResponse({ query, result });
      } catch (reason) {
        if (!signal.aborted) setResponse({ query, error: String(reason) });
      }
    };
    if (entrypoint !== 'custom') {
      void load();
      return () => controller.abort();
    }
    const timer = window.setTimeout(() => { void load(); }, 250);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [query, entrypoint]);

  return (
    <div className={styles.previewPanel}>
      <div className={styles.previewForm}>
        <fieldset className={styles.previewControls}>
          <Select ariaLabel="凭证分组" value={group ? String(group) : ''} onChange={(value) => setSelectedGroup(Number(value))}
            disabled={!groupOptions.length} options={groupOptions}
            placeholder={loadingGroups ? '加载分组…' : '暂无分组'} />
          <Select ariaLabel="入站协议" value={entrypoint} onChange={(value) => setSelectedPath({ image: imageRoute, value })} options={entrypoints} />
          <Select ariaLabel="推理档位" value={effort} onChange={setEffort} disabled={imagePath}
            options={efforts.map((value) => ({ value, label: `推理：${value || '默认'}` }))} />
        </fieldset>
        {imagePath && !imageRoute && entrypoint !== 'custom' && <p className={styles.hint}>{path} · 当前请求未启用图片协议，请在线路编排的「协议 / 成本」中选择 Images。</p>}
        {entrypoint === 'custom' && <Field className={styles.fieldCompact} label="自定义入口路径" hint="以 / 开头">
          <TextInput value={customPath} onChange={setCustomPath} placeholder="例如 /responses" />
        </Field>}
        {groupError && <div className={styles.row}>
          <p role="alert" className={styles.error}>无法加载分组：{groupError}</p>
          <Button size="sm" variant="secondary" onPress={onRetryGroups}>重试</Button>
        </div>}
        {exact?.error && <p role="alert" className={styles.error}>{exact.error}</p>}
      </div>
      <PreviewResults result={displayed?.result} busy={pending && !displayed?.result} refreshing={refreshing}
        emptyText={issue || (model ? '暂无预览结果' : '暂无请求模型')} />
    </div>
  );
}
