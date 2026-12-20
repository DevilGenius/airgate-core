import { getToken } from './client';

const BASE_URL = import.meta.env.VITE_API_BASE_URL || '';
const ADMIN_EVENTS_PATH = '/api/v1/admin/events';

let adminServerClockOffsetMs = 0;

function syncAdminServerClock(timestamp: string | undefined) {
  const serverNow = Date.parse(timestamp ?? '');
  if (Number.isFinite(serverNow)) {
    adminServerClockOffsetMs = serverNow - Date.now();
  }
}

// 管理状态中的截止时间由服务端生成，统一用校准后的服务端时间计算剩余时长，
// 避免浏览器与服务端时钟不一致导致倒计时虚高或提前消失。
export function getAdminServerNowMs() {
  return Date.now() + adminServerClockOffsetMs;
}

export interface AdminServerEvent {
  type: string;
  ts?: string;
  seq?: number;
  account_id?: number;
  current_concurrency?: number;
  reason?: string;
  max_concurrency?: number;
  model_downgrade_threshold?: number;
  cognition?: { degraded: boolean | null };
  state?: string;
  state_until?: string;
  error_msg?: string;
  family_cooldown_action?: 'upsert' | 'clear';
  family?: string;
  family_until?: string;
  family_reason?: string;
  /** 本次家族冷却窗口的总时长（毫秒），用于 tooltip 展示"总退避时间"。 */
  family_duration_ms?: number;
  expected_seq?: number;
  received_seq?: number;
  [key: string]: unknown;
}

type AdminEventListener = (event: AdminServerEvent) => void;

function adminEventsUrl() {
  return new URL(`${BASE_URL}${ADMIN_EVENTS_PATH}`, window.location.origin).toString();
}

function isAbortError(err: unknown) {
  return typeof err === 'object'
    && err !== null
    && 'name' in err
    && (err as { name?: unknown }).name === 'AbortError';
}

function sleep(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(signal.reason);
      return;
    }
    const timeoutId = window.setTimeout(resolve, ms);
    signal.addEventListener('abort', () => {
      window.clearTimeout(timeoutId);
      reject(signal.reason);
    }, { once: true });
  });
}

class AdminEventStream {
  private listeners = new Set<AdminEventListener>();
  private controller: AbortController | null = null;
  private generation = 0;
  private hasSequenceBaseline = false;
  private lastSequence = 0;
  private running = false;

  subscribe(listener: AdminEventListener) {
    this.listeners.add(listener);
    this.start();

    return () => {
      this.listeners.delete(listener);
      if (this.listeners.size === 0) {
        this.stop();
      }
    };
  }

  private start() {
    if (this.running || typeof window === 'undefined') return;
    this.running = true;
    this.generation += 1;
    void this.run(this.generation);
  }

  private stop() {
    this.running = false;
    this.generation += 1;
    this.controller?.abort();
    this.controller = null;
    this.hasSequenceBaseline = false;
    this.lastSequence = 0;
  }

  private async run(generation: number) {
    let retryDelayMs = 1000;
    let connectedOnce = false;

    while (this.running && this.generation === generation && this.listeners.size > 0) {
      const controller = new AbortController();
      this.controller = controller;

      try {
        const token = getToken();
        const headers: Record<string, string> = {};
        if (token) headers.Authorization = `Bearer ${token}`;

        const res = await fetch(adminEventsUrl(), {
          method: 'GET',
          headers,
          signal: controller.signal,
        });
        if (!res.ok || !res.body) {
          throw new Error(`admin events HTTP ${res.status}`);
        }

        if (connectedOnce) {
          this.emit({ type: 'admin_events.reconnected', ts: new Date().toISOString() });
        }
        connectedOnce = true;
        retryDelayMs = 1000;
        this.hasSequenceBaseline = false;
        this.lastSequence = 0;
        await this.readStream(res.body, controller.signal);
      } catch (err) {
        if (!this.running || this.generation !== generation || controller.signal.aborted || isAbortError(err)) {
          break;
        }
      } finally {
        if (this.controller === controller) {
          this.controller = null;
        }
      }

      if (!this.running || this.generation !== generation || this.listeners.size === 0) {
        break;
      }
      try {
        await sleep(retryDelayMs, controller.signal);
      } catch {
        break;
      }
      // oxlint-disable-next-line no-useless-assignment -- The next failed fetch uses this backoff; only a successful connection resets it.
      retryDelayMs = Math.min(Math.round(retryDelayMs * 1.7), 15000);
    }

    if (this.generation === generation) {
      this.running = false;
    }
  }

  private async readStream(body: ReadableStream<Uint8Array>, signal: AbortSignal) {
    const reader = body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';

    try {
      while (!signal.aborted) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split('\n');
        buffer = lines.pop() ?? '';

        for (const line of lines) {
          this.handleLine(line);
        }
      }
    } finally {
      reader.releaseLock();
    }
  }

  private handleLine(line: string) {
    const trimmed = line.trim();
    if (!trimmed.startsWith('data:')) return;

    const raw = trimmed.slice(5).trimStart();
    if (!raw) return;

    let event: AdminServerEvent;
    try {
      event = JSON.parse(raw) as AdminServerEvent;
    } catch {
      return;
    }
    if (!event.type) return;

    const sequence = Number(event.seq);
    if (event.type === 'connected') {
      syncAdminServerClock(event.ts);
      this.hasSequenceBaseline = Number.isSafeInteger(sequence) && sequence >= 0;
      this.lastSequence = this.hasSequenceBaseline ? sequence : 0;
      this.emit(event);
      return;
    }
    if (Number.isSafeInteger(sequence) && sequence > 0) {
      const expectedSequence = this.lastSequence + 1;
      if (this.hasSequenceBaseline && sequence !== expectedSequence) {
        this.emit({
          type: 'admin_events.gap',
          ts: new Date().toISOString(),
          expected_seq: expectedSequence,
          received_seq: sequence,
        });
      }
      this.hasSequenceBaseline = true;
      this.lastSequence = sequence;
    }

    this.emit(event);
  }

  private emit(event: AdminServerEvent) {
    for (const listener of this.listeners) {
      listener(event);
    }
  }
}

const adminEventStream = new AdminEventStream();

export function subscribeAdminEvents(listener: AdminEventListener) {
  return adminEventStream.subscribe(listener);
}
