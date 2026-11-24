import { useEffect, useState } from 'react';
import { Button, Table } from '@heroui/react';
import { Radar } from 'lucide-react';
import { routingApi, type RoutingBinding, type RoutingCatalog } from '../../../../shared/api/routing';
import styles from '../RoutingConfigModal.module.css';
import { efforts } from '../routingEditor';
import { Field, Select, TextInput } from './Fields';
import type { RoutingGroupList } from './types';

const entrypoints = [
  { value: '/v1/responses', label: 'Responses' },
  { value: '/v1/chat/completions', label: 'Chat' },
  { value: '/v1/messages', label: 'Messages' },
  { value: 'custom', label: '自定义入口…' },
];

type Preview = Awaited<ReturnType<typeof routingApi.preview>>;

function PreviewResults({ result, busy }: { result?: Preview; busy: boolean }) {
  const candidates = result?.candidates ?? [];
  return (
    <Table variant="secondary" className={styles.candidateFrame}>
      <Table.ScrollContainer className={styles.candidateScroller} role="region" aria-label="预览结果" aria-live="polite" tabIndex={0}>
        <Table.Content className={styles.candidateTable} aria-label="预览候选">
          <Table.Header>
            <Table.Column isRowHeader>实际模型</Table.Column>
            <Table.Column>上游凭证</Table.Column>
            <Table.Column>有效优先级</Table.Column>
          </Table.Header>
          <Table.Body renderEmptyState={() => (
            <div className={styles.candidateEmpty}>
              {result ? result.reason ?? '无合格凭证' : busy ? '正在预览…' : '暂无预览结果'}
            </div>
          )}>
          {candidates.map((item) => {
            const layer = item.layer ? `回退 ${item.layer}` : '首选层';
            const target = `${item.platform} / ${item.target}`;
            const credential = `#${item.account_id} · ${item.credential_type}`;
            const prioritySource = item.override == null ? '继承默认值' : `覆盖默认值 ${item.base_priority}`;
            const id = `${item.layer}:${item.model}:${item.target}:${item.account_id}`;
            return (
              <Table.Row key={id} id={id}>
                <Table.Cell><span title={`${item.model} · ${layer} · ${target}`}>
                  <strong>{item.model}</strong><small><span>{layer}</span> · <span>{target}</span></small>
                </span></Table.Cell>
                <Table.Cell><span title={`${item.account_name} · ${credential}`}>
                  <strong>{item.account_name}</strong><small>{credential}</small>
                </span></Table.Cell>
                <Table.Cell><span title={`${item.priority} · ${prioritySource}`}>
                  <strong className={styles.candidatePriority} data-override={item.override != null}>{item.priority}</strong><small>{prioritySource}</small>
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

export function PreviewPanel({ catalog, bindings, groupList, onRetryGroups, initialModel, readOnly }: {
  catalog: RoutingCatalog;
  bindings: RoutingBinding[];
  groupList?: RoutingGroupList;
  onRetryGroups: () => void;
  initialModel: string;
  readOnly: boolean;
}) {
  const [selectedGroup, setSelectedGroup] = useState(0);
  const [source, setSource] = useState('editor');
  const [published, setPublished] = useState<{ id: number; catalog: RoutingCatalog }>();
  const [selectedModel, setSelectedModel] = useState(initialModel);
  const [entrypoint, setEntrypoint] = useState('/v1/responses');
  const [customPath, setCustomPath] = useState('');
  const [effort, setEffort] = useState('');
  const [result, setResult] = useState<{ boundID: number; value: Preview }>();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const groups = groupList?.items ?? [];
  const group = groups.some((item) => item.id === selectedGroup) ? selectedGroup : groups[0]?.id ?? 0;
  const loadingGroups = !groupList;
  const groupError = groupList?.error;
  const boundID = source === 'bound' ? bindings.find((item) => item.group_id === group)?.bundle_id ?? 0 : 0;
  const requests = (source === 'editor' ? catalog : published?.id === boundID ? published.catalog : undefined)?.requests ?? [];
  const model = requests.some((item) => item.key === selectedModel) ? selectedModel : requests[0]?.key ?? '';
  const path = entrypoint === 'custom' ? customPath.trim() : entrypoint;
  const modelPlaceholder = source === 'bound' && group && !boundID ? '分组未绑定'
    : boundID && published?.id !== boundID && !error ? '读取配置中…' : '暂无请求模型';

  useEffect(() => {
    if (!boundID) return;
    let active = true;
    void routingApi.bundle(boundID).then(
      ({ catalog: boundCatalog }) => { if (active) setPublished({ id: boundID, catalog: boundCatalog }); },
      (reason) => { if (active) setError(String(reason)); },
    );
    return () => { active = false; };
  }, [boundID]);

  function changePreviewOption(update: (value: string) => void) {
    return (value: string) => {
      setResult(undefined);
      setError('');
      update(value);
    };
  }

  async function preview() {
    if (busy || !group || !model || !path.startsWith('/')) return;
    setBusy(true);
    setResult(undefined);
    setError('');
    try {
      setResult({ boundID, value: await routingApi.preview(boundID, source === 'editor' ? catalog : undefined, group, model, path, effort) });
    } catch (reason) {
      setError(String(reason));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className={styles.previewPanel}>
      <form className={styles.previewForm} onSubmit={(event) => { event.preventDefault(); void preview(); }}>
        <fieldset disabled={busy} className={styles.previewControls}>
          <Select ariaLabel="配置来源" value={source} disabled={busy} onChange={changePreviewOption(setSource)} options={[
            { value: 'editor', label: readOnly ? '当前已发布配置' : '当前编辑内容' },
            { value: 'bound', label: '分组绑定配置' },
          ]} />
          <Select ariaLabel="凭证分组" value={group ? String(group) : ''} onChange={changePreviewOption((value) => setSelectedGroup(Number(value)))}
            disabled={busy || !groups.length} options={groups.map((item) => ({ value: String(item.id), label: `分组：${item.name}` }))}
            placeholder={loadingGroups ? '加载分组…' : '暂无分组'} />
          <Select ariaLabel="请求模型" value={model} onChange={changePreviewOption(setSelectedModel)} disabled={busy || !requests.length}
            options={requests.map((item) => ({ value: item.key, label: `模型：${item.key}` }))} placeholder={modelPlaceholder} />
          <Select ariaLabel="原生入口" value={entrypoint} disabled={busy} onChange={changePreviewOption(setEntrypoint)} options={entrypoints} />
          <Select ariaLabel="推理档位" value={effort} disabled={busy} onChange={changePreviewOption(setEffort)}
            options={efforts.map((value) => ({ value, label: `推理：${value || '默认'}` }))} />
          <Button type="submit" size="sm" variant="primary" isDisabled={!model || !group || !path.startsWith('/') || busy}>
            <Radar size={15} aria-hidden="true" />
            {busy ? '正在预览…' : '预览候选'}
          </Button>
        </fieldset>
        {entrypoint === 'custom' && <Field label="自定义入口路径" hint="以 / 开头">
          <TextInput value={customPath} onChange={changePreviewOption(setCustomPath)} disabled={busy} placeholder="例如 /responses" />
        </Field>}
        {groupError && <div className={styles.row}>
          <p role="alert" className={styles.error}>无法加载分组：{groupError}</p>
          <Button size="sm" variant="secondary" onPress={onRetryGroups}>重试</Button>
        </div>}
        {error && <p role="alert" className={styles.error}>{error}</p>}
      </form>
      <PreviewResults result={result && result.boundID === boundID ? result.value : undefined} busy={busy} />
    </div>
  );
}
