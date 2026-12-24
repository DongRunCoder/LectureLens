import type { GlobalShortcut } from 'electron';

const bindings = [
  ['CommandOrControl+Shift+L', 'overlay:toggle'],
  ['CommandOrControl+Shift+U', 'overlay:unlock'],
  ['Alt+1', 'bookmark:confused'],
  ['Alt+2', 'bookmark:important'],
  ['Alt+3', 'bookmark:ddl'],
  ['Alt+M', 'live:catchup'],
  ['Alt+S', 'snapshot:capture'],
] as const;

export class RecordingShortcuts {
  private generation = 0;
  private active = false;
  private registered = new Set<string>();
  private conflicts: string[] = [];

  constructor(
    private readonly shortcuts: Pick<GlobalShortcut, 'register' | 'unregister'>,
    private readonly dispatch: (action: string) => void,
  ) {}

  status() {
    return { active: this.active, conflicts: [...this.conflicts], registered: [...this.registered] };
  }

  setActive(active: boolean): void {
    if (active === this.active) return;
    this.active = active;
    const generation = ++this.generation;
    if (!active) {
      for (const key of this.registered) {
        try { this.shortcuts.unregister(key); }
        catch { console.warn('无法释放全局快捷键', key); }
      }
      this.registered.clear();
      return;
    }
    this.conflicts = [];
    for (const [key, action] of bindings) {
      try {
        if (this.shortcuts.register(key, () => {
          if (this.generation === generation && this.active) this.dispatch(action);
        })) {
          this.registered.add(key);
          continue;
        }
      } catch { /* An invalid or unavailable accelerator must not interrupt capture. */ }
      this.conflicts.push(key);
    }
  }
}

export type CapturePhase = 'starting' | 'capturing' | 'paused' | 'saving';

// The workspace lock outlives capture while unsaved chunks are being drained.
// Legacy clients provide a checkpoint each second but no separate phase.
export class CaptureGate {
  private active = false;
  private lectureId?: string;
  private phase?: CapturePhase;
  private generation = 0;
  private timer?: NodeJS.Timeout;

  constructor(
    private readonly verify: (lectureId: string) => Promise<boolean>,
    private readonly changed: (active: boolean) => void,
  ) {}

  private update(active: boolean) {
    if (active === this.active) return;
    this.active = active;
    this.changed(active);
  }

  intent(lectureId?: string, phase?: CapturePhase) {
    if (lectureId === this.lectureId && phase === this.phase) return;
    this.generation++;
    clearTimeout(this.timer);
    if (lectureId !== this.lectureId) this.update(false);
    this.lectureId = lectureId;
    this.phase = phase;
    this.update(!!lectureId && phase === 'capturing');
  }

  async checkpoint(lectureId: string) {
    if (!lectureId || lectureId !== this.lectureId || this.phase !== undefined) return;
    const generation = ++this.generation;
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      if (generation !== this.generation) return;
      this.generation++;
      this.update(false);
    }, 4000);
    if (this.active) return;
    const confirmed = await this.verify(lectureId).catch(() => false);
    if (generation === this.generation) this.update(confirmed);
  }
}
