// Your guild: who's in it, what's in its vault and what that buys. Or the ones you
// could join. It's looked up when you open it, not every tick.
import { el, num, dur } from './dom.js';
import { Deeds } from './deeds.js';

const FULL = 12; // members

export class Guild extends Deeds {
  // ask fetches how things stand. chat is whether there's one to type in, and
  // rests whether guilds here have to rest between raids.
  constructor(root, act, ask, chat, rests) {
    const inside = el('div'), box = el('details', {}, el('summary', {}, 'Guild'), inside);
    super(inside, act);
    root.append(box);
    Object.assign(this, { outer: root, box, ask, chat, rests });
    box.ontoggle = () => { if (box.open) this.load(); };
  }

  draw(hero) {
    this.now = [hero];
    this.outer.hidden = !hero;
    if (!hero) { this.box.open = false; this.at = this.drawn = this.sure = null; this.said.textContent = ''; return; }
    // They came or went, in chat maybe. And the others in it spend the same vault.
    if (this.box.open && (this.of !== hero.guild || Date.now() - this.asked > 9000)) this.load();
    if (!this.at || this.waiting) return;
    const what = JSON.stringify([this.at, this.sure]);
    if (what === this.drawn) return;
    this.drawn = what;
    this.fill(this.at.guild ? this.mine(this.at.guild) : this.others(this.at.guilds));
  }

  async load() {
    if (this.loading) return;
    this.loading = true;
    this.asked = Date.now();
    try {
      this.of = this.now?.[0]?.guild;
      this.at = await this.ask();
      this.draw(...this.now);
    } catch (e) {
      console.warn(e);
      if (!this.at) this.said.textContent = "Couldn't look up the guilds. Close this and open it again.";
    }
    this.loading = false;
  }

  async go(what, which) {
    await super.go(what, which);
    await this.load();
  }

  mine(g) {
    const amount = el('input', { type: 'number', id: 'guild-gold', min: 1, step: 1, required: true, inputmode: 'numeric' });
    const deposit = el('form', { class: 'pick' }, el('label', { for: amount.id }, 'Gold'), amount, el('button', { 'data-do': 'deposit' }, 'Put in'));
    deposit.onsubmit = (e) => {
      e.preventDefault();
      const n = amount.value;
      amount.value = ''; // so pressing it again doesn't pay again
      this.go('guild', `deposit ${n}`);
    };
    const buy = (text, which, price) => this.button(`${text}, ${num(price)}g`, 'guild', which, { disabled: price > g.vault });
    const rest = this.rests() ? g.raided + 7200 - Date.now() / 1000 : 0;
    return [
      el('h3', {}, g.name),
      el('p', { class: 'sub' }, g.members.join(', ')),
      el('p', { class: 'meter' }, el('span', {}, 'Vault'), el('span', {}, `${num(g.vault)}g`)),
      deposit,
      el('h3', {}, 'Spend the vault'),
      el('ul', { class: 'items' }, g.perks.map((p) => el('li', { class: 'act' },
        el('span', {}, `${p.name[0].toUpperCase()}${p.name.slice(1)} ${p.level}/${p.max}`, el('small', {}, p.desc)),
        p.price ? buy('Raise', `perk ${p.name} ${p.level}`, p.price) : el('span', { class: 'sub' }, 'Mastered')))),
      !g.raid && rest > 0 && el('p', { class: 'sub' }, `Your guild can call another raid in ${dur(rest)}.`),
      g.raid ? el('p', { class: 'sub' }, `Fighting ${g.raid}, ${g.raid_pct}% left.`)
        : rest <= 0 && el('div', { class: 'row' }, buy('Call a guild raid', 'raid', g.raid_price)),
      this.sure ? this.leaving(g) : this.leave(),
    ].filter(Boolean);
  }

  leave() {
    const b = el('button', { type: 'button', 'data-do': 'leave' }, 'Leave the guild');
    b.onclick = () => this.think(true);
    return el('div', { class: 'row sure' }, b);
  }

  leaving(g) {
    const no = el('button', { type: 'button' }, 'Not now'), yes = el('button', { type: 'button' }, 'Yes, leave');
    no.onclick = () => this.think(false);
    yes.onclick = () => { this.sure = false; this.go('guild', 'leave'); };
    const text = g.members.length > 1 ? `Leave ${g.name}?` : `Leave ${g.name}? You're the last one, so that's the end of it.`;
    return el('div', { class: 'row sure', role: 'group', 'aria-label': text }, el('span', {}, text), no, yes);
  }

  think(sure) {
    this.sure = sure;
    this.draw(...this.now);
    this.body.querySelector('.sure button')?.focus();
  }

  others(guilds) {
    const found = this.chat() && el('p', { class: 'sub' }, 'To found your own, type ', el('code', {}, '!rpg guild create <name>'), ' in chat. It costs 500g.');
    const why = el('p', { class: 'sub' }, 'Guildmates who play at the same time level up faster.');
    if (!guilds.length) return [why, el('p', {}, 'There are no guilds yet.'), found].filter(Boolean);
    return [why, el('ul', { class: 'items' }, guilds.map((g) => el('li', { class: 'act' },
      el('span', {}, g.name, el('small', {}, `Level ${num(g.level)}, ${g.members} of ${FULL}`)),
      this.button(g.members < FULL ? 'Join' : 'Full', 'guild', `join ${g.name}`, { disabled: g.members >= FULL, 'aria-label': `Join ${g.name}` })))), found].filter(Boolean);
  }
}
