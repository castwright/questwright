// A world boss, acted out. The whole realm fights it, a tick at a time, for minutes:
// this shows a few seconds of that, or how it ended.
import { box, backdrop, upper } from './battle.js';
import { num } from './dom.js';

const BLOW = 0.62, INTRO = 1.4, OUTRO = 2.6; // seconds
export const PARTY = 6;
const INK = '#f4efde', GOLD = '#ffd98a';
const heroes = (n) => `${n} ${n === 1 ? 'hero' : 'heroes'}`;

export class Raid {
  // e is { key, name, biome, hp, max_hp, from } for a look at one that's still
  // going, or { key, name, biome, won, players, top_name } once it's over.
  constructor(sprites, e, party, calm) {
    this.f = e;
    this.sprites = sprites;
    this.party = party.slice(0, PARTY); // [{ key, cls, race, look }], yours first
    this.calm = calm;
    this.done = 'won' in e;
    this.end = INTRO + BLOW * Math.max(this.party.length, 2);
    this.t = calm ? this.end + 1 : 0;
    this.art = sprites.foes[e.name] || sprites.foes.lord;
  }

  get label() { return `${upper(this.f.name)} ${!this.done ? 'is under attack' : this.f.won ? 'is slain' : 'departs unbroken'}`; }

  get over() { return this.t >= this.end + OUTRO + (this.calm ? 2 : 0); }

  step(dt) { this.t += dt; }

  says() {
    const { f, t, end } = this, name = upper(f.name);
    if (this.done && t < end) return [name, 'One last push'];
    if (this.done) return [name, f.won ? `Slain by ${heroes(f.players)}!${f.top_name ? ` ${f.top_name} hit hardest` : ''}` : 'Departs unbroken. It ran out the clock'];
    if (t < end / 2) return [name, f.risen ? 'It rises! Everyone online strikes it' : 'Everyone online strikes it each tick'];
    return [name, `${num(f.hp)} of ${num(f.max_hp)} HP`];
  }

  draw(view) {
    const { g, w, h } = view, { sprites, t, f, calm } = this, foe = sprites.get(this.art);
    const n = Math.floor((t - INTRO) / BLOW), k = (t - INTRO) / BLOW - n, busy = t >= INTRO && t < this.end;
    const hit = busy && k > 0.45 && k < 0.75, ended = t >= this.end, last = Math.max(0, Math.min(1, (t - this.end) / 0.9));
    const floor = h - 50, fx = Math.round(Math.max(w - foe.w * 0.42, w * 0.7));
    g.save();
    if (hit && !calm) g.translate(Math.round(Math.sin(t * 80) * 2), 0);
    backdrop(g, sprites.backdrop(f.biome), w, h);

    // The colossus: it looms up, takes it, and goes down or goes away.
    const rise = calm || !f.risen ? 0 : Math.max(0, 1 - t / 0.9) * foe.h, gone = this.done && ended ? last : 0;
    const x = fx + (hit && !calm ? Math.round(Math.sin(t * 70) * 3) : 0) + (f.won ? 0 : gone * foe.w), y = Math.max(floor + 2, foe.h + 3) + (calm ? 0 : Math.round(Math.sin(t * 1.7) * 2)); // too tall to fit, it's knee-deep: never lose the head
    if (gone < 1) {
      view.shadow(x, floor, foe.w * 0.9);
      g.save();
      g.beginPath(); g.rect(0, 0, w, floor + 4); g.clip();
      g.globalAlpha = f.won ? 1 - gone : 1;
      sprites.draw(g, this.art, x - foe.w / 2, y + rise + (f.won ? gone * 30 : 0));
      g.restore();
    }

    // The party, in two ranks, taking turns.
    const wide = Math.min(170, w * 0.62);
    this.party.map((p, i) => ({ p, i, x: 24 + (i % 3) * (wide / 3) + (i > 2 ? wide / 6 : 0), y: floor + (i > 2 ? -22 : 4) })).sort((a, b) => a.y - b.y).forEach(({ p, i, x: px, y: py }) => {
      const mine = busy && n === i, go = mine ? Math.sin(k * Math.PI) * Math.max(10, Math.min(60, fx - foe.w * 0.4 - px)) : 0;
      const hop = this.done && f.won && ended && !calm && Math.floor(t * 4 + i * 0.7) % 2 ? 4 : 0;
      view.shadow(px + go, py, 32);
      view.fighter(p, Math.round(px + go), py - hop, false, mine ? k : null, calm ? null : t + i * 0.3);
    });
    g.restore();

    // Everything it says goes at the bottom, where there's no head to cover.
    const [line, more] = this.says(), top = h - (this.done ? 36 : 44), full = w - 26;
    box(g, 4, top, w - 8, h - 4 - top);
    view.label(line, 12, top + 13, INK, w - 24, 15, 0, 'left');
    view.label(more, 12, top + 26, GOLD, w - 24, 13, 0, 'left');
    if (this.done) return;
    const left = Math.round((full - 2) * Math.max(0, Math.min(1, f.hp / f.max_hp)));
    g.fillStyle = '#0c1614'; g.fillRect(13, top + 30, full, 6);
    g.fillStyle = '#c83c3c'; g.fillRect(14, top + 31, left, 4);
    g.fillStyle = '#f79070'; g.fillRect(14, top + 31, left, 2);
  }
}
