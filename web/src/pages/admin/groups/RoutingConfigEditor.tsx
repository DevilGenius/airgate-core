import { useEffect, useRef, useState } from 'react';
import { AlertDialog, Button, InputGroup, useOverlayState } from '@heroui/react';
import { CopyPlus, Trash2, Upload } from 'lucide-react';
import { CommonModal } from '../../../shared/components/CommonModal';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { groupsApi } from '../../../shared/api/groups';
import { routingApi, type RoutingBinding, type RoutingBindingChange, type RoutingCatalog, type RoutingDraft, type RoutingDraftSummary } from '../../../shared/api/routing';
import { usePlatforms } from '../../../shared/hooks/usePlatforms';
import { emptyCatalog, formatRouting, parseCatalog, timestampConfigName } from './routingEditor';
import { RoutingConfirmationContext, type Confirmation } from './routing/Confirmation';
import { DraftsPanel, routingConfigRows } from './routing/DraftsPanel';
import { RoutingWorkspace, type RoutingView } from './routing/RoutingWorkspace';
import type { GroupOption, RoutingGroupList } from './routing/types';
import styles from './RoutingConfigModal.module.css';

const errorText = (reason: unknown) => reason instanceof Error ? reason.message : String(reason);

interface EditorDocument {
  catalog: RoutingCatalog;
  title: string;
  text: string;
  row: RoutingDraft | null;
  baseBundleID: number | null;
  dirty: boolean;
}

function makeDocument(catalog = emptyCatalog(), title = '', row: RoutingDraft | null = null, baseBundleID: number | null = null): EditorDocument {
  const normalized = { ...catalog, bundle_id: 0 };
  return { catalog: normalized, title, text: formatRouting(normalized), row, baseBundleID, dirty: false };
}

async function loadDocument(summary: RoutingDraftSummary): Promise<EditorDocument> {
  if (summary.state === 'draft') {
    const row = await routingApi.draft(summary.id);
    if (!row.payload) throw new Error('草稿内容为空');
    return makeDocument(parseCatalog(formatRouting(row.payload)), row.title ?? '', row, row.base_bundle_id ?? null);
  }
  const { catalog, state, title, revision } = await routingApi.bundle(summary.id);
  return makeDocument(parseCatalog(formatRouting(catalog)), title, { id: summary.id, title, revision, state }, summary.id);
}

async function listPublished() {
  const published: RoutingDraftSummary[] = [];
  let before: number | undefined;
  do {
    const page = await routingApi.bundles(before);
    published.push(...page.items);
    before = page.next_before || undefined;
  } while (before);
  return published;
}

async function loadIndex() {
  const [drafts, bundles, bindings] = await Promise.all([routingApi.drafts(), listPublished(), routingApi.bindings()]);
  return { rows: routingConfigRows(drafts.items, bundles), bindings: bindings.items };
}

export function RoutingConfigEditor({ onClose }: { onClose: () => void }) {
  const [document, setDocument] = useState(makeDocument);
  const [index, setIndex] = useState<{ rows: RoutingDraftSummary[]; bindings: RoutingBinding[] }>({ rows: [], bindings: [] });
  const [view, setView] = useState<RoutingView>('requests');
  const [groupList, setGroupList] = useState<RoutingGroupList>();
  const [workspaceID, setWorkspaceID] = useState(0);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
  const lock = useRef(false);
  const groupsRequest = useRef<Promise<GroupOption[]> | null>(null);
  const operation = useRef<{ id: number; revision: number; key: string } | null>(null);
  const { platforms, platformName } = usePlatforms();
  const { catalog, title, text, row, dirty, baseBundleID } = document;
  const bindingBundle = row?.state === 'published' ? row : null;
  const published = !!bindingBundle;
  const selected = bindingBundle && index.rows.find((item) => item.id === bindingBundle.id && item.revision === bindingBundle.revision);
  const failed = selected?.validation_status === 'failed';
  const pending = selected?.validation_status === 'pending';
  const validationLabel = failed ? '未通过' : pending ? '待校验' : '已发布';
  const hasPending = index.rows.some((item) => item.validation_status === 'pending');
  const needsGroups = view === 'overview' || view === 'members';
  const boundGroups = published && row ? index.bindings.filter((item) => item.bundle_id === row.id).length : 0;

  useEffect(() => {
    let active = true;
    void (async () => {
      try {
        const next = await loadIndex();
        if (!active) return;
        setIndex(next);
        const first = next.rows[0];
        if (first) {
          const loaded = await loadDocument(first);
          if (active) setDocument(loaded);
        }
      } catch (reason) {
        if (active) setError(errorText(reason));
      } finally {
        if (active) setBusy(false);
      }
    })();
    return () => { active = false; };
  }, []);

  // Refresh verdicts only. Never replace an open document, local edits or
  // a newer revision with a background response from before a save.
  useEffect(() => {
    if (busy || !index.rows.some((item) => item.state === 'published')) return;
    let active = true;
    let checking = false;
    const timer = window.setInterval(async () => {
      if (window.document.hidden || lock.current || checking) return;
      checking = true;
      try {
        const latest = new Map((await listPublished()).map((item) => [item.id, item]));
        if (!active || lock.current) return;
        setIndex((current) => {
          let changed = false;
          const rows = current.rows.map((item) => {
            const next = latest.get(item.id);
            if (!next || item.revision !== next.revision || item.state !== 'published' ||
              (item.validation_status === next.validation_status && item.validation_error === next.validation_error)) return item;
            changed = true;
            return next;
          });
          return changed ? { ...current, rows } : current;
        });
      } catch {
        // Preserve the last verdict while Core is restarting.
      } finally {
        checking = false;
      }
    }, hasPending ? 3000 : 15000);
    return () => { active = false; window.clearInterval(timer); };
  }, [busy, hasPending, index.rows]);

  useEffect(() => {
    if (!needsGroups || groupList) return;
    let active = true;
    const request = (groupsRequest.current ??= groupsApi.listAll());
    void request.then((items) => { if (active) setGroupList({ items }); })
      .catch((reason) => { if (active) setGroupList({ items: [], error: errorText(reason) }); });
    return () => { active = false; };
  }, [needsGroups, groupList]);

  async function run(action: () => Promise<void>) {
    if (lock.current || busy) return;
    lock.current = true;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await action();
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }

  async function refresh() {
    setIndex(await loadIndex());
  }

  function bind(changes: RoutingBindingChange[]) {
    if (!bindingBundle) return;
    void run(async () => {
      const updated = await routingApi.saveBindings(bindingBundle.id, changes);
      const ids = new Set(updated.items.map((binding) => binding.group_id));
      setIndex((current) => ({ ...current, bindings: [...current.bindings.filter((binding) => !ids.has(binding.group_id)), ...updated.items] }));
      if (!updated.generation_ingress_attached || !updated.snapshot_loaded) {
        setNotice('分组绑定已保存，但当前节点的路由入口或快照未就绪。');
      }
    });
  }

  function install(next: EditorDocument) {
    setDocument(next);
    setView('requests');
    setWorkspaceID((current) => current + 1);
    setError('');
    setNotice('');
    operation.current = null;
  }

  function edit(patch: Partial<Pick<EditorDocument, 'catalog' | 'title' | 'text'>>) {
    if (busy) return;
    const next = { ...document, ...patch };
    if (next.title === title && next.text === text) return;
    setNotice('');
    setDocument({ ...next, dirty: true });
  }

  function leave(action: () => void, closing = false) {
    if (busy) return;
    if (!dirty) return action();
    setConfirmation({ title: '放弃未保存的修改？',
      message: '未保存的修改只在当前编辑中有效，离开后将丢失。',
      confirmLabel: closing ? '放弃并关闭' : '放弃并继续', cancelLabel: '继续编辑', onConfirm: action });
  }

  const close = () => leave(onClose, true);
  const state = useOverlayState({ isOpen: true, onOpenChange: (open) => { if (!open) close(); } });

  function load(summary: RoutingDraftSummary) {
    if (!dirty && row?.id === summary.id) return;
    leave(() => void run(async () => install(await loadDocument(summary))));
  }

  function currentCatalog() {
    return view === 'json' ? parseCatalog(text) : catalog;
  }

  function navigate(next: RoutingView) {
    if (next === view || busy) return;
    try {
      if (view === 'json') {
        const parsed = parseCatalog(text);
        setDocument({ ...document, catalog: parsed, text: formatRouting(parsed) });
      }
      setView(next);
      setError('');
    } catch (reason) {
      setError(`无法离开 JSON 编辑区，请先修正 DSL：${errorText(reason)}`);
    }
  }

  async function persist(value = currentCatalog()) {
    const name = title.trim() || timestampConfigName();
    let current = row;
    if (current?.state === 'published') {
      const saved = await routingApi.replace({ ...current, title: name }, value);
      setDocument(makeDocument(value, name, saved, current.id));
      return saved;
    }
    if (!current) {
      current = await routingApi.create(baseBundleID, value);
      setDocument({ ...document, row: current, dirty: true });
    }
    const updated = await routingApi.save({ ...current, title: name }, value);
    const saved = { ...current, ...updated, title: name };
    setDocument(makeDocument(value, name, saved, baseBundleID));
    return saved;
  }

  function publish() {
    if (published || busy) return;
    try {
      const value = currentCatalog();
      setConfirmation({
        title: '发布此路由配置？',
        message: `${dirty || !row ? '先保存到服务器，再发布。' : ''}${value.requests.length ? `将发布 ${value.requests.length} 个请求名。` : '此配置没有请求名，发布后不会公开任何模型。'} 发布后不会自动变更分组绑定。`,
        confirmLabel: '确认发布', variant: 'primary',
        onConfirm: () => void run(async () => {
          const saved = dirty || !row ? await persist(value) : row;
          if (!operation.current || operation.current.id !== saved.id || operation.current.revision !== saved.revision) {
            operation.current = { id: saved.id, revision: saved.revision, key: crypto.randomUUID() };
          }
          await routingApi.publish(saved, operation.current.key);
          setDocument(makeDocument(value, saved.title ?? title, { ...saved, state: 'published' }, saved.id));
          setNotice(`配置 #${saved.id} 已发布，可在「概览」中绑定分组。`);
          await refresh();
        }),
      });
    } catch (reason) {
      setError(errorText(reason));
    }
  }

  function copy() {
    try {
      const next = makeDocument(currentCatalog(), `${title.trim() || '未命名配置'} 副本`, null, baseBundleID);
      install({ ...next, dirty: true });
    } catch (reason) {
      setError(errorText(reason));
    }
  }

  function remove() {
    if (dirty) {
      setConfirmation({ title: '放弃未保存的修改？', message: '仅清除本次修改，不会删除服务器配置或改变分组绑定。',
        confirmLabel: '放弃修改', onConfirm: () => void run(async () => {
          const original = index.rows.find((item) => item.id === (row?.id ?? baseBundleID)) ?? index.rows[0];
          install(original ? await loadDocument(original) : makeDocument());
        }) });
      return;
    }
    if (!row || boundGroups) return;
    setConfirmation({
      title: '删除配置？', message: `删除配置 #${row.id} 后，它将不再显示或可供绑定，历史审计数据保留。`, confirmLabel: '删除配置',
      onConfirm: () => void run(async () => {
        await routingApi.removeBundle(row.id);
        install(makeDocument());
        setNotice(`配置 #${row.id} 已删除。`);
        await refresh();
      }),
    });
  }

  const bundleDetails = row ? `#${row.id} · 修订 ${row.revision}` : baseBundleID ? `复制自配置 #${baseBundleID}` : '新配置';
  const status = busy ? '处理中…' : published ? (dirty ? '保存后将同步更新所有已绑定分组' : validationLabel)
    : dirty ? '临时草稿 · 关闭后不保留' : row ? '草稿已保存到服务器' : '新配置尚未保存';

  return (
    <RoutingConfirmationContext.Provider value={setConfirmation}>
      <CommonModal state={state} title="全局路由配置" size="lg" surface={false} onCloseTrigger={close}
        bodyClassName={styles.editorBody} dialogStyle={{
          height: 'min(920px, calc(100dvh - 2rem))', maxHeight: 'calc(100dvh - 2rem)',
          width: 'min(1280px, calc(100vw - 2rem))', maxWidth: 'calc(100vw - 2rem)', display: 'flex', flexDirection: 'column',
        }}
        footer={<div className={styles.editorFooter}>
          <p role="status" className={styles.footerStatus}>{status}</p>
          <div className={styles.footerActions}>
            <Button variant="ghost" isDisabled={busy} onPress={close}>关闭</Button>
            {published ? (
              <Button variant="primary" isDisabled={busy || (!dirty && !failed)} onPress={() => void run(async () => {
                const saved = await persist();
                setNotice(`配置 #${saved.id} 已更新，分组绑定保持不变。`);
                await refresh();
              })}>保存并生效</Button>
            ) : <>
              <Button variant="secondary" isDisabled={busy || (!!row && !dirty)} onPress={() => void run(async () => {
                await persist();
                setNotice('草稿已保存到服务器，分组绑定不受影响。');
                await refresh();
              })}>保存到服务器</Button>
              <Button variant="primary" isDisabled={busy} onPress={publish}><Upload aria-hidden="true" size={16} /> 发布</Button>
            </>}
          </div>
        </div>}
      >
        <div className={`${styles.root} ${styles.editorRoot}`}>
          <div className={styles.editorLayout}>
            <aside className={styles.editorSidebar} aria-label="配置和草稿">
              <DraftsPanel rows={index.rows} bindings={index.bindings} currentId={row?.id} busy={busy} onLoad={load}
                onRefresh={() => void run(refresh)} onNew={() => leave(() => install(makeDocument()))} />
            </aside>
            <section className={styles.editorMain} aria-label="配置内容">
              <header className={styles.bundleHeader}>
                <InputGroup fullWidth className={styles.bundleNameField} isDisabled={busy}>
                  <InputGroup.Input className={styles.bundleNameInput} aria-label="配置名称" value={title}
                    placeholder="留空时自动命名" disabled={busy} onChange={(event) => edit({ title: event.target.value })} />
                  <InputGroup.Suffix className={styles.bundleNameStatus}>
                    <span className={styles.bundleState} data-state={failed ? 'failed' : pending ? 'pending' : published ? 'published' : 'draft'}>
                      {published ? (dirty && !failed ? '未保存' : validationLabel) : dirty ? '临时草稿' : row ? '服务器草稿' : '草稿'}
                    </span>
                  </InputGroup.Suffix>
                </InputGroup>
                <div className={styles.bundleControls}>
                  <span className={styles.bundleDetails}>
                    {bundleDetails}{boundGroups > 0 && <> · <span title={`${boundGroups} 个分组使用中`}>{boundGroups} 组</span></>}
                  </span>
                  <Button variant="ghost" size="sm" isDisabled={busy || (!row && !dirty)} onPress={copy}>
                    <CopyPlus aria-hidden="true" size={16} /> <span className={styles.bundleLabel}>复制为草稿</span>
                  </Button>
                  <span className={styles.bundleRemove} title={boundGroups && !dirty ? '解除分组绑定后才可删除此配置。' : undefined}>
                    <Button variant="danger" size="sm" isDisabled={busy || (!dirty && (!row || !!boundGroups))} onPress={remove}>
                      <Trash2 aria-hidden="true" size={16} /> <span className={styles.bundleLabel}>{dirty ? '放弃修改' : '删除'}</span>
                    </Button>
                  </span>
                </div>
              </header>
              {failed && !error && <p role="alert" className={styles.workspaceError}>已发布配置校验未通过：{selected?.validation_error || '请检查模型、价格和插件配置。'}</p>}
              {error && <p role="alert" className={styles.workspaceError}>{error}</p>}
              {notice && <p role="status" className={styles.workspaceNotice}>{notice}</p>}
              <RoutingWorkspace key={workspaceID} catalog={catalog} bindings={index.bindings} bundles={index.rows} bindingBundleID={bindingBundle?.id ?? null}
                groupList={groupList} onRetryGroups={() => { groupsRequest.current = null; setGroupList(undefined); }}
                onBind={bind} view={view} onNavigate={navigate}
                onChange={(next) => edit({ catalog: next, text: formatRouting(next) })} busy={busy} published={published}
                text={text} onTextChange={(next) => edit({ text: next })} platforms={platforms} platformName={platformName} />
            </section>
          </div>
        </div>
      </CommonModal>
      <AlertDialog isOpen={confirmation !== null} onOpenChange={(open) => { if (!open) setConfirmation(null); }}>
        <DialogTriggerShim />
        <AlertDialog.Backdrop>
          <AlertDialog.Container placement="center" size="sm">
            <AlertDialog.Dialog className="ag-elevation-modal">
              <AlertDialog.Header><AlertDialog.Icon status="warning" /><AlertDialog.Heading>{confirmation?.title}</AlertDialog.Heading></AlertDialog.Header>
              <AlertDialog.Body>{confirmation?.message}</AlertDialog.Body>
              <AlertDialog.Footer>
                <Button variant="secondary" onPress={() => setConfirmation(null)}>{confirmation?.cancelLabel ?? '取消'}</Button>
                <Button variant={confirmation?.variant ?? 'danger'} onPress={() => {
                  const action = confirmation?.onConfirm;
                  setConfirmation(null);
                  action?.();
                }}>{confirmation?.confirmLabel ?? '确认'}</Button>
              </AlertDialog.Footer>
            </AlertDialog.Dialog>
          </AlertDialog.Container>
        </AlertDialog.Backdrop>
      </AlertDialog>
    </RoutingConfirmationContext.Provider>
  );
}
