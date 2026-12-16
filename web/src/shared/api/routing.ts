import { del, get, post, put } from './client';

/** A rate is bound to one dimension; `when` narrows it to attribute values. */
export interface RoutingRate {
  dimension: string;
  amount: string;
  per: string;
  when?: Record<string, string>;
}

/** Model-owned rate card: a model cannot be stored without one. */
export interface RoutingPricing {
  currency: string;
  /** Omitted or auto: client protocol for sales, execution endpoint for costs. */
  meter_scheme?: string;
  meter_scheme_version?: number;
  rates: RoutingRate[];
  tiering?: unknown;
}

export type ToolPolicy =
  | { action: 'strip' | 'deny' }
  | { action: 'bill'; price: string; cost: string; per: string };
export type ToolPolicies = Record<string, ToolPolicy>;

export interface RoutingModel {
  tool_costs?: Record<string, string>;
  key: string;
  display_name?: string;
  description?: string;
  context_window?: number;
  max_output_tokens?: number;
  capabilities?: unknown;
  enabled: boolean;
  profile?: { series?: string; edition?: string; max_effort?: string; tags?: string[] };
  pricing: RoutingPricing;
}

export interface RoutingRoute {
  tool_costs?: Record<string, string>;
  id?: string;
  disabled?: boolean;
  model: string;
  pool: string;
  platform: string;
  execution_template: 'api_key' | 'oauth' | '';
  capability_overrides?: { features?: string[]; context_window?: number; max_output_tokens?: number };
  upstream_model?: string;
  protocol?: string;
  max_effort?: string;
  /** Omitted means the route is priced by the model it executes. */
  actual_pricing?: RoutingPricing;
}

export interface RouteLayer {
  max_attempts: number;
  routes: RoutingRoute[];
}
export interface RoutingRequest {
  tool_policies?: ToolPolicies;
  key: string;
  /** Reference a registered price or define a private sale card, never both. */
  price_model?: string;
  pricing?: RoutingPricing;
  contract?: string;
  layers: RouteLayer[];
}
export interface RoutingContract {
  min_success_rate?: number;
  cognition_passed?: boolean;
  key: string;
  series?: string;
  edition?: string;
  min_effort?: string;
  tags?: string[];
}
export interface PoolScope {
  pool: string;
  platform: string;
  type: string;
}
export interface GroupMember extends PoolScope {
  id: number;
  name: string;
  priority: number;
}
export type MemberChange = { account_id: number } & Partial<Pick<GroupMember, 'pool' | 'priority'>>;

export type MemberPriorityOperation =
  | { priority: number }
  | { priority_offset: number }
  | { priority_sequence: { initial: number; step: number; group_size: number } };

export interface PreviewCandidate {
  account_id: number;
  account_name: string;
  platform: string;
  credential_type: string;
  upstream_protocol: string;
  cost_meter?: string;
  effort?: string;
  model: string;
  route_id: string;
  pool: string;
  layer: number;
  layer_attempts: number;
  priority: number;
}

export interface RoutingBinding {
  group_id: number;
  bundle_id: number;
  revision: number;
}
export interface RoutingBindingChange {
  group_id: number;
  action: 'bind' | 'unbind';
}
export interface RoutingCatalog {
  tool_policies?: ToolPolicies;
  bundle_id?: number;
  models: RoutingModel[];
  requests: RoutingRequest[];
  contracts: RoutingContract[];
  policy_snapshot?: unknown;
}
export interface RoutingDraft {
  id: number;
  /** Optimistic lock for unpublished edits; not a published revision. */
  draft_version?: number;
  revision: number;
  state: string;
  title: string;
  base_bundle_id?: number | null;
  payload?: RoutingCatalog;
}

/** Draft row shown in the editor's draft list. */
export interface RoutingDraftSummary {
  id: number;
  base_bundle_id: number | null;
  draft_version?: number;
  revision: number;
  state: string;
  title: string;
  updated_at: string;
  validation_status?: 'pending' | 'passed' | 'failed';
  validation_error?: string;
}

const base = '/api/v1/admin/routing';
export const routingApi = {
  pools: (groupID?: number) => get<{ items: PoolScope[] }>(`${base}/pools${groupID === undefined ? '' : `?group_id=${groupID}`}`),
  groupMembers: (groupID: number) => get<{ items: GroupMember[] }>(`${base}/groups/${groupID}/members`),
  applyMemberPriorities: (groupID: number, accountIDs: number[], operation: MemberPriorityOperation & { pool?: string }) =>
    post<{ snapshot_loaded: boolean }>(`${base}/groups/${groupID}/members/priority`, { account_ids: accountIDs, ...operation }),
  saveGroupMembers: (groupID: number, changes: MemberChange[]) =>
    put<{ snapshot_loaded: boolean }>(`${base}/groups/${groupID}/members`, { changes }),
  preview: (id: number, catalog: RoutingCatalog | undefined, group_id: number, model: string, path: string, effort: string, signal?: AbortSignal) =>
    post<{ candidates: PreviewCandidate[]; reason?: string; charge_price?: string; charge_meter?: string }>(`${base}/bundles/${id}/preview`, {
      catalog,
      group_id,
      model,
      path,
      effort,
    }, { signal }),
  bindings: () => get<{ items: RoutingBinding[] }>(`${base}/bindings`),
  saveBindings: (bundleID: number, changes: RoutingBindingChange[]) =>
    put<{ items: RoutingBinding[]; snapshot_loaded: boolean; generation_ingress_attached: boolean }>(
      `${base}/bundles/${bundleID}/bindings`,
      { changes },
    ),
  bundle: (id: number) => get<{ catalog: RoutingCatalog; state: string; title: string; revision: number }>(`${base}/bundles/${id}`),
  replace: (bundle: RoutingDraft, payload: RoutingCatalog) =>
    put<RoutingDraft>(`${base}/bundles/${bundle.id}`, {
      revision: bundle.revision,
      title: bundle.title,
      payload: { ...payload, bundle_id: 0 },
    }),
  bundles: (before?: number) =>
    get<{ items: RoutingDraftSummary[]; next_before: number }>(
      `${base}/bundles${before ? `?before=${before}` : ''}`,
    ),
  drafts: () => get<{ items: RoutingDraftSummary[] }>(`${base}/drafts`),
  draft: (id: number) => get<RoutingDraft>(`${base}/drafts/${id}`),
  removeBundle: (id: number) => del<{ id: number; deleted: boolean }>(`${base}/bundles/${id}`),
  create: (baseBundle: number | null, title: string, payload: RoutingCatalog, baseRevision?: number) =>
    post<RoutingDraft>(`${base}/drafts`, { base_bundle_id: baseBundle, base_revision: baseRevision, title, payload: { ...payload, bundle_id: 0 } }),
  save: (draft: RoutingDraft, payload: RoutingCatalog) =>
    put<RoutingDraft>(`${base}/drafts/${draft.id}`, {
      draft_version: draft.draft_version,
      title: draft.title,
      payload: { ...payload, bundle_id: 0 },
    }),
  publish: (draft: RoutingDraft, operationID: string) =>
    post<{ state: string; bundle_id: number; event_id: number; revision: number }>(`${base}/drafts/${draft.id}/publish`, {
      draft_version: draft.draft_version,
      operation_id: operationID,
    }),
};
