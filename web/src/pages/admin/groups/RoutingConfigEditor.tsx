import { useEffect, useMemo, useRef, useState } from 'react';
import { AlertDialog, Button, InputGroup, useOverlayState } from '@heroui/react';
import { Braces, PanelsTopLeft, Save } from 'lucide-react';
import { CommonModal } from '../../../shared/components/CommonModal';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { groupsApi } from '../../../shared/api/groups';
import { routingApi, type RoutingBinding, type RoutingBindingChange, type RoutingCatalog, type RoutingDraft, type RoutingDraftSummary } from '../../../shared/api/routing';
import { usePlatforms } from '../../../shared/hooks/usePlatforms';
import { emptyCatalog, formatRouting, parseCatalog, routingComparisonKey, timestampConfigName } from './routingEditor';
import { RoutingConfirmationContext, type Confirmation } from './routing/Confirmation';
import { CatalogSidebar, useCatalogSelection } from './routing/CatalogSection';
import { DraftsPanel, routingConfigRows, sidebarConfigs } from './routing/DraftsPanel';
import { firstRoutingView, RoutingWorkspace, type RoutingView } from './routing/RoutingWorkspace';
import { catalogIssue } from './routing/imageRouting';
import type { GroupOption, RoutingGroupList } from './routing/types';
import styles from './RoutingConfigModal.module.css';

const errorText = (reason: unknown) => reason instanceof Error ? reason.message : String(reason);

interface EditorDocument {
  catalog: RoutingCatalog;
  title: string;
  text: string;
  row: RoutingDraft | null;
  baseBundleID: number | null;
  savedKey: string;
}

function makeDocument(catalog = emptyCatalog(), title = '', row: RoutingDraft | null = null, baseBundleID: number | null = null): EditorDocument {
  const normalized = { ...catalog, bundle_id: 0 };
  const text = formatRouting(normalized);
  return { catalog: normalized, title, text, row, baseBundleID, savedKey: routingComparisonKey(normalized) };
}

async function loadDocument(summary: RoutingDraftSummary): Promise<EditorDocument> {
  if (summary.state === 'draft') {
    const row = await routingApi.draft(summary.id);
    if (!row.payload) throw new Error('草稿内容为空');
    return makeDocument(parseCatalog(formatRouting(row.payload)), row.title, row, row.base_bundle_id ?? null);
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
  const [view, setView] = useState<RoutingView>(firstRoutingView);
  const [dsl, setDSL] = useState(false);
  const [groupList, setGroupList] = useState<RoutingGroupList>();
  const selection = useCatalogSelection(document.catalog);
  const collection = dsl || view === 'tools' ? null : view === 'layers' ? 'requests' : view;
  const showSelector = selection.pickerOpen && collection !== null && document.catalog[collection].length > 0;
  const [workspaceID, setWorkspaceID] = useState(0);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
  const lock = useRef(false);
  const groupsRequest = useRef<Promise<GroupOption[]> | null>(null);
  const operations = useRef(new Map<number, { draftVersion: number; key: string }>());
  const { platforms, platformName } = usePlatforms();
  const { catalog, title, text, row, savedKey, baseBundleID } = document;
  const contentChanged = useMemo(() => {
    try {
      return routingComparisonKey(dsl ? parseCatalog(text) : catalog) !== savedKey;
    } catch {
      // Invalid DSL is still an unsaved edit.
      return true;
    }
  }, [catalog, dsl, text, savedKey]);
  const dirty = title.trim() !== (row?.title ?? '') || contentChanged;
  const published = row?.state === 'published';
  const bindingBundle = published ? row : row && row.revision > 0
    ? index.rows.find((item) => item.id === baseBundleID && item.state === 'published') : null;
  const selected = bindingBundle && index.rows.find((item) => item.id === bindingBundle.id && item.revision === bindingBundle.revision);
  const failed = selected?.validation_status === 'failed';
  const pending = selected?.validation_status === 'pending';
  const validationLabel = failed ? '未通过' : pending ? '待校验' : '已发布';
  const hasPending = index.rows.some((item) => item.validation_status === 'pending');
  const needsGroups = !dsl && view === 'requests';

  useEffect(() => {
    let active = true;
    void (async () => {
      try {
        const next = await loadIndex();
        if (!active) return;
        setIndex(next);
        const first = sidebarConfigs(next.rows)[0];
        if (first) {
          const loaded = await loadDocument(first.update ?? first.item);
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
        setNotice('绑定已保存，路由快照未就绪');
      }
    });
  }

  function install(next: EditorDocument) {
    setDocument(next);
    setView(firstRoutingView);
    setDSL(false);
    selection.reset();
    setWorkspaceID((current) => current + 1);
    setError('');
    setNotice('');
  }

  function edit(patch: Partial<Pick<EditorDocument, 'catalog' | 'title' | 'text'>>) {
    if (busy) return;
    const next = { ...document, ...patch };
    if (next.title === title && next.text === text) return;
    if (error && (patch.catalog || patch.text !== undefined)) setError('');
    setNotice('');
    setDocument(next);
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
    if (row?.id === summary.id) return;
    leave(() => void run(async () => install(await loadDocument(summary))));
  }

  function currentCatalog() {
    return dsl ? parseCatalog(text) : catalog;
  }

  function catalogForPublication() {
    const value = currentCatalog();
    const issue = catalogIssue(value);
    if (issue) throw new Error(issue);
    return value;
  }

  function navigate(next: RoutingView) {
    if ((!dsl && next === view) || busy) return;
    try {
      if (dsl) {
        const parsed = parseCatalog(text);
        setDocument({ ...document, catalog: parsed, text: formatRouting(parsed) });
        setDSL(false);
      }
      selection.setPickerOpen(false);
      setView(next);
      setError('');
    } catch (reason) {
      setError(`无法离开 JSON 编辑区，请先修正 DSL：${errorText(reason)}`);
    }
  }

  async function persist(value = currentCatalog()) {
    const name = title.trim() || timestampConfigName();
    if (row && name === row.title && !contentChanged) {
      setDocument(makeDocument(value, name, row, baseBundleID));
      return row;
    }
    const saved = !row ? await routingApi.create(baseBundleID, name, value)
      : published ? await routingApi.create(row.id, name, value, row.revision)
      : await routingApi.save({ ...row, title: name }, value);
    setDocument(makeDocument(value, saved.title, saved, baseBundleID));
    if (row && row.revision === saved.revision && row.draft_version === saved.draft_version) return saved;
    // Keep the edit token available even if the following publication fails.
    setIndex((prev) => {
      const previous = prev.rows.find((item) => item.id === saved.id);
      const summary: RoutingDraftSummary = {
        id: saved.id, title: saved.title, revision: saved.revision, draft_version: saved.draft_version, state: saved.state,
        base_bundle_id: baseBundleID, updated_at: previous?.updated_at ?? '',
      };
      return { ...prev, rows: previous ? prev.rows.map((item) => item.id === saved.id ? summary : item) : [summary, ...prev.rows] };
    });
    return saved;
  }

  function publish(target?: RoutingDraftSummary) {
    if (busy || (target && target.state !== 'draft')) return;
    // Never publish unrelated local changes along with a sidebar draft.
    const other = target && target.id !== row?.id ? target : null;
    if (!other && published) return;
    const updatesOpenBundle = other && other.revision > 0 && other.base_bundle_id === bindingBundle?.id;
    if (updatesOpenBundle && dirty) {
      setError('请先保存或放弃当前配置的修改，再发布它的更新草稿。');
      return;
    }
    try {
      const value = other ? undefined : catalogForPublication();
      const name = (other ? other.title : title).trim() || '未命名配置';
      const details = other ? `将发布服务器草稿${other.revision ? '' : ` #${other.id}`}，${updatesOpenBundle ? '发布后重新加载当前配置' : '不影响正在编辑的配置'}。`
        : `${dirty || !row ? '先保存到服务器，再发布。' : ''}${value?.requests.length ? `将发布 ${value.requests.length} 个请求名。` : '此配置没有请求名，发布后不会公开任何模型。'}`;
      const draft = other ?? row;
      const impact = draft && draft.revision > 0 && draft.base_bundle_id
        ? `将更新配置 #${draft.base_bundle_id}，所有已绑定分组将同步生效。`
        : '发布后不会自动变更分组绑定。';
      setConfirmation({
        title: `发布「${name}」？`, message: `${details} ${impact}`,
        confirmLabel: '确认发布', variant: 'primary',
        onConfirm: () => void run(async () => {
          const saved = other ?? (dirty || !row ? await persist(value) : row);
          if (!saved.draft_version) throw new Error('缺少草稿版本，请刷新后重试。');
          let op = operations.current.get(saved.id);
          if (!op || op.draftVersion !== saved.draft_version) {
            op = { draftVersion: saved.draft_version, key: crypto.randomUUID() };
            operations.current.set(saved.id, op);
          }
          const { bundle_id: id, revision, event_id: eventID } = await routingApi.publish(saved, op.key);
          operations.current.delete(saved.id);
          const head = { id, title: saved.title, state: 'published', revision, draft_version: undefined };
          if (value) setDocument(makeDocument(value, saved.title, head, id));
          setIndex((prev) => ({ ...prev, rows: prev.rows
            .filter((item) => item.id !== saved.id || item.id === id)
            .map((item) => item.id === id ? { ...item, ...head, validation_status: undefined, validation_error: undefined } : item) }));
          if (updatesOpenBundle) install(await loadDocument({ ...other, ...head }));
          setNotice(eventID === 0 ? `配置 #${id} 已发布，内容未变化，沿用修订 ${revision}` : `配置 #${id} 已发布`);
          await refresh();
        }),
      });
    } catch (reason) {
      setError(errorText(reason));
    }
  }

  function copy(target?: RoutingDraftSummary) {
    const other = target && target.id !== row?.id ? target : null;
    const duplicate = () => void run(async () => {
      const source = other ? await loadDocument(other) : { catalog: currentCatalog(), title, baseBundleID };
      const next = makeDocument(source.catalog, `${source.title.trim() || '未命名配置'} 副本`, null, source.baseBundleID);
      install(next);
    });
    if (other) leave(duplicate);
    else duplicate();
  }

  function remove(target?: RoutingDraftSummary) {
    const current = !target || target.id === row?.id;
    if (current && dirty) {
      setConfirmation({ title: '放弃未保存的修改？', message: '仅清除本次修改，不会删除服务器配置或改变分组绑定。',
        confirmLabel: '放弃修改', onConfirm: () => void run(async () => {
          const original = index.rows.find((item) => item.id === (row?.id ?? baseBundleID)) ?? index.rows[0];
          install(original ? await loadDocument(original) : makeDocument());
        }) });
      return;
    }
    if (!target || index.bindings.some((item) => item.bundle_id === target.id)) return;
    const original = target.state === 'draft' && target.revision > 0
      ? index.rows.find((item) => item.id === target.base_bundle_id && item.state === 'published') : undefined;
    setConfirmation({
      title: original ? '放弃草稿？' : '删除配置？',
      message: original ? `仅删除配置 #${original.id}「${original.title}」的更新草稿，已发布版本和分组绑定不变。`
        : `删除配置 #${target.id}「${target.title || '未命名配置'}」后，它将不再显示或可供绑定，历史审计数据保留。`,
      confirmLabel: original ? '放弃草稿' : '删除配置',
      onConfirm: () => void run(async () => {
        await routingApi.removeBundle(target.id);
        const rows = index.rows.filter((item) => item.id !== target.id);
        setIndex((prev) => ({ ...prev, rows }));
        if (current) {
          const next = original && sidebarConfigs(rows).find(({ item }) => item.id === original.id);
          install(next ? await loadDocument(next.update ?? next.item) : makeDocument());
        }
        setNotice(original ? '已放弃草稿' : `配置 #${target.id} 已删除`);
        await refresh();
      }),
    });
  }

  const status = busy ? '处理中…' : published ? (dirty ? '保存为草稿，不影响已绑定分组' : validationLabel)
    : dirty ? '临时草稿 · 关闭后不保留' : row ? '草稿已保存到服务器' : '新配置尚未保存';
  const statusTone = busy ? 'busy' : failed ? 'failed' : dirty ? 'dirty' : pending ? 'pending' : published ? 'published' : 'draft';

  return (
    <RoutingConfirmationContext.Provider value={setConfirmation}>
      <CommonModal state={state} title="全局路由配置" size="lg" surface={false} onCloseTrigger={close}
        bodyClassName={styles.editorBody} dialogStyle={{
          height: 'min(1180px, calc(100dvh - 1.5rem))', maxHeight: 'calc(100dvh - 1.5rem)',
          width: 'min(1680px, calc(100vw - 1.5rem))', maxWidth: 'calc(100vw - 1.5rem)', display: 'flex', flexDirection: 'column',
        }}
        footer={<div className={styles.editorFooter}>
          <p role="status" className={styles.footerStatus} data-tone={statusTone}>{status}</p>
          <div className={styles.footerActions}>
            <Button variant="ghost" isDisabled={busy} onPress={close}>关闭</Button>
            <Button variant="primary" isDisabled={busy || (!!row && !dirty)} onPress={() => void run(async () => {
              const saved = await persist();
              setNotice(saved.draft_version === row?.draft_version ? '内容未变化' : '草稿已保存');
            })}><Save aria-hidden="true" size={16} /> 保存到服务器</Button>
          </div>
        </div>}
      >
        <div className={`${styles.root} ${styles.editorRoot}`}>
          <div className={styles.editorLayout}>
            <aside className={styles.editorSidebar} aria-label="配置和草稿">
              <div className={styles.draftSurface} inert={showSelector} aria-hidden={showSelector || undefined}>
                <DraftsPanel rows={index.rows} bindings={index.bindings} currentId={row?.id} busy={busy} onLoad={load}
                  localTitle={!published && (!row || !index.rows.some((item) => item.id === row.id)) ? title.trim() : undefined}
                  dirty={dirty} baseBundleID={baseBundleID} draftTitle={!published && dirty ? title.trim() : undefined}
                  onRemove={remove} onCopy={copy} onPublish={publish} onRefresh={() => void run(refresh)} onNew={() => leave(() => install(makeDocument()))} />
              </div>
              {showSelector && <CatalogSidebar collection={collection} catalog={catalog} selection={selection} disabled={busy}
                paused={confirmation !== null} onChange={(next) => edit({ catalog: next, text: formatRouting(next) })} />}
            </aside>
            <section className={styles.editorMain} aria-label="配置内容">
              <header className={styles.bundleHeader}>
                <InputGroup fullWidth className={styles.bundleNameField} isDisabled={busy}>
                  <InputGroup.Input className={styles.bundleNameInput} aria-label="配置名称" value={title}
                    placeholder="留空时自动命名" disabled={busy} onChange={(event) => edit({ title: event.target.value })} />
                  <InputGroup.Suffix className={styles.bundleNameStatus}>
                    {notice && <span role="status" className={`${styles.bundleState} ${styles.bundleNoticeTag}`} title={notice}>{notice}</span>}
                    <span className={styles.bundleState} data-state={failed ? 'failed' : pending ? 'pending' : published ? 'published' : 'draft'}>
                      {published ? (dirty && !failed ? '未保存' : validationLabel) : dirty ? '临时草稿' : row ? '服务器草稿' : '草稿'}
                    </span>
                  </InputGroup.Suffix>
                </InputGroup>
                <div className={styles.modeSwitch} role="group" aria-label="编辑模式">
                  <button type="button" disabled={busy} aria-pressed={!dsl} onClick={() => navigate(view)}>
                    <PanelsTopLeft aria-hidden="true" size={15} />图形化
                  </button>
                  <button type="button" disabled={busy} aria-pressed={dsl} onClick={() => { selection.setPickerOpen(false); setDSL(true); }}>
                    <Braces aria-hidden="true" size={15} />DSL
                  </button>
                </div>
              </header>
              {failed && !error && <p role="alert" className={styles.workspaceError}>已发布配置校验未通过：{selected?.validation_error || '请检查模型、价格和插件配置。'}</p>}
              {error && <p role="alert" className={styles.workspaceError}>{error}</p>}
              <RoutingWorkspace key={workspaceID} catalog={catalog} selection={selection} bindings={index.bindings} bundles={index.rows} bindingBundleID={bindingBundle?.id ?? null}
                groupList={groupList} onRetryGroups={() => { groupsRequest.current = null; setGroupList(undefined); }}
                onBind={bind} view={view} dsl={dsl} onNavigate={navigate}
                onChange={(next) => edit({ catalog: next, text: formatRouting(next) })} busy={busy}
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
              <AlertDialog.Footer className={styles.confirmFooter}>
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
