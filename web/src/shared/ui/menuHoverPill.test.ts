import { describe, expect, it } from 'vitest';
import {
  MENU_PILL_CONSTANTS,
  MenuHoverPillEngine,
  type MenuPillTarget,
} from './menuHoverPill';

function rowTarget(key: string, y: number, strength = 1): Extract<MenuPillTarget, { active: true }> {
  return {
    active: true,
    key,
    rect: { x: 12, y, width: 236, height: 40 },
    strength,
  };
}

describe('MenuHoverPillEngine', () => {
  it('fades in cleanly from entryAlpha on first hover and settles at full opacity', () => {
    const engine = new MenuHoverPillEngine();
    const row0 = rowTarget('/dashboard', 0);

    const start = engine.step(100, row0, false);
    expect(start.visible).toBe(true);
    expect(start.animating).toBe(true);
    expect(start.rect).toEqual(row0.rect);
    expect(start.opacity).toBeCloseTo(MENU_PILL_CONSTANTS.entryAlpha, 4);

    const mid = engine.step(125, row0, false);
    expect(mid.visible).toBe(true);
    expect(mid.animating).toBe(true);
    expect(mid.opacity).toBeGreaterThan(MENU_PILL_CONSTANTS.entryAlpha);
    expect(mid.opacity).toBeLessThan(1);

    const settled = engine.step(160, row0, false);
    expect(settled.visible).toBe(true);
    expect(settled.animating).toBe(false);
    expect(settled.opacity).toBe(1);
    expect(settled.rect).toEqual(row0.rect);
  });

  it('glides continuously across adjacent rows with lead progress and supports mid-flight retargeting', () => {
    const engine = new MenuHoverPillEngine();
    const row0 = rowTarget('/dashboard', 0);
    const row1 = rowTarget('/admin/monitor', 44);
    const row2 = rowTarget('/admin/users', 88);

    engine.step(0, row0, false);
    engine.step(60, row0, false);

    // Adjacent glide starts past halfway (cubic ease-out at u=0.25 => k≈0.578).
    const moveStart = engine.step(60, row1, false);
    expect(moveStart.visible).toBe(true);
    expect(moveStart.animating).toBe(true);
    expect(moveStart.rect.y).toBeGreaterThan(22);
    expect(moveStart.rect.y).toBeLessThan(44);

    // Duplicate timestamp is idempotent.
    const sameTs = engine.step(60, row1, false);
    expect(sameTs.rect).toEqual(moveStart.rect);

    // Mid-flight at +20ms advances smoothly toward row1.
    const moveMid = engine.step(80, row1, false);
    expect(moveMid.animating).toBe(true);
    expect(moveMid.rect.y).toBeGreaterThan(moveStart.rect.y);
    expect(moveMid.rect.y).toBeLessThan(44);

    // Mid-flight retarget to row2 continues forward from live interpolated Y without jumping back.
    const retarget = engine.step(80, row2, false);
    expect(retarget.animating).toBe(true);
    expect(retarget.rect.y).toBeGreaterThan(moveMid.rect.y);
    expect(retarget.rect.y).toBeLessThan(88);

    const settled = engine.step(180, row2, false);
    expect(settled.animating).toBe(false);
    expect(settled.rect).toEqual(row2.rect);
    expect(settled.opacity).toBe(1);
  });

  it('uses scaled quartic ease-out for long jumps across sections', () => {
    const engine = new MenuHoverPillEngine();
    const topRow = rowTarget('/dashboard', 0);
    const farRow = rowTarget('/admin/settings', 320);

    engine.step(0, topRow, false);
    engine.step(60, topRow, false);

    const jumpStart = engine.step(100, farRow, false);
    expect(jumpStart.animating).toBe(true);
    expect(jumpStart.rect.y).toBeGreaterThan(160);
    expect(jumpStart.rect.y).toBeLessThan(320);

    // Still gliding past base 80ms because dist=320 scales duration toward 120ms.
    const nearEnd = engine.step(175, farRow, false);
    expect(nearEnd.animating).toBe(true);
    expect(nearEnd.rect.y).toBeGreaterThan(jumpStart.rect.y);
    expect(nearEnd.rect.y).toBeLessThan(320);

    const settled = engine.step(230, farRow, false);
    expect(settled.animating).toBe(false);
    expect(settled.rect).toEqual(farRow.rect);
  });

  it('blends strength smoothly for active items and tracks same-row layout adjustments', () => {
    const engine = new MenuHoverPillEngine();
    const row = rowTarget('/admin/users', 88, 1);

    engine.step(0, row, false);
    engine.step(60, row, false);

    // Same-row layout shift tracks immediately without lagging.
    const shifted = rowTarget('/admin/users', 100, 1);
    const tracked = engine.step(70, shifted, false);
    expect(tracked.animating).toBe(false);
    expect(tracked.rect.y).toBe(100);

    // Clicking the hovered item makes it active: opacity smoothly eases to activeItemStrength.
    const activeRow = rowTarget('/admin/users', 100, MENU_PILL_CONSTANTS.activeItemStrength);
    const dimStart = engine.step(80, activeRow, false);
    expect(dimStart.animating).toBe(true);
    expect(dimStart.opacity).toBeLessThan(1);
    expect(dimStart.opacity).toBeGreaterThan(MENU_PILL_CONSTANTS.activeItemStrength);

    const dimEnd = engine.step(170, activeRow, false);
    expect(dimEnd.animating).toBe(false);
    expect(dimEnd.opacity).toBeCloseTo(MENU_PILL_CONSTANTS.activeItemStrength, 4);
  });

  it('fades out cleanly on leave and glides on nearby reattach', () => {
    const engine = new MenuHoverPillEngine();
    const row0 = rowTarget('/dashboard', 0);
    const row1 = rowTarget('/admin/monitor', 44);
    const farRow = rowTarget('/admin/settings', 320);

    engine.step(0, row0, false);
    engine.step(60, row0, false);

    // Leave starts 45ms fade-out.
    const leaveStart = engine.step(100, { active: false }, false);
    expect(leaveStart.visible).toBe(true);
    expect(leaveStart.animating).toBe(true);

    // Nearby reattach within fade-out glides from row0 toward row1 instead of snapping.
    const reattach = engine.step(115, row1, false);
    expect(reattach.visible).toBe(true);
    expect(reattach.animating).toBe(true);
    expect(reattach.rect.y).toBeGreaterThan(0);
    expect(reattach.rect.y).toBeLessThan(44);

    // Settle on row1, then leave completely.
    engine.step(220, row1, false);
    engine.step(230, { active: false }, false);
    const gone = engine.step(290, { active: false }, false);
    expect(gone.visible).toBe(false);
    expect(gone.animating).toBe(false);
    expect(gone.opacity).toBe(0);

    // Re-entering far away starts directly at farRow with entry fade-in (no cross-menu swoop).
    const freshEntry = engine.step(300, farRow, false);
    expect(freshEntry.visible).toBe(true);
    expect(freshEntry.animating).toBe(true);
    expect(freshEntry.rect).toEqual(farRow.rect);
    expect(freshEntry.opacity).toBeCloseTo(MENU_PILL_CONSTANTS.entryAlpha, 4);
  });

  it('snaps immediately without animation when reduceMotion is enabled', () => {
    const engine = new MenuHoverPillEngine();
    const row0 = rowTarget('/dashboard', 0);
    const row1 = rowTarget('/admin/monitor', 44);

    const first = engine.step(0, row0, true);
    expect(first.visible).toBe(true);
    expect(first.animating).toBe(false);
    expect(first.rect).toEqual(row0.rect);
    expect(first.opacity).toBe(1);

    const second = engine.step(10, row1, true);
    expect(second.visible).toBe(true);
    expect(second.animating).toBe(false);
    expect(second.rect).toEqual(row1.rect);

    const hidden = engine.step(20, { active: false }, true);
    expect(hidden.visible).toBe(false);
    expect(hidden.animating).toBe(false);
  });
});
