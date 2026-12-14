import { memo, useMemo, useRef, useSyncExternalStore, type CSSProperties, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useQueryClient } from '@tanstack/react-query';
import { RefreshCw, Server } from 'lucide-react';
import { getPluginPlatformIcon, getPlatformIconVersion, onPlatformIconChange } from '../../../app/plugin-frontend-registry';
import { useAccountMemberColumns } from './useAccountMemberColumns';
import { AccountIdentityCell } from './AccountIdentityCell';
import { accountsApi } from '../../../shared/api/accounts';
import { queryKeys } from '../../../shared/queryKeys';
import type { AccountResp } from '../../../shared/types';
import { useToast } from '../../../shared/ui';
import {
  AccountCapacityLiveChip,
  AccountRowActions,
  AccountSchedulingSwitch,
  AccountStatusCell,
  useUsageResetClock,
  type AccountCapacityStore,
  type AccountTableColumn,
  type AccountUsageCredits,
  type AccountUsageData,
  type AccountUsageInfo,
  type AccountUsageTodayStats,
  type AccountUsageWindow,
} from './AccountPageSupport';
import { buildWindowRows, getWindowDisplay, getWindowSlot, shouldExpandUsageWindows } from './accountUsageRows';
import {
  accountPoolDisplayName,
  accountPoolDisplayUsageWindows,
  isAccountPoolProAdjusted,
  type AccountPoolAdjustmentPlan,
} from './accountPoolAdjustment';

const ACCOUNT_GROUP_CARD_STYLE: CSSProperties = {
  background: 'var(--ag-bg-surface)',
  boxShadow: 'inset 0 0 0 1px color-mix(in oklab, var(--ag-primary) 28%, transparent)',
  color: 'var(--ag-text-secondary)',
};

const ACCOUNT_USAGE_BADGE_STYLE: CSSProperties = {
  background: 'var(--ag-bg-surface)',
  border: '1px solid var(--ag-glass-border)',
};

const ACCOUNT_USAGE_CELL_STYLE: CSSProperties = {
  fontFamily: 'var(--ag-font-mono)',
};

const ACCOUNT_USAGE_EMPTY_TEXT_STYLE: CSSProperties = {
  color: 'var(--ag-text-tertiary)',
};

const ACCOUNT_USAGE_REFRESH_ICON_STYLE: CSSProperties = {
  color: 'var(--ag-text-tertiary)',
};

type UsageMetricTone = 'info' | 'primary' | 'success' | 'warning';

type AccountUsageMetricLabels = {
  accountCostShort: string;
  imageCountInlineLabel: string;
  imageCountTooltip: string;
  refreshUsage: string;
  refreshUsageFailed: string;
  refreshUsageSuccess: string;
  refreshUsageLimited: string;
  todayAccessCount: string;
  todayStatsTooltip: string;
  userCostShort: string;
  accountCostTooltip: string;
  userCostTooltip: string;
};

type PreparedUsageWindowRow = {
  barPercent: number;
  color: string;
  id: string;
  label: string;
  percent: number;
  resetText: string;
  slot: string;
  title: string;
};

type PreparedUsageView = {
  accessImageText: string;
  accessRequestsText: string;
  accessText: string;
  canRefresh: boolean;
  credits: AccountUsageCredits | null;
  hasContent: boolean;
  hasTodayStats: boolean;
  missing: boolean;
  showImageCount: boolean;
  todayAccountCostText: string;
  todayStats: AccountUsageTodayStats | null;
  todayTokensText: string;
  todayUserCostText: string;
  windowRows: PreparedUsageWindowRow[];
  windowsClassName: string;
};

type PreparedRequestTime = {
  display: string;
  iso: string;
};

type AccountRowRenderMeta = {
  groupNames: string[];
  hiddenGroupCount: number;
  usage: PreparedUsageView;
  visibleGroups: string[];
};

const AccountUsageMetricChip = memo(function AccountUsageMetricChip({
  currency,
  hideLabelOnMobile,
  label,
  labelSecondary,
  mutedLabel,
  title,
  tone,
  value,
  valueSecondary,
}: {
  currency?: boolean;
  hideLabelOnMobile?: boolean;
  label: string;
  labelSecondary?: string;
  mutedLabel?: boolean;
  title?: string;
  tone: UsageMetricTone;
  value: string;
  valueSecondary?: string;
}) {
  const hasLabelSecondary = Boolean(labelSecondary);
  const hasValueSecondary = valueSecondary !== undefined;
  const labelClassName = mutedLabel
    ? 'ag-account-usage-metric-label text-text-secondary'
    : 'ag-account-usage-metric-label';

  return (
    <span
      className={`ag-account-usage-metric${hideLabelOnMobile ? ' ag-account-usage-metric--counts' : ''}`}
      data-tone={tone}
      title={title}
      aria-label={hideLabelOnMobile ? `${label}${hasLabelSecondary ? `/${labelSecondary}` : ''}: ${value}${hasValueSecondary ? `/${valueSecondary}` : ''}` : undefined}
    >
      <span className={labelClassName}>
        {hasLabelSecondary ? <span className="ag-account-usage-metric-segment">{label}</span> : label}
        {hasLabelSecondary ? (
          <>
            <span aria-hidden="true" className="ag-account-usage-metric-separator">/</span>
            <span className="ag-account-usage-metric-segment">{labelSecondary}</span>
          </>
        ) : null}
      </span>
      <span className="ag-account-usage-metric-value">
        {currency ? <span aria-hidden="true" className="ag-account-usage-metric-currency">$</span> : null}
        {hasValueSecondary ? <span className="ag-account-usage-metric-segment">{value}</span> : value}
        {hasValueSecondary ? (
          <>
            <span aria-hidden="true" className="ag-account-usage-metric-separator">/</span>
            <span className="ag-account-usage-metric-segment">{valueSecondary}</span>
          </>
        ) : null}
      </span>
    </span>
  );
});

const AccountUsageTodayMetricChips = memo(function AccountUsageTodayMetricChips({
  accessImageText,
  accessRequestsText,
  accessText,
  accountCostText,
  labels,
  showImageCount,
  tokensText,
  userCostText,
}: {
  accessImageText: string;
  accessRequestsText: string;
  accessText: string;
  accountCostText: string;
  labels: AccountUsageMetricLabels;
  showImageCount: boolean;
  tokensText: string;
  userCostText: string;
}) {
  return (
    <div className="ag-account-usage-metrics" title={labels.todayStatsTooltip}>
      <AccountUsageMetricChip
        hideLabelOnMobile
        label={showImageCount ? labels.imageCountInlineLabel : labels.todayAccessCount}
        labelSecondary={showImageCount ? labels.todayAccessCount : undefined}
        mutedLabel
        title={showImageCount ? labels.imageCountTooltip : undefined}
        tone="info"
        value={showImageCount ? accessImageText : accessText}
        valueSecondary={showImageCount ? accessRequestsText : undefined}
      />
      <AccountUsageMetricChip
        label="Token"
        mutedLabel
        tone="primary"
        value={tokensText}
      />
      <AccountUsageMetricChip
        currency
        label={labels.userCostShort}
        title={labels.userCostTooltip}
        tone="warning"
        value={userCostText}
      />
      <AccountUsageMetricChip
        currency
        label={labels.accountCostShort}
        title={labels.accountCostTooltip}
        tone="success"
        value={accountCostText}
      />
    </div>
  );
});

function toFiniteNumber(value: unknown) {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

function formatCompact(num: number, allowBillions = true) {
  if (!num) return '0';
  const abs = Math.abs(num);
  if (allowBillions && abs >= 1_000_000_000) return `${(num / 1_000_000_000).toFixed(1)}B`;
  if (abs >= 1_000_000) return `${(num / 1_000_000).toFixed(1)}M`;
  if (abs >= 1_000) return `${(num / 1_000).toFixed(1)}K`;
  return String(num);
}

function getResetSeconds(w: AccountUsageWindow, resetNow: number) {
  if (w.reset_at) {
    const delta = Date.parse(w.reset_at) - resetNow;
    if (Number.isFinite(delta)) return Math.max(0, Math.floor(delta / 1000));
  }
  if (typeof w.reset_seconds === 'number') return w.reset_seconds;
  if (typeof w.reset_after_seconds === 'number') return w.reset_after_seconds;
  return 0;
}

function formatReset(seconds: number) {
  if (!seconds || seconds <= 0) return '-';
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) {
    if (h > 0 || m === 0) return `${d}d${h}h`;
    return `${d}d${m}m`;
  }
  if (h > 0) return m > 0 ? `${h}h${m}m` : `${h}h`;
  return `${m}m`;
}

function usageColor(pct: number) {
  if (pct < 50) return 'var(--ag-success)';
  if (pct < 80) return 'var(--ag-warning)';
  return 'var(--ag-danger)';
}

function prepareUsageView(
  row: AccountResp,
  usage: AccountUsageInfo | undefined,
  resetNow: number,
  accountPoolAdjustmentPlans: ReadonlySet<AccountPoolAdjustmentPlan>,
  showAccountPoolAdjustedBaseFiveHour: boolean,
): PreparedUsageView {
  const missing = !usage;
  const windows: AccountUsageWindow[] = accountPoolDisplayUsageWindows(
    row,
    Array.isArray(usage?.windows) ? usage.windows : [],
    accountPoolAdjustmentPlans,
    showAccountPoolAdjustedBaseFiveHour,
  ) ?? [];
  const credits: AccountUsageCredits | null = usage?.credits || null;
  const todayStatsRaw = usage?.today_stats || null;
  const todayStats: AccountUsageTodayStats | null = todayStatsRaw
    ? {
        requests: toFiniteNumber(todayStatsRaw.requests),
        tokens: toFiniteNumber(todayStatsRaw.tokens),
        account_cost: toFiniteNumber(todayStatsRaw.account_cost),
        user_cost: toFiniteNumber(todayStatsRaw.user_cost),
      }
    : null;
  const windowRows = buildWindowRows(windows).map((item) => {
    const percent = Math.round(item.window.used_percent);
    const display = getWindowDisplay(item.window);
    const color = usageColor(item.window.used_percent);
    const { slot } = getWindowSlot(item.window);
    return {
      barPercent: Math.max(0, Math.min(100, percent)),
      color,
      id: item.id,
      label: display.label,
      percent,
      resetText: formatReset(getResetSeconds(item.window, resetNow)),
      slot,
      title: display.title,
    };
  });
  const hasTodayStats = todayStats != null;
  const showImageCount = row.platform === 'openai';
  const todayImageCount = showImageCount ? (row.today_image_count ?? 0) : 0;
  const accessRequestsText = formatCompact(todayStats?.requests ?? 0, false);
  const accessImageText = formatCompact(todayImageCount, false);
  const accessText = showImageCount ? `${accessRequestsText}/${accessImageText}` : accessRequestsText;
  const todayTokensText = todayStats ? formatCompact(todayStats.tokens) : '0';
  const todayUserCostText = todayStats ? todayStats.user_cost.toFixed(2) : '0.00';
  const todayAccountCostText = todayStats ? todayStats.account_cost.toFixed(2) : '0.00';
  return {
    accessImageText,
    accessRequestsText,
    accessText,
    canRefresh: row.type !== 'apikey',
    credits,
    hasContent: windowRows.length > 0 || Boolean(credits) || hasTodayStats,
    hasTodayStats,
    missing,
    showImageCount,
    todayAccountCostText,
    todayStats,
    todayTokensText,
    todayUserCostText,
    windowRows,
    windowsClassName: shouldExpandUsageWindows(windows)
      ? 'ag-account-usage-windows ag-account-usage-windows--expanded'
      : 'ag-account-usage-windows',
  };
}

function prepareRequestTime(value: string | undefined): PreparedRequestTime {
  if (!value) return { display: '-', iso: '' };
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return { display: '-', iso: '' };
  const pad = (part: number) => String(part).padStart(2, '0');
  const clock = `${pad(parsed.getHours())}:${pad(parsed.getMinutes())}`;
  const date = `${pad(parsed.getMonth() + 1)}/${pad(parsed.getDate())}`;
  return {
    display: `${clock} ${date}`,
    iso: parsed.toISOString(),
  };
}

export function isObservedToday(value: string | undefined, now = new Date()) {
  if (!value) return false;
  const observedAt = new Date(value);
  if (Number.isNaN(observedAt.getTime())) return false;
  return observedAt.getFullYear() === now.getFullYear()
    && observedAt.getMonth() === now.getMonth()
    && observedAt.getDate() === now.getDate();
}

function formatDailyUsageGrowth(value: number) {
  if (!Number.isFinite(value) || value < 0) return '0';
  return String(Math.round(value));
}

function formatUsageFullCost(value: number | undefined) {
  if (value == null || !Number.isFinite(value) || value <= 0) return null;
  return String(Math.round(value));
}

type UseAccountTableColumnsArgs = {
  accountPoolAdjustmentPlans: ReadonlySet<AccountPoolAdjustmentPlan>;
  showAccountPoolAdjustedBaseFiveHour: boolean;
  capacityStore: AccountCapacityStore;
  groupMap: Map<number, string>;
  onClearRateLimitMarkers: (id: number) => void;
  onDeleteAccount: (row: AccountResp) => void;
  onEditAccount: (row: AccountResp) => void;
  onRefreshToken: (id: number) => void;
  onStatsAccount: (id: number) => void;
  onTestAccount: (row: AccountResp) => void;
  onToggleScheduling: (id: number) => void;
  platformFilter: string;
  platformName: (platform: string) => string;
  platformsKey: string;
  groupID: number | null;
  rows: AccountResp[];
  usageData: AccountUsageData | undefined;
};

type UseAccountTableColumnsResult = {
  columns: AccountTableColumn[];
  rowMetaById: Map<number, AccountRowRenderMeta>;
};

function stringArraysEqual(left: string[], right: string[]) {
  return left.length === right.length && left.every((value, index) => value === right[index]);
}

function usageTodayStatsEqual(left: AccountUsageTodayStats | null, right: AccountUsageTodayStats | null) {
  if (left === right) return true;
  if (!left || !right) return false;
  return left.requests === right.requests
    && left.tokens === right.tokens
    && left.account_cost === right.account_cost
    && left.user_cost === right.user_cost;
}

function usageCreditsEqual(left: AccountUsageCredits | null, right: AccountUsageCredits | null) {
  if (left === right) return true;
  if (!left || !right) return false;
  return left.balance === right.balance && left.unlimited === right.unlimited;
}

function usageWindowRowsEqual(left: PreparedUsageWindowRow[], right: PreparedUsageWindowRow[]) {
  return left.length === right.length && left.every((item, index) => {
    const other = right[index];
    if (!other) return false;
    return item.barPercent === other.barPercent
      && item.color === other.color
      && item.id === other.id
      && item.label === other.label
      && item.percent === other.percent
      && item.resetText === other.resetText
      && item.title === other.title;
  });
}

function usageViewsEqual(left: PreparedUsageView, right: PreparedUsageView) {
  return left.accessImageText === right.accessImageText
    && left.accessRequestsText === right.accessRequestsText
    && left.accessText === right.accessText
    && left.canRefresh === right.canRefresh
    && usageCreditsEqual(left.credits, right.credits)
    && left.hasContent === right.hasContent
    && left.hasTodayStats === right.hasTodayStats
    && left.missing === right.missing
    && left.showImageCount === right.showImageCount
    && left.todayAccountCostText === right.todayAccountCostText
    && usageTodayStatsEqual(left.todayStats, right.todayStats)
    && left.todayTokensText === right.todayTokensText
    && left.todayUserCostText === right.todayUserCostText
    && left.windowsClassName === right.windowsClassName
    && usageWindowRowsEqual(left.windowRows, right.windowRows);
}

function accountRowRenderMetaEqual(left: AccountRowRenderMeta | undefined, right: AccountRowRenderMeta) {
  if (!left) return false;
  return left.hiddenGroupCount === right.hiddenGroupCount
    && stringArraysEqual(left.groupNames, right.groupNames)
    && stringArraysEqual(left.visibleGroups, right.visibleGroups)
    && usageViewsEqual(left.usage, right.usage);
}

export function useAccountTableColumns({
  accountPoolAdjustmentPlans,
  showAccountPoolAdjustedBaseFiveHour,
  capacityStore,
  groupMap,
  onClearRateLimitMarkers,
  onDeleteAccount,
  onEditAccount,
  onRefreshToken,
  onStatsAccount,
  onTestAccount,
  onToggleScheduling,
  platformFilter,
  platformName,
  platformsKey,
  groupID,
  rows,
  usageData,
}: UseAccountTableColumnsArgs): UseAccountTableColumnsResult {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const memberColumns = useAccountMemberColumns(groupID);
  // 图标注册表由整张表订阅一次，避免每个账号都挂载 PlatformIcon 的监听器。
  const platformIconVersion = useSyncExternalStore(onPlatformIconChange, getPlatformIconVersion, getPlatformIconVersion);
  const resetNow = useUsageResetClock(Boolean(usageData?.accounts));
  const rowMetaCacheRef = useRef<Map<number, AccountRowRenderMeta>>(new Map());

  const rowMetaById = useMemo(() => {
    const usageAccounts: Record<string, AccountUsageInfo> = usageData?.accounts ?? {};
    const previousMetaById = rowMetaCacheRef.current;
    const nextMeta = new Map<number, AccountRowRenderMeta>();

    for (const row of rows) {
      // Keep newer groups first regardless of relation query order after filter changes.
      const groupNames = [...(row.group_ids ?? [])].sort((a, b) => b - a).map((gid) => groupMap.get(gid) ?? `#${gid}`);
      const visibleGroups = groupNames.length > 3 ? groupNames.slice(0, 2) : groupNames.slice(0, 3);

      const rowMeta: AccountRowRenderMeta = {
        groupNames,
        hiddenGroupCount: Math.max(0, groupNames.length - visibleGroups.length),
        usage: prepareUsageView(
          row,
          usageAccounts[String(row.id)],
          resetNow,
          accountPoolAdjustmentPlans,
          showAccountPoolAdjustedBaseFiveHour,
        ),
        visibleGroups,
      };
      const previousMeta = previousMetaById.get(row.id);
      if (previousMeta && accountRowRenderMetaEqual(previousMeta, rowMeta)) {
        nextMeta.set(row.id, previousMeta);
      } else {
        nextMeta.set(row.id, rowMeta);
      }
    }

    rowMetaCacheRef.current = nextMeta;
    return nextMeta;
  }, [accountPoolAdjustmentPlans, groupMap, resetNow, rows, showAccountPoolAdjustedBaseFiveHour, t, usageData?.accounts]);

  const accountActionLabels = useMemo(() => ({
    actions: t('common.actions'),
    clearCooldowns: t('accounts.clear_family_cooldowns'),
    delete: t('common.delete'),
    edit: t('common.edit'),
    editShort: t('common.edit'),
    more: t('common.more'),
    refreshToken: t('accounts.refresh_token'),
    stats: t('accounts.view_stats'),
    statsShort: t('accounts.stats_short', '统计'),
    test: t('accounts.test_connection'),
    testShort: t('common.test'),
  }), [t]);

  const accountUsageLabels = useMemo<AccountUsageMetricLabels>(() => ({
    accountCostShort: t('accounts.account_cost_short', '成本'),
    imageCountInlineLabel: t('accounts.image_count_inline_label', '图').trim(),
    imageCountTooltip: t('accounts.image_count_tooltip', '生图请求数/总请求数'),
    refreshUsage: t('accounts.refresh_usage', '点击刷新用量'),
    refreshUsageFailed: t('accounts.refresh_usage_failed', '用量刷新失败'),
    refreshUsageSuccess: t('accounts.refresh_usage_success', '用量刷新成功'),
    refreshUsageLimited: t('accounts.refresh_usage_limited', '上游已限流'),
    todayAccessCount: t('accounts.today_access_count', '访问'),
    todayStatsTooltip: t('accounts.today_stats_tooltip', '今日账号消耗（本地时区自然日）'),
    userCostShort: t('accounts.user_cost_short', '消费'),
    accountCostTooltip: t('usage.account_cost', '上游计费'),
    userCostTooltip: t('usage.user_charged', '余额扣费'),
  }), [t]);

  const columns = useMemo<AccountTableColumn[]>(() => {
    const columns: AccountTableColumn[] = [
    {
      key: 'name',
      title: t('common.name'),
      width: '132px',
      mobileWidth: '112px',
      render: (row) => {
        const email = row.email;
        const displayName = accountPoolDisplayName(row, accountPoolAdjustmentPlans);
        return (
          <div className="flex w-full min-w-0 flex-col items-center text-center">
            <span style={{ color: 'var(--ag-text)' }} className="max-w-full truncate font-medium" title={displayName}>
              {displayName}
            </span>
            {email && (
              <span className="max-w-full truncate text-[11px]" style={{ color: 'var(--ag-text)' }} title={email}>
                {email}
              </span>
            )}
          </div>
        );
      },
    },
    {
      key: 'platform',
      title: t('accounts.platform_type'),
      width: '96px',
      mobileWidth: '84px',
      render: (row) => {
        const PlatformGlyph = getPluginPlatformIcon(row.platform) ?? Server;
        return (
          <AccountIdentityCell
            row={row}
            platformLabel={platformName(row.platform)}
            PlatformGlyph={PlatformGlyph}
            planOverride={isAccountPoolProAdjusted(row, accountPoolAdjustmentPlans) ? 'pro' : undefined}
          />
        );
      },
    },
    {
      key: 'groups',
      title: t('accounts.groups'),
      width: '92px',
      mobileWidth: '80px',
      align: 'center',
      render: (_row, rowMeta) => {
        const meta = rowMeta as AccountRowRenderMeta | undefined;
        if (!meta || meta.groupNames.length === 0) {
          return <span style={{ color: 'var(--ag-text-tertiary)' }}>-</span>;
        }
        return (
          <div className="ag-account-group-list" title={meta.groupNames.join('\n')}>
            {meta.visibleGroups.map((name, index) => (
              <span
                key={`${name}:${index}`}
                className="ag-account-group-chip"
              >
                {name}
              </span>
            ))}
            {meta.hiddenGroupCount > 0 ? (
              <span
                className="ag-account-group-chip ag-account-group-chip--more"
                style={ACCOUNT_GROUP_CARD_STYLE}
              >
                +{meta.hiddenGroupCount}
              </span>
            ) : null}
          </div>
        );
      },
    },
    {
      key: 'capacity',
      title: t('accounts.capacity'),
      width: '70px',
      mobileWidth: '62px',
      align: 'center',
      render: (row) => {
        const max = row.max_concurrency;
        return (
          <AccountCapacityLiveChip
            current={row.current_concurrency}
            max={max}
            rowId={row.id}
            store={capacityStore}
          />
        );
      },
    },
    {
      key: 'status',
      title: t('common.status'),
      width: '84px',
      mobileWidth: '76px',
      align: 'center',
      render: (row) => <AccountStatusCell row={row} />,
    },
    {
      key: 'scheduling',
      title: t('accounts.scheduling'),
      width: '80px',
      mobileWidth: '72px',
      align: 'center',
      render: (row) => (
        <AccountSchedulingSwitch
          ariaLabel={t('accounts.scheduling')}
          isSelected={row.state !== 'disabled'}
          rowId={row.id}
          onToggle={onToggleScheduling}
        />
      ),
    },
    ...memberColumns,
    {
      key: 'usage_window',
      title: t('accounts.usage_window'),
      width: '432px',
      mobileWidth: '400px',
      maxWidth: '432px',
      align: 'center',
      render: (row: AccountResp, rowMeta) => {
        const prepared = (rowMeta as AccountRowRenderMeta | undefined)?.usage;
        if (!prepared) {
          return <span style={ACCOUNT_USAGE_EMPTY_TEXT_STYLE}>-</span>;
        }

        const handleRefreshClick = async (event: MouseEvent<HTMLElement>) => {
          event.stopPropagation();
          const target = event.currentTarget as HTMLElement;
          target.style.opacity = '0.5';
          target.style.pointerEvents = 'none';
          try {
            const usage = await accountsApi.usageOne(row.id, { refresh: true });
            const limited = usage?.rate_limited === true;
            if (usage?.error || (!limited && !usage?.windows?.length && !usage?.credits)) {
              throw new Error(accountUsageLabels.refreshUsageFailed);
            }
            queryClient.setQueriesData<AccountUsageData>(
              { queryKey: queryKeys.accountUsage(platformFilter) },
              (current) => ({
                ...current,
                accounts: {
                  ...current?.accounts,
                  [String(row.id)]: limited
                    ? { ...current?.accounts?.[String(row.id)], ...usage }
                    : usage as AccountUsageInfo,
                },
              }),
            );
            await queryClient.invalidateQueries({ queryKey: queryKeys.accounts() });
            if (limited) toast('warning', accountUsageLabels.refreshUsageLimited);
            else toast('success', accountUsageLabels.refreshUsageSuccess);
          } catch (err) {
            const message = err instanceof Error && err.message ? err.message : accountUsageLabels.refreshUsageFailed;
            toast('error', message);
          } finally {
            target.style.opacity = '1';
            target.style.pointerEvents = '';
          }
        };

        if (prepared.missing) {
          return (
            <div
              className={
                prepared.canRefresh
                  ? 'flex items-center gap-1 cursor-pointer rounded px-1 py-0.5 transition-colors hover:bg-[var(--ag-glass-border)]'
                  : 'flex items-center gap-1 rounded px-1 py-0.5'
              }
              title={prepared.canRefresh ? accountUsageLabels.refreshUsage : undefined}
              onClick={prepared.canRefresh ? handleRefreshClick : undefined}
            >
              <span style={ACCOUNT_USAGE_EMPTY_TEXT_STYLE}>-</span>
              {prepared.canRefresh && <RefreshCw size={11} style={ACCOUNT_USAGE_REFRESH_ICON_STYLE} />}
            </div>
          );
        }

        if (!prepared.hasContent) {
          return (
            <div
              className={
                prepared.canRefresh
                  ? 'flex items-center gap-1 cursor-pointer rounded px-1 py-0.5 transition-colors hover:bg-[var(--ag-glass-border)]'
                  : 'flex items-center gap-1 rounded px-1 py-0.5'
              }
              title={prepared.canRefresh ? accountUsageLabels.refreshUsage : undefined}
              onClick={prepared.canRefresh ? handleRefreshClick : undefined}
            >
              <span style={ACCOUNT_USAGE_EMPTY_TEXT_STYLE}>-</span>
              {prepared.canRefresh && <RefreshCw size={11} style={ACCOUNT_USAGE_REFRESH_ICON_STYLE} />}
            </div>
          );
        }

        const hasTodayMetricChips = prepared.hasTodayStats;

        return (
          <div
            className={
              prepared.canRefresh
                ? 'ag-account-usage-cell ag-account-usage-cell--refreshable'
                : 'ag-account-usage-cell'
            }
            style={ACCOUNT_USAGE_CELL_STYLE}
            title={prepared.canRefresh ? accountUsageLabels.refreshUsage : undefined}
            onClick={prepared.canRefresh ? handleRefreshClick : undefined}
          >
            <div className={hasTodayMetricChips ? 'ag-account-usage-layout' : 'ag-account-usage-layout ag-account-usage-layout--centered'}>
              <div className={prepared.windowsClassName}>
                {prepared.windowRows.map((item) => (
                  <div key={item.id} className="ag-account-usage-window-row" data-slot={item.slot}>
                    <span className="ag-account-usage-window-label text-text-secondary" title={item.title}>
                      {item.label}
                    </span>
                    <div
                      className="ag-account-usage-bar"
                      style={{
                        '--ag-account-usage-bar-color': item.color,
                        '--ag-account-usage-bar-width': `${item.barPercent}%`,
                      } as CSSProperties}
                    />
                    <span className="ag-account-usage-percent" style={{ color: item.color }}>
                      {item.percent}%
                    </span>
                    <span className="ag-account-usage-reset" title={item.resetText}>
                      {item.resetText}
                    </span>
                  </div>
                ))}
                {prepared.credits && (
                  <div className="flex h-5 items-center gap-1">
                    <span className="inline-flex items-center justify-center px-1 py-0 rounded text-[10px] font-medium" style={ACCOUNT_USAGE_BADGE_STYLE}>
                      $
                    </span>
                    <span style={{ color: prepared.credits.unlimited ? 'var(--ag-success)' : prepared.credits.balance > 0 ? 'var(--ag-text)' : 'var(--ag-danger)' }}>
                      {prepared.credits.unlimited ? '∞' : `$${Number(prepared.credits.balance).toFixed(2)}`}
                    </span>
                  </div>
                )}
              </div>
              {hasTodayMetricChips && (
                <AccountUsageTodayMetricChips
                  accessImageText={prepared.accessImageText}
                  accessRequestsText={prepared.accessRequestsText}
                  accessText={prepared.accessText}
                  accountCostText={prepared.todayAccountCostText}
                  labels={accountUsageLabels}
                  showImageCount={prepared.showImageCount}
                  tokensText={prepared.todayTokensText}
                  userCostText={prepared.todayUserCostText}
                />
              )}
            </div>
          </div>
        );
      },
    },
    {
      key: 'last_used_at',
      title: t('accounts.last_used'),
      width: '104px',
      mobileWidth: '100px',
      align: 'center',
      render: (row) => {
        const access = prepareRequestTime(row.last_used_at);
        const growth = [
          isObservedToday(row.usage_5h_observed_at)
            ? {
                slot: '5h',
                value: formatDailyUsageGrowth(row.usage_5h_daily_growth ?? 0),
                fullCost: formatUsageFullCost(row.usage_5h_full_cost),
              }
            : null,
          isObservedToday(row.usage_7d_observed_at)
            ? {
                slot: '7d',
                value: formatDailyUsageGrowth(row.usage_7d_daily_growth ?? 0),
                fullCost: formatUsageFullCost(row.usage_7d_full_cost),
              }
            : null,
        ].filter((item): item is { slot: string; value: string; fullCost: string | null } => item !== null);
        const usageText = growth.map((item) => (
          `${item.slot} +${item.value}%${item.fullCost === null ? '' : `/$${item.fullCost}`}`
        )).join('\n');
        const detail = [access.display, usageText].filter(Boolean).join('\n');
        return (
          <div className="ag-account-request-times" title={detail}>
            <div className="ag-account-request-time">
              <time className="ag-account-request-time-value" dateTime={access.iso || undefined}>
                {access.display}
              </time>
            </div>
            {growth.length > 0 ? (
              <div className="ag-account-daily-usage-growth">
                {growth.map((item) => (
                  <span key={item.slot} className="ag-account-daily-usage-growth-item" data-slot={item.slot}>
                    <span className="ag-account-daily-usage-growth-slot">{item.slot}</span>
                    <span className="ag-account-daily-usage-growth-content">
                      <span className="ag-account-daily-usage-growth-value">+{item.value}%</span>
                      {item.fullCost !== null ? (
                        <>
                          <span className="ag-account-usage-full-estimate-separator">/</span>
                          <span className="ag-account-usage-full-estimate">
                            <span className="ag-account-usage-full-estimate-dollar">$</span>
                            {item.fullCost}
                          </span>
                        </>
                      ) : null}
                    </span>
                  </span>
                ))}
              </div>
            ) : null}
          </div>
        );
      },
    },
    {
      key: 'actions',
      title: t('common.actions'),
      width: '136px',
      mobileWidth: '124px',
      align: 'center',
      render: (row) => (
        <AccountRowActions
          row={row}
          labels={accountActionLabels}
          onEdit={onEditAccount}
          onDelete={onDeleteAccount}
          onTest={onTestAccount}
          onStats={onStatsAccount}
          onRefreshToken={onRefreshToken}
          onClearCooldowns={onClearRateLimitMarkers}
        />
      ),
    },
    ];
    return columns;
  }, [
    accountPoolAdjustmentPlans,
    accountActionLabels,
    accountUsageLabels,
    capacityStore,
    onClearRateLimitMarkers,
    onDeleteAccount,
    onEditAccount,
    onRefreshToken,
    onStatsAccount,
    onTestAccount,
    onToggleScheduling,
    platformFilter,
    platformName,
    platformIconVersion,
    platformsKey,
    queryClient,
    memberColumns,
    t,
    toast,
  ]);

  return useMemo(() => ({ columns, rowMetaById }), [columns, rowMetaById]);
}
