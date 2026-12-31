import {
  useCallback,
  useEffect,
  useRef,
  type FocusEvent as ReactFocusEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import {
  MENU_PILL_CONSTANTS,
  MenuHoverPillEngine,
  type MenuPillFrame,
  type MenuPillTarget,
  type PillRect,
} from './menuHoverPill';

const NAV_ITEM_SELECTOR = '[data-sidebar-nav-item]';
/**
 * Short grace window when the pointer crosses a 4px row gap or a section
 * heading inside the menu list so gliding across multiple sections stays
 * continuous instead of blinking out between items.
 */
const INTER_ITEM_GAP_GRACE_MS = 140;

interface UseMenuHoverPillOptions {
  activePath: string;
  collapsed: boolean;
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false;
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function isFocusVisible(element: HTMLElement): boolean {
  try {
    return element.matches(':focus-visible');
  } catch {
    return false;
  }
}

function measureNavItemRect(nav: HTMLElement, item: HTMLElement): PillRect {
  const navRect = nav.getBoundingClientRect();
  const itemRect = item.getBoundingClientRect();
  return {
    x: itemRect.left - navRect.left - nav.clientLeft + nav.scrollLeft,
    y: itemRect.top - navRect.top - nav.clientTop + nav.scrollTop,
    width: itemRect.width,
    height: itemRect.height,
  };
}

function targetFromItem(nav: HTMLElement, item: HTMLElement | null): MenuPillTarget {
  if (!item || !nav.contains(item)) {
    return { active: false };
  }
  const key = item.dataset.sidebarNavItem;
  if (!key) {
    return { active: false };
  }
  const rect = measureNavItemRect(nav, item);
  if (rect.width <= 0 || rect.height <= 0) {
    return { active: false };
  }
  return {
    active: true,
    key,
    rect,
    strength: item.dataset.active === 'true' ? MENU_PILL_CONSTANTS.activeItemStrength : 1,
  };
}

export function useMenuHoverPill({ activePath, collapsed }: UseMenuHoverPillOptions) {
  const navRef = useRef<HTMLElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);
  const pillRef = useRef<HTMLDivElement | null>(null);
  const engineRef = useRef<MenuHoverPillEngine | null>(null);
  if (!engineRef.current) {
    engineRef.current = new MenuHoverPillEngine();
  }

  const activeItemRef = useRef<HTMLElement | null>(null);
  const pointerInsideRef = useRef(false);
  const lastPointerRef = useRef<{ x: number; y: number } | null>(null);
  const rafIdRef = useRef<number | null>(null);
  const gapTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearGapTimer = useCallback(() => {
    if (gapTimerRef.current !== null) {
      clearTimeout(gapTimerRef.current);
      gapTimerRef.current = null;
    }
  }, []);

  const stopLoop = useCallback(() => {
    if (rafIdRef.current !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafIdRef.current);
      rafIdRef.current = null;
    }
  }, []);

  const applyFrame = useCallback((frame: MenuPillFrame) => {
    const pill = pillRef.current;
    if (!pill) return;

    if (!frame.visible) {
      pill.style.opacity = '0';
      pill.style.visibility = 'hidden';
      pill.dataset.visible = 'false';
      return;
    }

    pill.style.visibility = 'visible';
    pill.style.transform = `translate3d(${frame.rect.x}px, ${frame.rect.y}px, 0)`;
    pill.style.width = `${frame.rect.width}px`;
    pill.style.height = `${frame.rect.height}px`;
    pill.style.opacity = `${frame.opacity}`;
    pill.dataset.visible = 'true';
  }, []);

  const tick = useCallback((nowMs: number) => {
    const nav = navRef.current;
    const engine = engineRef.current;
    if (!nav || !engine) return;

    const target = targetFromItem(nav, activeItemRef.current);
    const frame = engine.step(nowMs, target, prefersReducedMotion());
    applyFrame(frame);

    if (frame.animating && typeof requestAnimationFrame === 'function') {
      rafIdRef.current = requestAnimationFrame((nextMs) => {
        rafIdRef.current = null;
        tick(nextMs);
      });
    }
  }, [applyFrame]);

  const scheduleUpdate = useCallback(() => {
    stopLoop();
    tick(typeof performance !== 'undefined' ? performance.now() : Date.now());
  }, [stopLoop, tick]);

  const setHoveredItem = useCallback((item: HTMLElement | null) => {
    clearGapTimer();
    if (activeItemRef.current === item && item === null && rafIdRef.current === null) {
      return;
    }
    activeItemRef.current = item;
    scheduleUpdate();
  }, [clearGapTimer, scheduleUpdate]);

  const scheduleGapClear = useCallback(() => {
    if (activeItemRef.current === null || gapTimerRef.current !== null) return;
    gapTimerRef.current = setTimeout(() => {
      gapTimerRef.current = null;
      if (activeItemRef.current !== null) {
        activeItemRef.current = null;
        scheduleUpdate();
      }
    }, INTER_ITEM_GAP_GRACE_MS);
  }, [scheduleUpdate]);

  const isInsideMenuList = useCallback((target: EventTarget | null, clientY: number): boolean => {
    const list = listRef.current;
    if (!list) return false;
    if (target instanceof Node && list.contains(target)) {
      return true;
    }
    const listRect = list.getBoundingClientRect();
    return listRect.height > 0 && clientY >= listRect.top && clientY <= listRect.bottom;
  }, []);

  const handlePointer = useCallback((event: ReactPointerEvent<HTMLElement>) => {
    if (event.pointerType === 'touch') return;
    pointerInsideRef.current = true;
    lastPointerRef.current = { x: event.clientX, y: event.clientY };
    const item = (event.target as Element | null)?.closest<HTMLElement>(NAV_ITEM_SELECTOR) ?? null;
    if (item) {
      clearGapTimer();
      if (item !== activeItemRef.current) {
        setHoveredItem(item);
      }
      return;
    }
    if (activeItemRef.current === null) return;
    if (isInsideMenuList(event.target, event.clientY)) {
      scheduleGapClear();
    } else {
      setHoveredItem(null);
    }
  }, [clearGapTimer, isInsideMenuList, scheduleGapClear, setHoveredItem]);

  const onPointerLeave = useCallback((event: ReactPointerEvent<HTMLElement>) => {
    if (event.pointerType === 'touch') return;
    clearGapTimer();
    pointerInsideRef.current = false;
    lastPointerRef.current = null;
    if (activeItemRef.current !== null) {
      setHoveredItem(null);
    }
  }, [clearGapTimer, setHoveredItem]);

  const onFocus = useCallback((event: ReactFocusEvent<HTMLElement>) => {
    const target = (event.target as Element | null)?.closest<HTMLElement>(NAV_ITEM_SELECTOR) ?? null;
    if (target && isFocusVisible(target)) {
      setHoveredItem(target);
    }
  }, [setHoveredItem]);

  const onBlur = useCallback((event: ReactFocusEvent<HTMLElement>) => {
    const next = (event.relatedTarget as Element | null)?.closest<HTMLElement>(NAV_ITEM_SELECTOR) ?? null;
    const nav = navRef.current;
    if (next && nav?.contains(next)) return;
    if (!pointerInsideRef.current && activeItemRef.current !== null) {
      setHoveredItem(null);
    }
  }, [setHoveredItem]);

  const onScroll = useCallback(() => {
    if (!pointerInsideRef.current || !lastPointerRef.current) return;
    if (typeof document === 'undefined' || typeof document.elementFromPoint !== 'function') return;
    const nav = navRef.current;
    if (!nav) return;
    const hit = document.elementFromPoint(lastPointerRef.current.x, lastPointerRef.current.y);
    const item = hit?.closest<HTMLElement>(NAV_ITEM_SELECTOR) ?? null;
    const nextItem = item && nav.contains(item) ? item : null;
    if (nextItem) {
      clearGapTimer();
      if (nextItem !== activeItemRef.current) {
        setHoveredItem(nextItem);
      }
      return;
    }
    if (activeItemRef.current !== null) {
      if (isInsideMenuList(hit, lastPointerRef.current.y)) {
        scheduleGapClear();
      } else {
        setHoveredItem(null);
      }
    }
  }, [clearGapTimer, isInsideMenuList, scheduleGapClear, setHoveredItem]);

  // Smoothly re-evaluate active item strength when navigation switches routes under the cursor.
  useEffect(() => {
    if (activeItemRef.current !== null) {
      scheduleUpdate();
    }
  }, [activePath, scheduleUpdate]);

  // Clear stale geometry cleanly when the sidebar collapses or expands.
  useEffect(() => {
    clearGapTimer();
    stopLoop();
    activeItemRef.current = null;
    pointerInsideRef.current = false;
    lastPointerRef.current = null;
    engineRef.current?.reset();
    const pill = pillRef.current;
    if (pill) {
      pill.style.opacity = '0';
      pill.style.visibility = 'hidden';
      pill.dataset.visible = 'false';
    }
  }, [clearGapTimer, collapsed, stopLoop]);

  useEffect(() => () => {
    clearGapTimer();
    stopLoop();
  }, [clearGapTimer, stopLoop]);

  return {
    listRef,
    navRef,
    pillRef,
    navHandlers: {
      onBlur,
      onFocus,
      onPointerLeave,
      onPointerMove: handlePointer,
      onPointerOver: handlePointer,
      onScroll,
    },
  };
}
