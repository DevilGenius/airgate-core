import { useState, useEffect, useRef, useCallback, useMemo, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Label, useOverlayState } from '@heroui/react';
import { AlertTriangle, Play, RotateCcw, Copy, Check, X, Server } from 'lucide-react';
import { getPluginPlatformIcon, getPlatformIconVersion, onPlatformIconChange } from '../../app/plugin-frontend-registry';
import { AccountPlatformTypeIcons } from './accounts/AccountPlatformTypeIcons';
import { accountIdentityDisplay } from './accounts/AccountIdentityCell';
import { accountsApi } from '../../shared/api/accounts';
import { isAccountMaintenanceWarning } from '../../shared/api/client';
import { useClipboard } from '../../shared/hooks/useClipboard';
import { CommonModal } from '../../shared/components/CommonModal';
import { useBackgroundTestNotification } from './accounts/useBackgroundTestNotification';
import { SimpleSelect } from '../../shared/components/SimpleSelect';
import {
  filterConnectivityTestModels,
  accountTestResultStatus,
  runAccountConnectivityTest,
  type AccountTestRunResult,
} from './accounts/accountTestRunner';
import type { AccountResp, ModelInfo } from '../../shared/types';

type TestStatus = 'idle' | 'connecting' | 'streaming' | 'success' | 'error';

interface OutputLine {
  text: string;
  color: string; // tailwind text color class
}

const resultAppearance = {
  success: { color: 'text-green-300', Icon: Check },
  warning: { color: 'text-yellow-400', Icon: AlertTriangle },
  cognition: { color: 'text-[#a855f7]', Icon: AlertTriangle },
  error: { color: 'text-red-400', Icon: X },
};

function formatTimingMs(value?: number): string {
  if (value === undefined || !Number.isFinite(value) || value <= 0) return '-';
  return value >= 1000 ? `${(value / 1000).toFixed(2)}s` : `${value}ms`;
}

interface AccountTestModalProps {
  open: boolean;
  account: AccountResp | null;
  onClose: () => void;
  onBackground: () => void;
  onRestore: () => void;
  onTestComplete?: (accountId: number, success: boolean) => void;
}

export function AccountTestModal({
  open,
  account,
  onClose,
  onBackground,
  onRestore,
  onTestComplete,
}: AccountTestModalProps) {
  const { t } = useTranslation();
  useSyncExternalStore(onPlatformIconChange, getPlatformIconVersion, getPlatformIconVersion);
  const identity = useMemo(() => account ? accountIdentityDisplay(account) : null, [account]);

  const [models, setModels] = useState<ModelInfo[]>([]);
  const [selectedModel, setSelectedModel] = useState('');
  const [loadingModels, setLoadingModels] = useState(false);
  const [modelError, setModelError] = useState<Error | null>(null);

  const [status, setStatus] = useState<TestStatus>('idle');
  const [outputLines, setOutputLines] = useState<OutputLine[]>([]);
  const [streamingContent, setStreamingContent] = useState('');
  const [result, setResult] = useState<AccountTestRunResult | null>(null);
  const [copied, setCopied] = useState(false);

  const terminalRef = useRef<HTMLDivElement>(null);
  const abortRef = useRef<AbortController | null>(null);
  const streamingRef = useRef('');
  const accountId = account?.id;

  // 加载模型列表
  useEffect(() => {
    if (!accountId) return;
    const controller = new AbortController();
    setModelError(null);
    accountsApi.models(accountId, controller.signal)
      .then((list) => {
        if (controller.signal.aborted) return;
        const items = filterConnectivityTestModels(list);
        setModels(items);
        if (items.length > 0) setSelectedModel(items[0]!.id);
      })
      .catch((error: unknown) => {
        if (!controller.signal.aborted && error instanceof Error) setModelError(error);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoadingModels(false);
      });
    return () => controller.abort();
  }, [accountId]);

  // Visibility changes must not reset a background test.
  useEffect(() => {
    abortRef.current?.abort();
    streamingRef.current = '';
    setStatus('idle');
    setOutputLines([]);
    setStreamingContent('');
    setResult(null);
    setSelectedModel('');
    setModels([]);
    setLoadingModels(Boolean(accountId));
    setCopied(false);
    return () => abortRef.current?.abort();
  }, [accountId]);

  const scrollToBottom = useCallback(() => {
    requestAnimationFrame(() => {
      if (terminalRef.current) {
        terminalRef.current.scrollTop = terminalRef.current.scrollHeight;
      }
    });
  }, []);

  const addLine = useCallback((text: string, color: string) => {
    setOutputLines((prev) => [...prev, { text, color }]);
    scrollToBottom();
  }, [scrollToBottom]);

  const startTest = useCallback(async () => {
    if (!account) return;

    // 重置
    setOutputLines([]);
    setStreamingContent('');
    streamingRef.current = '';
    setResult(null);
    setStatus('connecting');

    addLine(t('accounts.test_connecting'), 'text-yellow-400');

    const controller = new AbortController();
    abortRef.current = controller;
    const startedAt = performance.now();
    let outcome: AccountTestRunResult;

    try {
      outcome = await runAccountConnectivityTest({
        accountId: account.id,
        fallbackError: t('accounts.test_error'),
        modelId: selectedModel,
        signal: controller.signal,
        handlers: {
          onStart: (model, prompt) => {
            addLine(t('accounts.test_connected'), 'text-green-400');
            addLine(t('accounts.test_model_used', { model }), 'text-cyan-400');
            if (prompt) addLine(t('accounts.test_sending_prompt', { prompt }), 'text-gray-400');
            addLine(t('accounts.test_response'), 'text-yellow-400');
            setStatus('streaming');
          },
          onTextDelta: (text) => {
            streamingRef.current += text;
            setStreamingContent(streamingRef.current);
            scrollToBottom();
          },
        },
      });
    } catch (err) {
      if (controller.signal.aborted || (err instanceof Error && err.name === 'AbortError')) return;
      outcome = { success: false, error: err instanceof Error ? err.message : String(err) };
    }
    if (controller.signal.aborted) return;
    if (streamingRef.current) {
      addLine(streamingRef.current, 'text-green-300');
      streamingRef.current = '';
      setStreamingContent('');
    }
    setResult({ ...outcome, durationMs: outcome.durationMs ?? Math.round(performance.now() - startedAt) });
    setStatus(outcome.success ? 'success' : 'error');
    scrollToBottom();
    onTestComplete?.(account.id, outcome.success);
  }, [account, selectedModel, addLine, onTestComplete, scrollToBottom, t]);

  const handleClose = () => {
    abortRef.current?.abort();
    onClose();
  };

  const clipboardCopy = useClipboard();
  const isRunning = status === 'connecting' || status === 'streaming';
  const resultStatus = result ? accountTestResultStatus(result) : 'success';
  const { color: resultColor, Icon: ResultIcon } = resultAppearance[resultStatus];
  const resultMessage = result
    ? result.success
      ? result.cognitionDegraded === false ? '降智检测：正常' : ''
      : result.error || t('accounts.test_error')
    : '';
  const timingMessage = result ? t('accounts.test_timing', {
    firstEvent: formatTimingMs(result.firstEventMs),
    duration: formatTimingMs(result.durationMs),
  }) : '';
  const handleCopy = async () => {
    const text = [
      [...outputLines.map((line) => line.text), streamingContent].filter(Boolean).join('\n'),
      [resultMessage, timingMessage].filter(Boolean).join('\n'),
    ].filter(Boolean).join('\n\n');
    await clipboardCopy(text);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };
  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (nextOpen) return;
      if (status === 'success' || status === 'error') handleClose();
      else onBackground();
    },
  });

  useBackgroundTestNotification({
    open,
    running: isRunning,
    finished: result !== null,
    title: `${t('accounts.test_modal_title')} · ${account?.name ?? ''}`,
    type: resultStatus,
    onRestore,
  });

  if (!account || !identity) return null;

  const canStart = !isRunning && !!selectedModel;
  const modelOptions = loadingModels
    ? [{ id: '', label: t('common.loading') }]
    : models.map((m) => ({ id: m.id, label: m.name || m.id }));
  const selectedModelLabel = modelOptions.find((item) => item.id === selectedModel)?.label ?? '';

  return (
    <CommonModal
      className="ag-account-page-modal ag-account-test-modal"
      onCloseTrigger={handleClose}
      footer={(
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" onPress={handleClose}>
            {isRunning ? t('common.cancel') : t('common.close')}
          </Button>
          <Button
            variant={status === 'error' ? 'danger' : 'primary'}
            onPress={startTest}
            isDisabled={!canStart}
            aria-busy={isRunning}
          >
            {status === 'idle' || status === 'connecting' || status === 'streaming'
              ? <Play className="w-3.5 h-3.5" />
              : <RotateCcw className="w-3.5 h-3.5" />
            }
            {status === 'success' || status === 'error'
              ? t('accounts.retry')
              : t('accounts.start_test')
            }
          </Button>
        </div>
      )}
      icon={<Play className="size-5" />}
      size="md"
      state={modalState}
      title={t('accounts.test_modal_title')}
    >
              <div className="space-y-4">
                {/* 账号信息卡片 */}
                <div className="flex items-center gap-3 p-3 rounded-lg bg-[var(--ag-bg-surface)] border border-[var(--ag-glass-border)]">
                  <div className="flex-1 min-w-0">
                    <div className="flex min-w-0 items-center gap-2">
                      <span className="min-w-0 truncate font-medium text-sm text-[var(--ag-text)]" title={account.name}>
                        {account.name}
                      </span>
                    </div>
                    <div className="mt-1 truncate text-xs text-[var(--ag-text-secondary)]" title={account.email || undefined}>
                      {account.email || '—'}
                    </div>
                  </div>
                  <AccountPlatformTypeIcons
                    PlatformGlyph={getPluginPlatformIcon(account.platform) ?? Server}
                    platformLabel={account.platform.toUpperCase()}
                    type={identity.type}
                    typeLabel={identity.typeLabel}
                    size="lg"
                  />
                </div>

                {/* 模型选择 */}
                <div className="space-y-1.5">
                  <Label>{t('accounts.select_model')}</Label>
                  <SimpleSelect
                    ariaLabel={t('accounts.select_model')}
                    className="ag-account-test-model-select"
                    fullWidth
                    items={modelOptions.map((item) => ({ key: item.id, label: item.label }))}
                    selectedKey={selectedModel}
                    selectedLabel={selectedModelLabel}
                    onSelectionChange={setSelectedModel}
                    isDisabled={isRunning || loadingModels || models.length === 0}
                  />
                  {!loadingModels && models.length === 0 && (
                    <p className={`text-xs ${isAccountMaintenanceWarning(modelError) ? 'text-warning' : 'text-danger'}`} role="alert">{modelError?.message || t('accounts.test_models_empty')}</p>
                  )}
                </div>

                {/* 终端输出区域 */}
                <div className="relative group">
                  <div
                    ref={terminalRef}
                    className="bg-gray-900 rounded-lg border border-gray-700 p-4 pr-12 font-mono text-xs leading-relaxed overflow-y-auto whitespace-pre-wrap break-words text-gray-300"
                    style={{ minHeight: 120, maxHeight: 240 }}
                  >
                    {status === 'idle' && outputLines.length === 0 ? (
                      <span className="text-gray-500">{t('accounts.test_ready')}</span>
                    ) : (
                      <>
                        {outputLines.map((line, i) => (
                          <div key={i} className={line.color}>{line.text}</div>
                        ))}
                        {streamingContent && (
                          <span className="text-green-400">
                            {streamingContent}
                            <span className="animate-pulse">_</span>
                          </span>
                        )}
                        {result && (
                          <div className="mt-3 border-t border-gray-700 pt-3">
                            {resultMessage && (
                              <div className={resultColor}>
                                <ResultIcon className="w-3.5 h-3.5 inline mr-1" />
                                {resultMessage}
                              </div>
                            )}
                            <div className="mt-0.5 text-gray-400">{timingMessage}</div>
                          </div>
                        )}
                      </>
                    )}
                  </div>

                  {/* 复制按钮 */}
                  {outputLines.length > 0 && (
                    <Button
                      aria-label={t('common.copy')}
                      className="absolute top-2 right-2 opacity-0 group-hover:opacity-100 transition-opacity"
                      isIconOnly
                      size="sm"
                      variant="secondary"
                      onPress={handleCopy}
                    >
                      {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                    </Button>
                  )}
                </div>
              </div>
    </CommonModal>
  );
}
