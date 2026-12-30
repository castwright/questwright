// What your hero can do where they are, as buttons: travel anywhere, and whatever
// the town they're in is for. The server says what's on offer and what it costs.
import { el, num } from './dom.js';
import { Deeds } from './deeds.js';

const title = (s) => s[0].toUpperCase() + s.slice(1);
const GOLD = 'not enough gold'; // the price already says so
const PLACES = { inn: 'At the inn', market: 'At the market', temple: 'At the temple' };

const price = (o) => (o.price && !o.level ? `, ${num(o.price)}g` : '');

// replaced says what a plain new item would cost you, if it isn't just a number.
function replaced(o, items) {
  const old = items?.find((i) => i.slot === o.what);
  return old && (old.rarity !== 'common' || old.affix?.length) ? ` (replaces ${old.name || `your ${old.rarity} one`})` : '';
}

const LABELS = {
  quaff: () => 'Drink a healing draught',
  rest: () => 'Rest',
  revive: () => 'Get revived',
  bless: () => 'Buy a blessing',
  buy: (o, items) => (o.level ? title(o.what) + replaced(o, items) : o.what === 'potion' ? 'Healing draught' : 'Mount'),
  enchant: (o) => `${title(o.what)} to ${o.rarity}`,
};

export class Town extends Deeds {
  // draw rebuilds the buttons only when something about them changed: this is
  // called every tick, and you may be in the middle of pressing one.
  draw(hero, towns) {
    this.now = [hero, towns];
    this.root.hidden = !hero;
    if (!hero || this.waiting) return;
    // A town's offers last until you're out of it, even once you've set off.
    const away = (t) => Math.hypot(t.x - hero.x, t.y - hero.y);
    const offers = hero.offers.filter((o) => LABELS[o.do]);
    const here = offers.some((o) => o.do !== 'quaff') ? towns.reduce((a, b) => (away(b) < away(a) ? b : a)) : null;
    const others = towns.filter((t) => hero.location !== `at ${t.name} (${t.service})`);
    const what = JSON.stringify([offers, hero.items, here?.name, here && hero.gold, others.length]);
    if (what === this.drawn) return;
    this.drawn = what;
    this.fill([...this.offers({ ...hero, offers }, here), this.travel(others)]);
  }

  offers({ offers, items, gold }, here) {
    const row = (list) => el('div', { class: 'row' }, list.map((o) => {
      const why = o.no && o.no !== GOLD ? ` (${o.no})` : '';
      return this.button(LABELS[o.do](o, items) + price(o) + why, o.do, o.what, { disabled: !!o.no });
    }));
    const pick = (f) => offers.filter(f);
    const out = [], group = (name, list) => { if (list.length) out.push(name && el('h3', {}, name), row(list)); };
    if (here) out.push(el('h2', {}, PLACES[here.service] || here.name), el('p', { class: 'sub' }, `${here.name}. You have ${num(gold)}g.`));
    group('', pick((o) => o.do !== 'enchant' && !o.level));
    const gear = pick((o) => o.level); // one level and one price for the lot
    group(gear.length && `New gear, level ${num(gear[0].level)}, ${num(gear[0].price)}g each`, gear);
    group('Enchant', pick((o) => o.do === 'enchant'));
    return out.filter(Boolean);
  }

  travel(towns) {
    const pick = el('select', { id: 'travel-to' }, towns.map((t) => el('option', { value: t.name }, `${t.name} (${t.service})`)));
    const form = el('form', { class: 'row travel' }, el('label', { for: 'travel-to' }, 'Travel to'), pick, el('button', { 'data-do': 'travel' }, 'Set out'));
    form.onsubmit = (e) => { e.preventDefault(); this.go('travel', pick.value); };
    return form;
  }
}
