import { memo, startTransition, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Outlet, useRouterState } from '@tanstack/react-router';
import { PageFooterProvider } from '../../shared/components/PageFooter';
import { normalizePath, scheduleAfterPaint } from './navigationUtils';
import styles from './AppShell.module.css';

// Mount the incoming route on the next frame after paint via startTransition so
// old-page teardown and new-page mount never stack into a single blocking frame.
const ROUTE_CONTENT_ACTIVATION_DELAY_MS = 0;

function RouteRenderPlaceholder() {
  return <div className="min-h-[320px]" aria-hidden="true" />;
}

export const AppMainOutlet = memo(function AppMainOutlet() {
  const routerPath = useRouterState({ select: (s) => s.location.pathname });
  const [activatedPath, setActivatedPath] = useState(routerPath);
  const ready = normalizePath(activatedPath) === normalizePath(routerPath);
  const mainRef = useRef<HTMLElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (ready) return undefined;
    return scheduleAfterPaint(() => {
      startTransition(() => {
        setActivatedPath(routerPath);
      });
    }, ROUTE_CONTENT_ACTIVATION_DELAY_MS);
  }, [ready, routerPath]);

  // Track full-bleed plugin/loading pages via an explicit attribute on <main>
  // instead of `.ag-main:has([data-full-bleed])`, which forces Chromium Blink
  // to invalidate and recalculate styles across every node in <main> whenever
  // any descendant toggles popover/data-open state or mutates DOM.
  useLayoutEffect(() => {
    const mainEl = mainRef.current;
    const contentEl = contentRef.current;
    if (!mainEl || !contentEl) return undefined;

    let observedPluginScope: Element | null = null;
    let pluginObserver: MutationObserver | null = null;

    const syncFullBleed = () => {
      const firstChild = contentEl.firstElementChild;
      const pluginScope = firstChild?.classList.contains('ag-plugin-scope') ? firstChild : null;

      if (pluginScope !== observedPluginScope) {
        pluginObserver?.disconnect();
        pluginObserver = null;
        observedPluginScope = pluginScope;
        if (pluginScope && typeof MutationObserver !== 'undefined') {
          pluginObserver = new MutationObserver(syncFullBleed);
          pluginObserver.observe(pluginScope, {
            attributes: true,
            attributeFilter: ['data-full-bleed'],
            childList: true,
            subtree: true,
          });
        }
      }

      const isFullBleed = Boolean(
        firstChild?.hasAttribute('data-full-bleed')
        || pluginScope?.querySelector('[data-full-bleed]'),
      );
      if (isFullBleed) {
        if (mainEl.dataset.fullBleedPage !== 'true') mainEl.dataset.fullBleedPage = 'true';
      } else if (mainEl.dataset.fullBleedPage !== undefined) {
        delete mainEl.dataset.fullBleedPage;
      }
    };

    syncFullBleed();
    if (typeof MutationObserver === 'undefined') return undefined;

    const contentObserver = new MutationObserver(syncFullBleed);
    contentObserver.observe(contentEl, { childList: true });
    return () => {
      contentObserver.disconnect();
      pluginObserver?.disconnect();
    };
  }, [ready, routerPath]);

  const [footerContainer, setFooterContainer] = useState<HTMLDivElement | null>(null);

  return (
    <main ref={mainRef} id="main-content" tabIndex={-1} className={`${styles.main} min-h-0 flex flex-1 flex-col bg-bg ag-main`}>
      <PageFooterProvider container={footerContainer}>
        <div className="ag-main-scroll min-h-0 flex-1 overflow-auto">
          <div ref={contentRef} className="ag-main-content mx-auto w-full">
            {ready ? <Outlet /> : <RouteRenderPlaceholder />}
          </div>
        </div>
        <div ref={setFooterContainer} className="ag-page-footer-container empty:hidden" />
      </PageFooterProvider>
    </main>
  );
});
