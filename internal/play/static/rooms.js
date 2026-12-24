// What a hero gets up to indoors: a room of a dungeon, or a call at a town's inn,
// market or temple. Like a battle, it's over before we hear of it and this acts it
// out: they walk in, it happens, and that's that.
import { box } from './battle.js';

const PACE = 78, STAY = 3; // art pixels a second, then seconds
const CAPTION = 38; // the box at the top, which the room shouldn't hide behind
const STEP = [0, 1, 0, 2];
const INK = '#f4efde', GOLD = '#ffd98a', HURT = '#ff9a86';
const BAYER = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];
const rnd = (n) => { const v = Math.sin(n * 127.1) * 43758.5453; return v - Math.floor(v); };

const rooms = (n) => `${n} room${n === 1 ? '' : 's'}`;
const THINGS = { potion: 'a healing draught', mount: 'a mount' };

// tell puts what happened in two short lines.
const TELL = {
  found: (e) => [`${e.name} finds ${e.dungeon}`, `${rooms(e.left)} of darkness ahead`],
  chest: (e) => [`${e.name} opens a chest`, `+${e.gold} gold, ${rooms(e.left)} to go`],
  trap: (e) => (e.end ? [`A trap fells ${e.name}`, 'Dragged out into the daylight'] : [`Click. A trap gets ${e.name}`, `${e.hp} of ${e.max_hp} HP, ${rooms(e.left)} to go`]),
  lord: (e) => [`${e.name} clears ${e.dungeon}`, `+${e.gold} gold and treasure`],
  rest: (e) => [`${e.name} rests at ${e.town}`, 'Back to full health'],
  buy: (e) => [`${e.name} buys ${THINGS[e.item] || `a new ${e.item}`}`, `${e.paid} gold at ${e.town}`],
  enchant: (e) => [`${e.name} gets an enchanted ${e.item}`, `${e.paid} gold at ${e.town}`],
  bless: (e) => [`${e.name} is blessed`, `Hits harder for a while, ${e.paid} gold`],
  revive: (e) => [`${e.name} is back on their feet`, `${e.paid} gold at ${e.town}`],
};
const PLACE = { found: 'crypt', chest: 'crypt', trap: 'crypt', lord: 'hall' };

// worthwhile says if there's anything to see. A foe's room was the fight itself, and
// so was the last one if its lord won.
export const worthwhile = (e) => (e.service ? !!TELL[e.did] : e.room !== 'foe' && !(e.room === 'lord' && e.end !== 'cleared') && !!TELL[e.room]);

export class Visit {
  constructor(sprites, event, hero, calm) {
    this.f = event;
    this.sprites = sprites;
    this.hero = hero; // { cls, pet }
    this.calm = calm;
    this.what = event.did || event.room;
    this.room = sprites.room(PLACE[this.what] || event.service);
    this.path = this.what === 'found' || this.what === 'trap' ? this.room.path.slice(0, 2) : this.what === 'revive' ? [[104, 162]] : this.room.path;
    this.long = this.path.slice(1).reduce((n, p, i) => n + Math.hypot(p[0] - this.path[i][0], p[1] - this.path[i][1]), 0);
    this.there = this.long / PACE;
    this.t = calm ? this.there + 1.5 : 0;
    this.end = this.there + STAY + (calm ? 1.5 : 0);
    [this.line, this.more] = TELL[this.what](event);
    this.dark = gloom(this.room);
  }

  get label() { return this.line; }

  get over() { return this.t >= this.end; }

  step(dt) { this.t += dt; }

  // at says where someone is after d pixels of the walk in, and which way they face.
  at(d) {
    for (let i = 0; i + 1 < this.path.length; i++) {
      const [a, b] = [this.path[i], this.path[i + 1]], n = Math.hypot(b[0] - a[0], b[1] - a[1]);
      if (d > n && i + 2 < this.path.length) { d -= n; continue; }
      const k = Math.max(0, Math.min(1, d / n)), dx = b[0] - a[0], dy = b[1] - a[1];
      return [a[0] + dx * k, a[1] + dy * k, Math.abs(dx) > Math.abs(dy) ? (dx > 0 ? 'right' : 'left') : dy > 0 ? 'down' : 'up'];
    }
    return [...this.path[0], 'down'];
  }

  draw(view) {
    const { g, w, h } = view, { room, what, sprites, calm, f } = this, back = sprites.image(room.image);
    const k = this.t - this.there, walking = k < 0, d = Math.min(this.long, this.t * PACE), [x, y, way] = this.at(d);
    const cx = back.width < w ? Math.round((back.width - w) / 2) : Math.round(Math.max(0, Math.min(back.width - w, x - w / 2)));
    const cy = Math.round(Math.max(-CAPTION, Math.min(back.height - h, y - h / 2 - CAPTION / 2)));
    g.fillStyle = '#0a1218';
    g.fillRect(0, 0, w, h);
    g.save();
    g.translate(-cx, -cy);
    g.beginPath(); g.rect(0, 0, back.width, back.height); g.clip();
    g.drawImage(back, 0, 0);

    const things = [], put = (name, px, py, z = py) => things.push({ z, draw: () => { const s = sprites.get(name); if (s) sprites.draw(g, name, px - (s.w >> 1), py + 1); } });
    for (const [name, px, py, z] of room.set) put(`room/${name}`, px, py, z);
    if (room.keeper) things.push({ z: room.keeper[2], draw: () => view.figure(`walk/${room.keeper[0]}/down`, room.keeper[1], room.keeper[2], false, 0, 0) });
    if (what === 'chest') put(k > 0.4 ? 'room/opened' : 'room/chest', ...room.at);
    if (what === 'lord') put('room/hoard', ...room.at);
    if (this.hero.pet) {
      const [px, py, pw] = walking ? this.at(d - 24) : [x - 24, y + 6, 'right'];
      things.push({ z: py, draw: () => { view.shadow(px, py, 18); view.figure(`pet/${this.hero.pet}`, Math.round(px), Math.round(py), pw === 'right', walking ? Math.floor(this.t * 7) % 2 : 0, 0); } });
    }
    const face = walking ? way : what === 'chest' ? 'right' : what === 'trap' ? 'left' : what === 'bless' || what === 'revive' ? 'down' : 'up';
    const blink = what === 'trap' && !calm && k > 0.5 && k < 1.1 && Math.floor(k * 20) % 2, down = f.end === 'lost' && k > 1.1;
    if (!blink) things.push({ z: y + 0.5, draw: () => { view.shadow(x, y, 20); if (down) view.figure('grave', Math.round(x), Math.round(y), false, 0, 0); else view.figure(view.walker(this.hero.cls, face), Math.round(x), Math.round(y), face === 'right', walking ? STEP[Math.floor(this.t * 8) % 4] : 0, 0); } });
    things.sort((a, b) => a.z - b.z);
    for (const o of things) o.draw();

    for (const [fx, fy, size, cold] of room.fires) this.flame(g, fx, fy, size, cold);
    if (what === 'trap' && !calm) this.darts(g, k, x, y);
    g.drawImage(this.dark, 0, 0);
    if (k > 0.4 && (what === 'chest' || what === 'lord')) this.sparkle(g, room.at[0], room.at[1] - 22, k, what === 'lord' ? 34 : 16, what === 'lord' ? 110 : 60);
    if (what === 'bless' || what === 'revive') this.beam(g, Math.round(x), Math.round(y), calm ? 0.5 : k / STAY);
    if ((what === 'buy' || what === 'enchant') && k > 0.4) this.sparkle(g, x, y - 20, k, 10, 40);
    g.restore();

    // A night's sleep is the lights going out and coming back.
    if (what === 'rest' && k > 0.3 && !calm) {
      const dim = Math.max(0, Math.min(1, Math.min((k - 0.3) / 0.5, (STAY - k) / 0.6)));
      g.fillStyle = `rgba(12, 16, 28, ${Math.round(dim * 5) / 6})`;
      g.fillRect(0, 0, w, h);
      if (dim > 0.8) for (let i = 0; i < 3; i++) if (k > 0.9 + i * 0.35) view.label('z', w / 2 + 4 + i * 9, h / 2 - 14 - i * 8, INK, 20, 16 + i * 3);
    }
    if (what === 'trap' && k > 0.5 && k < 1.8) view.label(`-${f.damage}`, x - cx, y - cy - 32 - (calm ? 0 : (k - 0.5) * 10), HURT, 60, 24);

    const told = k > (calm ? -1 : 0.4) || what === 'found';
    box(g, 4, 4, w - 8, told ? 32 : 20);
    view.label(told ? this.line : this.f.dungeon || this.f.town, 12, 17, INK, w - 24, 15, 0, 'left');
    if (told) view.label(this.more, 12, 30, GOLD, w - 24, 13, 0, 'left');
  }

  flame(g, x, y, size, cold) {
    const hot = cold ? ['#d8fff0', '#58d8c0', '#2a7c7c'] : ['#fff4c0', '#ffc850', '#f07830'];
    for (let n = 0; n < 3 + size * 5; n++) {
      const up = ((this.calm ? 0 : this.t * 1.5) + rnd(n + x)) % 1, s = Math.max(1, Math.round(size * 0.8 * (1 - up)));
      g.fillStyle = hot[up < 0.35 ? 0 : up < 0.7 ? 1 : 2];
      g.fillRect(Math.round(x - s / 2 + (rnd(n * 3 + 9) - 0.5) * size * 4 * (1 - up * 0.7)), Math.round(y - up * size * 4), s, s);
    }
  }

  darts(g, k, hx, hy) {
    for (let n = 0; n < 4; n++) {
      const x = 14 + (k - 0.15 - n * 0.09) * 520;
      if (x < 14 || x > (n % 2 ? hx - 10 : 306)) continue;
      g.fillStyle = '#dfe8e6'; g.fillRect(Math.round(x), Math.round(hy - 18 + n * 5), 9, 1);
      g.fillStyle = '#f07860'; g.fillRect(Math.round(x - 2), Math.round(hy - 19 + n * 5), 3, 3);
    }
  }

  sparkle(g, x, y, k, n, wide) {
    for (let i = 0; i < n; i++) {
      const up = ((this.calm ? 0.5 : k * 0.9) + rnd(i + 3)) % 1;
      g.fillStyle = i % 4 ? '#ffe890' : '#ffffff';
      g.fillRect(Math.round(x + (rnd(i + 40) - 0.5) * wide * up), Math.round(y - Math.sin(up * Math.PI) * 30 + up * 14), 2, 2);
    }
  }

  beam(g, x, y, k) {
    const w = Math.round(17 * Math.sin(Math.max(0, Math.min(1, k)) * Math.PI));
    if (w < 1) return;
    g.fillStyle = '#ffe89040'; g.fillRect(x - w, 0, w * 2, y);
    g.fillStyle = '#fff4c050'; g.fillRect(x - Math.floor(w * 0.6), 0, Math.floor(w * 0.6) * 2, y);
    this.sparkle(g, x, y - 24, k * 2, 16, w * 3);
  }
}

// gloom is the dark of a room, with a dithered hole eaten in it by each light.
const made = new Map();
function gloom(room) {
  if (made.has(room)) return made.get(room);
  const c = document.createElement('canvas'), W = (c.width = 320), H = (c.height = 262), g = c.getContext('2d'), im = g.createImageData(W, H);
  for (let y = 0, i = 0; y < H; y++) for (let x = 0; x < W; x++, i += 4) {
    let l = 0;
    for (const [a, b, r] of room.lights) l = Math.max(l, 1.25 - Math.hypot(x - a, (y - b) * 1.15) / r);
    const n = Math.max(0, Math.min(4, Math.floor((1 - l) * 4 + ((BAYER[(y & 3) * 4 + (x & 3)] + 0.5) / 16 - 0.5) * 0.9 + 0.5)));
    im.data[i] = 14; im.data[i + 1] = 14; im.data[i + 2] = 42; im.data[i + 3] = n * 36;
  }
  g.putImageData(im, 0, 0);
  made.set(room, c);
  return c;
}
