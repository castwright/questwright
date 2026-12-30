// A panel of things your hero can do, as buttons. The server does them and says how
// it went; this keeps presses from piling up, and your place while it redraws.
import { el } from './dom.js';

export class Deeds {
  // act does something and resolves to what came of it, in words.
  constructor(root, act) {
    this.root = root;
    this.act = act;
    this.said = el('p', { class: 'sub', role: 'status' });
    this.body = el('div');
    root.append(this.body, this.said);
  }

  button(text, what, which = '', attrs = {}) {
    const b = el('button', { type: 'button', 'data-do': `${what} ${which}`, ...attrs }, text);
    b.onclick = () => this.go(what, which);
    return b;
  }

  // fill swaps in new contents, keeping what you'd picked and where you were.
  fill(kids) {
    const focus = this.body.contains(document.activeElement) ? document.activeElement : null, at = focus?.dataset.do;
    const picked = new Map([...this.body.querySelectorAll('select')].filter((s) => !s.selectedOptions[0]?.defaultSelected).map((s) => [s.id, s.value]));
    const typed = new Map([...this.body.querySelectorAll('input')].map((i) => [i.id, i.value]));
    this.body.replaceChildren(...kids);
    for (const s of this.body.querySelectorAll('select')) {
      const was = picked.get(s.id);
      if ([...s.options].some((o) => o.value === was)) { s.value = was; s.onchange?.(); }
    }
    for (const i of this.body.querySelectorAll('input')) i.value = typed.get(i.id) || '';
    if (!focus) return;
    const same = focus.id ? document.getElementById(focus.id) : this.body.querySelector(`[data-do="${CSS.escape(at)}"]:not(:disabled)`);
    (same || this.body.querySelector('select, button:not(:disabled)'))?.focus();
  }

  async go(what, which) {
    if (this.waiting) return;
    this.waiting = true;
    const held = [...this.body.querySelectorAll('button:not(:disabled), select, input')], focus = document.activeElement?.dataset?.do;
    for (const b of held) b.disabled = true;
    try {
      this.said.textContent = await this.act(what, which);
    } catch (e) {
      console.warn(e);
      this.said.textContent = "That didn't work. Try again in a moment.";
    }
    for (const b of held) b.disabled = false;
    this.waiting = false;
    if (focus && (!document.activeElement || document.activeElement === document.body)) this.body.querySelector(`[data-do="${CSS.escape(focus)}"]`)?.focus();
    this.draw(...this.now);
  }
}
