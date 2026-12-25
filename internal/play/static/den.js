// Underground. A dungeon is rooms on a string, with its lord in the last one. The
// game only knows its name, how many rooms it has and how many are left; the
// layout is made up here from those, so it comes out the same for everyone.
import { box, upper } from './battle.js';
import { flame, darts, sparkle } from './rooms.js';
import { TILE, hash } from './terrain.js';

const WALK = 1.8, STAY = 2.6, FADE = 0.45; // seconds
const STEP = [0, 1, 0, 2];
const INK = '#f4efde', GOLD = '#ffd98a', HURT = '#ff9a86', DIM = '#a9bdb0';
const EDGE = 4; // tiles of rock around the outside
const DIRS = [[1, 0], [0, 1], [-1, 0], [0, -1]];
const BAYER = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];

// What each place is built of: its floor, its walls, and whether it burns cold.
const LOOKS = {
  'the Sunken Crypt': [[84, 98, 120], [58, 66, 96], 1],
  'the Warrens of Ash': [[112, 98, 92], [84, 62, 60], 0],
  'the Hollow Spire': [[108, 96, 128], [78, 62, 110], 1],
  'the Drowned Vault': [[70, 112, 116], [44, 78, 92], 1],
  'the Gloomforge': [[116, 92, 72], [88, 54, 44], 0],
  'the Barrow of Kings': [[122, 110, 82], [92, 78, 54], 0],
  "the Serpent's Coil": [[84, 112, 78], [52, 82, 62], 0],
};
const ANY = Object.values(LOOKS);

const count = (n) => `${n} room${n === 1 ? '' : 's'}`;
const seedOf = (s) => [...s].reduce((n, c) => Math.imul(n, 31) + c.charCodeAt(0) | 0, 7);

// TELL puts what happened in a room in two short lines.
const TELL = {
  found: (e) => [`${e.name} finds a dungeon`, `${upper(e.dungeon)}, ${count(e.left)} deep`],
  chest: (e) => [`${e.name} opens a chest`, `+${e.gold} gold, ${count(e.left)} to go`],
  trap: (e) => (e.end ? [`A trap fells ${e.name}`, 'Dragged out into the daylight'] : [`A trap gets ${e.name}`, `${e.hp} of ${e.max_hp} HP, ${count(e.left)} to go`]),
  lord: (e) => [`${e.name} clears it out`, `${upper(e.dungeon)}: +${e.gold} gold and treasure`],
};

// eventful says if a room has something to see besides a fight. A foe's room was
// the fight itself, and so was the last one if its lord won.
export const eventful = (e) => !!TELL[e.room] && !(e.room === 'lord' && e.end !== 'cleared');

// plan lays out a dungeon: rooms[0] is the way in and the last is the lord's.
// Each is { x, y, rw, rh }: its middle, and how far it goes each way, in tiles.
// Neighbors line up, so the way between them is straight.
export function plan(name, total) {
  const seed = seedOf(name) + total;
  for (let go = 0; go < 80; go++) {
    const rooms = snake(seed + go * 101, total);
    if (rooms) return settle(rooms);
  }
  const line = Array.from({ length: total + 1 }, (_, i) => ({ x: i * 14, y: 0, rw: 4, rh: 3 }));
  return settle(line);
}

function snake(seed, total) {
  const rooms = [{ x: 0, y: 0, rw: 4, rh: 3 }], halls = [];
  const rect = (r, mx = 0, my = 0) => [r.x - r.rw - mx, r.y - r.rh - my, r.x + r.rw + mx, r.y + r.rh + my];
  const hits = (a, b) => a[0] <= b[2] && b[0] <= a[2] && a[1] <= b[3] && b[1] <= a[3];
  for (let i = 1; i <= total; i++) {
    const from = rooms[i - 1], last = i === total;
    const rw = last ? 6 : 3 + Math.floor(hash(seed, i, 1) * 3), rh = last ? 4 : 2 + Math.floor(hash(seed, i, 2) * 2);
    const order = DIRS.map((d, k) => [hash(seed, i, 3 + k), d]).sort((a, b) => a[0] - b[0]);
    let put = null;
    for (const [, [dx, dy]] of order) {
      const r = { x: from.x + dx * (from.rw + rw + 4), y: from.y + dy * (from.rh + rh + 5), rw, rh };
      const hall = [Math.min(from.x, r.x) - 1, Math.min(from.y, r.y) - 1, Math.max(from.x, r.x) + 1, Math.max(from.y, r.y) + 1];
      const wide = [hall[0] - 1, hall[1] - 3, hall[2] + 1, hall[3] + 3];
      if (rooms.some((o, k) => hits(rect(r, 2, 4), rect(o)) || (k < i - 1 && hits(wide, rect(o)))) || halls.some((h, k) => hits(rect(r, 1, 3), h) || (k < i - 2 && hits(wide, h)))) continue;
      put = r;
      halls.push(hall);
      break;
    }
    if (!put) return null;
    rooms.push(put);
  }
  return rooms;
}

// settle moves a layout so it starts at the corner, and says how big it is.
function settle(rooms) {
  const x0 = Math.min(...rooms.map((r) => r.x - r.rw)) - EDGE, y0 = Math.min(...rooms.map((r) => r.y - r.rh)) - EDGE;
  const all = rooms.map((r) => ({ ...r, x: r.x - x0, y: r.y - y0 }));
  return { rooms: all, w: Math.max(...all.map((r) => r.x + r.rw)) + EDGE + 1, h: Math.max(...all.map((r) => r.y + r.rh)) + EDGE + 1 };
}

const kept = new Map(); // the last few pictures, by name and size

// Den is a dungeon with a hero in it. pos is the room they're seen in, counting
// from 0 at the way in; the game can be a room ahead until its scene has played.
export class Den {
  constructor(sprites, name, total, pos) {
    Object.assign(this, { sprites, name, total, pos: Math.max(0, Math.min(total, pos)), seen: {} });
    const id = `${name}/${total}`;
    if (!kept.has(id)) {
      if (kept.size > 3) kept.delete(kept.keys().next().value);
      kept.set(id, paint(plan(name, total), name));
    }
    this.made = kept.get(id);
  }

  spot(i) { const r = this.made.rooms[Math.max(0, Math.min(this.total, i))]; return [r.x * TILE + 8, r.y * TILE + 12]; }

  // draw is the view underground, with the hero at (x, y) in the dungeon's own
  // pixels. over adds to it, in those pixels, before the dark is laid on.
  draw(view, who, { x, y, way = 'down', walk = false, hide = false, down = false, back = null, over = null, lit = 0 } = {}) {
    const { g, w, h, t } = view, { made, sprites } = this, [hx, hy] = x === undefined ? this.spot(this.pos) : [x, y];
    const cx = Math.round(hx) - (w >> 1), cy = Math.round(hy) - (h >> 1) - 16;
    g.fillStyle = '#0a0c14';
    g.fillRect(0, 0, w, h);
    g.save();
    g.translate(-cx, -cy);
    g.drawImage(made.image, 0, 0);

    const things = [], put = (name, px, py) => { const s = sprites.get(name); if (s) things.push({ z: py, draw: () => sprites.draw(g, name, px - (s.w >> 1), py + 1) }); };
    made.rooms.forEach((r, i) => {
      const [mx, my] = this.spot(i), side = r.rw * TILE - 6, top = (r.y - r.rh) * TILE + 14;
      if (i > this.pos + 1) return;
      if (i === this.total) {
        put('room/throne', mx, top + 12);
        put('room/candles', mx - side + 10, top + 10);
        put('room/candles', mx + side - 10, top + 10);
      } else {
        for (const s of [-1, 1]) {
          const pick = Math.floor(hash(made.seed, i * 2 + s, 21) * 8), thing = ['urn', 'barrel', 'crate', 'urn', 'coffin', 'sack'][pick];
          if (thing) put(`room/${thing}`, mx + s * (side - 10), top + (thing === 'coffin' ? 26 : 8));
        }
      }
      if (this.seen[i] === 'foe') put('room/bones', mx - 28, my + 14);
      if (this.seen[i] === 'chest') put('room/opened', mx + 30, my + 2);
      if (this.seen[i] === 'lord') put('room/hoard', mx, my - 14);
      if (this.seen[i] === 'trap') for (let k = 0; k < 4; k++) things.push({ z: my - 40, draw: () => { g.fillStyle = '#dfe8e6'; g.fillRect(mx - 20 + k * 11, my + 6 + (k * 7) % 12, 8, 1); g.fillStyle = '#f07860'; g.fillRect(mx - 22 + k * 11, my + 5 + (k * 7) % 12, 2, 3); } });
    });
    over?.things?.(put);
    if (who.pet && !down) {
      const [px, py, pw] = back || [hx - 24, hy + 6, 'right'];
      things.push({ z: py, draw: () => { view.shadow(px, py, 18); view.figure(`pet/${who.pet}`, Math.round(px), Math.round(py), pw === 'right', walk ? Math.floor(t * 7) % 2 : 0, 0); } });
    }
    if (!hide) things.push({ z: hy + 0.5, draw: () => { view.shadow(hx, hy, 20); if (down) view.figure('grave', Math.round(hx), Math.round(hy), false, 0, 0); else view.figure(view.walker(who.cls, way), Math.round(hx), Math.round(hy), way === 'right', walk ? STEP[Math.floor(t * 8) % 4] : 0, 0); } });
    things.sort((a, b) => a.z - b.z);
    for (const o of things) o.draw();

    for (const [i, fx, fy] of made.fires) if (i <= this.pos + 1 && Math.abs(fx - hx) < w && Math.abs(fy - hy) < h) flame(g, fx, fy, 2, made.cold, over?.calm ?? view.calm, t);
    over?.act?.(g);

    // Where they haven't been is dark, and so is anything far from their light.
    // The next room lights up as they walk in.
    for (const [i, a, b, c, d] of made.shade) {
      const dim = i <= this.pos ? 0 : i === this.pos + 1 ? 0.56 * (1 - lit) : 0.85;
      if (dim > 0) { g.fillStyle = `rgba(10, 12, 20, ${dim})`; g.fillRect(a, b, c, d); }
    }
    g.drawImage(lamp(w, h), cx, cy);
    g.restore();
    this.chart(g, w, h);
    return [cx, cy];
  }

  // chart is the little map in the corner.
  chart(g, w, h) {
    const { made, pos } = this, k = Math.min(1, 74 / made.w, 56 / made.h), mw = Math.ceil(made.w * k) + 6, mh = Math.ceil(made.h * k) + 6, x = w - mw - 5, y = h - mh - 5;
    box(g, x, y, mw, mh);
    const at = (r) => [x + 3 + Math.round(r.x * k), y + 3 + Math.round(r.y * k)];
    g.fillStyle = '#5f7f78';
    made.rooms.slice(1).forEach((r, i) => {
      const [ax, ay] = at(made.rooms[i]), [bx, by] = at(r);
      g.fillRect(Math.min(ax, bx), Math.min(ay, by), Math.abs(ax - bx) + 1, Math.abs(ay - by) + 1);
    });
    made.rooms.forEach((r, i) => {
      const [ax, ay] = at(r), rw = Math.max(2, Math.round(r.rw * k)), rh = Math.max(2, Math.round(r.rh * k));
      g.fillStyle = i === pos ? GOLD : i < pos ? '#c4d4c8' : i === this.total ? '#b8505a' : '#3f625c';
      g.fillRect(ax - rw, ay - rh, rw * 2 + 1, rh * 2 + 1);
    });
  }

  // idle is what's on between one room and the next.
  idle(view, who, name) {
    this.draw(view, who);
    const { w, h } = view;
    view.label(name, w / 2, h / 2 - 18, GOLD, 90, 15);
    this.title(view, this.name[0].toUpperCase() + this.name.slice(1), this.where());
  }

  where() { return this.pos === 0 ? `The way in. ${count(this.total)} ahead` : this.pos === this.total ? 'The last room' : `Room ${this.pos} of ${this.total}`; }

  title(view, line, more) {
    box(view.g, 4, 4, view.w - 8, 32);
    view.label(line, 12, 17, INK, view.w - 24, 15, 0, 'left');
    view.label(more, 12, 30, more === this.where() ? DIM : GOLD, view.w - 24, 13, 0, 'left');
  }
}

// Delving is a hero going on to the next room, and what's in it. A fight only
// has them walk in: then is the battle, which takes over once they're there.
export class Delving {
  constructor(den, f, who, calm, to, then = null) {
    Object.assign(this, { den, f, who, calm, then });
    this.from = den.pos;
    this.to = Math.max(this.from, Math.min(den.total, to));
    this.there = calm || this.to === this.from ? 0 : WALK * Math.min(2, this.to - this.from);
    this.what = then ? 'fight' : f.room;
    this.t = 0;
    this.end = this.there + (then ? 0.15 : STAY + (calm ? 1.4 : 0));
    [this.line, this.more] = then ? [then.label, den.where()] : TELL[f.room](f);
    this.arrive();
  }

  get label() { return this.then ? this.line : `${this.line}. ${this.more}`; }

  get over() { return this.t >= this.end; }

  step(dt) { this.t += dt; this.arrive(); }

  arrive() {
    if (this.t < this.there && !this.over) return;
    this.den.pos = this.to;
    if (!(this.then ? this.t >= this.there : this.t > this.there + 0.5 || this.calm)) return;
    // A fight comes before what the room turns out to be, which is what stays.
    const { seen } = this.den, had = seen[this.to];
    if (!had || (had === 'foe' && !this.then)) seen[this.to] = this.then ? 'foe' : this.what;
  }

  // at is where they are d of the way there, and which way they face.
  at(d) {
    const { den, from, to } = this, n = Math.max(0, Math.min(to - from, d * (to - from))), i = Math.min(to - 1, from + Math.floor(n)), k = from + n - i;
    if (to === from) return [...den.spot(to), 'down'];
    const [a, b] = den.spot(i), [c, e] = den.spot(i + 1), dx = c - a, dy = e - b;
    return [a + dx * k, b + dy * k, Math.abs(dx) > Math.abs(dy) ? (dx > 0 ? 'right' : 'left') : dy > 0 ? 'down' : 'up'];
  }

  draw(view) {
    const { den, f, what, calm, who } = this, { g, w, h } = view, k = this.t - this.there, walk = k < 0, [x, y, way] = this.at(walk ? this.t / this.there : 1);
    const down = f.end === 'lost' && !this.then && k > 1.1, hide = what === 'trap' && !calm && k > 0.5 && k < 1.1 && Math.floor(k * 20) % 2;
    const face = walk || this.then ? way : what === 'chest' ? 'right' : what === 'lord' ? 'up' : what === 'trap' ? 'left' : 'down';
    const back = walk ? this.at(this.t / this.there - 0.13) : null;
    const [cx, cy] = den.draw(view, who, { x, y, way: face, walk, lit: walk ? Math.min(1, this.t / this.there * 2.5) : 1, hide, down, back, over: {
      calm,
      things: (put) => { if (what === 'chest' && !walk && den.seen[den.pos] !== 'chest') put('room/chest', x + 30, y + 2); },
      act: (g) => {
        if (walk) return;
        if (what === 'trap' && !calm) darts(g, k, x - 160, x, y);
        if (k > 0.4 && what === 'chest') sparkle(g, x + 30, y - 20, k, 16, 60, calm);
        if (k > 0.4 && what === 'lord') sparkle(g, x, y - 36, k, 34, 110, calm);
      },
    } });
    if (what === 'trap' && k > 0.5 && k < 1.8) view.label(`-${f.damage}`, x - cx, y - cy - 32 - (calm ? 0 : (k - 0.5) * 10), HURT, 60, 24);
    // Nothing's given away before they've walked in on it.
    if (!this.then && (k > (calm ? -1 : 0.4) || what === 'found')) den.title(view, this.line, this.more);
    else den.title(view, den.name[0].toUpperCase() + den.name.slice(1), den.where());
    const dark = calm ? 0 : Math.max(what === 'found' ? 1 - this.t / FADE : 0, f.end && !this.then ? 1 - (this.end - this.t) / FADE : 0);
    if (dark > 0) { g.fillStyle = `rgba(10, 12, 20, ${Math.round(Math.min(1, dark) * 6) / 6})`; g.fillRect(0, 0, w, h); }
  }
}

// paint draws a whole dungeon once: flagstones, brick walls and torches.
function paint({ rooms, w, h }, name) {
  const seed = seedOf(name), [floor, wall, cold] = LOOKS[name] || ANY[Math.abs(seed) % ANY.length];
  const open = new Uint8Array(w * h), dig = (x0, y0, x1, y1) => { for (let y = y0; y <= y1; y++) open.fill(1, y * w + x0, y * w + x1 + 1); };
  const fires = [], shade = [];
  rooms.forEach((r, i) => {
    dig(r.x - r.rw, r.y - r.rh, r.x + r.rw, r.y + r.rh);
    for (const s of [-1, 1]) fires.push([i, (r.x + s * Math.max(2, r.rw - 2)) * TILE + 8, (r.y - r.rh) * TILE - 12]);
    shade.push([i, (r.x - r.rw - 1) * TILE, (r.y - r.rh - 2) * TILE, (r.rw * 2 + 3) * TILE, (r.rh * 2 + 4) * TILE]);
    if (!i) return;
    const p = rooms[i - 1], flat = p.y === r.y;
    dig(Math.min(p.x, r.x) - (flat ? 0 : 1), Math.min(p.y, r.y) - (flat ? 1 : 0), Math.max(p.x, r.x) + (flat ? 0 : 1), Math.max(p.y, r.y) + (flat ? 1 : 0));
    // The way there is as dark as the room it leads to.
    if (flat) { const a = r.x > p.x ? p.x + p.rw + 2 : r.x + r.rw + 2; shade.push([i, a * TILE, (r.y - 3) * TILE, TILE * (Math.abs(r.x - p.x) - p.rw - r.rw - 3), 6 * TILE]); }
    else { const a = r.y > p.y ? p.y + p.rh + 2 : r.y + r.rh + 2; shade.push([i, (r.x - 2) * TILE, a * TILE, 5 * TILE, TILE * (Math.abs(r.y - p.y) - p.rh - r.rh - 4)]); }
  });
  const at = (x, y) => x >= 0 && y >= 0 && x < w && y < h && open[y * w + x];
  const c = document.createElement('canvas');
  c.width = w * TILE;
  c.height = h * TILE;
  const g = c.getContext('2d'), im = g.createImageData(c.width, c.height), out = im.data;
  for (let py = 0, i = 0; py < c.height; py++) {
    for (let px = 0; px < c.width; px++, i += 4) {
      const x = px >> 4, y = py >> 4, u = px & 15, v = py & 15, grit = (hash(px, py, 24) - 0.5) * 0.09;
      let tone = null, lit = 0;
      if (at(x, y)) {
        tone = floor;
        lit = 0.82 + hash(x, y, 22) * 0.2 + grit;
        if (u === 0 || v === 0) lit *= 0.72;
        else if (u === 1 || v === 1) lit *= 1.1;
        if (hash(x, y, 23) < 0.12 && Math.abs(u - 8 + Math.round(Math.sin(v * 0.9 + x) * 2)) < 1) lit *= 0.7; // cracked
        if (!at(x, y - 1) && v < 6) lit *= 0.55 + v * 0.07; // in the wall's shadow
      } else if (at(x, y + 1) || at(x, y + 2)) { // a wall's face, two tiles high
        const row = (py >> 3) & 1, bu = (px + row * 8) & 15, down = at(x, y + 1) ? 1 : 0;
        tone = wall;
        lit = (down ? 0.95 : 1.12) + (hash((px + row * 8) >> 4, py >> 3, 25) - 0.5) * 0.2 + grit;
        if (bu === 0 || (py & 7) === 0) lit *= 0.6;
        if (!down && v < 3) lit = 1.75;
        if (down && v > 13) lit *= 0.55;
      } else if (at(x, y - 1) || at(x - 1, y) || at(x + 1, y) || at(x - 1, y + 1) || at(x + 1, y + 1) || at(x - 1, y - 1) || at(x + 1, y - 1) || at(x - 1, y + 2) || at(x + 1, y + 2)) {
        tone = wall;
        lit = 0.5 + grit;
        if ((at(x, y - 1) && v < 2) || (at(x - 1, y) && u < 2) || (at(x + 1, y) && u > 13)) lit = 1.5;
      }
      if (tone) { out[i] = tone[0] * lit; out[i + 1] = tone[1] * lit; out[i + 2] = tone[2] * lit; out[i + 3] = 255; }
    }
  }
  g.putImageData(im, 0, 0);
  // Daylight comes down the stairs at the way in.
  const [r] = rooms, sx = r.x * TILE - 8, sy = (r.y - r.rh) * TILE;
  for (let i = 0; i < 8; i++) {
    g.fillStyle = `rgb(${236 - i * 14}, ${228 - i * 14}, ${196 - i * 10})`;
    g.fillRect(sx - 2, sy - 28 + i * 4, 36, 3);
    g.fillStyle = '#1a1c28';
    g.fillRect(sx - 2, sy - 25 + i * 4, 36, 1);
  }
  return { rooms, w, h, image: c, fires, shade, cold, seed };
}

// lamp is the dark around a hero, with a dithered hole in it.
let lit = null;
function lamp(w, h) {
  if (lit?.width === w && lit.height === h) return lit;
  lit = document.createElement('canvas');
  lit.width = w;
  lit.height = h;
  const g = lit.getContext('2d'), im = g.createImageData(w, h);
  for (let y = 0, i = 0; y < h; y++) for (let x = 0; x < w; x++, i += 4) {
    const far = Math.hypot(x - w / 2, (y - h / 2 - 10) * 1.2) / 175;
    im.data[i] = 10; im.data[i + 1] = 12; im.data[i + 2] = 32;
    im.data[i + 3] = Math.max(0, Math.min(4, Math.floor((far - 0.35) * 4 + (BAYER[(y & 3) * 4 + (x & 3)] + 0.5) / 16))) * 38;
  }
  g.putImageData(im, 0, 0);
  return lit;
}
