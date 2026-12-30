// What's yours to decide about your hero, wherever they are: who they are, what they
// wear and what stays in the stash, and starting over.
import { el } from './dom.js';
import { Deeds } from './deeds.js';
import { item } from './panels.js';

const STASH = 12; // as many as fit

export class Own extends Deeds {
  // lists is what there is to choose from: help, from the server. look opens
  // somebody else's sheet.
  constructor(root, act, lists, look) {
    super(root, act);
    this.asking = lists;
    this.look = look;
  }

  // draw rebuilds this only when something in it changed: it's called every tick, and
  // you may be in the middle of choosing.
  draw(hero, online) {
    this.now = [hero, online];
    this.root.hidden = !hero;
    if (!hero) { this.sure = this.drawn = null; this.said.textContent = ''; return; }
    if (!this.lists) this.load();
    if (this.waiting) return;
    const offers = hero.offers.filter((o) => ['stash', 'equip', 'rebirth'].includes(o.do));
    const others = online.filter((o) => o.key !== hero.key).map(({ key, name }) => ({ key, name })).sort((a, b) => a.name.localeCompare(b.name));
    const what = JSON.stringify([others, hero.class, hero.race, hero.align, hero.items, hero.stash, offers, !!this.lists, this.sure]);
    if (what === this.drawn) return;
    this.drawn = what;
    this.fill([...this.gear(hero, offers), ...(this.lists ? this.choices(hero) : []), ...this.company(others), ...this.again(offers)]);
  }

  async load() {
    if (this.loading) return;
    this.loading = true;
    try {
      this.lists = await this.asking();
      this.draw(...this.now);
    } catch (e) {
      console.warn(e); // the next tick asks again
    }
    this.loading = false;
  }

  gear(hero, offers) {
    const bank = new Map(offers.filter((o) => o.do === 'stash').map((o) => [o.what, o])), wear = offers.filter((o) => o.do === 'equip');
    const full = [...bank.values()].some((o) => o.no);
    return [
      el('h3', {}, 'Equipped'),
      hero.items?.length ? el('ul', { class: 'items' }, hero.items.map((i) => {
        const o = bank.get(i.slot);
        return item(i, o && this.button('Stash', 'stash', i.slot, { disabled: !!o.no, 'aria-label': `Put your ${i.slot} in the stash` }));
      })) : el('p', { class: 'sub' }, 'Nothing yet. Monsters drop gear.'),
      el('h3', {}, `Stash, ${hero.stash.length} of ${STASH}`),
      hero.stash.length ? el('ul', { class: 'items' }, hero.stash.map((i, n) =>
        item(i, wear[n] && this.stashed(`${i.name || `${i.rarity} ${i.slot}`}, level ${i.level}`, wear[n].what))))
        : el('p', { class: 'sub' }, 'Empty. A better find replaces what you wear, so stash anything you want to keep.'),
      full && el('p', { class: 'sub' }, 'Your stash is full.'),
    ].filter(Boolean);
  }

  // stashed is the buttons for something in the stash. Throwing it away is for good.
  stashed(name, what) {
    if (this.sure === what) return this.confirm('Throw it away?', 'toss', what);
    const toss = el('button', { type: 'button', 'data-do': `toss ${what}`, 'aria-label': `Throw away the ${name}` }, 'Toss');
    toss.onclick = () => this.ask(what);
    return el('span', { class: 'pair' }, this.button('Equip', 'equip', what, { 'aria-label': `Equip the ${name}` }), toss);
  }

  choices(hero) {
    const { classes, races, alignments } = this.lists;
    const said = (c) => c && `${c.ability}. ${c.power}`, bonus = (r) => r && `${r.bonus}, ${r.blurb}. You only choose this once.`;
    return [
      el('h3', {}, 'Who they are'),
      this.choose('class', 'Class', classes.map((c) => c.name), hero.class, (n) => said(classes.find((c) => c.name === n))),
      hero.race ? null : this.sure === 'race' ? this.confirm(`Be ${this.born} for good?`, 'race', this.born)
        : this.choose('race', 'Race', races.map((r) => r.name), '', (n) => bonus(races.find((r) => r.name === n)), (n) => { this.born = n; this.ask('race'); }),
      this.choose('align', 'Alignment', alignments, hero.align, () => ''),
    ].filter(Boolean);
  }

  // choose is a list and a button. go is what the button does, if not just that.
  choose(what, label, names, now, about, go = (n) => this.go(what, n)) {
    const pick = el('select', { id: `own-${what}` }, !now && el('option', { value: '' }, 'Pick one'), names.map((n) => el('option', { value: n, selected: n === now }, n)));
    const set = el('button', { 'data-do': `${what} ` }, 'Choose'), more = el('p', { class: 'sub' });
    pick.onchange = () => { more.textContent = about(pick.value) || ''; set.disabled = !pick.value || pick.value === now; };
    pick.onchange();
    const form = el('form', { class: 'pick' }, el('label', { for: pick.id }, label), pick, set, more);
    form.onsubmit = (e) => { e.preventDefault(); go(pick.value); };
    return form;
  }

  // company is who else is here, to duel or give something to.
  company(others) {
    if (!others.length) return [];
    const pick = el('select', { id: 'own-who' }, others.map((o) => el('option', { value: o.key }, o.name)));
    const form = el('form', { class: 'pick' }, el('label', { for: pick.id }, 'Hero'), pick, el('button', { 'data-do': 'look' }, 'Visit'));
    form.onsubmit = (e) => { e.preventDefault(); this.look(pick.value); };
    return [el('h3', {}, "Who's here"), el('p', { class: 'sub' }, 'Open their sheet to duel them, give them something and more.'), form];
  }

  again(offers) {
    if (!offers.some((o) => o.do === 'rebirth')) return [];
    const ask = el('button', { type: 'button', 'data-do': 'rebirth ' }, 'Be reborn');
    ask.onclick = () => this.ask('rebirth');
    return [
      el('h3', {}, 'Rebirth'),
      el('p', { class: 'sub' }, 'Start over at level 0 and level faster for good. You keep your gold and gear.'),
      this.sure === 'rebirth' ? this.confirm('Go back to level 0?', 'rebirth') : ask,
    ];
  }

  // ask has you say it twice: there's no going back.
  ask(what) {
    this.sure = what;
    this.draw(...this.now);
    this.body.querySelector('.sure button')?.focus();
  }

  confirm(text, what, which) {
    const no = el('button', { type: 'button' }, 'Not now');
    no.onclick = () => this.ask(null);
    const yes = this.button('Yes', what, which);
    yes.onclick = () => { this.sure = null; this.go(what, which); };
    return el('div', { class: 'row sure', role: 'group', 'aria-label': text }, el('span', {}, text), no, yes);
  }
}
