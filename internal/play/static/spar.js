// A duel, acted out: two heroes, three rounds, no blood. The game settled it
// before we heard about it. This only shows who took what.
import { box, backdrop } from './battle.js';

const INTRO = 1.4, ROUND = 1.3, OUTRO = 2.4; // seconds
const TOUCH = 0.45; // how far into a round the blades meet
const INK = '#f4efde', DIM = '#a9bdb0', GOLD = '#ffd98a';

// facing puts a duel the way key sees it: them on the left, whoever asked for it.
export function facing(d, key) {
  if (d.rival.key !== key) return d;
  const { rival, ...e } = d;
  return { ...e, ...rival, rival: { key: d.key, name: d.name, power: d.power }, rounds: d.rounds.map((r) => !r), won: !d.won, asked: true };
}

export class Spar {
  // d is { key, name, power, rival: { key, name, power }, rounds, won }, where a
  // round is true if the one on the left took it. asked is there if the one on the
  // right did the challenging.
  constructor(sprites, d, hero, rival, biome, calm) {
    this.f = d;
    this.sprites = sprites;
    this.sides = [hero, rival]; // { cls, race, look }, left then right
    this.biome = biome;
    this.calm = calm; // no motion: just how it ended
    this.end = INTRO + ROUND * d.rounds.length;
    this.t = calm ? this.end + 1 : 0;
  }

  get label() { return `${this.f.name} is dueling ${this.f.rival.name}`; }

  get over() { return this.t >= this.end + OUTRO + (this.calm ? 2 : 0); }

  step(dt) { this.t += dt; }

  // taken is how many rounds each side has so far.
  taken() {
    const seen = this.f.rounds.filter((_, i) => this.t >= INTRO + ROUND * (i + TOUCH));
    const mine = seen.filter(Boolean).length;
    return [mine, seen.length - mine];
  }

  says() {
    const { f, t, end } = this, names = [f.name, f.rival.name], n = Math.floor((t - INTRO) / ROUND);
    if (t < INTRO) return [`${names[f.asked ? 1 : 0]} wants a duel!`, 'Three rounds, no hard feelings'];
    if (t >= end) {
      const [a, b] = this.taken();
      return [`${names[f.won ? 0 : 1]} wins, ${Math.max(a, b)} to ${Math.min(a, b)}!`, 'All in fun. Nobody got hurt'];
    }
    const told = (t - INTRO) / ROUND - n >= TOUCH;
    return [`Round ${n + 1}`, told ? `${names[f.rounds[n] ? 0 : 1]} takes it` : ''];
  }

  // draw paints onto a view: its canvas g, its size w by h, and its label().
  draw(view) {
    const { g, w, h } = view, { f, t, sprites, calm } = this, floor = h - 60;
    const n = Math.floor((t - INTRO) / ROUND), busy = t >= INTRO && t < this.end, k = busy ? (t - INTRO) / ROUND - n : 0, ended = t >= this.end;
    const mid = w / 2, stand = Math.min(74, w * 0.27), meet = 19;
    backdrop(g, sprites.backdrop(this.biome), w, h);

    // They run in, their blades meet, and whoever lost the round is knocked back.
    const near = k < TOUCH ? (k / TOUCH) ** 2 : 1 - (k - TOUCH) / (1 - TOUCH);
    this.sides.forEach((who, i) => {
      const side = i ? 1 : -1, took = busy && f.rounds[n] === !i, champ = ended && f.won === !i;
      const shoved = busy && !took && k > TOUCH ? Math.sin((k - TOUCH) / (1 - TOUCH) * Math.PI) * 14 : 0;
      const x = Math.round(mid + side * (stand - (stand - meet) * near + shoved));
      const hop = champ && !calm && Math.floor(t * 4) % 2 ? 4 : 0;
      view.shadow(x, floor, 34);
      view.fighter(who, x, floor - hop, !!i, busy && k > 0.15 && k < 0.75 ? (k - 0.15) / 0.6 : null, calm ? null : t + i * 0.4);
    });
    if (busy && k > TOUCH - 0.04 && k < TOUCH + 0.12) {
      const r = k < TOUCH + 0.04 ? 9 : 6;
      g.fillStyle = '#ffe890'; g.fillRect(Math.round(mid) - r, floor - 27, r * 2, 2); g.fillRect(Math.round(mid) - 1, floor - 26 - r, 2, r * 2);
      g.fillStyle = '#ffffff'; g.fillRect(Math.round(mid) - 3, floor - 29, 6, 6);
    }

    // A box each, with a light for every round they've taken
    const half = Math.floor((w - 12) / 2), top = h - 44, won = this.taken();
    [f, f.rival].forEach((who, i) => {
      const x = i ? w - half - 4 : 4;
      box(g, x, top, half, 40);
      view.label(who.name, x + 8, top + 14, GOLD, half - 16, 14, 0, 'left');
      for (let p = 0; p < f.rounds.length; p++) {
        g.fillStyle = '#0c1614'; g.fillRect(x + 8 + p * 11, top + 18, 8, 8);
        g.fillStyle = p < won[i] ? '#ffd98a' : '#3a5a54'; g.fillRect(x + 9 + p * 11, top + 19, 6, 6);
      }
      view.label(`Power ${who.power}`, x + 8, top + 35, DIM, half - 16, 12, 0, 'left');
    });
    const [line, more] = this.says();
    box(g, 4, 4, w - 8, 32);
    view.label(line, 12, 17, INK, w - 24, 15, 0, 'left');
    if (more) view.label(more, 12, 30, GOLD, w - 24, 13, 0, 'left');
  }
}
