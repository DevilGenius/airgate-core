import { Panel } from '../shared/components/Panel';
import { TokenTrendChart } from '../shared/charts/TokenTrendChart';
import { TimeSeriesChart } from '../shared/charts/TimeSeriesChart';
import { buildAPIKeyTrendModel } from '../shared/charts/apiKeyTrend';
import { Fragment, memo, useCallback, useMemo, useState, type CSSProperties, type ReactNode } from 'react';
import { keepPreviousData, useIsFetching, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Card } from '../shared/components/Card';
import { Alert, Skeleton, Tabs } from '@heroui/react';
import {
  Activity,
  Astroid,
  Bell,
  Calculator,
  CalendarDays,
  Clock,
  KeyRound,
  MoveDown,
  MoveRight,
  MoveUp,
  ToggleRight,
  Zap,
} from 'lucide-react';
import { dashboardApi } from '../shared/api/dashboard';
import { queryKeys } from '../shared/queryKeys';
import { DISTRIBUTION_COLORS } from '../shared/constants';
import { RefreshControl } from '../shared/components/RefreshControl';
import { CompactDataTable } from '../shared/components/CompactDataTable';
import { CostPair, CostValue } from '../shared/components/CostValue';
import { SimpleSelect } from '../shared/components/SimpleSelect';
import { UserSearchFilterComboBox } from '../shared/components/UserSearchFilterComboBox';
import { usePersistentAutoRefresh } from '../shared/hooks/usePersistentAutoRefresh';
import { STORAGE_KEYS } from '../shared/storageKeys';
import { type MetricTone, METRIC_TONE_CLASSES, METRIC_TONE_STYLES } from '../shared/ui/metricTones';
import type { DashboardStatsResp, DashboardTrendResp, DashboardUsageEstimate } from '../shared/types';

const DISTRIBUTION_DOT_COLORS = DISTRIBUTION_COLORS;
const DASHBOARD_AUTO_REFRESH_STORAGE_KEY = STORAGE_KEYS.ui.adminDashboardAutoRefresh;
const DASHBOARD_AUTO_REFRESH_OPTIONS = [0, 5, 15, 30] as const;

type RangePreset = 'today' | '7d' | '30d' | '90d';
type Granularity = 'hour' | 'day';

const RANGE_PRESETS = ['today', '7d', '30d', '90d'] as const;
type MetaTone = 'default' | 'success' | 'warning' | 'danger' | 'accent';

const META_TONE_CLASSES: Record<MetaTone, string> = {
  accent: 'text-primary',
  danger: 'text-danger',
  default: 'text-text',
  success: 'text-emerald-600 dark:text-emerald-400',
  warning: 'text-amber-600 dark:text-amber-400',
};


function fmtNum(n: number | undefined | null): string {
  if (n == null) return '0';
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(2)}K`;
  return n.toLocaleString();
}

function fmtDurationMs(ms: number | undefined | null): string {
  if (ms == null || ms <= 0) return '0s';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const seconds = ms / 1000;
  if (seconds >= 100) return `${Math.round(seconds)}s`;
  return `${seconds.toFixed(seconds >= 10 ? 1 : 2)}s`;
}

/** 速率指标紧凑格式化：最多 1 位小数（截断防进位），整数省略 .0 */
function fmtRate(n: number | undefined | null): string {
  if (n == null || n <= 0) return '0';
  const units: Array<[divisor: number, suffix: string]> = [
    [1_000_000_000, 'B'],
    [1_000_000, 'M'],
    [1_000, 'K'],
  ];
  for (const [divisor, suffix] of units) {
    if (n >= divisor) {
      const truncated = Math.floor((n / divisor) * 10) / 10;
      return `${Number.isInteger(truncated) ? truncated.toFixed(0) : truncated.toFixed(1)}${suffix}`;
    }
  }
  return String(Math.floor(n));
}

function fmtCoefficient(n: number | undefined | null): string {
  if (n == null || n <= 0) return '0.00';
  return n.toFixed(2);
}

export function fmtCostPerMinute(value: number | undefined | null): string {
  if (value == null || !Number.isFinite(value) || value <= 0) return '$0';
  return `$${value.toLocaleString(undefined, { maximumFractionDigits: 2 })}`;
}

export function fmtUsageEstimateDuration(minutes: number | undefined): string {
  if (minutes == null || !Number.isFinite(minutes) || minutes < 0) return '';
  const totalMinutes = Math.round(minutes);
  // 超过 1000h 时封顶显示 ">1000h"，避免超长文本撑破卡片布局。
  if (totalMinutes > 1000 * 60) return '>1000h';
  const hours = Math.floor(totalMinutes / 60);
  const remainingMinutes = totalMinutes % 60;
  if (hours <= 0) return `${remainingMinutes}m`;
  if (remainingMinutes === 0) return `${hours}h`;
  return `${hours}h${remainingMinutes}m`;
}

export function fmtUsageEstimateCost(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '$0';
  if (value < 1000) return `$${Math.round(value)}`;
  // 千位以上按 K/M/B 归一化（保留一位小数，整数去尾零），控制卡片内容宽度。
  const units: Array<{ divisor: number; suffix: string }> = [
    { divisor: 1e9, suffix: 'B' },
    { divisor: 1e6, suffix: 'M' },
    { divisor: 1e3, suffix: 'K' },
  ];
  for (const unit of units) {
    if (value < unit.divisor) continue;
    const scaled = Math.round((value / unit.divisor) * 10) / 10;
    // 四舍五入撞上下一档边界（如 999.95K → 1000.0K）时晋升到更大单位。
    if (scaled < 1000) {
      return `$${Number.isInteger(scaled) ? scaled : scaled.toFixed(1)}${unit.suffix}`;
    }
  }
  return `$${Math.round(value / 1e9)}B`;
}

/** 金额数字继承文字颜色，$ 默认绿色，也可单独指定颜色。 */
function GreenCost({ text, symbolClassName = 'text-success' }: { text: string; symbolClassName?: string }) {
  if (!text.startsWith('$')) return <>{text}</>;
  return (
    <>
      <span className={symbolClassName}>$</span>
      {text.slice(1)}
    </>
  );
}

function MutedSlashText({ text }: { text: string }) {
  const parts = text.split('/');
  return parts.map((part, index) => (
    <Fragment key={`${part}-${index}`}>
      {index > 0 ? <span className="mx-1 text-text-tertiary">/</span> : null}
      {part}
    </Fragment>
  ));
}

/** 短期额度 / 时间使用主字号，5h 账号额度 / 时间使用小字。 */
export function UsageEstimateCell({ estimate }: { estimate?: DashboardUsageEstimate }) {
  const { t } = useTranslation();
  const renderWindow = (window: DashboardUsageEstimate['total'] | undefined, compact = false) => {
    if (window?.status !== 'ready' || window.remaining_cost == null) {
      return <span className="font-sans text-xs">{t('dashboard.usage_estimate_insufficient')}</span>;
    }
    const duration = window.remaining_cost === 0 ? '0m' : window.remaining_minutes == null
      ? '>1000h'
      : fmtUsageEstimateDuration(window.remaining_minutes);
    return (
      <span className="inline-flex items-baseline gap-1">
        <GreenCost text={fmtUsageEstimateCost(window.remaining_cost)} />
        <span className={compact ? 'text-text-tertiary' : 'font-mono text-base leading-none text-text-tertiary'}>/</span>
        <span>{duration || '-'}</span>
      </span>
    );
  };
  return (
    <span className="inline-flex flex-wrap items-baseline gap-x-1.5 gap-y-1 font-mono font-semibold leading-none text-text">
      <span className="ag-dashboard-metric-value whitespace-nowrap text-xl leading-none">{renderWindow(estimate?.total)}</span>{' '}
      <span className="whitespace-nowrap text-xs leading-none">{renderWindow(estimate?.five_hour, true)}</span>
    </span>
  );
}

function MetricCard({
  icon,
  meta,
  metaTone = 'default',
  title,
  tone,
  value,
  valueSuffix,
}: {
  icon: ReactNode;
  meta: ReactNode;
  metaTone?: MetaTone;
  title: ReactNode;
  tone: MetricTone;
  value: ReactNode;
  valueSuffix?: string;
}) {
  return (
    <Card density="compact" className="ag-dashboard-metric min-h-[72px]">
      <Card.Content className="ag-dashboard-metric-content p-3">
        <div className="ag-dashboard-metric-copy flex flex-col self-stretch">
          <div className="flex h-5 min-w-0 items-center truncate text-sm font-semibold tracking-normal text-text">{title}</div>
          <div className="mt-auto flex min-w-0 items-baseline gap-2 pt-1">
            <div className="ag-dashboard-metric-value flex min-w-0 items-baseline font-mono text-xl font-semibold leading-none text-text">
              {value}
              {valueSuffix ? <span className="ml-1.5 text-[11px] font-medium leading-none text-text">{valueSuffix}</span> : null}
            </div>
            <div className={`min-w-0 truncate text-xs font-semibold ${META_TONE_CLASSES[metaTone]}`}>{meta}</div>
          </div>
        </div>
        <span
          className={`ag-dashboard-metric-badge h-11 w-11 shrink-0 items-center justify-center rounded-[var(--field-radius)] ring-1 shadow-sm ${METRIC_TONE_CLASSES[tone]}`}
          style={METRIC_TONE_STYLES[tone]}
        >
          {icon}
        </span>
      </Card.Content>
    </Card>
  );
}

/** 指标徽章的高位告警色（红/黑），RPM 负载徽章与用量估算 Bell 徽章共用，保证语义一致。 */
const METRIC_BADGE_DANGER_CLASS = 'bg-red-100 text-red-600 ring-red-200 dark:bg-red-400/15 dark:text-red-300 dark:ring-red-400/25';
const METRIC_BADGE_CRITICAL_CLASS = 'bg-zinc-900 text-white ring-zinc-700 dark:bg-zinc-950 dark:text-zinc-100 dark:ring-zinc-700';

/** RPM 负载等级对应的图标徽章配色：0 灰，≤50 同账号卡片(emerald)，≤200 同总Token卡片(stream)，≤500 同今日Token卡片(amber)，≤1000 红，>1000 黑 */
const RPM_BADGE_LEVELS: Array<{ max: number; className: string; style?: CSSProperties }> = [
  { max: 0, className: METRIC_TONE_CLASSES.gray, style: METRIC_TONE_STYLES.gray },
  { max: 50, className: METRIC_TONE_CLASSES.emerald, style: METRIC_TONE_STYLES.emerald },
  { max: 200, className: METRIC_TONE_CLASSES.stream, style: METRIC_TONE_STYLES.stream },
  { max: 500, className: METRIC_TONE_CLASSES.amber },
  { max: 1000, className: METRIC_BADGE_DANGER_CLASS },
];
const RPM_BADGE_MAX_CLASS = METRIC_BADGE_CRITICAL_CLASS;

function rpmBadge(rpm: number): { className: string; style?: CSSProperties } {
  for (const level of RPM_BADGE_LEVELS) {
    if (rpm <= level.max) return level;
  }
  return { className: RPM_BADGE_MAX_CLASS };
}

/** 用量估算 Bell 徽章配色：按所有非 Free 账号的短期可用总量分档。 */
const USAGE_ESTIMATE_BADGE_LEVELS: Array<{ maxExclusive: number; className: string }> = [
  { maxExclusive: 100, className: METRIC_BADGE_CRITICAL_CLASS },
  { maxExclusive: 200, className: METRIC_BADGE_DANGER_CLASS },
  { maxExclusive: 300, className: METRIC_TONE_CLASSES.amber },
];

export function usageEstimateBadgeClass(remainingCost: number | undefined): string {
  if (remainingCost == null || !Number.isFinite(remainingCost)) return METRIC_TONE_CLASSES.violet;
  for (const level of USAGE_ESTIMATE_BADGE_LEVELS) {
    if (remainingCost < level.maxExclusive) return level.className;
  }
  return METRIC_TONE_CLASSES.violet;
}

function PerformanceMetricCard({
  icon,
  rpm1m,
  rpm10m,
  title,
  tpm1m,
  tpm10m,
}: {
  icon: ReactNode;
  rpm1m: number;
  rpm10m: number;
  title: string;
  tpm1m: number;
  tpm10m: number;
}) {
  const { t } = useTranslation();
  const rpmTexts = [fmtRate(rpm1m), fmtRate(rpm10m)];
  const tpmTexts = [fmtRate(tpm1m), fmtRate(tpm10m)];
  const rpm1mInteger = Math.trunc(rpm1m);
  const rpm10mInteger = Math.trunc(rpm10m);
  const rpmTrend = rpm1mInteger > rpm10mInteger ? 'up' : rpm1mInteger < rpm10mInteger ? 'down' : 'flat';
  const badge = rpmBadge(rpm1m);
  return (
    <Card density="compact" className="ag-dashboard-metric min-h-[72px]">
      <Card.Content className="ag-dashboard-metric-content p-3">
        <div className="ag-dashboard-metric-copy flex flex-col self-stretch">
          <div className="flex h-5 min-w-0 items-center gap-1 text-sm font-semibold tracking-normal text-text-secondary">
            <span className="truncate">{typeof title === 'string' ? <MutedSlashText text={title} /> : title}</span>
            {rpmTrend === 'up' ? (
              <MoveUp className="h-3.5 w-3.5 shrink-0 text-success" />
            ) : rpmTrend === 'down' ? (
              <MoveDown className="h-3.5 w-3.5 shrink-0 text-danger" />
            ) : (
              <MoveRight className="h-3.5 w-3.5 shrink-0 text-black" />
            )}
          </div>
          <div className="mt-auto flex min-w-0 items-baseline gap-x-1 whitespace-nowrap pt-1">
            {rpmTexts.map((rpmText, index) => (
              <Fragment key={index}>
                {index > 0 ? (
                  <span aria-hidden="true" className="font-mono text-base leading-none text-text-tertiary">/</span>
                ) : null}
                <span className="flex items-baseline gap-x-1">
                  <span className="flex items-baseline gap-1">
                    <span className="ag-dashboard-metric-value font-mono text-xl font-semibold leading-none text-text-secondary">
                      {rpmText}
                    </span>
                    <span className="text-[11px] font-medium leading-none text-text-secondary">{t('dashboard.rpm')}</span>
                  </span>
                  <span className="flex items-baseline gap-1">
                    <span className="font-mono text-sm font-semibold leading-none text-text-secondary">
                      {tpmTexts[index]}
                    </span>
                    <span className="text-[11px] font-medium leading-none text-text-secondary">{t('dashboard.tpm')}</span>
                  </span>
                </span>
              </Fragment>
            ))}
          </div>
        </div>
        <span
          className={`ag-dashboard-metric-badge h-11 w-11 shrink-0 items-center justify-center rounded-[var(--field-radius)] ring-1 shadow-sm ${badge.className}`}
          style={badge.style}
        >
          {icon}
        </span>
      </Card.Content>
    </Card>
  );
}

function StatsSkeleton() {
  return (
    <div className="ag-dashboard-metrics-grid grid auto-rows-fr gap-3">
      {Array.from({ length: 8 }).map((_, index) => (
        <Card density="compact" className="ag-dashboard-metric min-h-[72px]" key={index}>
          <Card.Content className="ag-dashboard-metric-content p-3">
            <div className="ag-dashboard-metric-copy space-y-2">
              <Skeleton className="h-3 w-24" />
              <div className="flex items-baseline gap-2">
                <Skeleton className="h-6 w-24" />
                <Skeleton className="h-3 w-32" />
              </div>
            </div>
            <Skeleton className="ag-dashboard-metric-badge ag-dashboard-metric-badge-skeleton h-11 w-11 shrink-0 rounded-[var(--field-radius)]" />
          </Card.Content>
        </Card>
      ))}
    </div>
  );
}

const StatsCards = memo(function StatsCards({ stats }: { stats: DashboardStatsResp }) {
  const { t } = useTranslation();
  const todayImageRequests = stats.today_image_requests ?? 0;
  const todayTextRequests = Math.max(0, (stats.today_requests ?? 0) - todayImageRequests);
  const usageEstimate = stats.usage_estimate;
  const total = usageEstimate?.total;
  const totalRemainingCost = total?.status === 'ready' ? total.remaining_cost : undefined;
  return (
    <div className="ag-dashboard-metrics-grid grid auto-rows-fr gap-3">
      <Card density="compact" className="ag-dashboard-metric min-h-[72px]">
        <Card.Content className="ag-dashboard-metric-content p-3">
        <div className="ag-dashboard-metric-copy flex flex-col self-stretch">
          <div className="flex h-5 min-w-0 items-center truncate text-sm font-semibold tracking-normal text-text">
            <MutedSlashText text={t('dashboard.users_summary', { active: stats.active_users, total: stats.total_users })} />{' '}
            {t('dashboard.new_users', { count: stats.new_users_today })}
          </div>
          <div className="mt-auto flex min-w-0 items-baseline gap-x-2 whitespace-nowrap pt-1">
              <span className="flex items-baseline gap-1">
                <span className="ag-dashboard-metric-value font-mono text-xl font-semibold leading-none text-text">{stats.enabled_api_keys}</span>
                <span className="text-xs font-semibold leading-none text-text">{t('dashboard.enabled_label')}</span>
              </span>
              <span className="flex items-baseline gap-1">
                <span className="ag-dashboard-metric-value font-mono text-xl font-semibold leading-none text-text">{stats.total_api_keys}</span>
                <span className="text-xs font-semibold leading-none text-text">{t('dashboard.total_label')}</span>
              </span>
            </div>
          </div>
          <span
            className={`ag-dashboard-metric-badge h-11 w-11 shrink-0 items-center justify-center rounded-[var(--field-radius)] ring-1 shadow-sm ${METRIC_TONE_CLASSES.gray}`}
            style={METRIC_TONE_STYLES.gray}
          >
            <KeyRound className="h-5 w-5" />
          </span>
        </Card.Content>
      </Card>
      <MetricCard
        icon={<ToggleRight className="h-5 w-5" />}
        tone="emerald"
        title={t('dashboard.accounts')}
        value={stats.total_accounts}
        meta={t('dashboard.accounts_status', { closed: stats.closed_accounts, enabled: stats.enabled_accounts, errors: stats.error_accounts })}
      />
      <MetricCard
        icon={<Activity className="h-5 w-5" />}
        tone="cyan"
        title={t('dashboard.today_requests')}
        value={(
          <span className="inline-flex items-baseline gap-1">
            <span>{fmtNum(todayTextRequests)}</span>
            <span className="font-mono text-base leading-none text-text-tertiary">/</span>
            <span>{fmtNum(todayImageRequests)}</span>
          </span>
        )}
        valueSuffix={t('dashboard.image_suffix')}
        meta={t('dashboard.alltime_requests', { count: fmtNum(stats.alltime_requests) } as Record<string, string>)}
      />
      <MetricCard
        icon={<Clock className="h-5 w-5" />}
        tone="rose"
        title={t('dashboard.avg_response')}
        value={(
          <span className="inline-flex items-baseline gap-1">
            <span>{fmtDurationMs(stats.avg_first_event_ms)}</span>
            <span className="font-mono text-base leading-none text-text-tertiary">/</span>
            <span>{fmtDurationMs(stats.avg_duration_ms)}</span>
          </span>
        )}
        meta={
          (stats.avg_image_duration_ms ?? 0) > 0
            ? t('dashboard.image_response_time', { time: fmtDurationMs(stats.avg_image_duration_ms) })
            : undefined
        }
      />
      <PerformanceMetricCard
        icon={<Zap className="h-5 w-5" />}
        title={t('dashboard.performance_window', {
          coefficient1m: fmtCoefficient(stats.tpm_per_rpm_coefficient_1m),
          coefficient10m: fmtCoefficient(stats.tpm_per_rpm_coefficient_10m),
        })}
        rpm1m={stats.rpm_1m ?? 0}
        tpm1m={stats.tpm_1m ?? 0}
        rpm10m={stats.rpm_10m ?? 0}
        tpm10m={stats.tpm_10m ?? 0}
      />
      <Card density="compact" className="ag-dashboard-metric min-h-[72px]">
        <Card.Content className="ag-dashboard-metric-content p-3">
          <div className="ag-dashboard-metric-copy flex flex-col self-stretch">
            <div className="flex h-5 min-w-0 items-center truncate text-sm font-semibold tracking-normal text-text">
              {t('dashboard.usage_estimate')}(1min-<GreenCost text={fmtCostPerMinute(stats.account_cost_per_minute_1m)} /><span className="mx-1 text-text-tertiary">/</span>10min-<GreenCost text={fmtCostPerMinute(stats.account_cost_per_minute_10m)} />)
            </div>
            <div className="mt-auto flex min-w-0 items-baseline whitespace-nowrap pt-1">
              <UsageEstimateCell estimate={usageEstimate} />
            </div>
          </div>
          <span
            className={`ag-dashboard-metric-badge h-11 w-11 shrink-0 items-center justify-center rounded-[var(--field-radius)] ring-1 shadow-sm ${usageEstimateBadgeClass(totalRemainingCost)}`}
          >
            <Bell className="h-5 w-5" />
          </span>
        </Card.Content>
      </Card>
      <MetricCard
        icon={<Astroid className="h-5 w-5" />}
        tone="amber"
        title={t('dashboard.today_tokens')}
        value={fmtNum(stats.today_tokens)}
        meta={<CostPair actual={stats.today_cost} standard={stats.today_standard_cost} />}
      />
      <MetricCard
        icon={<Calculator className="h-5 w-5" />}
        tone="stream"
        title={t('dashboard.total_tokens')}
        value={fmtNum(stats.alltime_tokens)}
        meta={<CostPair actual={stats.alltime_cost} standard={stats.alltime_standard_cost} />}
      />
    </div>
  );
});

type DashboardDistributionTableRow = {
  actualCost: number;
  key: string | number;
  name: string;
  requests: number;
  standardCost: number;
  tokens: number;
};

type DashboardDistributionTab = 'model' | 'user' | 'account' | 'group';

function dashboardDistributionRows(trend: DashboardTrendResp, tab: DashboardDistributionTab): DashboardDistributionTableRow[] {
  if (tab === 'model') {
    return (trend.model_distribution ?? []).map((item) => ({
      actualCost: item.actual_cost,
      key: `model:${item.model}`,
      name: item.model,
      requests: item.requests,
      standardCost: item.standard_cost,
      tokens: item.tokens,
    }));
  }
  if (tab === 'user') {
    return (trend.user_ranking ?? []).map((item) => ({
      actualCost: item.actual_cost,
      key: `user:${item.user_id}`,
      name: item.email || `#${item.user_id}`,
      requests: item.requests,
      standardCost: item.standard_cost,
      tokens: item.tokens,
    }));
  }
  const items = tab === 'account' ? trend.account_distribution : trend.group_distribution;
  return (items ?? []).map((item) => ({
    actualCost: item.actual_cost,
    key: `${tab}:${item.id}`,
    name: item.name || `#${item.id}`,
    requests: item.requests,
    standardCost: item.standard_cost,
    tokens: item.tokens,
  }));
}

const DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS = {
  name: '32%',
  requests: '16%',
  tokens: '18%',
  actual: '17%',
  standard: '17%',
} as const;

export const ModelDistributionCard = memo(function ModelDistributionCard({ trend }: { trend: DashboardTrendResp }) {
  const { t } = useTranslation();
  const [tab, setTab] = useState<DashboardDistributionTab>('model');
  const tabTitleKeys = {
    model: 'dashboard.model_distribution',
    user: 'dashboard.user_ranking',
    account: 'dashboard.by_account',
    group: 'dashboard.by_group',
  } as const;
  const activeTitle = t(tabTitleKeys[tab]);
  const tableRows: DashboardDistributionTableRow[] = useMemo(
    () => dashboardDistributionRows(trend, tab),
    [trend, tab],
  );
  const firstColumnTitle = t({
    model: 'dashboard.model',
    user: 'dashboard.email',
    account: 'usage.upstream_credential',
    group: 'groups.group',
  }[tab]);
  const rowKey = useCallback((row: DashboardDistributionTableRow) => row.key, []);
  const columns = useMemo(() => [
    {
      key: 'name',
      title: firstColumnTitle,
      width: DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS.name,
      render: (row: DashboardDistributionTableRow, index: number) => (
        <>
          <span className="shrink-0 font-mono text-[11px] font-semibold text-text">#{index + 1}</span>
          <span className="h-2 w-2 shrink-0 rounded-full" style={{ background: DISTRIBUTION_DOT_COLORS[index % DISTRIBUTION_DOT_COLORS.length] }} />
          <span className="min-w-0 truncate font-medium text-text" title={row.name}>{row.name}</span>
        </>
      ),
    },
    {
      align: 'end' as const,
      key: 'requests',
      title: t('dashboard.requests'),
      width: DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS.requests,
      render: (row: DashboardDistributionTableRow) => <span className="truncate font-mono text-text">{row.requests.toLocaleString()}</span>,
    },
    {
      align: 'end' as const,
      key: 'tokens',
      title: t('dashboard.tokens'),
      width: DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS.tokens,
      render: (row: DashboardDistributionTableRow) => <span className="truncate font-mono text-text">{fmtNum(row.tokens)}</span>,
    },
    {
      align: 'end' as const,
      key: 'actual',
      title: t('dashboard.actual'),
      width: DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS.actual,
      render: (row: DashboardDistributionTableRow) => <CostValue className="truncate font-mono" value={row.actualCost} tone="actual" />,
    },
    {
      align: 'end' as const,
      key: 'standard',
      title: t('dashboard.standard'),
      width: DASHBOARD_DISTRIBUTION_COLUMN_WIDTHS.standard,
      render: (row: DashboardDistributionTableRow) => <CostValue className="truncate font-mono" value={row.standardCost} tone="standard" />,
    },
  ], [firstColumnTitle, t]);
  const distributionTabs = (
    <Tabs className="ag-segmented-tabs ag-segmented-tabs-compact ag-segmented-tabs-auto" selectedKey={tab} onSelectionChange={(key) => setTab(key as DashboardDistributionTab)}>
      <Tabs.List>
        {(['model', 'user', 'account', 'group'] as const).map((key, index) => (
          <Tabs.Tab id={key} key={key}>
            {index > 0 ? <Tabs.Separator /> : null}
            <Tabs.Indicator />
            <span>{t(tabTitleKeys[key])}</span>
          </Tabs.Tab>
        ))}
      </Tabs.List>
    </Tabs>
  );

  return (
    <Panel title={activeTitle} extra={distributionTabs}>
      <div className="ag-distribution-table-scroll ag-dashboard-distribution-scroll">
        <CompactDataTable
          key={tab}
          virtualize
          ariaLabel={activeTitle}
          className="ag-compact-data-table--dense ag-dashboard-distribution-table"
          emptyText={t('common.no_data')}
          minWidth={480}
          rowKey={rowKey}
          rows={tableRows}
          columns={columns}
        />
      </div>
    </Panel>
  );
}, (a, b) => a.trend.model_distribution === b.trend.model_distribution
  && a.trend.user_ranking === b.trend.user_ranking
  && a.trend.account_distribution === b.trend.account_distribution
  && a.trend.group_distribution === b.trend.group_distribution);

const TokenTrendCard = memo(function TokenTrendCard({ rows }: { rows: DashboardTrendResp['token_trend'] }) {
  const { t } = useTranslation();
  const data = useMemo(() => (rows ?? []).map(item => ({
    time: item.time, input: item.input_tokens, output: item.output_tokens,
    cacheRead: item.cached_input, cacheCreation: item.cache_creation,
    actualCost: item.actual_cost, standardCost: item.standard_cost,
  })), [rows]);
  return (
    <Panel title={t('dashboard.token_trend')}>
      <div className="ag-dashboard-token-trend-chart h-[248px] w-full min-w-0">
        {data.length > 0 ? <TokenTrendChart data={data} /> : (
          <div className="flex h-full items-center justify-center text-sm text-text">{t('common.no_data')}</div>
        )}
      </div>
    </Panel>
  );
});

const TopAPIKeysCard = memo(function TopAPIKeysCard({ rows }: { rows: DashboardTrendResp['top_api_keys'] }) {
  const { t } = useTranslation();
  const model = useMemo(() => buildAPIKeyTrendModel(rows ?? [], t('usage.api_key_plugin_call')), [rows, t]);
  return (
    <Panel title={t('dashboard.top_api_keys')}>
      <div className="ag-dashboard-api-key-trend-chart h-[268px] w-full min-w-0">
        {model.times.length > 0 ? <TimeSeriesChart model={model} label={t('dashboard.top_api_keys')} /> : (
          <div className="flex h-full items-center justify-center text-sm text-text">{t('common.no_data')}</div>
        )}
      </div>
    </Panel>
  );
});

const TrendCharts = memo(function TrendCharts({ trend }: { trend: DashboardTrendResp }) {
  return (
    <div className="ag-dashboard-trends">
      <div className="ag-dashboard-trend-grid grid grid-cols-1 gap-4">
        <ModelDistributionCard trend={trend} />
        <TokenTrendCard rows={trend.token_trend} />
      </div>
      <TopAPIKeysCard rows={trend.top_api_keys} />
    </div>
  );
});

type TrendParams = Parameters<typeof dashboardApi.trend>[0];

const DashboardStats = memo(function DashboardStats({ userId }: { userId?: number }) {
  const { t } = useTranslation();
  const { data, isLoading, error } = useQuery({
    queryKey: queryKeys.dashboard(userId),
    queryFn: () => dashboardApi.stats(userId ? { user_id: userId } : undefined),
  });
  return (
    <>
      {error ? (
        <Alert status="danger">
          {t('dashboard.load_failed', { error: error instanceof Error ? error.message : '' })}
        </Alert>
      ) : null}
      {isLoading ? <StatsSkeleton /> : data ? <StatsCards stats={data} /> : null}
    </>
  );
});

function DashboardRefresh({ params }: { params: TrendParams }) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const [autoRefresh, setAutoRefresh] = usePersistentAutoRefresh(DASHBOARD_AUTO_REFRESH_STORAGE_KEY, 0, DASHBOARD_AUTO_REFRESH_OPTIONS);
  const statsKey = queryKeys.dashboard(params.user_id);
  const trendKey = queryKeys.dashboardTrend(params);
  const statsFetching = useIsFetching({ queryKey: statsKey, exact: true });
  const trendFetching = useIsFetching({ queryKey: trendKey, exact: true });
  const refreshing = statsFetching + trendFetching > 0;
  const refresh = useCallback(() => {
    void client.refetchQueries({ queryKey: queryKeys.dashboard(params.user_id), exact: true, type: 'active' });
    void client.refetchQueries({ queryKey: queryKeys.dashboardTrend(params), exact: true, type: 'active' });
  }, [client, params]);
  return (
    <RefreshControl
      value={autoRefresh}
      options={DASHBOARD_AUTO_REFRESH_OPTIONS}
      ariaLabel={t('dashboard.auto_refresh')}
      refreshAriaLabel={t('common.refresh', 'Refresh')}
      onChange={setAutoRefresh}
      onAutoRefresh={refresh}
      onRefresh={refresh}
      isRefreshing={refreshing}
      isAutoRefreshing={refreshing}
      isAutoRefreshDisabled={params.range !== 'today'}
    />
  );
}

const DashboardFilters = memo(function DashboardFilters({ userId, isToday, granularity, onUser, onGranularity }: {
  userId?: number;
  isToday: boolean;
  granularity: Granularity;
  onUser: (id?: number) => void;
  onGranularity: (value: Granularity) => void;
}) {
  const { t } = useTranslation();
  const [label, setLabel] = useState('');
  const options = useMemo(() => [
    { key: 'day', label: t('dashboard.granularity_day') },
    { key: 'hour', label: t('dashboard.granularity_hour') },
  ], [t]);
  const selectUser = useCallback((value: string, name: string) => {
    onUser(value ? Number(value) : undefined);
    setLabel(value ? name : '');
  }, [onUser]);
  return (
    <div className="ag-dashboard-toolbar-col-4">
      <div className="ag-dashboard-toolbar-control">
        <UserSearchFilterComboBox
          ariaLabel={t('dashboard.all_users')}
          emptyPrompt={t('dashboard.all_users')}
          loadingLabel={t('common.loading')}
          noDataLabel={t('common.no_data')}
          placeholder={t('dashboard.all_users')}
          selectedKey={userId ? String(userId) : null}
          selectedLabel={label}
          onSelectionChange={selectUser}
        />
      </div>
      <div className="ag-dashboard-toolbar-control">
        <SimpleSelect
          ariaLabel={t('dashboard.granularity')}
          fullWidth
          isDisabled={isToday}
          items={options}
          selectedKey={granularity}
          selectedLabel={(
            <span className="inline-flex min-w-0 items-center gap-1.5">
              <CalendarDays className="h-3.5 w-3.5 shrink-0 text-text-tertiary" />
              <span className="min-w-0 truncate">{options.find(item => item.key === granularity)?.label}</span>
            </span>
          )}
          onSelectionChange={key => onGranularity(key as Granularity)}
        />
      </div>
    </div>
  );
});

export default function DashboardPage() {
  const { t } = useTranslation();
  const [range, setRange] = useState<RangePreset>('today');
  const [granularity, setGranularity] = useState<Granularity>('day');
  const [selectedUserId, setSelectedUserId] = useState<number | undefined>();
  const isTodayRange = range === 'today';
  const selectedGranularity = isTodayRange ? 'hour' : granularity;
  const trendParams = useMemo(() => ({
    range,
    granularity: selectedGranularity,
    ...(selectedUserId ? { user_id: selectedUserId } : {}),
  }), [range, selectedGranularity, selectedUserId]);

  return (
    <div className="ag-dashboard-page">
      <DashboardStats userId={selectedUserId} />

      <div className="ag-dashboard-toolbar py-1">
        <div className="ag-dashboard-toolbar-col-1">
          <Tabs
            className="ag-segmented-tabs ag-segmented-tabs-dashboard w-full"
            selectedKey={range}
            onSelectionChange={(key) => setRange(key as RangePreset)}
          >
            <Tabs.List
              className="w-full ag-dashboard-range-list"
              style={{ '--range-index': RANGE_PRESETS.indexOf(range), '--range-count': RANGE_PRESETS.length } as CSSProperties}
            >
              {RANGE_PRESETS.map((item, index) => (
                <Tabs.Tab id={item} key={item} className="flex-1 min-w-0">
                  {index > 0 ? <Tabs.Separator /> : null}
                  <span>{t(`dashboard.range_${item}`)}</span>
                </Tabs.Tab>
              ))}
            </Tabs.List>
          </Tabs>
        </div>

        <div className="ag-dashboard-toolbar-col-3">
          <div className="ag-dashboard-toolbar-refresh">
            <DashboardRefresh params={trendParams} />
          </div>
        </div>

        <DashboardFilters
          userId={selectedUserId}
          isToday={isTodayRange}
          granularity={selectedGranularity}
          onUser={setSelectedUserId}
          onGranularity={setGranularity}
        />
      </div>

      <DashboardTrends params={trendParams} />
    </div>
  );
}

function DashboardTrends({ params }: { params: TrendParams }) {
  const { data, isLoading } = useQuery({
    queryKey: queryKeys.dashboardTrend(params),
    queryFn: () => dashboardApi.trend(params),
    placeholderData: keepPreviousData,
  });
  if (data) return <TrendCharts trend={data} />;
  if (!isLoading) return null;
  return (
    <div className="ag-dashboard-trends">
      <div className="ag-dashboard-trend-grid grid grid-cols-1 gap-4">
        {Array.from({ length: 2 }).map((_, index) => (
          <Card className="ag-dashboard-panel" key={index}>
            <Card.Content>
              <Skeleton className="ag-dashboard-token-trend-skeleton h-[280px] w-full" />
            </Card.Content>
          </Card>
        ))}
      </div>
      <Card className="ag-dashboard-panel">
        <Card.Content>
          <Skeleton className="ag-dashboard-api-key-trend-skeleton h-[300px] w-full" />
        </Card.Content>
      </Card>
    </div>
  );
}
