// The top-down view: heroes walking the real map, with the camera on yours, or
// on someone else's when you haven't got one. The server decides where everyone
// is, and moves() says so once a tick. This only walks them there.
import { Battle } from './battle.js';
import { Raid } from './raid.js';
import { Spar, facing } from './spar.js';
import { Visit, worthwhile } from './rooms.js';
import { Den, Delving, eventful } from './den.js';
import { Terrain, TILE, CHUNK_PX, DEEP, hash } from './terrain.js';

const still = matchMedia('(prefers-reduced-motion: reduce)');
const JUMP = 60; // tiles: further than this in a tick isn't walking
const SEAT = 16, LEGS = 5; // how far up a rider sits, and how much of a hero is legs
const STEP = [0, 1, 0, 2]; // the walk cycle, as sprite frames
const SHADOW = '#0c161455';
const STALE = 20; // seconds after which a fight is old news
const LULL = 60; // seconds between duels you didn't ask for
const ROW = 3; // tiles from land: any further out and heroes take a boat
// What a world event does to the light, and to the air: how many bits drift by, how
// fast they cross the view each way, in views a second, and their colors.
const OMENS = {
  bloodmoon: { light: '#c8706c', bits: 26, dx: 0.012, dy: -0.05, colors: ['#ff6a50', '#c8303c', '#ffa070'] },
  harvest: { light: '#ffe2a0', bits: 30, dx: 0.05, dy: 0.045, colors: ['#e8a030', '#c85c28', '#ffd860'] },
  tempest: { light: '#b0a0ec', bits: 14, dx: -0.22, dy: 0.16, colors: ['#e4d8ff', '#a890ff', '#ffffff'] },
};
const FLAT = new Set(['prop/flower', 'prop/reeds']); // too low to throw a shadow

export class TopDown {
  constructor(canvas, sprites, map) {
    this.canvas = canvas;
    this.out = canvas.getContext('2d');
    this.art = document.createElement('canvas');
    this.g = this.art.getContext('2d');
    this.sprites = sprites;
    this.land = new Terrain(sprites, map);
    this.state = { weather: 'clear', lead: null, party: [] };
    this.people = new Map(); // by hero key
    this.follow = null;
    this.labels = [];
    this.floats = [];
    this.queue = []; // what to act out next
    this.dueled = -LULL; // when the last duel you didn't ask for took over
    this.show = null;
    this.den = null; // the dungeon the hero we're following is seen in
    this.onchange = () => {}; // a show began or ended, or there's a new one to watch
    this.t = 0;
    this.drops = Array.from({ length: 70 }, () => ({ x: Math.random(), y: Math.random(), v: 0.7 + Math.random() * 0.6 }));
    this.watcher = new ResizeObserver(() => { this.resize(); this.draw(); });
    this.watcher.observe(canvas);
    this.click = (e) => this.press(e);
    canvas.addEventListener('click', this.click);
    this.hide = () => { if (document.hidden) this.skip(); };
    document.addEventListener('visibilitychange', this.hide);
    this.resize();
    let prev = performance.now();
    const loop = (now) => { // the browser stops calling this in a hidden tab
      if (this.stopped) return;
      const dt = Math.min(0.1, (now - prev) / 1000);
      prev = now;
      if (!still.matches || this.floats.length || this.show) this.step(dt);
      requestAnimationFrame(loop);
    };
    requestAnimationFrame(loop);
  }

  stop() {
    this.stopped = true;
    this.watcher.disconnect();
    this.canvas.removeEventListener('click', this.click);
    document.removeEventListener('visibilitychange', this.hide);
  }

  // ---- shows: fights, dungeon rooms and town calls, acted out ----

  get calm() { return still.matches; }

  // busy says something the hero you're following did is being acted out, or about
  // to be. Until it's done, the page shouldn't say how it went.
  get busy() { return !!this.show && this.show.f.key === this.follow || this.queue.length > 0; }

  // fight takes one the game just settled. The followed hero's take over the
  // view; anyone else's is a mark over their head, to press.
  fight(f) {
    if (document.hidden) return;
    const p = this.people.get(f.key);
    if (f.key === this.follow) return this.line({ ...f, ...(f.dungeon && p?.delve && { pos: p.delve.total - p.delve.left + 1, total: p.delve.total }) });
    if (p) p.mark = { f, at: this.clock() };
    setTimeout(() => { if (!this.stopped) this.onchange(); }, STALE * 1000 + 100); // too late to watch by then
    this.onchange();
    if (still.matches && !this.show) this.draw();
  }

  // duel takes a spar between two heroes. The one you follow is always on the left.
  // One you didn't ask for only takes over the view now and then, or anyone could
  // keep you from your own hero. The rest are there to watch, like anyone else's.
  duel(d) {
    if (document.hidden) return;
    let left = d.rival.key === this.follow || !this.people.has(d.key) ? d.rival.key : d.key;
    if (left === this.follow && d.key !== this.state.lead?.key) {
      if (this.clock() - this.dueled < LULL) left = left === d.key ? d.rival.key : d.key;
      else this.dueled = this.clock();
    }
    this.fight(facing(d, left));
  }

  // visit takes a town call. Only the followed hero's are shown.
  visit(e) {
    if (!document.hidden && e.key === this.follow && worthwhile(e)) this.line(e);
  }

  // delve takes a room of a dungeon, once it's settled. Everyone's are noted, so
  // the view knows who's underground if it turns to them.
  delve(e) {
    const p = this.people.get(e.key), total = Math.max(e.rooms || 0, e.left, p?.delve?.name === e.dungeon ? p.delve.total : 0);
    if (p) p.delve = e.end ? null : { name: e.dungeon, left: e.left, total };
    if (!document.hidden && e.key === this.follow && eventful(e)) this.line({ ...e, pos: total - e.left, total });
    else if (still.matches && !this.show) this.draw();
  }

  // raid shows a world boss: one that's risen or is still up, or how it ended.
  raid(e) {
    if (document.hidden) return;
    const eye = this.people.get(this.follow), [x, y] = eye ? this.where(eye) : [250, 250];
    this.line({ ...e, raid: true, key: this.follow, biome: this.land.near(x, y).terrain });
  }

  line(f) {
    this.queue = [...this.queue.slice(-1), { f, at: this.clock() }];
    if (this.show && this.show.f.key !== f.key) this.show = null; // you were watching someone else
    this.next();
  }

  clock() { return performance.now() / 1000; }

  watchable() {
    const fresh = [...this.people.values()].filter((p) => p.mark && p.key !== this.follow && this.clock() - p.mark.at < STALE);
    return fresh.sort((a, b) => b.mark.at - a.mark.at).map((p) => p.mark.f);
  }

  watch(f) {
    if (this.busy) return;
    const p = this.people.get(f.key);
    if (p) p.mark = null;
    this.begin(f);
  }

  begin(f) {
    const p = this.people.get(f.key);
    const who = { key: f.key, cls: p?.cls, race: p?.race, look: p?.look, pet: p?.pet }, calm = still.matches;
    if (f.rival) {
      const r = this.people.get(f.rival.key), at = p || r;
      this.show = new Spar(this.sprites, f, who, { cls: r?.cls, race: r?.race, look: r?.look, key: f.rival.key }, at?.delve ? 'dungeon' : (at && this.land.near(...this.where(at))?.terrain) || 'plains', calm);
    } else if (f.room) {
      if (this.den?.name !== f.dungeon || f.room === 'found') this.den = new Den(this.sprites, f.dungeon, f.total, f.pos - 1);
      this.show = new Delving(this.den, f, who, calm, f.pos);
    } else if (f.rounds) {
      this.show = new Battle(this.sprites, f, who, calm);
      if (f.pos && f.key === this.follow) { // underground, they walk in on it first
        if (this.den?.name !== f.dungeon) this.den = new Den(this.sprites, f.dungeon, f.total, f.pos - 1);
        this.show = new Delving(this.den, f, who, calm, f.pos, this.show);
      }
    } else this.show = f.raid ? new Raid(this.sprites, f, this.party(), calm) : new Visit(this.sprites, f, who, calm);
    this.onchange();
  }

  // party is who's at a raid: the hero you're following, then the strongest.
  party() {
    const all = [...this.people.values()].sort((a, b) => (b.key === this.follow) - (a.key === this.follow) || b.level - a.level);
    return all.map((p) => ({ key: p.key, cls: p.cls, race: p.race, look: p.look }));
  }

  next() {
    if (this.show) return;
    this.queue = this.queue.filter((q) => this.clock() - q.at < STALE);
    const q = this.queue.shift();
    if (q) this.begin(q.f);
    else this.onchange();
  }

  // settle has the view underground when the followed hero is, and out when
  // they're not. It waits for whatever's playing, which may be the way out.
  settle() {
    if (this.busy) return;
    const d = this.people.get(this.follow)?.delve;
    if (!d) this.den = null;
    else if (this.den?.name !== d.name || this.den.total !== d.total || this.den.key !== this.follow) {
      const seen = this.den?.name === d.name && this.den.total === d.total && !this.den.key ? this.den.seen : {};
      this.den = Object.assign(new Den(this.sprites, d.name, d.total, d.total - d.left), { key: this.follow, seen });
    } else this.den.pos = d.total - d.left;
  }

  // skip drops whatever is playing or waiting to.
  skip() {
    this.show = null;
    this.queue = [];
    this.onchange();
  }

  press(e) {
    const box = this.canvas.getBoundingClientRect(), x = (e.clientX - box.left) / this.scale, y = (e.clientY - box.top) / this.scale;
    const hit = this.show ? null : this.marks?.find((m) => Math.abs(m.x - x) < 16 && Math.abs(m.y - y) < 22);
    if (hit) this.watch(hit.f);
  }

  resize() {
    const { clientWidth: cw, clientHeight: ch } = this.canvas;
    this.scale = 2;
    this.dpr = window.devicePixelRatio || 1;
    this.canvas.width = Math.max(1, Math.round(cw * this.dpr));
    this.canvas.height = Math.max(1, Math.round(ch * this.dpr));
    this.w = this.art.width = Math.max(1, Math.ceil(cw / this.scale));
    this.h = this.art.height = Math.max(1, Math.ceil(ch / this.scale));
  }

  set({ weather, winter = false, omen, lead, party }) {
    this.land.freeze(winter);
    this.state = { weather, omen: OMENS[omen] && omen, lead, party };
    const here = new Set();
    for (const p of lead ? [...party, lead] : party) {
      if (!p.x || !p.y) continue; // not on the map until their first tick
      here.add(p.key);
      const known = this.people.get(p.key);
      const delve = p.dungeon ? { name: p.dungeon, left: p.rooms, total: Math.max(p.rooms_total || 0, p.rooms, known?.delve?.name === p.dungeon ? known.delve.total : 0) } : null;
      if (known) Object.assign(known, { name: p.name, cls: p.class, race: p.race, look: p.look, mount: p.mount, pet: p.pet, level: p.level, delve });
      else this.people.set(p.key, { key: p.key, name: p.name, cls: p.class, race: p.race, look: p.look, mount: p.mount, pet: p.pet, level: p.level, delve, from: [p.x, p.y], to: [p.x, p.y], at: 0, secs: 0, dir: 'down', dog: null });
    }
    for (const k of this.people.keys()) if (!here.has(k)) this.people.delete(k);
    this.pick();
    if (still.matches) this.draw();
  }

  // pick says who the camera follows: you, or whoever it was already on, or the
  // highest level around.
  pick() {
    if (this.state.lead && this.people.has(this.state.lead.key)) this.follow = this.state.lead.key;
    else if (!this.people.has(this.follow)) this.follow = [...this.people.values()].sort((a, b) => b.level - a.level)[0]?.key ?? null;
  }

  moves({ secs, heroes }) {
    for (const m of heroes) {
      const p = this.people.get(m.key);
      if (!p) continue;
      const now = this.where(p), dx = m.x - now[0], dy = m.y - now[1];
      const walk = !still.matches && Math.hypot(dx, dy) < JUMP;
      Object.assign(p, { from: walk ? now : [m.x, m.y], to: [m.x, m.y], at: this.t, secs });
      if (dx || dy) p.dir = Math.abs(dx) > Math.abs(dy) ? (dx > 0 ? 'right' : 'left') : dy > 0 ? 'down' : 'up';
      if (!walk) p.dog = null;
    }
    if (still.matches) this.draw();
  }

  float(text) { this.floats.push({ text, age: 0 }); }

  // where is a hero's spot on the map right now, part way through their walk.
  where(p) {
    const f = p.secs ? Math.min(1, (this.t - p.at) / p.secs) : 1;
    return [p.from[0] + (p.to[0] - p.from[0]) * f, p.from[1] + (p.to[1] - p.from[1]) * f];
  }

  walking(p) { return !still.matches && this.t - p.at < p.secs && (p.from[0] !== p.to[0] || p.from[1] !== p.to[1]); }

  step(dt) {
    this.dt = dt;
    this.t += dt;
    for (const f of this.floats) f.age += dt;
    this.floats = this.floats.filter((f) => f.age < 3);
    if (this.show) {
      this.show.step(dt);
      if (this.show.over) { this.show = this.show.then || null; this.next(); }
    }
    this.draw();
  }

  draw() {
    this.labels.length = 0;
    this.g.imageSmoothingEnabled = false;
    this.marks = [];
    this.settle();
    const eye = this.people.get(this.follow);
    if (this.show) this.show.draw(this);
    else if (this.den) this.den.idle(this, eye, eye.name);
    else this.map();
    this.present();
  }

  map() {
    const { g, w, h, land, sprites, t } = this, { lead } = this.state;
    const eye = this.people.get(this.follow), town = land.towns[0] || { x: 250, y: 250 };
    const [ex, ey] = eye ? this.where(eye) : [town.x, town.y];
    // Rounded the way person() rounds a hero, or the two take turns and they shake.
    const cx = Math.round(ex * TILE + 8) - (w >> 1), cy = Math.round(ey * TILE + 4) - (h >> 1);

    const sea = still.matches ? 0 : Math.floor(t * 3) % 4;
    for (let row = Math.floor(cy / 32); row * 32 < cy + h; row++) { // each row shifted, so the waves don't line up
      const off = cx + Math.floor(hash(row, 0, 53) * 32);
      for (let x = -(((off % 32) + 32) % 32); x < w; x += 32) sprites.draw(g, 'ground/water', x, row * 32 - cy + 32, 0, (sea + row & 3));
    }
    const x0 = Math.floor(cx / CHUNK_PX), x1 = Math.floor((cx + w) / CHUNK_PX), y0 = Math.floor(cy / CHUNK_PX), y1 = Math.floor((cy + h) / CHUNK_PX);
    for (let y = y0; y <= y1; y++) for (let x = x0; x <= x1; x++) g.drawImage(land.chunk(x, y), x * CHUNK_PX - cx, y * CHUNK_PX - cy);
    ahead: for (let y = y0 - 1; y <= y1 + 1; y++) for (let x = x0 - 1; x <= x1 + 1; x++) if (!land.has(x, y)) { land.chunk(x, y); break ahead; } // one a frame, before it's needed

    // Whatever would hide the hero we're following goes see-through.
    const hides = (px, py, s) => eye && py > h / 2 + 8 && py - s.h < h / 2 + 4 && Math.abs(px - w / 2) < s.w / 2 + 6;
    const things = []; // drawn from the back forward: { y, draw }
    for (let y = Math.floor(cy / TILE) - 1; y < (cy + h) / TILE + 4; y++) {
      for (let x = Math.floor(cx / TILE) - 3; x < (cx + w) / TILE + 3; x++) {
        const name = land.prop(x, y);
        if (!name) continue;
        const built = land.built.has(`${x},${y}`), s = sprites.get(name);
        const px = x * TILE + 8 + (built ? 0 : (hash(x, y, 51) - 0.5) * 7) - cx, py = y * TILE + 14 + (built ? 0 : (hash(x, y, 52) - 0.5) * 5) - cy;
        const afloat = land.cell(x, y).ground === 'water';
        things.push({ y: py, draw: () => { if (afloat) this.foam(px, py, s.w); else if (!FLAT.has(name)) this.shadow(px, py, s.w); g.globalAlpha = hides(px, py, s) ? 0.45 : 1; if (land.winter && !afloat) g.drawImage(sprites.snowy(name), Math.round(px - s.w / 2), Math.round(py + 1 - s.h)); else sprites.draw(g, name, px - s.w / 2, py + 1); g.globalAlpha = 1; } });
      }
    }
    for (const p of this.people.values()) this.person(p, cx, cy, things);
    if (!still.matches) this.sea(cx, cy, things);
    things.sort((a, b) => a.y - b.y);
    for (const o of things) o.draw();

    for (const o of land.towns) {
      const x = o.x * TILE + 8 - cx, y = (o.y - 10) * TILE - cy;
      if (x > -60 && x < w + 60 && y > 0 && y < h + 20) this.label(o.name, x, y, '#ffe890', 140, 15);
    }
    this.sky(this.state.weather);
    this.omen(this.state.omen);
    for (const f of this.floats) this.label(f.text, w / 2, h / 2 - 44 - f.age * 6, '#ffe28a', 160, 20);
  }

  // each calls fn for every square of the map in view, size tiles a side.
  each(size, cx, cy, fn) {
    const s = size * TILE;
    for (let y = Math.floor(cy / s); y * s < cy + this.h; y++) for (let x = Math.floor(cx / s); x * s < cx + this.w; x++) fn(x, y);
  }

  // sea is what moves on open water: crests, fish, gulls and whales. When and
  // where comes from the clock and fixed noise, so there's nothing to keep.
  sea(cx, cy, things) {
    const { g, land, sprites, t } = this;
    // turn is one square's go at something that lasts secs and comes round every
    // so often: how far through it is and its tile, somewhere new each time.
    const turn = (x, y, size, every, secs, seed, deep) => {
      const at = t / every + hash(x, y, seed), n = Math.floor(at), f = (at - n) * every / secs;
      if (f >= 1) return null;
      const mx = x * size + Math.floor(hash(x, y, seed + n * 7) * size), my = y * size + Math.floor(hash(x, y, seed + n * 7 + 1) * size);
      return land.depth(mx, my) >= deep && !land.prop(mx, my) ? { f, x: mx * TILE + 8 - cx, y: my * TILE + 8 - cy, left: hash(x, y, seed + n) < 0.5 } : null;
    };
    this.each(4, cx, cy, (x, y) => {
      const c = turn(x, y, 4, 4.5, 2.6, 81, 2);
      if (!c) return;
      const wide = Math.round(Math.sin(c.f * Math.PI) * 9), at = Math.round(c.x + c.f * 6);
      g.fillStyle = '#d4f0ec';
      g.fillRect(at - wide, c.y, wide * 2, 1);
      g.fillStyle = '#8ccce0';
      g.fillRect(at - wide - 2, c.y + 1, wide * 2 + 1, 1);
    });
    this.each(11, cx, cy, (x, y) => {
      const c = turn(x, y, 11, 11, 1.1, 83, 2);
      if (!c) return;
      const go = (c.f - 0.5) * 22 * (c.left ? -1 : 1), up = Math.sin(c.f * Math.PI) * 13;
      things.push({ y: c.y, draw: () => {
        g.fillStyle = '#d4f0ec';
        for (const side of [-1, 1]) if (side < 0 ? c.f < 0.4 : c.f > 0.7) g.fillRect(Math.round(c.x + side * 11 * (c.left ? -1 : 1)) - 4, c.y, 8, 1);
        this.figure('sea/fish', Math.round(c.x + go), Math.round(c.y - up), !c.left, c.f < 0.5 ? 0 : 1, 0);
      } });
    });
    this.each(26, cx, cy, (x, y) => {
      const c = turn(x, y, 26, 47, 5, 87, DEEP);
      if (!c) return;
      const tail = c.f > 0.6, f = tail ? (c.f - 0.6) / 0.4 : c.f / 0.6, sunk = Math.round((1 - Math.sin(f * Math.PI)) * 23);
      things.push({ y: c.y, draw: () => {
        this.figure('sea/whale', c.x, c.y, !c.left, tail ? 1 : 0, Math.max(1, sunk));
        if (tail || f < 0.35 || f > 0.75) return;
        g.fillStyle = '#e8f8f4';
        for (let i = 0; i < 9; i++) g.fillRect(Math.round(c.x + (hash(i, Math.floor(t * 8)) - 0.5) * 12), c.y - 22 + sunk - (i * 2), 2, 2);
      } });
    });
    this.each(30, cx, cy, (x, y) => {
      const mx = x * 30 + 8 + Math.floor(hash(x, y, 91) * 14), my = y * 30 + 8 + Math.floor(hash(x, y, 92) * 14), a = t * 0.35 + hash(x, y, 93) * 6;
      if (land.depth(mx, my) < 2) return;
      const gx = Math.round(mx * TILE - cx + Math.cos(a) * 90), gy = Math.round(my * TILE - cy + Math.sin(a) * 50);
      things.push({ y: 1e5, draw: () => { this.shadow(gx, gy + 34, 12); this.figure('sea/gull', gx, gy, Math.sin(a) < 0, Math.sin(t * 0.7 + mx) > 0.2 ? 0 : Math.floor(t * 5) % 2, 0); } });
    });
  }

  // foam is the water breaking around something that stands in it.
  foam(x, y, wide) {
    const { g } = this, half = Math.floor(wide / 2) + (still.matches ? 0 : Math.floor(this.t * 1.5 + x) % 2);
    g.fillStyle = '#d4f0ec';
    g.fillRect(Math.round(x) - half, Math.round(y) - 1, half * 2, 3);
    g.fillRect(Math.round(x) - half + 3, Math.round(y) + 2, half * 2 - 6, 1);
  }

  // boat draws a hero rowing: the far side, them, then the near side.
  boat(p, x, y, walk) {
    const { g, sprites, t } = this, side = p.dir === 'left' || p.dir === 'right', name = side ? 'boat/side' : 'boat/end', s = sprites.get(name);
    const bob = still.matches ? 0 : Math.round(Math.sin(t * 2.2 + x)), oars = walk ? Math.floor(t * 2.5) % 2 : 0, bottom = y + 6 + bob;
    g.fillStyle = '#d4f0ec';
    if (walk) for (let i = 1; i < 4; i++) {
      const back = { left: [i * 7 + 14, 0], right: [-i * 7 - 14, 0], up: [0, i * 4 + 3], down: [0, -i * 4 - 14] }[p.dir], half = 9 - i * 2;
      if (side) { g.fillRect(x + back[0] - half, y + 3 - i, half * 2, 1); g.fillRect(x + back[0] - half, y + 4 + i, half * 2, 1); } else g.fillRect(x - half - i * 2, y + 3 + back[1], half * 2 + i * 4, 1);
    }
    g.fillRect(x - (side ? 18 : 10), y + 5, side ? 36 : 20, 2);
    this.figure(name, x, bottom, p.dir === 'right', oars * 2, 0);
    this.figure(this.walker(p, p.dir), x, bottom - s.h + 20, p.dir === 'right', 0, 0);
    this.figure(name, x, bottom, p.dir === 'right', oars * 2 + 1, 0);
  }

  // ride draws a hero on their mount: its far side, them from the waist up, then
  // the near side.
  ride(p, x, y, step, wet) {
    const { g } = this, dir = p.dir === 'right' ? 'left' : p.dir, name = `mount/${p.mount}/${dir}`, flip = p.dir === 'right', up = y - SEAT - (step ? 1 : 0) + wet;
    this.figure(name, x, y, flip, step * 2, wet);
    g.save();
    g.beginPath(); g.rect(x - 40, up - 60, 80, 60); g.clip();
    this.figure(this.walker(p, p.dir), x, up + LEGS, flip, 0, 0);
    g.restore();
    this.figure(name, x, y, flip, step * 2 + 1, wet);
  }

  person(p, cx, cy, things) {
    const { g, w, h, sprites, t } = this, { lead } = this.state;
    const [mx, my] = this.where(p), x = Math.round(mx * TILE + 8 - cx), y = Math.round(my * TILE + 12 - cy);
    if (x < -40 || x > w + 40 || y < -10 || y > h + 50) { p.dog = null; return; }
    const mine = p.key === lead?.key, down = mine && lead.hp === 0, away = mine && !lead.online;
    if (p.delve) { // somebody else's: all there is to see up here is the way down
      things.push({ y, draw: () => sprites.draw(g, 'cave', x - 23, y + 1) });
      this.label(p.name, x, y - 42, '#ffffff', 80, 12, 1);
      if (p.mark && this.clock() - p.mark.at < STALE) { this.marks.push({ x, y: y - 24, f: p.mark.f }); things.push({ y: 1e6, draw: () => sprites.draw(g, 'fight', x - 8, y - 52) }); }
      return;
    }
    const deep = this.land.depth(Math.round(mx), Math.round(my)), wet = deep > 0, rows = deep >= ROW, walk = this.walking(p);
    const rides = !down && !rows && this.sprites.get(`mount/${p.mount}/down`), high = rides ? 13 : 0; // how much further up their head is
    if (p.pet && !down) {
      const back = { left: [18, 0], right: [-18, 0], up: [-13, 6], down: [13, -6] }[p.dir].map((v) => (rows ? v * 2 : v));
      const goal = [mx * TILE + back[0], my * TILE + back[1]], k = still.matches || !p.dog ? 1 : Math.min(1, (this.dt || 0) * 5);
      p.dog = p.dog ? [p.dog[0] + (goal[0] - p.dog[0]) * k, p.dog[1] + (goal[1] - p.dog[1]) * k] : goal;
      const dx = Math.round(p.dog[0] + 8 - cx), dy = Math.round(p.dog[1] + 12 - cy);
      things.push({ y: dy, draw: () => { if (!wet) this.shadow(dx, dy, 18); this.figure(`pet/${p.pet}`, dx, dy, p.dir === 'right', walk ? Math.floor(t * 6) % 2 : 0, wet ? 4 : 0); } });
    }
    things.push({ y: y + 0.5, draw: () => {
      g.globalAlpha = away ? 0.6 : 1;
      if (!wet) this.shadow(x, y, rides ? 38 : 20);
      if (rows && !down) this.boat(p, x, y, walk);
      else if (rides) this.ride(p, x, y, walk ? STEP[Math.floor(t * 7) % 4] : 0, wet ? 9 : 0);
      else if (down) this.figure('grave', x, y, false, 0, 0);
      else this.figure(this.walker(p, p.dir), x, y, p.dir === 'right', walk ? STEP[Math.floor(t * 6) % 4] : 0, wet ? 9 : 0);
      g.globalAlpha = 1;
    } });
    this.label(p.name, x, y - 32 - high, mine ? '#ffd98a' : '#ffffff', 80, mine ? 15 : 12, mine ? 0 : 1);
    if (p.mark && this.clock() - p.mark.at < STALE) {
      const my2 = y - 50 - high - (still.matches ? 0 : Math.round(Math.abs(Math.sin(t * 4)) * 3));
      this.marks.push({ x, y: y - 24, f: p.mark.f });
      things.push({ y: 1e6, draw: () => sprites.draw(g, 'fight', x - 8, my2 + 8) });
    }
    if (away) this.label('z', x + 12 + Math.sin(t * 2), y - 24 - high - (t * 3) % 6, '#ffffff', 20, 14);
  }

  walker(who, dir) { return this.sprites.hero(who, dir === 'right' ? 'left' : dir); }

  // fighter draws a hero ready for a fight, from the world's sprite pack if it
  // covers them. blow is how far through their own attack they are, 0 to 1, and
  // null between attacks. t is the scene's clock, or null to hold still.
  fighter(who, x, y, flip, blow, t) {
    const { g, sprites } = this, { pack } = sprites, hero = pack?.heroes[sprites.job(who.cls)];
    if (!hero) return this.figure(sprites.hero(who, 'battle'), x, y, flip, blow !== null && blow > 0.3 && blow < 0.8 ? 1 : 0, 0);
    const { frame, anchor, animations } = pack, hit = blow !== null && animations.attack, a = hit || animations.idle;
    const n = hit ? Math.floor(blow * a.frames) : t === null ? 0 : Math.floor(t * a.fps), f = !hit && a.loop ? n % a.frames : Math.min(n, a.frames - 1);
    const { width: w, height: h } = frame, k = hero.scale;
    g.save();
    g.translate(x, y + 1);
    if (flip) g.scale(-1, 1);
    g.drawImage(hero.image, f * w, a.row * h, w, h, Math.round(-anchor.x * k), Math.round(-(anchor.y + 1) * k), Math.round(w * k), Math.round(h * k));
    g.restore();
  }

  // figure draws a sprite standing at (x, y), turned around if flip, and sunk
  // that many pixels into water.
  figure(name, x, y, flip, frame, sunk) {
    const { g, sprites } = this, s = sprites.get(name);
    if (!s) return;
    g.save();
    g.translate(x, y + sunk);
    if (flip) g.scale(-1, 1);
    if (sunk) { g.beginPath(); g.rect(-s.w, -s.h, s.w * 2, s.h - sunk); g.clip(); }
    sprites.draw(g, name, -(s.w >> 1), 1, 0, frame);
    g.restore();
    if (sunk) { g.fillStyle = '#d4f0ec'; g.fillRect(x - (s.w >> 1), y, s.w, 1); }
  }

  shadow(x, y, wide) {
    const { g } = this, half = Math.floor(wide * 0.42);
    x = Math.round(x); y = Math.round(y);
    g.fillStyle = SHADOW;
    g.fillRect(x - half, y - 2, half * 2, 3);
    g.fillRect(x - half + 2, y - 3, half * 2 - 4, 5);
  }

  sky(kind) {
    const { g, w, h, t } = this;
    if (kind === 'storm' || kind === 'rain') { g.fillStyle = kind === 'storm' ? '#1c243380' : '#1c2c4840'; g.fillRect(0, 0, w, h); }
    if (kind === 'fog') { g.fillStyle = '#dfe6e24d'; g.fillRect(0, 0, w, h); for (let i = 0; i < 4; i++) g.fillRect(0, Math.round(h * (0.1 + i * 0.25) + Math.sin(t * 0.4 + i) * 4), w, 18); }
    if (kind !== 'rain' && kind !== 'storm' && kind !== 'snow') return;
    const snow = kind === 'snow', big = snow && this.land.winter; // on white ground a flake needs its shadow
    g.fillStyle = snow ? '#ffffffdd' : '#bcd8ec99';
    for (const d of this.drops) {
      const y = (d.y + t * d.v * (snow ? 0.12 : 1.4)) % 1, x = (d.x + (snow ? Math.sin(t + d.y * 9) * 0.01 : -t * 0.12 * d.v)) % 1;
      const px = Math.round((x < 0 ? x + 1 : x) * w), py = Math.round(y * h);
      if (big) { g.fillStyle = '#7f9ac4'; g.fillRect(px, py + 1, 2, 2); g.fillStyle = '#ffffff'; }
      g.fillRect(px, py, big ? 2 : 1, big ? 2 : snow ? 1 : 4);
    }
  }

  // omen turns the light for a world event, with embers, leaves or falling stars in it.
  omen(kind) {
    const { g, w, h, t } = this, o = OMENS[kind];
    if (!o) return;
    g.globalCompositeOperation = 'multiply';
    g.fillStyle = o.light;
    g.fillRect(0, 0, w, h);
    g.globalCompositeOperation = 'source-over';
    const wrap = (n) => ((n % 1) + 1) % 1;
    for (let i = 0; i < o.bits; i++) {
      const pace = 0.7 + hash(i, 3, 101) * 0.6, sway = kind === 'tempest' ? 0 : Math.sin(t * 1.3 + i) * 0.012;
      const x = Math.round(wrap(hash(i, 1, 101) + t * o.dx * pace + sway) * (w + 40)) - 20, y = Math.round(wrap(hash(i, 2, 101) + t * o.dy * pace) * (h + 40)) - 20;
      g.fillStyle = o.colors[i % o.colors.length];
      if (kind === 'harvest') { const flat = Math.sin(t * 2 + i * 2) > 0; g.fillRect(x, y, flat ? 4 : 2, flat ? 2 : 3); g.fillRect(x + 1, y - 1, 2, 1); }
      else if (kind === 'tempest') { g.fillRect(x - 1, y - 1, 3, 3); for (let n = 1; n < 6; n++) { g.globalAlpha = 0.7 - n * 0.12; g.fillRect(x + n * 3, y - n * 2, 3, 1); } g.globalAlpha = 1; }
      else g.fillRect(x, y, i % 3 ? 1 : 2, i % 3 ? 2 : 2);
    }
  }

  // label queues text for present: x, y and max width in art pixels, size in
  // screen pixels. A yielding one is left out if it would cover another.
  label(text, x, y, color, max, size, yields = 0, align = 'center') { this.labels.push({ text, x, y, color, max, size, yields, align }); }

  // present blows the art up in whole pixels and writes the names over it at the
  // screen's own resolution, so any alphabet stays readable.
  present() {
    const { out, canvas, art, dpr } = this, k = this.scale * dpr, taken = [];
    out.imageSmoothingEnabled = false;
    out.drawImage(art, 0, 0, art.width * k, art.height * k);
    out.lineJoin = 'round';
    for (const l of this.labels.sort((a, b) => a.yields - b.yields)) {
      out.font = `600 ${l.size * dpr}px system-ui, sans-serif`;
      let text = String(l.text ?? '');
      if (out.measureText(text).width > l.max * k) {
        while (text && out.measureText(`${text}…`).width > l.max * k) text = text.slice(0, -1);
        text += '…';
      }
      const wide = out.measureText(text).width, edge = 4 * dpr;
      const left = l.align === 'left' ? l.x * k : l.align === 'right' ? l.x * k - wide : Math.max(edge, Math.min(canvas.width - wide - edge, l.x * k - wide / 2));
      const y = l.y * k, box = [left, y - l.size * dpr, left + wide, y + 3 * dpr];
      if (l.yields && taken.some((b) => box[0] < b[2] && box[2] > b[0] && box[1] < b[3] && box[3] > b[1])) continue;
      taken.push(box);
      out.textAlign = 'left';
      out.lineWidth = 3 * dpr;
      out.strokeStyle = '#0d1615cc';
      out.strokeText(text, left, y);
      out.fillStyle = l.color;
      out.fillText(text, left, y);
    }
  }
}
