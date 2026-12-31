export interface PillRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export type MenuPillTarget =
  | { active: false }
  | {
      active: true;
      key: string;
      rect: PillRect;
      strength?: number;
    };

export interface MenuPillFrame {
  visible: boolean;
  animating: boolean;
  rect: PillRect;
  opacity: number;
}

/**
 * Motion constants aligned with ArcMD's top-right More menu sliding capsule
 * (internal/editor/menupill.go):
 * - 80ms–120ms cubic/quartic ease-out glide with a 25% lead so the capsule
 *   snaps under the newly hovered row on frame 0 and keeps up with sweeps.
 * - 55ms fade-in from 0.78 opacity on fresh entry; 45ms fade-out on leave.
 */
export const MENU_PILL_CONSTANTS = {
  durationMs: 80,
  maxDurationMs: 120,
  widthMorphDurationMs: 100,
  fadeInMs: 55,
  fadeOutMs: 45,
  lead: 0.25,
  longDist: 64,
  widthMorphThreshold: 80,
  reattachDist: 96,
  entryAlpha: 0.78,
  activeItemStrength: 0.42,
} as const;

const EMPTY_RECT: PillRect = { x: 0, y: 0, width: 0, height: 0 };
const ALPHA_EPSILON = 0.005;
const REATTACH_ALPHA_THRESHOLD = 0.05;

function lerpRect(a: PillRect, b: PillRect, k: number): PillRect {
  return {
    x: a.x + (b.x - a.x) * k,
    y: a.y + (b.y - a.y) * k,
    width: a.width + (b.width - a.width) * k,
    height: a.height + (b.height - a.height) * k,
  };
}

function rectsEqual(a: PillRect, b: PillRect): boolean {
  return a.x === b.x && a.y === b.y && a.width === b.width && a.height === b.height;
}

function isValidRect(rect: PillRect): boolean {
  return rect.width > 0 && rect.height > 0;
}

function clampStrength(value: number | undefined): number {
  if (value === undefined || Number.isNaN(value)) return 1;
  if (value <= 0) return 0;
  if (value >= 1) return 1;
  return value;
}

export class MenuHoverPillEngine {
  private hasTarget = false;
  private targetKey = '';
  private targetRect: PillRect = { ...EMPTY_RECT };
  private targetStrength = 1;

  private moving = false;
  private quartic = false;
  private startMs = 0;
  private durationMs = 0;
  private fromRect: PillRect = { ...EMPTY_RECT };
  private fromAlpha = 0;
  private toAlpha = 0;

  private curRect: PillRect = { ...EMPTY_RECT };
  private curAlpha = 0;
  private lastNowMs = Number.NEGATIVE_INFINITY;

  reset(): void {
    this.hasTarget = false;
    this.targetKey = '';
    this.targetRect = { ...EMPTY_RECT };
    this.targetStrength = 1;
    this.moving = false;
    this.quartic = false;
    this.startMs = 0;
    this.durationMs = 0;
    this.fromRect = { ...EMPTY_RECT };
    this.fromAlpha = 0;
    this.toAlpha = 0;
    this.curRect = { ...EMPTY_RECT };
    this.curAlpha = 0;
    this.lastNowMs = Number.NEGATIVE_INFINITY;
  }

  step(rawNowMs: number, target: MenuPillTarget, reduceMotion: boolean): MenuPillFrame {
    const nowMs = rawNowMs < this.lastNowMs ? this.lastNowMs : rawNowMs;
    this.lastNowMs = nowMs;
    const activeTarget = target.active && isValidRect(target.rect) ? target : null;
    const strength = activeTarget ? clampStrength(activeTarget.strength) : 0;

    if (reduceMotion) {
      this.moving = false;
      if (activeTarget) {
        this.hasTarget = true;
        this.targetKey = activeTarget.key;
        this.targetRect = { ...activeTarget.rect };
        this.targetStrength = strength;
        this.curRect = { ...activeTarget.rect };
        this.curAlpha = strength;
        this.toAlpha = strength;
        return {
          visible: strength > ALPHA_EPSILON,
          animating: false,
          rect: { ...this.curRect },
          opacity: this.curAlpha,
        };
      }
      this.hasTarget = false;
      this.targetKey = '';
      this.curAlpha = 0;
      this.toAlpha = 0;
      return {
        visible: false,
        animating: false,
        rect: { ...EMPTY_RECT },
        opacity: 0,
      };
    }

    this.advance(nowMs);

    if (!activeTarget) {
      if (this.hasTarget) {
        this.hasTarget = false;
        this.targetKey = '';
        if (this.curAlpha > ALPHA_EPSILON) {
          this.moving = true;
          this.quartic = false;
          this.startMs = nowMs;
          this.durationMs = MENU_PILL_CONSTANTS.fadeOutMs;
          this.fromRect = { ...this.curRect };
          this.targetRect = { ...this.curRect };
          this.fromAlpha = this.curAlpha;
          this.toAlpha = 0;
        } else {
          this.curAlpha = 0;
          this.toAlpha = 0;
          this.moving = false;
        }
      }
    } else if (!this.hasTarget) {
      this.hasTarget = true;
      this.targetKey = activeTarget.key;
      this.targetRect = { ...activeTarget.rect };
      this.targetStrength = strength;
      this.toAlpha = strength;

      const reattachDist = Math.hypot(
        activeTarget.rect.x - this.curRect.x,
        activeTarget.rect.y - this.curRect.y,
      );
      if (this.curAlpha <= REATTACH_ALPHA_THRESHOLD || reattachDist > MENU_PILL_CONSTANTS.reattachDist) {
        const entryAlpha = strength * MENU_PILL_CONSTANTS.entryAlpha;
        this.fromRect = { ...activeTarget.rect };
        this.curRect = { ...activeTarget.rect };
        this.fromAlpha = entryAlpha;
        this.curAlpha = entryAlpha;
        this.startMs = nowMs;
        this.durationMs = MENU_PILL_CONSTANTS.fadeInMs;
        this.quartic = false;
        this.moving = true;
      } else {
        this.beginMove(nowMs, activeTarget.rect, strength);
      }
    } else if (activeTarget.key === this.targetKey) {
      // Track layout adjustments immediately while staying on the same row.
      if (!rectsEqual(activeTarget.rect, this.targetRect)) {
        const dx = activeTarget.rect.x - this.targetRect.x;
        const dy = activeTarget.rect.y - this.targetRect.y;
        this.targetRect = { ...activeTarget.rect };
        if (this.moving) {
          this.fromRect = {
            ...this.fromRect,
            x: this.fromRect.x + dx,
            y: this.fromRect.y + dy,
          };
          this.curRect = {
            ...this.curRect,
            x: this.curRect.x + dx,
            y: this.curRect.y + dy,
          };
        } else {
          this.curRect = { ...activeTarget.rect };
        }
      }
      if (strength !== this.targetStrength) {
        this.targetStrength = strength;
        this.fromRect = { ...this.curRect };
        this.fromAlpha = this.curAlpha;
        this.toAlpha = strength;
        this.durationMs = MENU_PILL_CONSTANTS.durationMs;
        this.startMs = nowMs - this.durationMs * MENU_PILL_CONSTANTS.lead;
        this.quartic = false;
        this.moving = true;
      }
    } else {
      this.targetKey = activeTarget.key;
      this.targetRect = { ...activeTarget.rect };
      this.targetStrength = strength;
      this.toAlpha = strength;
      this.beginMove(nowMs, activeTarget.rect, strength);
    }

    // Apply lead progress immediately on the frame a glide starts.
    this.advance(nowMs);

    if (this.curAlpha <= ALPHA_EPSILON || !isValidRect(this.curRect)) {
      return {
        visible: false,
        animating: this.moving,
        rect: { ...EMPTY_RECT },
        opacity: 0,
      };
    }

    return {
      visible: true,
      animating: this.moving,
      rect: { ...this.curRect },
      opacity: this.curAlpha,
    };
  }

  private advance(nowMs: number): void {
    if (!this.moving) return;
    const elapsed = nowMs - this.startMs;
    if (this.durationMs <= 0 || elapsed >= this.durationMs) {
      this.curRect = { ...this.targetRect };
      this.curAlpha = this.toAlpha;
      this.moving = false;
      return;
    }
    if (elapsed <= 0) return;

    const u = elapsed / this.durationMs;
    const inv = 1 - u;
    const k = this.quartic
      ? 1 - inv * inv * inv * inv
      : 1 - inv * inv * inv;

    this.curRect = lerpRect(this.fromRect, this.targetRect, k);
    this.curAlpha = this.fromAlpha + (this.toAlpha - this.fromAlpha) * k;
  }

  private beginMove(nowMs: number, nextRect: PillRect, nextStrength: number): void {
    const dx = nextRect.x - this.curRect.x;
    const dy = nextRect.y - this.curRect.y;
    const dw = Math.abs(nextRect.width - this.curRect.width);
    const dist = Math.hypot(dx, dy);

    this.fromRect = { ...this.curRect };
    this.fromAlpha = this.curAlpha;
    this.toAlpha = nextStrength;

    let dur: number = MENU_PILL_CONSTANTS.durationMs;
    if (dist > MENU_PILL_CONSTANTS.longDist) {
      const extra = Math.min(1, (dist - MENU_PILL_CONSTANTS.longDist) / 360);
      dur += extra * (MENU_PILL_CONSTANTS.maxDurationMs - MENU_PILL_CONSTANTS.durationMs);
      this.quartic = true;
    } else if (dw > MENU_PILL_CONSTANTS.widthMorphThreshold) {
      dur = MENU_PILL_CONSTANTS.widthMorphDurationMs;
      this.quartic = true;
    } else {
      this.quartic = false;
    }

    this.durationMs = dur;
    this.startMs = nowMs - dur * MENU_PILL_CONSTANTS.lead;
    this.moving = true;
  }
}
