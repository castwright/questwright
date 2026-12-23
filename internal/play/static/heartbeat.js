// The tab heartbeat: what keeps a hero online while this page is open.
import { post } from './api.js';

const newTab = () => crypto.getRandomValues(new Uint32Array(3)).join('-');

export class Heartbeat {
  // playerState returns {playing, muted} or null; onChange gets each answer.
  constructor(csrf, playerState, onChange) {
    this.csrf = csrf;
    this.playerState = playerState;
    this.onChange = onChange;
    this.tab = newTab();
    this.last = 0;
    this.running = false;
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden) this.soon();
    });
  }

  // soon beats as early as one can count: they have to be 20s apart.
  soon() {
    if (!this.running) return;
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.beat(), Math.max(0, this.last + 21000 - Date.now()));
  }

  start() {
    if (this.running) return;
    this.running = true;
    this.beat();
  }

  // takeOver makes this the tab that counts again after a newer one took over.
  takeOver() {
    this.tab = newTab();
    this.start();
  }

  async beat() {
    clearTimeout(this.timer);
    this.last = Date.now();
    let next = 60;
    try {
      const player = this.playerState();
      const r = await post('api/heartbeat', this.csrf, { tab: this.tab, visible: !document.hidden, ...(player && { player }) });
      next = r.next || next;
      if (r.superseded) this.running = false;
      this.onChange(r);
    } catch (e) {
      if (e.status === 401 || e.status === 403) this.running = false;
      this.onChange({ present: false, reason: this.running ? 'unreachable' : 'signed_out' });
    }
    clearTimeout(this.timer);
    if (this.running) this.timer = setTimeout(() => this.beat(), next * 1000);
  }
}
