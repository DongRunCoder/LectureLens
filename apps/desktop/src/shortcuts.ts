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

export class CapturePower {
  private id?: number;
  private sleeping = false;
  constructor(private readonly blocker: Pick<Electron.PowerSaveBlocker, 'start' | 'stop'>) {}

  active(on: boolean) {
    if (on && !this.sleeping && this.id === undefined) {
      this.id = this.blocker.start('prevent-app-suspension');
    } else if (!on && this.id !== undefined) {
      const id = this.id;
      this.id = undefined;
      this.blocker.stop(id);
    }
  }

  suspend() {
    const capturing = this.id !== undefined;
    this.sleeping = true;
    this.active(false);
    return capturing;
  }

  wake() { this.sleeping = false; }
}

const defaults: Record<string, string> = Object.fromEntries(bindings.map(([key, action]) => [action, key]));

export function shortcutBindings(value: unknown) {
  if (!value || Array.isArray(value) || typeof value !== 'object') throw new Error('快捷键设置无效。');
  const keys = { ...defaults };
  for (const [action, key] of Object.entries(value)) {
    if (!Object.hasOwn(defaults, action) || typeof key !== 'string' || (key &&
        !/^(?:(?:CommandOrControl|Command|Control|Alt|Shift|Super)\+){1,4}(?:[0-9A-Z]|F[1-9]|F1[0-9]|F2[0-4]|Space|Enter|Tab)$/.test(key))) {
      throw new Error('快捷键格式无效。');
    }
    keys[action] = key;
  }
  const seen = new Set<string>();
  for (const key of Object.values(keys).filter(Boolean)) {
    const parts = key.replace('CommandOrControl', process.platform === 'darwin' ? 'Command' : 'Control').split('+');
    const canonical = parts.sort().join('+');
    if (seen.has(canonical) || new Set(parts).size !== parts.length) throw new Error('快捷键重复。');
    seen.add(canonical);
  }
  return keys;
}

export class RecordingShortcuts {
  private keys = defaults;

  configure(value: unknown) {
    const keys = shortcutBindings(value);
    const active = this.active;
    this.setActive(false);
    this.keys = keys;
    this.conflicts = [];
    this.setActive(active);
  }

  private generation = 0;
  private active = false;
  private registered = new Set<string>();
  private conflicts: string[] = [];

  constructor(
    private readonly shortcuts: Pick<GlobalShortcut, 'register' | 'unregister'>,
    private readonly dispatch: (action: string) => void,
  ) {}

  status() {
    return { bindings: { ...this.keys }, active: this.active, conflicts: [...this.conflicts], registered: [...this.registered] };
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
    for (const [action, key] of Object.entries(this.keys)) {
      if (!key) continue;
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
