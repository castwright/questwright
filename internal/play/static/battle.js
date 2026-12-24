// A battle, acted out. The game settled it before we heard about it: this only
// plays back the rounds it sent, squeezed into a few seconds.
import { dur } from './dom.js';

const INTRO = 1, OUTRO = 2.2, LONGEST = 8; // seconds
const GROUPS = 4; // a long fight is shown as this many exchanges
const RANGED = new Set(['wizard', 'ranger']);
const INK = '#f4efde', DIM = '#a9bdb0', GOLD = '#ffd98a', HURT = '#ff9a86', HEAL = '#b8f090';

const upper = (s) => s.charAt(0).toUpperCase() + s.slice(1);

// script turns a fight into beats: who acts, when, and where that leaves both.
export function script(f) {
  const size = Math.max(1, Math.ceil(f.rounds.length / GROUPS)), beats = [];
  let hp = f.hp, foe = f.foe_hp;
  for (let i = 0; i < f.rounds.length; i += size) {
    const some = f.rounds.slice(i, i + size), last = some[some.length - 1];
    const dealt = some.reduce((n, r) => n + r.dealt, 0), taken = some.reduce((n, r) => n + r.taken, 0);
    const healed = last.hp > 0 ? Math.max(0, last.hp - (hp - taken)) : 0, falls = last.foe_hp === 0;
    const hit = { who: 'hero', n: dealt, crit: some.some((r) => r.crit), hp: falls ? last.hp : hp, foe: last.foe_hp };
    const back = { who: 'foe', n: taken, healed, hp: last.hp, foe: falls ? foe : last.foe_hp };
    // Nobody hits back from zero, so a foe that's about to fall goes first.
    beats.push(...(!taken ? [hit] : falls ? [back, hit] : [hit, back]));
    foe = last.foe_hp;
    hp = last.hp;
  }
  const each = Math.min(0.9, (LONGEST - INTRO - OUTRO) / Math.max(1, beats.length));
  beats.forEach((b, i) => { b.at = INTRO + i * each; b.secs = each; });
  const end = INTRO + beats.length * each;
  return { beats, end, over: end + OUTRO, hp, foe };
}

// box is the frame everything is written in.
export function box(g, x, y, w, h) {
  g.fillStyle = '#0c1614'; g.fillRect(x + 1, y, w - 2, h); g.fillRect(x, y + 1, w, h - 2);
  g.fillStyle = '#f4efde'; g.fillRect(x + 2, y + 1, w - 4, h - 2); g.fillRect(x + 1, y + 2, w - 2, h - 4);
  g.fillStyle = '#1b3d3c'; g.fillRect(x + 3, y + 3, w - 6, h - 6);
  g.fillStyle = '#26564f'; g.fillRect(x + 3, y + 3, w - 6, (h - 6) >> 1);
}

export class Battle {
  constructor(sprites, fight, hero, calm) {
    this.sprites = sprites;
    this.f = fight;
    this.hero = hero; // { cls, pet }
    this.calm = calm; // no motion: just how it ended
    this.s = script(fight);
    this.t = calm ? this.s.end + 1 : 0;
    this.shown = { hp: fight.hp, foe: fight.foe_hp };
    if (calm) this.shown = { hp: this.s.hp, foe: this.s.foe };
    this.art = sprites.foes[fight.foe] || (fight.foe.startsWith('the lord of ') && sprites.foes.lord) || sprites.foes['an orc'];
  }

  get label() { return `${this.f.name} is fighting ${this.f.foe}`; }

  get over() { return this.t >= this.s.over + (this.calm ? 2 : 0); }

  step(dt) {
    this.t += dt;
    const past = this.s.beats.filter((b) => this.t >= b.at + b.secs * 0.45).pop();
    const hp = past ? past.hp : this.f.hp, foe = past ? past.foe : this.f.foe_hp, k = Math.min(1, dt * 9);
    this.shown.hp += (hp - this.shown.hp) * k;
    this.shown.foe += (foe - this.shown.foe) * k;
    this.now = { hp, foe };
  }

  // draw paints onto a view: its canvas g, its size w by h, and its label().
  draw(view) {
    const { g, w, h } = view, { f, s, t, sprites, calm } = this;
    const beat = s.beats.find((b) => t >= b.at && t < b.at + b.secs), k = beat ? (t - beat.at) / beat.secs : 0;
    const won = f.result === 'won', ended = t >= s.end, hit = beat && k > 0.45 && k < 0.7;
    const back = sprites.backdrop(f.dungeon ? 'dungeon' : f.biome);

    g.save();
    if (hit && beat.crit && !calm) g.translate(Math.round(Math.sin(t * 80) * 3), 0);
    this.backdrop(g, back, w, h);
    const floor = h - 66, foe = sprites.get(this.art);
    const fx = Math.min(w * 0.7, w - foe.w / 2 + 10), hx = Math.max(26, Math.min(w * 0.3, fx - foe.w / 2 - 4));

    // The foe
    const lunge = beat?.who === 'foe' ? Math.sin(k * Math.PI) * 24 : 0;
    const shake = hit && beat.who === 'hero' && beat.n ? Math.round(Math.sin(t * 70) * 3) : 0;
    const gone = won && ended ? Math.min(1, (t - s.end) / 0.7) : 0, bob = calm ? 0 : Math.round(Math.sin(t * 2.4) * 1.4);
    if (gone < 1) {
      view.shadow(fx - lunge, floor, foe.w * 0.85);
      g.globalAlpha = 1 - gone;
      sprites.draw(g, this.art, fx - foe.w / 2 - lunge + shake, floor + 1 + bob + gone * 10);
      g.globalAlpha = 1;
    }

    // The hero, and whoever trots beside them
    const cls = sprites.get(`battle/${this.hero.cls}`) ? this.hero.cls : 'adventurer', ranged = RANGED.has(cls);
    const mine = beat?.who === 'hero', reach = ranged ? 8 : Math.max(8, fx - foe.w * 0.4 - hx - 22);
    const go = mine ? Math.sin(k * Math.PI) * reach : 0, ow = hit && beat.who === 'foe';
    const fled = f.result === 'fled' && ended ? Math.min(1, (t - s.end) / 0.9) * (calm ? 0 : w * 0.5) : 0;
    const cheer = won && ended && !calm && Math.floor(t * 3) % 2 ? 4 : 0, x = hx + go - (ow ? 5 : 0) - fled;
    if (this.hero.pet && sprites.get(`battlepet/${this.hero.pet}`)) {
      const px = x - 34 - go * 0.7;
      view.shadow(px, floor + 6, 30);
      view.figure(`battlepet/${this.hero.pet}`, Math.round(px), floor + 6, fled > 0, calm ? 0 : Math.floor(t * 2) % 2, 0);
    }
    view.shadow(x, floor, 34);
    if (f.result === 'lost' && ended) view.figure('grave', Math.round(hx), floor, false, 0, 0);
    else view.figure(`battle/${cls}`, Math.round(x), floor - cheer, fled > 0, mine && k > 0.3 && k < 0.75 ? 1 : 0, 0);
    if (mine && ranged && k > 0.25 && k < 0.5) this.shot(g, cls, hx + 20, floor - 34, fx - 10, floor - foe.h * 0.45, (k - 0.25) / 0.25);
    g.restore();

    // What it cost
    if (beat && k > 0.45) {
      const up = Math.abs(Math.sin(Math.min(1, (k - 0.45) / 0.4) * Math.PI)) * 12, foeHit = beat.who === 'hero';
      const px = foeHit ? fx : hx, py = floor - (foeHit ? foe.h * 0.7 : 58) - up;
      view.label(beat.n ? beat.n : 'Miss', px, py, foeHit ? (beat.crit ? GOLD : '#ffffff') : HURT, 90, beat.n ? 26 : 18);
      if (foeHit && beat.crit) view.label('Critical!', px, py - 14, GOLD, 90, 15);
      if (beat.healed) view.label(`+${beat.healed}`, px + 24, py + 12, HEAL, 60, 18);
    }

    // The two boxes, and the line at the top
    const half = Math.floor((w - 12) / 2), top = h - 44;
    box(g, 4, top, half, 40);
    box(g, w - half - 4, top, half, 40);
    const now = this.now || { hp: this.shown.hp, foe: this.shown.foe };
    this.stat(view, w - half - 4, top, half, upper(f.foe), this.shown.foe, now.foe, f.foe_hp, '#f79070', '#c83c3c');
    const low = this.shown.hp < f.max_hp * 0.3;
    this.stat(view, 4, top, half, f.name, this.shown.hp, now.hp, f.max_hp, low ? '#ffe890' : '#b8e888', low ? '#e09830' : '#58a350');
    const [line, more] = this.says(beat);
    box(g, 4, 4, w - 8, more ? 32 : 20);
    view.label(line, 12, 17, INK, w - 24, 15, 0, 'left');
    if (more) view.label(more, 12, 30, GOLD, w - 24, 13, 0, 'left');
  }

  says(beat) {
    const { f, s, t } = this, foe = upper(f.foe);
    if (t >= s.end) {
      if (f.result === 'won') return [`${f.name} wins!`, [f.gold && `+${f.gold} gold`, f.closer && `${dur(f.closer)} closer to the next level`].filter(Boolean).join(', ')];
      return [f.result === 'lost' ? `${f.name} falls. They'll be back on their feet soon.` : `${f.name} gets away, bloodied but alive.`];
    }
    if (!beat) return [f.dungeon ? `${foe} waits in the dark!` : `${foe} blocks the way!`];
    return [beat.who === 'hero' ? `${f.name} attacks!` : `${foe} strikes!`];
  }

  // backdrop stands on the bottom edge. It's mirrored outwards to fill a wide view.
  backdrop(g, img, w, h) {
    const x = Math.floor((w - img.width) / 2), y = h - img.height;
    if (y > 0) g.drawImage(img, 0, 0, 1, 1, 0, 0, w, y);
    g.drawImage(img, x, y);
    for (const side of x > 0 ? [-1, 1] : []) {
      g.save();
      g.translate(side < 0 ? x * 2 : (x + img.width) * 2, 0);
      g.scale(-1, 1);
      g.drawImage(img, x, y);
      g.restore();
    }
  }

  shot(g, cls, x0, y0, x1, y1, k) {
    const x = Math.round(x0 + (x1 - x0) * k), y = Math.round(y0 + (y1 - y0) * k);
    if (cls === 'ranger') { g.fillStyle = '#fffaf0'; g.fillRect(x - 12, y, 14, 1); g.fillRect(x, y - 1, 2, 3); return; }
    ['#ffffff', '#ffe890', '#f0a040', '#e05a40', '#a8323a'].forEach((c, i) => { const r = 8 - i; g.fillStyle = c; g.fillRect(x - i * 5 - (r >> 1), y - (r >> 1), r, r); });
  }

  stat(view, x, y, w, name, shown, now, max, light, dark) {
    const { g } = view, full = w - 18, n = Math.round(full * Math.max(0, Math.min(1, shown / max)));
    view.label(name, x + 8, y + 14, GOLD, w - 16, 14, 0, 'left');
    g.fillStyle = '#0c1614'; g.fillRect(x + 8, y + 18, full + 2, 6);
    g.fillStyle = dark; g.fillRect(x + 9, y + 19, n, 4);
    g.fillStyle = light; g.fillRect(x + 9, y + 19, n, 2);
    view.label(`${Math.round(now)} of ${max} HP`, x + 8, y + 34, DIM, w - 16, 12, 0, 'left');
  }
}
