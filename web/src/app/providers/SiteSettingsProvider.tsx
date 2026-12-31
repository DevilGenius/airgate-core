import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { settingsApi } from '../../shared/api/settings';
import defaultLogoUrl from '../../assets/logo.svg';
import { STORAGE_KEYS } from '../../shared/storageKeys';

export { defaultLogoUrl };

const DATA_IMAGE_URL_RE = /^data:(image\/[a-zA-Z0-9.+-]+);base64,(.+)$/;
const activeLogos = new Map<string, { url: string; users: number }>();

function createLogoUrl(logo: string): string {
  if (typeof URL?.createObjectURL !== 'function' || typeof atob !== 'function') return logo;

  const match = DATA_IMAGE_URL_RE.exec(logo);
  if (!match?.[1] || !match[2]) return logo;

  try {
    const binary = atob(match[2]);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) {
      bytes[i] = binary.charCodeAt(i);
    }
    return URL.createObjectURL(new Blob([bytes], { type: match[1] }));
  } catch {
    return logo;
  }
}

// Provider 与预览各持有一份引用；只在提交后分配，最后一个使用者离开时释放。
export function useLogoUrl(logo: string) {
  const inline = logo.length >= 4096 && logo.startsWith('data:image/') ? logo : '';
  const [resolved, setResolved] = useState<{ source: string; url: string } | null>(null);
  useLayoutEffect(() => {
    if (!inline) {
      setResolved(null);
      return;
    }
    const entry = activeLogos.get(inline) ?? { url: createLogoUrl(inline), users: 0 };
    entry.users += 1;
    activeLogos.set(inline, entry);
    setResolved({ source: inline, url: entry.url });
    return () => {
      if (--entry.users !== 0) return;
      activeLogos.delete(inline);
      if (entry.url !== inline) URL.revokeObjectURL(entry.url);
    };
  }, [inline]);
  return !inline ? logo : resolved?.source === inline ? resolved.url : '';
}

interface SiteSettings {
  site_name: string;
  site_subtitle: string;
  site_logo: string;
  api_base_url: string;
  frontend_url: string;
  contact_info: string;
  doc_url: string;
  home_content: string;
  registration_enabled: boolean;
  email_verify_enabled: boolean;
  settings_loaded: boolean;
}

const defaults: SiteSettings = {
  site_name: 'AirGate',
  site_subtitle: 'Control Panel',
  site_logo: '',
  api_base_url: '',
  frontend_url: '',
  contact_info: '',
  doc_url: '',
  home_content: '',
  registration_enabled: true,
  email_verify_enabled: false,
  settings_loaded: false,
};

const SiteSettingsContext = createContext<SiteSettings>(defaults);
const SITE_SETTINGS_STALE_MS = 5 * 60_000;

function normalizeSiteSettings(data?: Record<string, string>, settingsLoaded = false): SiteSettings {
  const rawLogo = data?.site_logo ?? defaults.site_logo;
  return {
    ...defaults,
    ...data,
    site_logo: typeof rawLogo === 'string' ? rawLogo : '',
    registration_enabled: data?.registration_enabled !== 'false',
    email_verify_enabled: data?.email_verify_enabled === 'true',
    settings_loaded: settingsLoaded,
  };
}

function readCachedSiteSettings(): { raw: string | null; settings: SiteSettings } {
  if (typeof window === 'undefined') return { raw: null, settings: defaults };
  try {
    const raw = window.localStorage.getItem(STORAGE_KEYS.settings.publicSite);
    if (!raw) return { raw: null, settings: defaults };
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return { raw: null, settings: defaults };
    }
    return { raw, settings: normalizeSiteSettings(parsed as Record<string, string>, false) };
  } catch {
    return { raw: null, settings: defaults };
  }
}

function scheduleIdleWrite(work: () => void): () => void {
  if (typeof window === 'undefined') return () => {};
  const win = window as Window & {
    requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number;
    cancelIdleCallback?: (id: number) => void;
  };
  if (typeof win.requestIdleCallback === 'function') {
    const id = win.requestIdleCallback(work, { timeout: 1500 });
    return () => win.cancelIdleCallback?.(id);
  }
  const id = window.setTimeout(work, 0);
  return () => window.clearTimeout(id);
}

export function SiteSettingsProvider({ children }: { children: ReactNode }) {
  const [initialCache] = useState(readCachedSiteSettings);
  const lastWrittenRawRef = useRef<string | null>(initialCache.raw);
  const { data, isPending } = useQuery({
    queryKey: ['site-settings'],
    queryFn: () => settingsApi.getPublic(),
    staleTime: SITE_SETTINGS_STALE_MS,
    refetchOnWindowFocus: true,
  });

  const settings = useMemo(
    () => (data ? normalizeSiteSettings(data, true) : { ...initialCache.settings, settings_loaded: !isPending }),
    [initialCache.settings, data, isPending],
  );

  const logo = useLogoUrl(settings.site_logo);
  const value = useMemo(() => ({ ...settings, site_logo: logo }), [settings, logo]);

  // Defer potentially large (e.g. inline data-URI logo) localStorage writes off
  // the critical render path and skip writing when the serialized payload matches.
  useEffect(() => {
    if (!data || typeof window === 'undefined') return undefined;
    return scheduleIdleWrite(() => {
      try {
        const serialized = JSON.stringify(data);
        if (serialized === lastWrittenRawRef.current) return;
        window.localStorage.setItem(STORAGE_KEYS.settings.publicSite, serialized);
        lastWrittenRawRef.current = serialized;
      } catch {
        // Storage can be unavailable in restricted browser modes.
      }
    });
  }, [data]);

  // 动态设置 favicon（优先自定义 logo，否则使用默认 logo）
  useEffect(() => {
    if (settings.site_logo && !logo) return;
    const logoHref = logo || defaultLogoUrl;
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (!link) {
      link = document.createElement('link');
      link.rel = 'icon';
      document.head.appendChild(link);
    }
    if (link.getAttribute('href') !== logoHref) {
      link.href = logoHref;
    }
    if (value.site_name) {
      const nextTitle = value.site_subtitle
        ? `${value.site_name} - ${value.site_subtitle}`
        : value.site_name;
      if (document.title !== nextTitle) {
        document.title = nextTitle;
      }
    }
  }, [settings.site_logo, logo, value.site_name, value.site_subtitle]);

  return (
    <SiteSettingsContext.Provider value={value}>
      {children}
    </SiteSettingsContext.Provider>
  );
}

export function useSiteSettings(): SiteSettings {
  return useContext(SiteSettingsContext);
}
