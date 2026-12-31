import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Label, Modal, Spinner, TextField as HeroTextField, useOverlayState } from '@heroui/react';
import { DialogTriggerShim } from '../../../shared/components/DialogTriggerShim';
import { Eye, EyeOff, RefreshCw } from 'lucide-react';
import { useClipboard } from '../../../shared/hooks/useClipboard';
import type { CreateUserReq } from '../../../shared/types';

interface CreateUserModalProps {
  open: boolean;
  onClose: () => void;
  onSubmit: (data: CreateUserReq) => void;
  loading: boolean;
  defaultMaxConcurrency?: number;
  onRetryDefaults?: () => void;
}

export function CreateUserModal({ open, onClose, onSubmit, loading, defaultMaxConcurrency, onRetryDefaults }: CreateUserModalProps) {
  const { t } = useTranslation();
  const copy = useClipboard();
  const [form, setForm] = useState({ email: '', password: '', username: '' });
  const [showPassword, setShowPassword] = useState(false);
  const [override, setOverride] = useState<string>();
  const concurrency = override ?? defaultMaxConcurrency?.toString() ?? '';
  const validConcurrency = concurrency !== '' && Number.isSafeInteger(Number(concurrency)) && Number(concurrency) >= 0;

  const generatePassword = () => {
    const chars = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%&*';
    const arr = new Uint8Array(16);
    crypto.getRandomValues(arr);
    const pwd = Array.from(arr, (b) => chars[b % chars.length]).join('');
    setForm({ ...form, password: pwd });
    copy(pwd);
  };

  const handleSubmit = () => {
    if (loading || !validConcurrency || !form.email || !form.password) return;
    onSubmit({ ...form, role: 'user', max_concurrency: Number(concurrency) });
  };
  const modalState = useOverlayState({
    isOpen: open,
    onOpenChange: (nextOpen) => {
      if (!nextOpen) onClose();
    },
  });

  return (
    <Modal state={modalState}>
      <DialogTriggerShim />
      <Modal.Backdrop>
        <Modal.Container placement="center" scroll="inside" size="md">
          <Modal.Dialog className="ag-elevation-modal">
            <Modal.Header>
              <Modal.Heading>{t('users.create')}</Modal.Heading>
              <Modal.CloseTrigger />
            </Modal.Header>
            <Modal.Body>
              <div className="space-y-4">
                <HeroTextField fullWidth isRequired>
                  <Label>{t('users.email')}</Label>
                  <Input
                    name="email"
                    type="email"
                    value={form.email}
                    onChange={(e) => setForm({ ...form, email: e.target.value })}
                    autoComplete="email"
                    required
                  />
                </HeroTextField>
                <div className="space-y-1.5">
                  <HeroTextField fullWidth isRequired>
                    <Label>{t('users.password')}</Label>
                    <div className="relative">
                      <Input
                        className="pr-10"
                        name="new-password"
                        type={showPassword ? 'text' : 'password'}
                        value={form.password}
                        onChange={(e) => setForm({ ...form, password: e.target.value })}
                        autoComplete="new-password"
                        required
                      />
                      <Button
                        isIconOnly
                        aria-label={showPassword ? 'Hide password' : 'Show password'}
                        className="absolute right-1 top-1/2 z-10 -translate-y-1/2"
                        size="sm"
                        type="button"
                        variant="ghost"
                        onPress={() => setShowPassword((value) => !value)}
                      >
                        {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                      </Button>
                    </div>
                  </HeroTextField>
                  <Button size="sm" variant="ghost" onPress={generatePassword}>
                    <RefreshCw className="h-3 w-3" />
                    {t('users.generate_password')}
                  </Button>
                </div>
                <HeroTextField fullWidth>
                  <Label>{t('users.username')}</Label>
                  <Input
                    name="username"
                    value={form.username}
                    onChange={(e) => setForm({ ...form, username: e.target.value })}
                    autoComplete="username"
                  />
                </HeroTextField>
                <HeroTextField fullWidth>
                  <Label>{t('users.max_concurrency')}</Label>
                  <Input
                    type="number"
                    min="0"
                    value={concurrency}
                    placeholder={defaultMaxConcurrency == null && !onRetryDefaults ? t('common.loading') : undefined}
                    onChange={(e) => setOverride(e.target.value)}
                  />
                </HeroTextField>
                {defaultMaxConcurrency == null && onRetryDefaults ? (
                  <Button size="sm" variant="secondary" onPress={onRetryDefaults}>
                    {t('users.retry_concurrency')}
                  </Button>
                ) : null}
              </div>
            </Modal.Body>
            <Modal.Footer>
              <Button variant="secondary" onPress={onClose}>
                {t('common.cancel')}
              </Button>
              <Button variant="primary" isDisabled={loading || !validConcurrency} onPress={handleSubmit}>
                {loading ? <Spinner size="sm" /> : null}
                {t('common.create')}
              </Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  );
}
