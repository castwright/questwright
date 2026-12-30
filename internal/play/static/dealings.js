// What your hero can do with somebody else's: duel them, or give them something.
import { el } from './dom.js';
import { Deeds } from './deeds.js';

export class Dealings extends Deeds {
  // mine is your own hero as they are now, or null. duel is what the button does: a
  // duel has a scene, and that's behind this. hunts is whether this world has parties.
  constructor(root, act, mine, duel, hunts) {
    super(root, act);
    Object.assign(this, { mine, duel, hunts });
  }

  // draw rebuilds this when your stash or your party changes. It keeps what you'd filled in.
  draw(them) {
    this.now = [them];
    const me = this.mine();
    this.root.hidden = !me || me.key === them.key;
    if (this.root.hidden || this.waiting) return;
    const wear = me.offers.filter((o) => o.do === 'equip'), what = JSON.stringify([wear, me.party]);
    if (what === this.drawn) return;
    this.drawn = what;
    const spar = el('button', { type: 'button', 'data-do': 'duel ' }, 'Duel');
    spar.onclick = () => this.duel(them.key);
    const gold = el('input', { type: 'number', id: 'give-gold', min: 1, step: 1, required: true, inputmode: 'numeric' });
    const item = el('select', { id: 'give-item', required: true }, el('option', { value: '' }, 'Pick one'),
      wear.map((o, n) => el('option', { value: o.what }, `${me.stash[n].name || `${me.stash[n].rarity} ${me.stash[n].slot}`}, level ${me.stash[n].level}`)));
    this.fill([
      el('h3', {}, `You and ${them.name}`),
      them.online ? el('div', { class: 'row' }, spar, this.hunts && !me.party?.target && this.button('Ask along on a hunt', 'party', `ask ${them.key}`)) : el('p', { class: 'sub' }, 'They need to be online to duel.'),
      this.gift('Gold', gold, them, (v) => v),
      wear.length ? this.gift('From your stash', item, them, (v) => `item ${v}`) : el('p', { class: 'sub' }, 'To give an item, put it in your stash first.'),
    ]);
  }

  gift(label, input, them, words) {
    const form = el('form', { class: 'pick' }, el('label', { for: input.id }, label), input, el('button', { 'data-do': `give ${input.id}` }, 'Give'));
    form.onsubmit = async (e) => {
      e.preventDefault();
      const what = words(input.value);
      input.value = ''; // so pressing it again doesn't give again
      await this.go('give', `${them.key} ${what}`);
    };
    return form;
  }
}
