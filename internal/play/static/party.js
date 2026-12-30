// Hunting parties: the one you're in, or the ones you could join. Like the guild, it's
// looked up when it's open and something about it changed.
import { el, num, dur, bar } from './dom.js';
import { Deeds } from './deeds.js';

export class Party extends Deeds {
  // ask fetches how things stand.
  constructor(root, act, ask) {
    const inside = el('div'), head = el('summary', {}, 'Hunting party'), box = el('details', {}, head, inside);
    super(inside, act);
    root.append(box);
    Object.assign(this, { outer: root, box, head, ask, at: null });
    box.ontoggle = () => { if (box.open) this.load(); };
  }

  // draw is called every tick. hero.party is the short of it.
  draw(hero) {
    this.now = [hero];
    this.outer.hidden = !hero;
    if (!hero) { this.box.open = false; this.at = this.drawn = null; this.said.textContent = ''; return; }
    const p = hero.party, title = !p ? 'Hunting party' : p.by ? `Hunting party: ${p.by} asks you along` : p.target ? `Hunting party: ${num(p.progress || 0)} of ${num(p.target)}` : `Hunting party: ${p.members} of 4`;
    if (this.head.textContent !== title) this.head.textContent = title;
    const note = JSON.stringify(p);
    if (this.box.open && (note !== this.note || Date.now() - this.asked > 9000)) this.load(); // others come and go too
    this.note = note;
    if (!this.at || this.waiting) return;
    const what = JSON.stringify([this.at, hero.key]);
    if (what === this.drawn) return;
    this.drawn = what;
    this.fill(this.at.party ? this.mine(this.at.party, hero) : this.others(this.at.parties));
  }

  async load() {
    if (this.loading) return;
    this.loading = true;
    this.asked = Date.now();
    try {
      this.at = await this.ask();
      this.draw(...this.now);
    } catch (e) {
      console.warn(e);
      if (!this.at) this.said.textContent = "Couldn't look up the parties. Close this and open it again.";
    }
    this.loading = false;
  }

  async go(what, which) {
    await super.go(what, which);
    await this.load();
  }

  // who is the people in a party, and what each of them is up to.
  who(p) {
    return el('ul', { class: 'items' }, p.members.map((o, i) => el('li', {}, el('span', {}, o.name),
      el('span', { class: 'sub' }, [i === 0 && 'Leads', !o.online && 'Offline', !p.target && o.rest && `Resting, ${dur(o.rest)}`].filter(Boolean).join(', ')))));
  }

  mine(p, hero) {
    const leave = this.button('Leave the party', 'party', 'leave');
    if (p.target) {
      return [this.who(p), el('p', { class: 'meter' }, el('span', {}, 'Monsters felled'), el('span', {}, `${num(p.progress || 0)} of ${num(p.target)}`)),
        bar('hunt', p.progress || 0, p.target), el('p', { class: 'sub' }, `${dur(p.left || 0)} left. Your heroes fight on their own, and every kill counts for all of you.`),
        el('div', { class: 'row' }, leave)];
    }
    const lead = p.members[0].key === hero.key, ready = p.members.filter((o) => o.online), tired = ready.some((o) => o.rest);
    const why = ready.length < 2 ? "It takes at least two of you. Visit someone who's here to ask them along." : tired ? 'Someone needs to rest first.' : lead ? '' : `${p.members[0].name} says when you set off.`;
    return [this.who(p), why && el('p', { class: 'sub' }, why), el('div', { class: 'row' }, lead && this.button('Set off', 'party', 'go', { disabled: !!why }), leave)].filter(Boolean);
  }

  others(parties) {
    return [
      el('p', { class: 'sub' }, 'Two to four heroes, half an hour, and so many monsters between you. Win, and everyone gets gold and a push toward their next level.'),
      parties.length ? el('ul', { class: 'items' }, parties.map((p) => el('li', { class: 'act' },
        el('span', {}, p.members.map((o) => o.name).join(', '), p.asked && el('small', {}, 'Asked you along')),
        p.asked && this.button('No thanks', 'party', 'decline'),
        this.button('Join', 'party', `join ${p.members[0].key}`, { 'aria-label': `Join ${p.members[0].name}'s party` })))) : el('p', {}, "Nobody's getting one together right now."),
      el('div', { class: 'row' }, this.button('Start a party', 'party', 'open')),
    ];
  }
}
