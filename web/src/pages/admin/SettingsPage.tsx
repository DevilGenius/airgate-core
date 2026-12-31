import { type FormEvent, useState, useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { Card } from '../../shared/components/Card';
import { ContentPage } from '../../shared/components/ContentPage';
import { Alert, AlertDialog, Button, Form, Input, Label, Modal, Spinner, Tabs, TextArea, useOverlayState } from '@heroui/react';
import { DialogTriggerShim } from '../../shared/components/DialogTriggerShim';
import { settingsApi } from '../../shared/api/settings';
import {
  adminApiKeyApi,
  credKeyApi,
  type ManagedAPIKeyResp,
} from '../../shared/api/adminApiKey';
import { defaultLogoUrl, useLogoUrl } from '../../app/providers/SiteSettingsProvider';
import { useCrudMutation } from '../../shared/hooks/useCrudMutation';
import { useClipboard } from '../../shared/hooks/useClipboard';
import { queryKeys } from '../../shared/queryKeys';
import { useToast } from '../../shared/ui';
import {
  Save, Loader2, Globe, Mail, MailSearch, Send, Upload, X, RotateCcw,
  ShieldCheck, Copy, Trash2, KeyRound, Download, Database, TriangleAlert, Gauge,
} from 'lucide-react';
import type { SettingItem, TestSMTPReq, TestNotificationReq } from '../../shared/types';
import { SystemUpdatePanel } from './SystemUpdatePanel';
import { NativeSwitch } from '../../shared/components/NativeSwitch';
import { CommonModal } from '../../shared/components/CommonModal';
import { sanitizeHtml } from '../../shared/utils/sanitizeHtml';

// ==================== 设置 key 定义 ====================

const SITE_KEYS = [
  'site_name', 'site_subtitle', 'site_logo', 'api_base_url',
  'contact_info', 'doc_url',
] as const;

const REG_KEYS = [
  'registration_enabled', 'email_verify_enabled',
  'registration_email_suffix_whitelist',
] as const;

const DEFAULT_KEYS = [
  'default_balance', 'default_concurrency',
] as const;

const SMTP_KEYS = [
  'smtp_host', 'smtp_port', 'smtp_username', 'smtp_password',
  'smtp_from_email', 'smtp_from_name', 'smtp_use_tls',
  'email_template_subject', 'email_template_body',
  'balance_alert_email_subject', 'balance_alert_email_body',
] as const;

const NOTIFICATION_KEYS = [
  'notification_enabled',
  'notification_webhook_url',
  'notification_webhook_header_name',
  'notification_webhook_header_value',
  'notification_webhook_body',
] as const;

const STORAGE_KEYS = [
  's3_endpoint', 's3_bucket', 's3_access_key', 's3_secret_key',
  's3_region', 's3_use_ssl', 's3_public_base_url',
  's3_presign_ttl_minutes', 's3_path_prefix', 'local_storage_dir',
  'asset_retention_generated_days',
] as const;

const PLUGIN_ROUTING_DEFAULTS = {
  plugin_route_failover: 'true',
  plugin_route_timeout_seconds: '600',
  plugin_route_max_attempts: '6',
} as const;

type PluginRoutingKey = keyof typeof PLUGIN_ROUTING_DEFAULTS;

const PLUGIN_ROUTING_MAX: Record<Exclude<PluginRoutingKey, 'plugin_route_failover'>, number> = {
  plugin_route_timeout_seconds: 3600,
  plugin_route_max_attempts: 32,
};

export function normalizePluginRoutingValue(key: PluginRoutingKey, raw: string | undefined): string {
  const trimmed = (raw ?? '').trim();
  if (key === 'plugin_route_failover') {
    return trimmed === 'true' || trimmed === 'false' ? trimmed : PLUGIN_ROUTING_DEFAULTS[key];
  }
  if (/^\d+$/.test(trimmed)) {
    const parsed = Number(trimmed);
    if (Number.isSafeInteger(parsed) && parsed >= 1 && parsed <= PLUGIN_ROUTING_MAX[key]) {
      return String(parsed);
    }
  }
  return PLUGIN_ROUTING_DEFAULTS[key];
}

const SCHEDULING_KEYS = [
  ...Object.keys(PLUGIN_ROUTING_DEFAULTS),
  'family_transient_backoff_seconds',
] as const;

const DEFAULT_EMAIL_SUBJECT = '{{site_name}} - 邮箱验证码';
const DEFAULT_EMAIL_BODY = `<div style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; max-width: 420px; margin: 0 auto; background: #ffffff; border-radius: 8px; border: 1px solid #e5e7eb;">
  <div style="padding: 32px 28px;">
    <div style="font-size: 16px; font-weight: 600; color: #111; margin-bottom: 20px;">{{site_name}}</div>
    <p style="color: #555; font-size: 14px; line-height: 1.6; margin: 0 0 24px;">您好，您正在注册账户，请使用以下验证码完成操作：</p>
    <div style="background: #f7f8fa; border: 1px solid #eef0f3; border-radius: 8px; padding: 20px; text-align: center; margin-bottom: 24px;">
      <span style="font-size: 32px; font-weight: 700; letter-spacing: 10px; color: #111;">{{code}}</span>
    </div>
    <p style="color: #999; font-size: 12px; line-height: 1.6; margin: 0;">验证码 10 分钟内有效，请勿泄露给他人。如非本人操作，请忽略此邮件。</p>
  </div>
  <div style="border-top: 1px solid #f0f0f0; padding: 14px 28px;">
    <p style="color: #c0c0c0; font-size: 11px; margin: 0; text-align: center;">此邮件由 {{site_name}} 系统自动发送，请勿直接回复</p>
  </div>
</div>`;

const DEFAULT_BALANCE_ALERT_SUBJECT = '{{site_name}} - 余额预警';
const DEFAULT_BALANCE_ALERT_BODY = `<div style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; max-width: 420px; margin: 0 auto; background: #ffffff; border-radius: 8px; border: 1px solid #e5e7eb;">
  <div style="padding: 32px 28px;">
    <div style="font-size: 16px; font-weight: 600; color: #111; margin-bottom: 20px;">{{site_name}}</div>
    <p style="color: #555; font-size: 14px; line-height: 1.6; margin: 0 0 16px;">您的账户余额已低于预警阈值：</p>
    <div style="background: #fef3c7; border: 1px solid #fde68a; border-radius: 8px; padding: 16px; margin-bottom: 20px;">
      <div style="display: flex; justify-content: space-between; margin-bottom: 8px;">
        <span style="color: #92400e; font-size: 13px;">当前余额</span>
        <span style="color: #92400e; font-size: 16px; font-weight: 700;">{{balance}}</span>
      </div>
      <div style="display: flex; justify-content: space-between;">
        <span style="color: #92400e; font-size: 13px;">预警阈值</span>
        <span style="color: #92400e; font-size: 13px;">{{threshold}}</span>
      </div>
    </div>
    <p style="color: #999; font-size: 12px; line-height: 1.6; margin: 0;">请及时充值以免影响正常使用。余额回到阈值以上后，预警将自动重置。</p>
  </div>
  <div style="border-top: 1px solid #f0f0f0; padding: 14px 28px;">
    <p style="color: #c0c0c0; font-size: 11px; margin: 0; text-align: center;">此邮件由 {{site_name}} 系统自动发送</p>
  </div>
</div>`;

const DEFAULT_NOTIFICATION_BODY = `{
  "title": "{{title}}",
  "message": "{{message}}"
}`;

// ==================== Tab 定义 ====================

type TabKey = 'site' | 'security' | 'smtp' | 'notification' | 'storage' | 'scheduling' | 'system';

const TABS: { key: TabKey; labelKey: string; icon: typeof Globe }[] = [
  { key: 'site', labelKey: 'settings.tab_site', icon: Globe },
  { key: 'security', labelKey: 'settings.tab_security', icon: ShieldCheck },
  { key: 'scheduling', labelKey: 'settings.tab_scheduling', icon: Gauge },
  { key: 'smtp', labelKey: 'settings.tab_smtp', icon: Mail },
  { key: 'notification', labelKey: 'settings.tab_notification', icon: Send },
  { key: 'storage', labelKey: 'settings.tab_storage', icon: Database },
  { key: 'system', labelKey: 'settings.tab_system', icon: Download },
];

// system tab 通过独立的 upgrade API 管理，不走通用 settings save 流程。
type SaveTabKey = Exclude<TabKey, 'security' | 'system'>;

const TAB_GROUP: Record<SaveTabKey, string> = {
  site: 'site',
  smtp: 'smtp',
  notification: 'notification',
  storage: 'storage',
  scheduling: 'scheduling',
};

const TAB_KEYS: Record<SaveTabKey, readonly string[]> = {
  site: SITE_KEYS,
  smtp: SMTP_KEYS,
  notification: NOTIFICATION_KEYS,
  storage: STORAGE_KEYS,
  scheduling: SCHEDULING_KEYS,
};

// ==================== Component ====================

function buildSettingsMap(settings?: SettingItem[]): Record<string, string> {
  const map: Record<string, string> = {};
  if (!settings) return map;
  for (const s of settings) {
    if (s.key in PLUGIN_ROUTING_DEFAULTS) {
      map[s.key] = normalizePluginRoutingValue(s.key as PluginRoutingKey, s.value);
    } else {
      map[s.key] = s.value;
    }
  }
  return map;
}

export default function SettingsPage() {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();

  const [activeTab, setActiveTab] = useState<TabKey>('site');
  const [hasChanges, setHasChanges] = useState(false);
  const [emailTplType, setEmailTplType] = useState<'verify' | 'balance_alert'>('verify');
  const [isEmailPreviewOpen, setEmailPreviewOpen] = useState(false);
  const [isSmtpTestOpen, setSmtpTestOpen] = useState(false);

  // 获取所有设置
  const { data: settings, isLoading } = useQuery({
    queryKey: queryKeys.settings(),
    queryFn: () => settingsApi.list(),
  });

  const [values, setValues] = useState<Record<string, string>>(() => buildSettingsMap(settings));
  const syncedSettingsRef = useRef<SettingItem[] | undefined>(settings);

  // 初始化（仅在服务端数据引用变化时同步，避免命中缓存的二次重渲染）
  useEffect(() => {
    if (settings && settings !== syncedSettingsRef.current) {
      syncedSettingsRef.current = settings;
      setValues(buildSettingsMap(settings));
      setHasChanges(false);
    }
  }, [settings]);

  // 保存
  const saveMutation = useCrudMutation({
    mutationFn: (items: SettingItem[]) => settingsApi.update({ settings: items }),
    successMessage: t('settings.save_success'),
    queryKey: queryKeys.settings(),
    onSuccess: () => {
      setHasChanges(false);
      queryClient.invalidateQueries({ queryKey: ['site-settings'] });
    },
  });

  // SMTP 测试
  const smtpTestMutation = useMutation({
    mutationFn: (data: TestSMTPReq) => settingsApi.testSMTP(data),
    onSuccess: () => {
      setSmtpTestOpen(false);
      toast('success', t('settings.smtp_test_success'));
    },
    onError: (err: Error) => toast('error', err.message),
  });

  // 消息通知测试
  const notificationTestMutation = useMutation({
    mutationFn: (data: TestNotificationReq) => settingsApi.testNotification(data),
    onSuccess: () => {
      toast('success', t('settings.notification_test_success'));
    },
    onError: (err: Error) => toast('error', err.message),
  });

  function set(key: string, value: string) {
    setValues((prev) => ({ ...prev, [key]: value }));
    setHasChanges(true);
  }

  function val(key: string): string {
    return values[key] ?? '';
  }

  function valOrDefault(key: string, fallback: string): string {
    return Object.prototype.hasOwnProperty.call(values, key) ? (values[key] ?? '') : fallback;
  }

  function boolVal(key: string): boolean {
    return val(key) === 'true';
  }

  function buildSaveItems(): SettingItem[] {
    if (activeTab === 'system') return [];
    if (activeTab === 'security') {
      return [
        ...REG_KEYS.map((key) => ({
          key,
          value: values[key] ?? '',
          group: 'registration',
        })),
        ...DEFAULT_KEYS.map((key) => ({
          key,
          value: values[key] ?? '',
          group: 'defaults',
        })),
      ];
    }

    const tab = activeTab as SaveTabKey;
    const group = TAB_GROUP[tab];
    const keys = TAB_KEYS[tab];
    function saveValue(key: string): string {
      if (tab === 'notification' && key === 'notification_enabled') {
        return values[key] ?? 'false';
      }
      if (tab === 'notification' && key === 'notification_webhook_body') {
        return valOrDefault(key, DEFAULT_NOTIFICATION_BODY);
      }
      if (tab === 'scheduling' && key in PLUGIN_ROUTING_DEFAULTS) {
        return valOrDefault(key, PLUGIN_ROUTING_DEFAULTS[key as keyof typeof PLUGIN_ROUTING_DEFAULTS]).trim();
      }
      if (tab === 'scheduling' && key === 'family_transient_backoff_seconds') {
        return val(key).trim() || '-1';
      }
      return values[key] ?? '';
    }

    return keys.map((key) => ({
      key,
      value: saveValue(key),
      group,
    }));
  }

  function handleSave() {
    const items = buildSaveItems();
    if (items.length === 0) return;
    saveMutation.mutate(items);
  }

  function handleTestSMTP() {
    setSmtpTestOpen(true);
  }

  function submitSmtpTest(testTo: string) {
    smtpTestMutation.mutate({
      host: val('smtp_host'),
      port: Number(val('smtp_port')) || 587,
      username: val('smtp_username'),
      password: val('smtp_password'),
      use_tls: boolVal('smtp_use_tls'),
      from: val('smtp_from_email'),
      to: testTo,
    });
  }

  function notificationBody(): string {
    return valOrDefault('notification_webhook_body', DEFAULT_NOTIFICATION_BODY);
  }

  function handleTestNotification() {
    notificationTestMutation.mutate({
      webhook_url: val('notification_webhook_url'),
      header_name: val('notification_webhook_header_name'),
      header_value: val('notification_webhook_header_value'),
      body: notificationBody(),
    });
  }

  if (isLoading) {
    return (
      <div className="flex items-center justify-center py-16">
        <Loader2 className="w-5 h-5 animate-spin text-primary" />
        <span className="ml-2 text-sm text-text-tertiary">{t('common.loading')}</span>
      </div>
    );
  }

  function renderSaveAction(left?: React.ReactNode) {
    if (activeTab === 'system') return null;
    return (
      <div className="ag-settings-card-footer">
        {left ? <div className="ag-settings-card-footer-left">{left}</div> : null}
        <Button
          onPress={handleSave}
          isDisabled={!hasChanges || saveMutation.isPending}
          aria-busy={saveMutation.isPending}
        >
          <Save className="w-4 h-4" />
          {t('common.save')}
        </Button>
      </div>
    );
  }

  const saveAction = renderSaveAction();
  const smtpSaveAction = renderSaveAction(
    <>
      <Button
        size="sm"
        variant="ghost"
        onPress={() => setEmailPreviewOpen(true)}
      >
        <MailSearch className="w-3.5 h-3.5" />
        {t('settings.template_preview')}
      </Button>
      <Button
        size="sm"
        variant="ghost"
        onPress={() => {
          if (emailTplType === 'verify') {
            set('email_template_subject', DEFAULT_EMAIL_SUBJECT);
            set('email_template_body', DEFAULT_EMAIL_BODY);
            return;
          }
          set('balance_alert_email_subject', DEFAULT_BALANCE_ALERT_SUBJECT);
          set('balance_alert_email_body', DEFAULT_BALANCE_ALERT_BODY);
        }}
      >
        <RotateCcw className="w-3.5 h-3.5" />
        {t('settings.template_reset')}
      </Button>
    </>,
  );
  const notificationSaveAction = renderSaveAction(
    <Button
      size="sm"
      variant="ghost"
      onPress={() => set('notification_webhook_body', DEFAULT_NOTIFICATION_BODY)}
    >
      <RotateCcw className="w-3.5 h-3.5" />
      {t('settings.template_reset')}
    </Button>,
  );

  return (
    <ContentPage>
      <div className="mx-auto w-full max-w-full overflow-x-auto hide-scrollbar pb-1">
        <Tabs
          className="ag-page-tabs ag-settings-tabs whitespace-nowrap"
          selectedKey={activeTab}
          onSelectionChange={(key) => setActiveTab(key as TabKey)}
        >
          <Tabs.List>
            {TABS.map((tab, index) => {
              const Icon = tab.icon;
              return (
                <Tabs.Tab key={tab.key} id={tab.key}>
                  {index > 0 ? <Tabs.Separator /> : null}
                  <Tabs.Indicator />
                  <Icon className="w-4 h-4" />
                  <span>{t(tab.labelKey)}</span>
                </Tabs.Tab>
              );
            })}
          </Tabs.List>
        </Tabs>
      </div>

      {/* Content */}
      <div className="flex-1 w-full flex flex-col gap-[var(--ag-page-gap)]">
        {activeTab === 'site' && (
          <Card>
            <Card.Header>
              <Card.Title>{t('settings.site_branding')}</Card.Title>
            </Card.Header>
            <Card.Content>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
                <Field label={t('settings.site_name')} hint={t('settings.site_name_hint')}>
                  <Input value={val('site_name')} onChange={(e) => set('site_name', e.target.value)} placeholder="AirGate" />
                </Field>
                <Field label={t('settings.site_subtitle')}>
                  <Input value={val('site_subtitle')} onChange={(e) => set('site_subtitle', e.target.value)} placeholder="AI API Gateway" />
                </Field>
                <Field className="col-span-1 md:col-span-2" label={t('settings.api_base_url')} hint={t('settings.api_base_url_hint')}>
                  <Input value={val('api_base_url')} onChange={(e) => set('api_base_url', e.target.value)} placeholder="https://api.example.com" />
                </Field>
                <Field label={t('settings.contact_info')}>
                  <Input value={val('contact_info')} onChange={(e) => set('contact_info', e.target.value)} />
                </Field>
                <Field label={t('settings.doc_url')}>
                  <Input value={val('doc_url')} onChange={(e) => set('doc_url', e.target.value)} placeholder="https://docs.example.com" />
                </Field>
                <Field className="col-span-1 md:col-span-2" label={t('settings.site_logo')} hint={t('settings.site_logo_hint')}>
                  <LogoUpload value={val('site_logo')} onChange={(url) => set('site_logo', url)} />
                </Field>
              </div>
              {saveAction}
            </Card.Content>
          </Card>
        )}

        {activeTab === 'security' && (
          <Card>
            <Card.Content>
              <div className="ag-settings-section-stack">
                <SecurityPanel />

                <SettingsSection title={t('settings.registration_auth')}>
                  <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
                    <div className="space-y-6">
                      <NativeSwitch
                        isSelected={boolVal('registration_enabled')}
                        label={(
                          <>
                            <span className="text-sm font-medium text-text">{t('settings.registration_enabled')}</span>
                            <span className="block text-xs text-text-tertiary">{t('settings.registration_enabled_desc')}</span>
                          </>
                        )}
                        onChange={(v) => set('registration_enabled', String(v))}
                      />
                      <NativeSwitch
                        isDisabled={!val('smtp_host')}
                        isSelected={boolVal('email_verify_enabled')}
                        label={(
                          <>
                            <span className="text-sm font-medium text-text">{t('settings.email_verify_enabled')}</span>
                            <span className="block text-xs text-text-tertiary">
                              {val('smtp_host') ? t('settings.email_verify_enabled_desc') : t('settings.email_verify_no_smtp')}
                            </span>
                          </>
                        )}
                        onChange={(v) => {
                          if (v && !val('smtp_host')) return;
                          set('email_verify_enabled', String(v));
                        }}
                      />
                    </div>
                    <Field className="col-span-1" label={t('settings.email_suffix_whitelist')} hint={t('settings.email_suffix_whitelist_hint')}>
                    <TextArea
                        value={val('registration_email_suffix_whitelist')}
                        onChange={(e) => set('registration_email_suffix_whitelist', e.target.value)}
                        rows={3}
                        placeholder="gmail.com&#10;outlook.com"
                      />
                    </Field>
                  </div>
                </SettingsSection>

                <SettingsSection title={t('settings.new_user_defaults')}>
                  <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
                    <Field label={t('settings.default_balance')} hint={t('settings.default_balance_hint')}>
                      <Input
                        type="number"
                        value={val('default_balance')}
                        onChange={(e) => set('default_balance', e.target.value)}
                        placeholder="0"
                      />
                    </Field>
                    <Field label={t('settings.default_concurrency')} hint={t('settings.default_concurrency_hint')}>
                      <Input
                        type="number"
                        value={val('default_concurrency')}
                        onChange={(e) => set('default_concurrency', e.target.value)}
                        placeholder="5"
                      />
                    </Field>
                  </div>
                </SettingsSection>
              </div>
              {saveAction}
            </Card.Content>
          </Card>
        )}

        {activeTab === 'smtp' && (
          <Card>
            <Card.Header className="justify-between gap-3">
              <Card.Title>{t('settings.smtp_config')}</Card.Title>
              <Button
                size="sm"
                variant="secondary"
                onPress={handleTestSMTP}
                isDisabled={!val('smtp_host') || smtpTestMutation.isPending}
                aria-busy={smtpTestMutation.isPending}
              >
                <Send className="w-3.5 h-3.5" />
                {t('settings.smtp_test')}
              </Button>
            </Card.Header>
            <Card.Content>
              <div className="ag-settings-section-stack">
                <SettingsSection title={t('settings.smtp_config')}>
                  <Form className="space-y-4" onSubmit={(e) => e.preventDefault()}>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                      <Field label={t('settings.smtp_host')}>
                        <Input value={val('smtp_host')} onChange={(e) => set('smtp_host', e.target.value)} placeholder="smtp.gmail.com" />
                      </Field>
                      <Field label={t('settings.smtp_port')}>
                        <Input type="number" value={val('smtp_port')} onChange={(e) => set('smtp_port', e.target.value)} placeholder="587" />
                      </Field>
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                      <Field label={t('settings.smtp_username')}>
                        <Input value={val('smtp_username')} onChange={(e) => set('smtp_username', e.target.value)} />
                      </Field>
                      <Field label={t('settings.smtp_password')}>
                        <Input name="smtp_password" type="password" value={val('smtp_password')} onChange={(e) => set('smtp_password', e.target.value)} autoComplete="off" />
                      </Field>
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                      <Field label={t('settings.smtp_from_email')}>
                        <Input value={val('smtp_from_email')} onChange={(e) => set('smtp_from_email', e.target.value)} placeholder="noreply@example.com" />
                      </Field>
                      <Field label={t('settings.smtp_from_name')}>
                        <Input value={val('smtp_from_name')} onChange={(e) => set('smtp_from_name', e.target.value)} placeholder="AirGate" />
                      </Field>
                    </div>
                    <NativeSwitch
                      isSelected={boolVal('smtp_use_tls')}
                      label={(
                        <>
                          <span className="text-sm font-medium text-text">{t('settings.smtp_use_tls')}</span>
                          <span className="block text-xs text-text-tertiary">{t('settings.smtp_use_tls_desc')}</span>
                        </>
                      )}
                      onChange={(v) => set('smtp_use_tls', String(v))}
                    />
                  </Form>
                </SettingsSection>

                <SettingsSection
                  action={(
                    <Tabs
                      className="ag-page-tabs ag-page-tabs-compact"
                      selectedKey={emailTplType}
                      onSelectionChange={(key) => setEmailTplType(key as 'verify' | 'balance_alert')}
                    >
                      <Tabs.List>
                        <Tabs.Tab id="verify">
                          <Tabs.Indicator />
                          <span>{t('settings.email_template')}</span>
                        </Tabs.Tab>
                        <Tabs.Tab id="balance_alert">
                          <Tabs.Separator />
                          <Tabs.Indicator />
                          <span>{t('settings.balance_alert_email_template')}</span>
                        </Tabs.Tab>
                      </Tabs.List>
                    </Tabs>
                  )}
                  title={emailTplType === 'verify' ? t('settings.email_template') : t('settings.balance_alert_email_template')}
                >
                  {emailTplType === 'verify' ? (
                    <EmailTemplateEditor
                      subject={val('email_template_subject') || DEFAULT_EMAIL_SUBJECT}
                      body={val('email_template_body') || DEFAULT_EMAIL_BODY}
                      onSubjectChange={(v) => set('email_template_subject', v)}
                      onBodyChange={(v) => set('email_template_body', v)}
                      siteName={val('site_name') || 'AirGate'}
                      variables={[
                        { name: 'site_name', sample: val('site_name') || 'AirGate' },
                        { name: 'code', sample: '888888' },
                        { name: 'email', sample: 'user@example.com' },
                      ]}
                      isPreviewOpen={isEmailPreviewOpen}
                      onPreviewOpenChange={setEmailPreviewOpen}
                    />
                  ) : (
                    <EmailTemplateEditor
                      subject={val('balance_alert_email_subject') || DEFAULT_BALANCE_ALERT_SUBJECT}
                      body={val('balance_alert_email_body') || DEFAULT_BALANCE_ALERT_BODY}
                      onSubjectChange={(v) => set('balance_alert_email_subject', v)}
                      onBodyChange={(v) => set('balance_alert_email_body', v)}
                      siteName={val('site_name') || 'AirGate'}
                      variables={[
                        { name: 'site_name', sample: val('site_name') || 'AirGate' },
                        { name: 'balance', sample: '$1.2345' },
                        { name: 'threshold', sample: '$5.00' },
                      ]}
                      isPreviewOpen={isEmailPreviewOpen}
                      onPreviewOpenChange={setEmailPreviewOpen}
                    />
                  )}
                </SettingsSection>
              </div>
              {smtpSaveAction}
            </Card.Content>
          </Card>
        )}

        {activeTab === 'notification' && (
          <NotificationPanel
            body={notificationBody()}
            footer={notificationSaveAction}
            isTesting={notificationTestMutation.isPending}
            onTest={handleTestNotification}
            set={set}
            val={val}
          />
        )}

        {activeTab === 'storage' && (
          <StoragePanel set={set} boolVal={boolVal} val={val} footer={saveAction} />
        )}

        {activeTab === 'scheduling' && (
          <Card>
            <Card.Header>
              <Card.Title>{t('settings.scheduling_title')}</Card.Title>
            </Card.Header>
            <Card.Content>
              <SettingsSection title={t('settings.plugin_routing')} description={t('settings.plugin_routing_hint')}>
                <div className="space-y-4">
                  <NativeSwitch
                    label={t('settings.plugin_route_failover')}
                    isSelected={valOrDefault('plugin_route_failover', PLUGIN_ROUTING_DEFAULTS.plugin_route_failover) === 'true'}
                    onChange={(v) => set('plugin_route_failover', String(v))}
                  />
                  <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
                    {(['plugin_route_timeout_seconds', 'plugin_route_max_attempts'] as const).map((key) => (
                      <Field key={key} label={t(`settings.${key}`)} hint={t(`settings.${key}_hint`)}>
                        <Input type="number" min="1" step="1" max={key === 'plugin_route_timeout_seconds' ? '3600' : '32'}
                          aria-label={t(`settings.${key}`)} value={valOrDefault(key, PLUGIN_ROUTING_DEFAULTS[key])}
                          onChange={(event) => set(key, event.target.value)} />
                      </Field>
                    ))}
                  </div>
                </div>
              </SettingsSection>
              <div className="mt-6">
                <SettingsSection
                  description={t('settings.family_transient_backoff_description')}
                  title={t('settings.family_transient_backoff_title')}
                >
                  <div className="max-w-xl">
                    <Field
                      hint={t('settings.family_transient_backoff_seconds_hint')}
                      label={t('settings.family_transient_backoff_seconds')}
                    >
                      <Input
                        min="-1"
                        onChange={(event) => set('family_transient_backoff_seconds', event.target.value)}
                        step="1"
                        type="number"
                        value={valOrDefault('family_transient_backoff_seconds', '-1')}
                      />
                    </Field>
                  </div>
                </SettingsSection>
              </div>
              {saveAction}
            </Card.Content>
          </Card>
        )}

        {activeTab === 'system' && <SystemUpdatePanel />}
      </div>

      {isSmtpTestOpen ? (
        <SmtpTestModal
          isPending={smtpTestMutation.isPending}
          open={isSmtpTestOpen}
          onClose={() => setSmtpTestOpen(false)}
          onSubmit={submitSmtpTest}
        />
      ) : null}
    </ContentPage>
  );
}

// ==================== SMTP Test Modal ====================

function SmtpTestModal({
  isPending,
  onClose,
  onSubmit,
  open,
}: {
  isPending: boolean;
  onClose: () => void;
  onSubmit: (email: string) => void;
  open: boolean;
}) {
  const { t } = useTranslation();
  const [email, setEmail] = useState('');
  const trimmedEmail = email.trim();

  useEffect(() => {
    if (open) setEmail('');
  }, [open]);

  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (!nextOpen && !isPending) onClose();
    },
  });

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!trimmedEmail || isPending) return;
    onSubmit(trimmedEmail);
  }

  return (
    <CommonModal
      description={t('settings.smtp_test_prompt')}
      footer={(
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" onPress={onClose} isDisabled={isPending}>
            {t('common.cancel')}
          </Button>
          <Button
            aria-busy={isPending}
            form="smtp-test-form"
            isDisabled={isPending || !trimmedEmail}
            type="submit"
            variant="primary"
          >
            {isPending ? <Spinner size="sm" /> : null}
            {t('settings.smtp_test')}
          </Button>
        </div>
      )}
      icon={<Send className="w-4 h-4" />}
      showCloseTrigger={!isPending}
      size="sm"
      state={modalState}
      surface={false}
      title={t('settings.smtp_test')}
    >
      <Form id="smtp-test-form" className="space-y-4" onSubmit={handleSubmit}>
        <Field label={t('settings.smtp_test_recipient')}>
          <Input
            autoFocus
            autoComplete="email"
            disabled={isPending}
            onChange={(event) => setEmail(event.target.value)}
            placeholder="user@example.com"
            type="text"
            value={email}
          />
        </Field>
      </Form>
    </CommonModal>
  );
}

// ==================== Security Panel ====================

function SecurityPanel() {
  const { t } = useTranslation();

  return (
    <SettingsSection
      description={t('settings.security_api_keys_desc')}
      title={t('settings.security_api_keys')}
    >
      <div className="divide-y divide-border/60">
        <ManagedAPIKeySetting
          api={adminApiKeyApi}
          labels={{
            title: t('settings.security_admin_key'),
            description: t('settings.security_admin_key_desc'),
            warning: t('settings.security_admin_key_warning'),
            current: t('settings.security_admin_key_current'),
            none: t('settings.security_admin_key_none'),
            generate: t('settings.security_admin_key_generate'),
            regenerate: t('settings.security_admin_key_regenerate'),
            delete: t('settings.security_admin_key_delete'),
            generated: t('settings.security_admin_key_generated'),
            regenerated: t('settings.security_admin_key_regenerated'),
            deleted: t('settings.security_admin_key_deleted'),
            showTitle: t('settings.security_admin_key_show_title'),
            showHint: t('settings.security_admin_key_show_hint'),
            copy: t('settings.security_admin_key_copy'),
            regenerateConfirmTitle: t('settings.security_admin_key_regenerate_confirm_title'),
            regenerateConfirmMessage: t('settings.security_admin_key_regenerate_confirm_msg'),
            deleteConfirmTitle: t('settings.security_admin_key_delete_confirm_title'),
            deleteConfirmMessage: t('settings.security_admin_key_delete_confirm_msg'),
          }}
          queryKey={queryKeys.adminApiKey()}
        />

        <ManagedAPIKeySetting
          api={credKeyApi}
          labels={{
            title: t('settings.security_credential_key'),
            description: t('settings.security_credential_key_desc'),
            warning: t('settings.security_credential_key_warning'),
            current: t('settings.security_credential_key_current'),
            none: t('settings.security_credential_key_none'),
            generate: t('settings.security_credential_key_generate'),
            regenerate: t('settings.security_credential_key_regenerate'),
            delete: t('settings.security_credential_key_delete'),
            generated: t('settings.security_credential_key_generated'),
            regenerated: t('settings.security_credential_key_regenerated'),
            deleted: t('settings.security_credential_key_deleted'),
            showTitle: t('settings.security_credential_key_show_title'),
            showHint: t('settings.security_credential_key_show_hint'),
            copy: t('settings.security_credential_key_copy'),
            regenerateConfirmTitle: t('settings.security_credential_key_regenerate_confirm_title'),
            regenerateConfirmMessage: t('settings.security_credential_key_regenerate_confirm_msg'),
            deleteConfirmTitle: t('settings.security_credential_key_delete_confirm_title'),
            deleteConfirmMessage: t('settings.security_credential_key_delete_confirm_msg'),
          }}
          queryKey={queryKeys.credKey()}
        />
      </div>
    </SettingsSection>
  );
}

interface ManagedAPIKeyClient {
  get: () => Promise<ManagedAPIKeyResp | null>;
  generate: () => Promise<ManagedAPIKeyResp>;
  remove: () => Promise<null>;
}

interface ManagedAPIKeyLabels {
  title: string;
  description: string;
  warning: string;
  current: string;
  none: string;
  generate: string;
  regenerate: string;
  delete: string;
  generated: string;
  regenerated: string;
  deleted: string;
  showTitle: string;
  showHint: string;
  copy: string;
  regenerateConfirmTitle: string;
  regenerateConfirmMessage: string;
  deleteConfirmTitle: string;
  deleteConfirmMessage: string;
}

function ManagedAPIKeySetting({
  api,
  labels,
  queryKey,
}: {
  api: ManagedAPIKeyClient;
  labels: ManagedAPIKeyLabels;
  queryKey: readonly unknown[];
}) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const copy = useClipboard();

  const [showKeyModal, setShowKeyModal] = useState(false);
  const [plainKey, setPlainKey] = useState('');
  const [confirmRegen, setConfirmRegen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const { data, isLoading } = useQuery({
    queryKey,
    queryFn: () => api.get(),
  });

  const hasKey = !!data?.hint;

  const generateMutation = useMutation({
    mutationFn: () => api.generate(),
    onSuccess: (resp: ManagedAPIKeyResp) => {
      queryClient.setQueryData(queryKey, { hint: resp.hint });
      queryClient.invalidateQueries({ queryKey });
      setPlainKey(resp.key ?? '');
      setShowKeyModal(true);
      setConfirmRegen(false);
      toast('success', hasKey ? labels.regenerated : labels.generated);
    },
    onError: (err: Error) => toast('error', err.message),
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.remove(),
    onSuccess: () => {
      queryClient.setQueryData(queryKey, null);
      queryClient.invalidateQueries({ queryKey });
      setConfirmDelete(false);
      toast('success', labels.deleted);
    },
    onError: (err: Error) => toast('error', err.message),
  });
  const showKeyModalState = useOverlayState({
    isOpen: showKeyModal,
    onOpenChange: (nextOpen) => {
      if (!nextOpen) {
        setShowKeyModal(false);
        setPlainKey('');
      }
    },
  });

  return (
    <>
      <div className="py-5 first:pt-1 last:pb-1">
        <div className="min-w-0">
          <h4 className="text-[13px] font-semibold text-text">{labels.title}</h4>
          <p className="mt-1 text-[12px] leading-5 text-text-tertiary">{labels.description}</p>
          <p className="mt-2 flex items-start gap-1.5 text-[12px] leading-5 text-warning">
            <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            <span>{labels.warning}</span>
          </p>
        </div>

        {isLoading ? (
          <div className="mt-3 flex items-center py-1 text-text-tertiary text-sm">
            <Loader2 className="w-4 h-4 animate-spin mr-2" />
            {t('common.loading')}
          </div>
        ) : (
          <div className="mt-3 flex flex-col sm:flex-row sm:items-end sm:justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="text-[12px] text-text-tertiary mb-1.5">
                {labels.current}
              </div>
              {hasKey ? (
                <code className="inline-block px-2.5 py-1.5 rounded-md bg-surface border border-glass-border text-[13px] font-mono text-text break-all">
                  {data!.hint}
                </code>
              ) : (
                <span className="text-[13px] text-text-tertiary">
                  {labels.none}
                </span>
              )}
            </div>

            <div className="flex items-center gap-2 shrink-0">
              {hasKey ? (
                <>
                  <Button
                    size="sm"
                    variant="secondary"
                    onPress={() => setConfirmRegen(true)}
                    isDisabled={generateMutation.isPending}
                    aria-busy={generateMutation.isPending}
                  >
                    <RotateCcw className="w-3.5 h-3.5" />
                    {labels.regenerate}
                  </Button>
                  <Button
                    size="sm"
                    variant="danger"
                    onPress={() => setConfirmDelete(true)}
                    isDisabled={deleteMutation.isPending}
                    aria-busy={deleteMutation.isPending}
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                    {labels.delete}
                  </Button>
                </>
              ) : (
                <Button
                  size="sm"
                  onPress={() => generateMutation.mutate()}
                  isDisabled={generateMutation.isPending}
                  aria-busy={generateMutation.isPending}
                >
                  <KeyRound className="w-3.5 h-3.5" />
                  {labels.generate}
                </Button>
              )}
            </div>
          </div>
        )}
      </div>

      <Modal state={showKeyModalState}>
        <DialogTriggerShim />
        <Modal.Backdrop>
          <Modal.Container placement="center" scroll="inside" size="md">
            <Modal.Dialog
              className="ag-elevation-modal"
              style={{ maxWidth: '520px', width: 'min(100%, calc(100vw - 2rem))' }}
            >
              <Modal.Header>
                <Modal.Heading>{labels.showTitle}</Modal.Heading>
                <Modal.CloseTrigger />
              </Modal.Header>
              <Modal.Body>
                <div className="space-y-3">
                  <Alert status="warning">
                    <Alert.Content>
                      <Alert.Description>{labels.showHint}</Alert.Description>
                    </Alert.Content>
                  </Alert>
                  <div className="flex items-center gap-2">
                    <code className="flex-1 min-w-0 px-3 py-2 rounded-md bg-surface border border-glass-border text-[13px] font-mono text-text break-all">
                      {plainKey}
                    </code>
                    <Button
                      size="sm"
                      variant="secondary"
                      onPress={() => copy(plainKey)}
                    >
                      <Copy className="w-3.5 h-3.5" />
                      {labels.copy}
                    </Button>
                  </div>
                </div>
              </Modal.Body>
              <Modal.Footer>
                <Button
                  onPress={() => {
                    setShowKeyModal(false);
                    setPlainKey('');
                  }}
                >
                  {t('common.confirm')}
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal>

      <AlertDialog isOpen={confirmRegen} onOpenChange={setConfirmRegen}>
        <DialogTriggerShim />
        <AlertDialog.Backdrop>
          <AlertDialog.Container placement="center" size="sm">
            <AlertDialog.Dialog className="ag-elevation-modal">
              <AlertDialog.Header>
                <AlertDialog.Icon status="danger" />
                <AlertDialog.Heading>{labels.regenerateConfirmTitle}</AlertDialog.Heading>
              </AlertDialog.Header>
              <AlertDialog.Body>{labels.regenerateConfirmMessage}</AlertDialog.Body>
              <AlertDialog.Footer>
                <Button variant="secondary" onPress={() => setConfirmRegen(false)}>
                  {t('common.cancel')}
                </Button>
                <Button
                  aria-busy={generateMutation.isPending}
                  isDisabled={generateMutation.isPending}
                  variant="danger"
                  onPress={() => generateMutation.mutate()}
                >
                  {generateMutation.isPending ? <Spinner size="sm" /> : null}
                  {t('common.confirm')}
                </Button>
              </AlertDialog.Footer>
            </AlertDialog.Dialog>
          </AlertDialog.Container>
        </AlertDialog.Backdrop>
      </AlertDialog>

      <AlertDialog isOpen={confirmDelete} onOpenChange={setConfirmDelete}>
        <DialogTriggerShim />
        <AlertDialog.Backdrop>
          <AlertDialog.Container placement="center" size="sm">
            <AlertDialog.Dialog className="ag-elevation-modal">
              <AlertDialog.Header>
                <AlertDialog.Icon status="danger" />
                <AlertDialog.Heading>{labels.deleteConfirmTitle}</AlertDialog.Heading>
              </AlertDialog.Header>
              <AlertDialog.Body>{labels.deleteConfirmMessage}</AlertDialog.Body>
              <AlertDialog.Footer>
                <Button variant="secondary" onPress={() => setConfirmDelete(false)}>
                  {t('common.cancel')}
                </Button>
                <Button
                  aria-busy={deleteMutation.isPending}
                  isDisabled={deleteMutation.isPending}
                  variant="danger"
                  onPress={() => deleteMutation.mutate()}
                >
                  {deleteMutation.isPending ? <Spinner size="sm" /> : null}
                  {t('common.confirm')}
                </Button>
              </AlertDialog.Footer>
            </AlertDialog.Dialog>
          </AlertDialog.Container>
        </AlertDialog.Backdrop>
      </AlertDialog>
    </>
  );
}

// ==================== Email Template Editor ====================

function EmailTemplateEditor({
  subject,
  body,
  onSubjectChange,
  onBodyChange,
  siteName,
  variables,
  isPreviewOpen,
  onPreviewOpenChange,
}: {
  subject: string;
  body: string;
  onSubjectChange: (v: string) => void;
  onBodyChange: (v: string) => void;
  siteName: string;
  variables: { name: string; sample: string }[];
  isPreviewOpen: boolean;
  onPreviewOpenChange: (isOpen: boolean) => void;
}) {
  const { t } = useTranslation();
  const previewFrameRef = useRef<HTMLIFrameElement>(null);

  // 模板变量替换预览
  function replaceVars(text: string) {
    let result = text;
    for (const v of variables) {
      result = result.replace(new RegExp(`\\{\\{${v.name}\\}\\}`, 'g'), v.sample);
    }
    return result;
  }

  const previewHtml = sanitizeHtml(replaceVars(body), { mode: 'rich' });
  const previewDocument = `<!doctype html>
<html>
  <head>
    <meta charset="UTF-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src http: https: data: cid:; style-src 'unsafe-inline'; font-src http: https: data:; base-uri 'none'; form-action 'none'">
  </head>
  <body>${previewHtml}</body>
</html>`;
  function resizePreviewFrame() {
    const frame = previewFrameRef.current;
    const documentElement = frame?.contentDocument?.documentElement;
    if (!documentElement) return;
    frame.style.height = '1px';
    const bodyElement = frame.contentDocument?.body;
    const contentHeight = Math.max(
      documentElement.scrollHeight,
      documentElement.offsetHeight,
      bodyElement?.scrollHeight ?? 0,
      bodyElement?.offsetHeight ?? 0,
    );
    const maxHeight = Math.max(240, Math.floor(window.innerHeight * 0.6));
    frame.style.height = `${Math.min(Math.max(contentHeight, 80), maxHeight)}px`;
  }
  const previewModalState = useOverlayState({
    isOpen: isPreviewOpen,
    onOpenChange: onPreviewOpenChange,
  });

  return (
    <>
      <div className="space-y-4">
        <div className="text-[11px] text-text-tertiary space-x-3">
          <span>{t('settings.template_vars')}:</span>
          {variables.map((v) => (
            <code key={v.name} className="px-1.5 py-0.5 rounded bg-surface border border-glass-border text-primary">{`{{${v.name}}}`}</code>
          ))}
        </div>
        <Field label={t('settings.template_subject')}>
          <Input value={subject} onChange={(e) => onSubjectChange(e.target.value)} />
        </Field>
        <Field label={t('settings.template_body')} hint={t('settings.template_body_hint')}>
          <TextArea
            aria-label={t('settings.template_body')}
            value={body}
            onChange={(e) => onBodyChange(e.target.value)}
            className="h-80 w-full font-mono text-xs leading-5"
          />
        </Field>
      </div>
      {isPreviewOpen ? (
        <Modal state={previewModalState}>
          <DialogTriggerShim />
          <Modal.Backdrop>
            <Modal.Container placement="center" scroll="inside" size="lg">
              <Modal.Dialog
                className="ag-elevation-modal"
                style={{ maxWidth: '820px', width: 'min(100%, calc(100vw - 2rem))' }}
              >
                <Modal.Header>
                  <Modal.Heading>{t('settings.template_preview')}</Modal.Heading>
                  <Modal.CloseTrigger />
                </Modal.Header>
                <Modal.Body>
                  <div className="overflow-hidden rounded-xl border border-glass-border bg-overlay shadow-sm">
                    <div className="space-y-0.5 border-b border-glass-border bg-bg-hover/50 px-4 py-2.5 text-[11px]">
                      <div className="flex gap-2">
                        <span className="w-8 shrink-0 text-text-tertiary">From</span>
                        <span className="text-text-secondary">{siteName}</span>
                      </div>
                      <div className="flex gap-2">
                        <span className="w-8 shrink-0 text-text-tertiary">To</span>
                        <span className="text-text-secondary">user@example.com</span>
                      </div>
                      <div className="flex gap-2">
                        <span className="w-8 shrink-0 text-text-tertiary">Sub</span>
                        <span className="font-medium text-text">{replaceVars(subject)}</span>
                      </div>
                    </div>
                    <div className="bg-[#f8f9fa] p-5">
                      <iframe
                        className="w-full border-0 bg-white"
                        onLoad={resizePreviewFrame}
                        referrerPolicy="no-referrer"
                        ref={previewFrameRef}
                        sandbox="allow-same-origin"
                        srcDoc={previewDocument}
                        style={{ height: 80 }}
                        title={t('settings.template_preview')}
                      />
                    </div>
                  </div>
                </Modal.Body>
                <Modal.Footer>
                  <Button onPress={() => onPreviewOpenChange(false)}>{t('common.close')}</Button>
                </Modal.Footer>
              </Modal.Dialog>
            </Modal.Container>
          </Modal.Backdrop>
        </Modal>
      ) : null}
    </>
  );
}

// ==================== Notification Panel ====================

function NotificationPanel({
  body,
  footer,
  isTesting,
  onTest,
  set,
  val,
}: {
  body: string;
  footer?: React.ReactNode;
  isTesting: boolean;
  onTest: () => void;
  set: (key: string, value: string) => void;
  val: (key: string) => string;
}) {
  const { t } = useTranslation();
  const variables = ['title', 'message'];
  const headerName = val('notification_webhook_header_name').trim();
  const headerValue = val('notification_webhook_header_value').trim();
  const headerConfigured = (headerName === '' && headerValue === '')
    || (headerName !== '' && headerValue !== '');
  const canTest = val('notification_webhook_url').trim() !== ''
    && body.trim() !== ''
    && headerConfigured;
  const notificationEnabled = val('notification_enabled') === 'true';

  return (
    <Card>
      <Card.Content>
        <div className="ag-settings-section-stack">
          <SettingsSection
            description={t('settings.notification_enabled_section_desc')}
            title={t('settings.notification_enabled_section')}
          >
            <NativeSwitch
              isSelected={notificationEnabled}
              label={(
                <>
                  <span className="text-sm font-medium text-text">{t('settings.notification_enabled')}</span>
                  <span className="block text-xs text-text-tertiary">{t('settings.notification_enabled_desc')}</span>
                </>
              )}
              onChange={(v) => set('notification_enabled', String(v))}
            />
          </SettingsSection>

          <SettingsSection
            action={(
              <Button
                aria-busy={isTesting}
                isDisabled={!canTest || isTesting}
                onPress={onTest}
                size="sm"
                variant="secondary"
              >
                <Send className="w-3.5 h-3.5" />
                {t('settings.notification_test')}
              </Button>
            )}
            description={t('settings.notification_webhook_desc')}
            title={t('settings.notification_webhook')}
          >
            <Form className="grid grid-cols-1 md:grid-cols-2 gap-6" onSubmit={(e) => e.preventDefault()}>
              <Field
                className="col-span-1 md:col-span-2"
                hint={t('settings.notification_webhook_url_hint')}
                label={t('settings.notification_webhook_url')}
              >
                <Input
                  onChange={(e) => set('notification_webhook_url', e.target.value)}
                  placeholder="https://example.com/webhook"
                  value={val('notification_webhook_url')}
                />
              </Field>
              <Field
                hint={t('settings.notification_webhook_header_name_hint')}
                label={t('settings.notification_webhook_header_name')}
              >
                <Input
                  autoComplete="off"
                  name="notification_webhook_header_name"
                  onChange={(e) => set('notification_webhook_header_name', e.target.value)}
                  placeholder="X-Webhook-Key"
                  value={val('notification_webhook_header_name')}
                />
              </Field>
              <Field
                hint={t('settings.notification_webhook_header_value_hint')}
                label={t('settings.notification_webhook_header_value')}
              >
                <Input
                  autoComplete="off"
                  name="notification_webhook_header_value"
                  onChange={(e) => set('notification_webhook_header_value', e.target.value)}
                  type="password"
                  value={val('notification_webhook_header_value')}
                />
              </Field>
            </Form>
          </SettingsSection>

          <SettingsSection
            description={t('settings.notification_body_desc')}
            title={t('settings.notification_body')}
          >
            <div className="space-y-4">
              <div className="text-[11px] text-text-tertiary space-x-3">
                <span>{t('settings.template_vars')}:</span>
                {variables.map((name) => (
                  <code key={name} className="px-1.5 py-0.5 rounded bg-surface border border-glass-border text-primary">{`{{${name}}}`}</code>
                ))}
              </div>
              <Field label={t('settings.notification_body')} hint={t('settings.notification_body_hint')}>
                <TextArea
                  aria-label={t('settings.notification_body')}
                  className="h-80 w-full font-mono text-xs leading-5"
                  onChange={(e) => set('notification_webhook_body', e.target.value)}
                  placeholder={DEFAULT_NOTIFICATION_BODY}
                  value={body}
                />
              </Field>
            </div>
          </SettingsSection>
        </div>
        {footer}
      </Card.Content>
    </Card>
  );
}

// ==================== Storage Panel ====================

function StoragePanel({
  set,
  boolVal,
  val,
  footer,
}: {
  set: (key: string, value: string) => void;
  boolVal: (key: string) => boolean;
  val: (key: string) => string;
  footer?: React.ReactNode;
}) {
  const { t } = useTranslation();

  return (
      <Card>
        <Card.Header>
          <Card.Title>{t('settings.storage_config')}</Card.Title>
        </Card.Header>
        <Card.Content>
          <Form className="grid grid-cols-1 md:grid-cols-2 gap-6" onSubmit={(e) => e.preventDefault()}>
          <Field label={t('settings.s3_endpoint')} hint={t('settings.s3_endpoint_hint')}>
            <Input
              value={val('s3_endpoint')}
              onChange={(e) => set('s3_endpoint', e.target.value)}
              placeholder="http://minio:9000"
            />
          </Field>
          <Field label={t('settings.s3_bucket')} hint={t('settings.s3_bucket_hint')}>
            <Input
              value={val('s3_bucket')}
              onChange={(e) => set('s3_bucket', e.target.value)}
              placeholder="airgate"
            />
          </Field>
          <Field label={t('settings.s3_access_key')}>
            <Input
              value={val('s3_access_key')}
              onChange={(e) => set('s3_access_key', e.target.value)}
              autoComplete="off"
            />
          </Field>
          <Field label={t('settings.s3_secret_key')}>
            <Input
              name="s3_secret_key"
              type="password"
              value={val('s3_secret_key')}
              onChange={(e) => set('s3_secret_key', e.target.value)}
              autoComplete="off"
            />
          </Field>
          <Field label={t('settings.s3_region')} hint={t('settings.s3_region_hint')}>
            <Input
              value={val('s3_region')}
              onChange={(e) => set('s3_region', e.target.value)}
              placeholder="us-east-1"
            />
          </Field>
          <Field label={t('settings.s3_presign_ttl_minutes')} hint={t('settings.s3_presign_ttl_minutes_hint')}>
            <Input
              type="number"
              value={val('s3_presign_ttl_minutes')}
              onChange={(e) => set('s3_presign_ttl_minutes', e.target.value)}
              placeholder="360"
            />
          </Field>
          <Field className="col-span-1 md:col-span-2" label={t('settings.s3_public_base_url')} hint={t('settings.s3_public_base_url_hint')}>
            <Input
              value={val('s3_public_base_url')}
              onChange={(e) => set('s3_public_base_url', e.target.value)}
              placeholder="https://cdn.example.com/airgate"
            />
          </Field>
          <Field label={t('settings.s3_path_prefix')} hint={t('settings.s3_path_prefix_hint')}>
            <Input
              value={val('s3_path_prefix')}
              onChange={(e) => set('s3_path_prefix', e.target.value)}
              placeholder="airgate"
            />
          </Field>
          <Field label={t('settings.local_storage_dir')} hint={t('settings.local_storage_dir_hint')}>
            <Input
              value={val('local_storage_dir')}
              onChange={(e) => set('local_storage_dir', e.target.value)}
              placeholder="data/assets"
            />
          </Field>
          <NativeSwitch
            className="col-span-1 md:col-span-2"
            isSelected={boolVal('s3_use_ssl')}
            label={(
              <>
                <span className="text-sm font-medium text-text">{t('settings.s3_use_ssl')}</span>
                <span className="block text-xs text-text-tertiary">{t('settings.s3_use_ssl_desc')}</span>
              </>
            )}
            onChange={(v) => set('s3_use_ssl', String(v))}
          />
          <div className="col-span-1 md:col-span-2 pt-2 border-t border-border">
            <div className="text-sm font-medium text-text">{t('settings.asset_retention_section')}</div>
            <div className="mt-1 text-xs text-text-tertiary">{t('settings.asset_retention_section_hint')}</div>
          </div>
          <Field label={t('settings.asset_retention_generated_days')} hint={t('settings.asset_retention_generated_days_hint')}>
            <Input
              type="number"
              value={val('asset_retention_generated_days')}
              onChange={(e) => set('asset_retention_generated_days', e.target.value)}
              placeholder="7"
            />
          </Field>
        </Form>
        {footer}
      </Card.Content>
    </Card>
  );
}

// ==================== Logo Upload ====================

function LogoUpload({ value, onChange }: { value: string; onChange: (url: string) => void }) {
  const { t } = useTranslation();
  const { toast } = useToast();
  const fileInputRef = useRef<HTMLInputElement>(null);

  const handleFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    if (file.size > 512 * 1024) {
      toast('error', t('settings.logo_too_large'));
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      onChange(reader.result as string);
    };
    reader.readAsDataURL(file);
    e.target.value = '';
  };

  const previewLogoUrl = useLogoUrl(value || defaultLogoUrl);

  return (
    <div className="flex items-center gap-3">
      <div className="relative group">
        <img src={previewLogoUrl || undefined} alt="Logo" decoding="async" className="w-14 h-14 rounded-sm object-cover" />
        {value && (
          <Button
            aria-label={t('settings.restore_default_logo')}
            className="absolute -top-1.5 -right-1.5 opacity-0 group-hover:opacity-100 transition-opacity"
            isIconOnly
            size="sm"
            variant="danger"
            onPress={() => onChange('')}
          >
            <X className="w-3 h-3" />
          </Button>
        )}
      </div>
      <div className="flex flex-col gap-1.5">
        <input
          ref={fileInputRef}
          type="file"
          accept="image/png,image/jpeg,image/gif,image/x-icon,image/webp"
          onChange={handleFile}
          className="hidden"
        />
        <Button
          size="sm"
          variant="secondary"
          onPress={() => fileInputRef.current?.click()}
        >
          <Upload className="w-3.5 h-3.5" />
          {value ? t('settings.change_logo') : t('settings.upload_logo')}
        </Button>
        {value && (
          <Button
            size="sm"
            variant="ghost"
            onPress={() => onChange('')}
          >
            <RotateCcw className="w-3.5 h-3.5" />
            {t('settings.restore_default_logo')}
          </Button>
        )}
      </div>
    </div>
  );
}

// ==================== Field wrapper ====================

function SettingsSection({
  action,
  children,
  description,
  title,
}: {
  action?: React.ReactNode;
  children: React.ReactNode;
  description?: React.ReactNode;
  title: React.ReactNode;
}) {
  return (
    <section className="ag-settings-section">
      <div className="ag-settings-section-heading">
        <div className="min-w-0">
          <h3 className="text-sm font-semibold text-text">{title}</h3>
          {description ? (
            <p className="mt-1 text-[12px] leading-5 text-text-tertiary">{description}</p>
          ) : null}
        </div>
        {action ? <div className="shrink-0">{action}</div> : null}
      </div>
      <div className="ag-settings-section-body">{children}</div>
    </section>
  );
}

function Field({
  className = '',
  label,
  hint,
  children,
}: {
  className?: string;
  label: string;
  hint?: string;
  children: React.ReactNode;
}) {
  return (
    <div className={`flex flex-col ${className}`}>
      <Label className="block text-[13px] font-medium text-text-secondary mb-1.5">
        {label}
      </Label>
      {children}
      {hint && <p className="text-[11px] text-text-tertiary mt-1">{hint}</p>}
    </div>
  );
}
