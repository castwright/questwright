// Draws the top-down view's placeholder art. It runs in the generator's browser
// (see main.go), never on the play page: what ships is the sheets it makes.
// Everything is modelled from shaded shapes, in code, and is CC0.
const mk = (w, h) => { const c = document.createElement('canvas'); c.width = w; c.height = h; return c; };
const hash = (x, y = 0, s = 0) => { let n = Math.imul(x | 0, 374761393) + Math.imul(y | 0, 668265263) + Math.imul(s, 1274126177) | 0; n = Math.imul(n ^ (n >>> 13), 1274126177); return ((n ^ (n >>> 16)) >>> 0) / 4294967296; };
const BAYER = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5].map((v) => (v + 0.5) / 16 - 0.5);
const bay = (x, y) => BAYER[(y & 3) * 4 + (x & 3)];
const lerp = (a, b, t) => a + (b - a) * t;
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
const noise = (x, y, s) => { const a = Math.floor(x), b = Math.floor(y), u = x - a, v = y - b, e = u * u * (3 - 2 * u), f = v * v * (3 - 2 * v); return lerp(lerp(hash(a, b, s), hash(a + 1, b, s), e), lerp(hash(a, b + 1, s), hash(a + 1, b + 1, s), e), f); };

// Px: a small picture built from lit, dithered solids. Ramps run dark to light.
// zoom draws a shape at another size, and dyes swaps its colors as it's baked,
// so one body can be several creatures.
let zoom = 1, dyes = {};
const L = [-0.5, -0.68, 0.54];
class Px {
  constructor(w, h) { this.z = zoom; this.w = Math.ceil(w * zoom); this.h = Math.ceil(h * zoom); this.d = new Array(this.w * this.h).fill(null); }
  set(x, y, c) { x |= 0; y |= 0; if (x >= 0 && y >= 0 && x < this.w && y < this.h) this.d[y * this.w + x] = c; return this; }
  lit(x, y, nx, ny, nz, r) { const t = clamp((nx * L[0] + ny * L[1] + nz * L[2]) * 0.62 + 0.42, 0, 0.999); this.set(x, y, r[clamp(Math.floor(t * r.length + bay(x, y) * 0.75), 0, r.length - 1)]); }
  cap(x1, y1, x2, y2, r1, r2, ramp) { // a tapered limb; a ball when both ends meet
    [x1, y1, x2, y2, r1, r2] = [x1, y1, x2, y2, r1, r2].map((v) => v * this.z);
    const R = Math.max(r1, r2) + 1, dx = x2 - x1, dy = y2 - y1, len = dx * dx + dy * dy || 1;
    for (let y = Math.floor(Math.min(y1, y2) - R); y <= Math.max(y1, y2) + R; y++) for (let x = Math.floor(Math.min(x1, x2) - R); x <= Math.max(x1, x2) + R; x++) {
      const t = clamp(((x - x1) * dx + (y - y1) * dy) / len, 0, 1), r = lerp(r1, r2, t), ox = (x - x1 - dx * t) / r, oy = (y - y1 - dy * t) / r, d = ox * ox + oy * oy;
      if (d <= 1) this.lit(x, y, ox, oy, Math.sqrt(1 - d), ramp);
    }
    return this;
  }
  ell(cx, cy, rx, ry, ramp) {
    [cx, cy, rx, ry] = [cx, cy, rx, ry].map((v) => v * this.z);
    for (let y = Math.floor(cy - ry); y <= cy + ry; y++) for (let x = Math.floor(cx - rx); x <= cx + rx; x++) {
      const ox = (x - cx) / rx, oy = (y - cy) / ry, d = ox * ox + oy * oy;
      if (d <= 1) this.lit(x, y, ox, oy, Math.sqrt(1 - d), ramp);
    }
    return this;
  }
  poly(p, ramp, f = 0.6) { // f: brightness, or a function of position
    p = p.map((q) => q.map((v) => v * this.z));
    const ys = p.map((q) => q[1]);
    for (let y = Math.floor(Math.min(...ys)); y <= Math.max(...ys); y++) {
      const xs = [];
      p.forEach((a, i) => { const b = p[(i + 1) % p.length], c = y + 0.5; if ((a[1] <= c) !== (b[1] <= c)) xs.push(a[0] + (c - a[1]) / (b[1] - a[1]) * (b[0] - a[0])); });
      xs.sort((a, b) => a - b);
      for (let i = 0; i + 1 < xs.length; i += 2) for (let x = Math.round(xs[i]); x < Math.round(xs[i + 1]); x++) {
        const t = typeof f === 'function' ? f(x / this.z, y / this.z) : f;
        this.set(x, y, ramp[clamp(Math.floor(t * ramp.length + bay(x, y) * 0.6), 0, ramp.length - 1)]);
      }
    }
    return this;
  }
  box(x, y, w, h, c) { const z = this.z; if (z !== 1) { x = Math.round(x * z); y = Math.round(y * z); w = Math.max(1, Math.round(w * z)); h = Math.max(1, Math.round(h * z)); } for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) this.set(x + i, y + j, c); return this; }
  edge(c = '#16161f') {
    const s = this.d.slice(), at = (x, y) => x >= 0 && y >= 0 && x < this.w && y < this.h && s[y * this.w + x];
    for (let y = 0; y < this.h; y++) for (let x = 0; x < this.w; x++) if (!at(x, y) && (at(x - 1, y) || at(x + 1, y) || at(x, y - 1) || at(x, y + 1))) this.set(x, y, c);
    return this;
  }
  bake() {
    const c = mk(this.w, this.h), g = c.getContext('2d');
    this.d.forEach((v, i) => { if (v) { g.fillStyle = dyes[v] || v; g.fillRect(i % this.w, i / this.w | 0, 1, 1); } });
    return c;
  }
}
const flip = (c) => { const o = mk(c.width, c.height), g = o.getContext('2d'); g.translate(c.width, 0); g.scale(-1, 1); g.drawImage(c, 0, 0); return o; };

const R = {
  skin: ['#8a4a34', '#c47a52', '#eaa878', '#ffd2a4'], steel: ['#39465a', '#66788c', '#a2b2bc', '#dfe8e6', '#ffffff'],
  red: ['#6e1f2c', '#a8323a', '#dc5748', '#f79070'], blue: ['#1e2a66', '#33489c', '#5676d0', '#92b4f2'], green: ['#1d4a34', '#2f7442', '#58a350', '#98d070'],
  cream: ['#8c7a68', '#c0ae90', '#e8dcbc', '#fffaf0'], gold: ['#7a4a1c', '#b87828', '#f0b444', '#ffe890'], brown: ['#3a2420', '#603c2c', '#8c5c3a', '#bc8850'],
  leaf: ['#12382c', '#1c5636', '#2f7c3e', '#58a648', '#94d060'], pine: ['#10302e', '#1a4c40', '#2c6e50', '#4c9662', '#e4f0ee'], rock: ['#38344a', '#565468', '#7c7c8c', '#a8aab2', '#dadcd8'],
  orc: ['#24402c', '#3e6a38', '#6a9a48', '#a4ca68'], fur: ['#262838', '#40465c', '#667088', '#98a4b4', '#ccd6da'], crab: ['#641c30', '#a4303a', '#e05a40', '#ff9c64', '#ffd4a0'],
  krak: ['#301a4a', '#542a6e', '#8a4290', '#c468a4', '#f4a4bc'], wisp: ['#2a6a80', '#48b0a8', '#98f0c8', '#f0ffe8'], bone: ['#6c6458', '#a89c84', '#dcd4b8', '#fffff0'],
};

// Heroes on the map: front, back and side, two steps each.
const LOOK = {
  adventurer: { cloth: R.fur, trim: '#b87828', hair: R.brown },
  fighter: { cloth: R.steel, trim: '#dc5748', hair: R.steel, plume: 1 }, wizard: { cloth: R.blue, trim: '#f0b444', hair: R.brown, hat: R.blue },
  ranger: { cloth: R.green, trim: '#8c5c3a', hair: R.green, hood: 1 }, cleric: { cloth: R.cream, trim: '#f0b444', hair: R.gold },
  rogue: { cloth: R.brown, trim: '#dc5748', hair: R.fur, hood: 1 }, bard: { cloth: R.red, trim: '#ffe890', hair: R.brown, hat: R.red, flat: 1 }, keeper: { cloth: R.cream, trim: '#8c5c3a', hair: R.brown },
};
LOOK.shopkeep = { cloth: R.green, trim: '#f0b444', hair: R.fur }; LOOK.priest = { cloth: R.cream, trim: '#5676d0', hair: R.bone };
function walker(cls) {
  const k = LOOK[cls], S = k.skin || R.skin, H = k.hair, C = k.cloth, out = {};
  for (const dir of ['down', 'up', 'left']) out[dir] = [0, 1, 2].map((f) => {
    const p = new Px(20, 27), side = dir === 'left', a = f === 1 ? 1 : 0, b = f === 2 ? 1 : 0;
    if (side) { p.box(8 - (f ? 2 : 0), 21, 3, 4 - b, '#3a2420'); p.box(10 + (f ? 1 : 0), 21, 3, 4 - a, '#603c2c'); } else { p.box(6, 21, 3, 4 - a, '#603c2c'); p.box(11, 21, 3, 4 - b, '#3a2420'); }
    p.ell(9.5, 18, side ? 3.8 : 5, 5, C).box(side ? 6 : 5, 19, side ? 8 : 10, 1, k.trim);
    if (side) p.cap(10, 16, 9 + (a - b) * 2, 20, 1.5, 1.5, C).box(9 + (a - b) * 2, 20, 2, 2, S[2]);
    else { p.cap(4, 16, 4, 19 - a, 1.5, 1.5, C).cap(15, 16, 15, 19 - b, 1.5, 1.5, C); p.box(3, 20 - a, 2, 2, S[2]).box(14, 20 - b, 2, 2, S[2]); }
    p.ell(9.5, 9, 6, 5.8, H);
    if (dir === 'down') { p.box(6, 9, 8, 5, S[2]).box(7, 9, 6, 1, S[3]).box(7, 10, 1, 3, '#16161f').box(12, 10, 1, 3, '#16161f'); if (k.plume) p.box(5, 8, 10, 1, '#f0b444'); }
    if (side) { p.box(4, 9, 6, 5, S[2]).box(5, 10, 1, 3, '#16161f'); if (k.plume) p.box(4, 8, 9, 1, '#f0b444'); }
    if (k.plume) p.cap(9.5, 3, side ? 15 : 9.5, side ? 5 : 1.5, 2, 1.6, R.red);
    if (k.hat) k.flat ? p.ell(9.5, 5, 8, 2.4, k.hat).ell(9.5, 3.5, 4.5, 2.5, k.hat).box(6, 5, 8, 1, k.trim) : p.ell(9.5, 7, 8, 2, k.hat).poly([[5, 7], [side ? 13 : 10, 0], [15, 7]], k.hat, (x) => 1 - (x - 4) / 12).box(6, 6, 8, 1, k.trim);
    return p.edge().bake();
  });
  out.right = out.left.map(flip);
  return out;
}

// Heroes in battle, facing right, with a second frame for the swing.
function fighterFor(cls, swing) {
  const k = LOOK[cls], p = new Px(58, 56), C = k.cloth, S = R.skin, x = 24, arm = swing ? [38, 28] : [33, 35];
  if (cls === 'fighter') p.poly([[18, 24], [7, swing ? 40 : 46], [17, 48], [24, 30]], R.red, (a, b) => 0.9 - (b - 22) / 34);
  p.cap(x - 3, 38, x - (swing ? 9 : 5), 50, 3.4, 2.8, R.brown).cap(x + 3, 38, x + (swing ? 9 : 5), 50, 3.6, 2.8, R.brown);
  p.cap(x - (swing ? 9 : 5), 51, x - (swing ? 6 : 2), 52, 2.2, 2, R.brown).cap(x + (swing ? 9 : 5), 51, x + (swing ? 13 : 9), 52, 2.2, 2, R.brown);
  if (cls === 'wizard' || cls === 'cleric') p.poly([[17, 30], [31, 30], [35, 49], [13, 49]], C, (a) => 0.95 - Math.abs(a - 20) / 17).box(13, 47, 22, 1, k.trim);
  p.ell(x, 31, 8, 9, C).box(x - 7, 37, 14, 2, k.trim);
  p.ell(x + 1, 15, 8.5, 8.5, k.hair).ell(x + 4, 17, 5.4, 5.2, S).box(x + 5, 15, 1, 4, '#16161f').box(x + 9, 15, 1, 3, '#16161f');
  if (k.plume) p.ell(x, 12, 9, 6.5, R.steel).box(x - 7, 14, 17, 2, '#f0b444').cap(x - 2, 5, x - 13, 12, 3.4, 1.8, R.red);
  if (k.hood) p.cap(x - 4, 9, x - 6, 20, 4.5, 3.5, k.hair).cap(x - 2, 8, x + 5, 9, 4, 3, k.hair);
  if (k.hat) p.ell(x + 1, 11, 13, 3.2, k.hat).poly([[x - 7, 11], [x - 6, 0], [x + 9, 11]], k.hat, (a) => 0.95 - (a - x + 7) / 22).box(x - 6, 9, 14, 2, k.trim);
  const [ax, ay] = arm;
  if (cls === 'fighter') swing ? p.poly([[ax, ay - 3], [57, ay - 4], [57, ay - 1], [ax, ay + 1]], R.steel, 0.85) : p.poly([[ax - 1, ay], [ax + 7, 6], [ax + 11, 6], [ax + 3, ay]], R.steel, (a, b) => (a - ax) * 0.1 + 0.4);
  if (cls === 'wizard') p.cap(ax + 2, swing ? 8 : 14, ax + 2, 50, 1.2, 1.2, R.brown).ell(ax + 2, swing ? 7 : 12, 4, 4, R.wisp);
  if (cls === 'cleric') p.cap(ax, ay, ax + (swing ? 14 : 6), swing ? ay - 2 : 17, 1.3, 1.3, R.brown).ell(ax + (swing ? 15 : 7), swing ? ay - 2 : 15, 4, 4, R.gold);
  if (cls === 'ranger') { for (let a = -1.25; a <= 1.25; a += 0.03) p.box(ax + 1 + Math.cos(a) * 7, ay - 5 + Math.sin(a) * 16, 2, 2, R.brown[2]); for (let i = -14; i < 15; i++) p.set(ax + 3 - (swing ? 0 : (14 - Math.abs(i)) * 0.4), ay - 5 + i, '#fffaf0'); }
  p.cap(x + 2, 28, ax, ay, 3, 2.4, C).ell(ax + 1, ay, 2.5, 2.5, S);
  if (cls === 'fighter' && !swing) p.ell(x - 4, 34, 6, 8, R.blue).ell(x - 4, 34, 2, 2, R.gold);
  return p.edge().bake();
}

const FOES = {
  orc() {
    const p = new Px(80, 78), O = R.orc;
    p.cap(32, 52, 27, 71, 7, 6, O).cap(50, 52, 56, 71, 7, 6, O).cap(24, 73, 21, 73, 4, 3, R.brown).cap(54, 73, 50, 73, 4, 3, R.brown);
    p.poly([[14, 6], [20, 3], [27, 40], [22, 42]], R.brown, 0.6).poly([[17, 5], [6, 0], [1, 10], [5, 22], [19, 16]], R.steel, (x) => 0.95 - x / 26).poly([[21, 6], [28, 3], [27, 15], [22, 14]], R.steel, 0.3);
    p.cap(56, 34, 67, 50, 7, 5, O).ell(41, 40, 17, 16, O).poly([[26, 50], [57, 50], [54, 62], [41, 66], [29, 62]], R.brown, (x) => 0.85 - (x - 24) / 45).box(26, 49, 31, 3, '#b87828').box(38, 48, 6, 5, '#ffe890');
    p.poly([[26, 27], [32, 24], [57, 48], [52, 50]], R.brown, 0.75).cap(28, 33, 24, 42, 7, 5, O).ell(24, 43, 5, 5, O).ell(26, 28, 8, 6, R.steel);
    p.poly([[25, 15], [16, 9], [28, 22]], O, 0.6).poly([[50, 14], [60, 8], [50, 22]], O, 0.4).ell(38, 18, 12, 12, O).ell(34, 25, 8, 5, O);
    p.box(29, 16, 5, 2, '#ffe890').box(30, 16, 2, 2, '#dc3030').box(39, 16, 5, 2, '#ffe890').box(40, 16, 2, 2, '#dc3030').box(28, 14, 7, 1, '#24402c').box(38, 14, 7, 1, '#24402c').box(29, 26, 11, 1, '#24402c');
    return p.poly([[29, 27], [30, 21], [32, 27]], R.bone, 0.9).poly([[37, 27], [39, 21], [40, 27]], R.bone, 0.9).cap(38, 6, 47, 10, 3, 2, R.fur).edge().bake();
  },
  wolf() {
    const p = new Px(96, 70), F = R.fur;
    p.cap(74, 34, 92, 18, 5, 2, F).cap(68, 40, 76, 53, 8, 4, F).cap(76, 53, 70, 65, 3.5, 3, F).cap(58, 42, 62, 64, 6, 3, F).cap(40, 42, 44, 64, 6, 3, F).cap(33, 40, 30, 64, 7, 3.4, F);
    for (const x of [27, 41, 59, 67]) p.cap(x, 65, x - 3, 65, 2.4, 2, F);
    p.cap(36, 33, 68, 33, 14, 11, F);
    for (let i = 0; i < 9; i++) p.poly([[28 + i * 5, 26], [33 + i * 5, 12 + (i % 2) * 3 + i * 0.8], [36 + i * 5, 26]], F, 0.25);
    p.ell(26, 28, 13, 12, F).cap(18, 31, 7, 34, 6.5, 4, F).poly([[20, 20], [19, 5], [29, 17]], F, 0.7).poly([[30, 18], [35, 6], [37, 21]], F, 0.3);
    p.poly([[5, 37], [21, 37], [19, 43], [9, 42]], R.red, 0.2).cap(9, 44, 20, 42, 2, 3, F);
    for (let x = 6; x < 19; x += 3) p.box(x, 37, 1, 3, '#fffff0').box(x + 1, 41, 1, 2, '#fffff0');
    return p.box(17, 25, 5, 2, '#ffe890').box(18, 25, 2, 2, '#dc3030').ell(4, 32, 2, 2, ['#16161f', '#40465c']).edge().bake();
  },
  crab() {
    const p = new Px(96, 66), C = R.crab;
    for (const s of [-1, 1]) for (let i = 0; i < 3; i++) p.cap(48 + s * 20, 44, 48 + s * (34 + i * 3), 38 + i * 7, 3, 2.4, C).cap(48 + s * (34 + i * 3), 38 + i * 7, 48 + s * (36 + i * 4 - i * 2), 56 + i * 3, 2.4, 1, C);
    p.cap(26, 38, 16, 28, 4, 4, C).cap(70, 38, 80, 28, 4, 4, C).ell(13, 18, 11, 13, C).ell(83, 20, 10, 11, C);
    p.poly([[14, 2], [20, 18], [9, 14]], ['#16161f'], 0.5).poly([[83, 6], [87, 20], [76, 16]], ['#16161f'], 0.5);
    p.ell(48, 42, 28, 17, C);
    for (let i = 0; i < 9; i++) p.ell(30 + hash(i, 3) * 36, 31 + hash(i, 4) * 10, 1.8, 1.3, ['#ff9c64', '#ffd4a0']);
    p.cap(40, 30, 38, 18, 2, 1.8, C).cap(56, 30, 58, 18, 2, 1.8, C).ell(38, 16, 5, 5, R.bone).ell(58, 16, 5, 5, R.bone).box(35, 15, 3, 4, '#16161f').box(55, 15, 3, 4, '#16161f');
    return p.poly([[38, 48], [58, 48], [54, 54], [42, 54]], ['#16161f', '#641c30'], 0.4).box(41, 48, 2, 3, '#ffd4a0').box(53, 48, 2, 3, '#ffd4a0').edge().bake();
  },
  giant() {
    const p = new Px(100, 88), S = R.rock;
    p.cap(38, 60, 34, 78, 10, 9, S).cap(62, 60, 66, 78, 10, 9, S).ell(31, 81, 11, 5, S).ell(67, 81, 11, 5, S);
    p.cap(76, 34, 88, 56, 9, 8, S).ell(88, 65, 10, 10, S).ell(50, 42, 26, 23, S).ell(25, 28, 11, 10, S).ell(75, 28, 11, 10, S);
    p.cap(23, 32, 12, 50, 9, 8, S).ell(12, 60, 11, 11, S).ell(47, 17, 13, 12, S).poly([[33, 13], [61, 13], [59, 18], [35, 18]], S, 0.35);
    for (const [a, b, c] of [[40, 38, 5], [58, 46, 7], [48, 54, 4], [10, 56, 5], [88, 62, 5]]) for (let i = 0; i < c * 2; i++) p.set(a + i, b + Math.round(Math.sin(i * 1.7) * 2), '#38344a');
    for (const [a, b, r] of [[24, 19, 8], [76, 19, 8], [45, 6, 7], [54, 64, 5]]) p.ell(a, b, r, r * 0.5, R.leaf);
    return p.box(39, 19, 5, 3, '#ffe890').box(50, 19, 5, 3, '#ffe890').box(40, 26, 13, 2, '#38344a').edge().bake();
  },
  wisp() {
    const p = new Px(64, 74), W = R.wisp;
    p.poly([[14, 34], [22, 12], [25, 22], [34, 0], [38, 20], [46, 9], [50, 34], [32, 46]], W, (x, y) => y / 44).ell(32, 38, 19, 19, W).ell(32, 42, 13, 12, ['#98f0c8', '#f0ffe8', '#ffffff']);
    p.ell(26, 36, 3, 5, ['#14211f']).ell(38, 36, 3, 5, ['#14211f']).poly([[25, 46], [40, 46], [32, 53]], ['#14211f'], 0.5);
    for (let i = 0; i < 5; i++) p.ell(16 + i * 8, 62 + (i % 2) * 6, 3 - i * 0.3, 3, W);
    return p.edge('#1c4a5c').bake();
  },
  kraken() {
    const p = new Px(150, 118), K = R.krak;
    const arm = (pts, r) => { for (let i = 0; i < 40; i++) { const t = i / 39, q = (n) => { const u = 1 - t; return u * u * u * pts[0][n] + 3 * u * u * t * pts[1][n] + 3 * u * t * t * pts[2][n] + t * t * t * pts[3][n]; }; const x = q(0), y = q(1), s = lerp(r, 1.6, t); p.ell(x, y, s, s, K); if (i % 4 === 2 && s > 2.6) p.ell(x - s * 0.35, y + s * 0.4, s * 0.32, s * 0.32, ['#f4a4bc', '#ffe0dc']); } };
    arm([[108, 100], [146, 92], [150, 40], [126, 30]], 8); arm([[44, 100], [6, 96], [0, 40], [26, 22]], 8);
    arm([[100, 104], [130, 112], [140, 78], [146, 74]], 7); arm([[52, 104], [24, 114], [12, 80], [2, 82]], 7);
    p.ell(76, 40, 34, 38, K).ell(76, 70, 30, 24, K);
    for (let i = 0; i < 14; i++) p.ell(56 + hash(i, 9) * 44, 8 + hash(i, 8) * 34, 2.4, 1.8, ['#542a6e', '#8a4290']);
    p.poly([[48, 60], [70, 66], [70, 58], [50, 52]], K, 0.05).poly([[104, 60], [82, 66], [82, 58], [102, 52]], K, 0.05);
    p.ell(60, 67, 9, 7, R.gold).ell(92, 67, 9, 7, R.gold).box(58, 61, 3, 13, '#16161f').box(90, 61, 3, 13, '#16161f');
    p.poly([[68, 82], [84, 82], [76, 96]], R.bone, (x) => 0.9 - (x - 68) / 24);
    arm([[86, 92], [92, 120], [116, 116], [122, 98]], 7); arm([[66, 92], [58, 122], [32, 118], [30, 98]], 7);
    return p.edge().bake();
  },
};

// Scenery.
const PROP = {
  tree: () => new Px(30, 34).cap(15, 24, 15, 31, 3, 3, R.brown).ell(8, 17, 7, 7, R.leaf).ell(21, 18, 7, 7, R.leaf).ell(15, 11, 10, 10, R.leaf).ell(14, 20, 7, 5, R.leaf).edge('#0e2a26').bake(),
  pine: () => { const p = new Px(26, 38).cap(13, 30, 13, 35, 2.4, 2.4, R.brown); for (const [y, w] of [[31, 11], [23, 9], [15, 7]]) p.poly([[13, y - 14], [13 + w, y], [13, y + 2], [13 - w, y]], R.pine.slice(0, 4), (x, q) => 0.75 - (x - 13) / 26 - (q - y + 6) / 30).poly([[13, y - 14], [13 + w * 0.4, y - 8], [13, y - 6], [13 - w * 0.5, y - 7]], ['#a8c8cc', '#f4fffc'], 0.8); return p.edge('#0e2a26').bake(); },
  peak: () => { const p = new Px(46, 42); p.poly([[2, 40], [20, 4], [27, 9], [44, 40]], R.rock, (x, y) => (x < 20 + (y - 4) * 0.18 + Math.sin(y * 0.8) * 2 ? 0.78 : 0.24)); p.poly([[20, 3], [27, 8], [31, 17], [26, 14], [23, 20], [18, 15], [13, 19]], ['#a8bcd4', '#ffffff'], (x) => (x < 22 ? 1 : 0.3)); return p.edge('#26243a').bake(); },
  rock: () => new Px(18, 14).ell(9, 8, 7, 5, R.rock).edge('#26243a').bake(),
  palm: () => { const p = new Px(34, 36); for (let i = 0; i < 20; i++) p.ell(18 - Math.sin(i / 8) * 3, 33 - i, 2, 1.6, i % 4 ? R.brown : R.brown.slice(0, 2)); for (const a of [-2.9, -2.2, -1.2, -0.5, 0.2, 3.2]) p.cap(16, 13, 16 + Math.cos(a) * 8, 11 + Math.sin(a) * 7, 2.5, 2.8, R.leaf).cap(16 + Math.cos(a) * 8, 11 + Math.sin(a) * 7, 16 + Math.cos(a) * 14, 16 + Math.sin(a) * 7, 2.6, 0.8, R.leaf); return p.ell(15, 15, 2, 2, R.brown).edge('#0e2a26').bake(); },
  dead: () => new Px(28, 34).cap(14, 31, 13, 14, 3.2, 2, R.fur).cap(13, 20, 4, 11, 1.8, 0.8, R.fur).cap(13, 16, 21, 5, 1.8, 0.8, R.fur).cap(18, 9, 25, 9, 1.2, 0.6, R.fur).cap(7, 14, 7, 6, 1, 0.6, R.fur).edge('#161a22').bake(),
  reeds: () => { const p = new Px(16, 18); for (let i = 0; i < 6; i++) p.cap(3 + i * 2, 17, 2 + i * 2.4, 5 + (i % 3) * 3, 0.8, 0.6, R.green); return p.cap(5, 3, 5, 7, 1.2, 1.2, R.brown).cap(12, 5, 12, 9, 1.2, 1.2, R.brown).bake(); },
  flower: () => { const p = new Px(14, 10); for (const [x, y, c] of [[3, 4, '#f79070'], [9, 2, '#ffe890'], [7, 7, '#fffaf0']]) p.box(x - 1, y, 3, 1, c).box(x, y - 1, 1, 3, c).set(x, y, '#b87828').set(x, y + 2, '#1c5636'); return p.bake(); },
  skerry: () => new Px(28, 22).ell(9, 15, 7, 6, R.rock).ell(18, 12, 8, 9, R.rock).ell(13, 17, 9, 5, R.rock).box(15, 5, 4, 1, '#e4f0ee').box(7, 10, 3, 1, '#e4f0ee').edge('#26243a').bake(),
  wreck: () => { const p = new Px(56, 40); p.cap(20, 30, 28, 3, 1.6, 1.2, R.brown).poly([[27, 7], [44, 12], [38, 17], [42, 23], [24, 22]], R.cream, (x, y) => 0.8 - (x - 24) / 40); p.poly([[3, 20], [12, 27], [44, 30], [53, 38], [8, 38]], R.brown, (x, y) => (y % 5 === 0 ? 0.2 : 0.75 - (x - 3) / 90)); for (const [x, y] of [[15, 32], [32, 34]]) p.ell(x, y, 3, 2.4, ['#16161f']); return p.edge().bake(); },
  house: () => house(R.red), house2: () => house(R.blue), house3: () => house(R.green),
  temple: () => { const p = new Px(58, 60); p.box(6, 28, 46, 27, '#e8dcbc').box(6, 52, 46, 4, '#8c7a68').poly([[2, 29], [29, 8], [56, 29]], R.blue, (x, y) => 0.9 - (x - 2) / 70 - (y % 4 ? 0 : 0.25)); for (const x of [9, 19, 36, 46]) p.box(x, 30, 4, 23, '#fffaf0').box(x + 3, 30, 1, 23, '#a08c74'); p.box(25, 36, 8, 18, '#3a2420').box(27, 34, 4, 2, '#3a2420').ell(29, 21, 4, 4, R.gold).cap(29, 1, 29, 7, 1, 1, R.gold).box(27, 3, 5, 1, '#f0b444'); return p.edge().bake(); },
  well: () => new Px(22, 24).box(3, 6, 2, 12, '#603c2c').box(17, 6, 2, 12, '#3a2420').ell(11, 17, 9, 5, R.rock).ell(11, 15, 6, 2.6, ['#1e2a66', '#5676d0']).poly([[0, 8], [11, 1], [22, 8]], R.red, 0.6).edge().bake(),
};
function house(roof) {
  const p = new Px(46, 44);
  p.box(5, 21, 36, 19, '#e8dcbc').box(5, 21, 36, 2, '#a08c74').box(5, 38, 36, 2, '#8c7a68').box(5, 21, 2, 19, '#603c2c').box(39, 21, 2, 19, '#603c2c');
  p.poly([[8, 4], [38, 4], [45, 23], [1, 23]], roof, (x, y) => (y % 5 === 0 || (x + (Math.floor(y / 5) % 2) * 3) % 6 === 0 ? 0.3 : 0.82 - (y - 4) / 60)).box(8, 4, 30, 1, roof[3]);
  p.box(19, 27, 9, 13, '#3a2420').box(20, 28, 7, 12, '#8c5c3a').set(25, 34, '#ffe890');
  for (const x of [9, 31]) p.box(x, 27, 7, 7, '#3a2420').box(x + 1, 28, 5, 5, '#ffe890').box(x + 3, 28, 1, 5, '#b87828');
  return p.box(31, 0, 5, 8, '#7c7c8c').edge().bake();
}

R.wet = ['#16242e', '#22363e', '#30494e', '#456466', '#648684']; R.drown = ['#0e2c38', '#17505a', '#2a7c7c', '#58ac9c'];
FOES.bones = () => {
  const p = new Px(72, 78), B = R.bone;
  p.cap(32, 48, 27, 60, 2.6, 2, B).cap(27, 60, 30, 73, 2, 1.6, B).cap(42, 48, 48, 60, 2.6, 2, B).cap(48, 60, 46, 73, 2, 1.6, B).cap(30, 74, 24, 74, 1.8, 1.4, B).cap(46, 74, 40, 74, 1.8, 1.4, B);
  p.cap(37, 26, 37, 46, 2, 2, B).ell(37, 47, 8, 4, B); for (let i = 0; i < 4; i++) p.cap(28 + i, 28 + i * 4, 46 - i, 28 + i * 4, 1.3, 1.3, B);
  p.poly([[26, 48], [49, 48], [46, 60], [41, 55], [36, 62], [31, 55], [27, 59]], R.drown, (x) => 0.85 - (x - 24) / 40).cap(48, 27, 58, 38, 2.2, 1.8, B).cap(58, 38, 52, 47, 1.8, 1.6, B).ell(54, 45, 9, 10, R.brown).ell(54, 45, 3, 3, R.steel);
  p.poly([[11, 38], [15, 40], [12, 3], [7, 8]], R.steel, (x) => 0.95 - (x - 7) / 14).box(8, 39, 11, 3, '#b87828').cap(27, 27, 19, 36, 2.2, 1.8, B).cap(19, 36, 13, 45, 1.8, 1.8, B);
  p.ell(35, 14, 11, 10.5, B).box(27, 20, 13, 6, '#dcd4b8').box(28, 23, 11, 1, '#6c6458'); for (let x = 29; x < 39; x += 3) p.box(x, 21, 1, 4, '#6c6458');
  return p.ell(30, 14, 3.4, 3.6, ['#0a1218']).ell(39, 14, 3, 3.6, ['#0a1218']).box(29, 13, 2, 2, '#f07860').box(38, 13, 2, 2, '#f07860').box(33, 18, 2, 2, '#16161f').cap(40, 6, 44, 11, 1, 1, ['#6c6458']).edge().bake();
};
FOES.lord = () => {
  const p = new Px(108, 104), D = R.drown, B = R.bone;
  p.poly([[36, 34], [74, 34], [92, 98], [80, 93], [70, 100], [58, 94], [46, 101], [36, 94], [22, 99]], D, (x, y) => 0.95 - Math.abs(x - 46) / 46 - (x % 9 < 2 ? 0.2 : 0));
  p.poly([[50, 44], [60, 44], [64, 92], [46, 92]], R.krak, 0.35).box(49, 44, 1, 48, '#f0b444').box(61, 44, 1, 48, '#b87828').ell(55, 40, 23, 13, D).ell(34, 38, 10, 8, R.gold).ell(76, 38, 10, 8, R.gold);
  p.cap(33, 42, 20, 58, 7, 5, D).ell(18, 61, 4.5, 4.5, B).cap(77, 42, 92, 54, 7, 5, D).ell(94, 57, 4.5, 4.5, B);
  p.cap(17, 14, 19, 96, 1.6, 1.6, R.steel).poly([[8, 20], [6, 2], [12, 12], [17, 0], [22, 12], [28, 2], [26, 20], [17, 23]], R.steel, (x) => 0.95 - (x - 6) / 34);
  p.cap(94, 60, 94, 68, 1, 1, R.gold).ell(94, 77, 8, 9, ['#48b0a8', '#98f0c8', '#f0ffe8', '#ffffff']).box(87, 67, 15, 2, '#f0b444').box(87, 86, 15, 2, '#b87828').box(90, 69, 1, 17, '#7a4a1c').box(98, 69, 1, 17, '#7a4a1c');
  p.ell(54, 21, 13, 13, B).box(46, 29, 16, 8, '#dcd4b8').box(47, 32, 14, 1, '#6c6458'); for (let x = 48; x < 61; x += 3) p.box(x, 30, 1, 6, '#6c6458');
  p.ell(48, 21, 4, 4.4, ['#0a1218']).ell(59, 21, 3.8, 4.4, ['#0a1218']).box(47, 20, 2, 3, '#98f0c8').box(58, 20, 2, 3, '#98f0c8').box(53, 26, 2, 3, '#16161f');
  p.poly([[40, 14], [39, 1], [46, 9], [54, -2], [62, 9], [70, 1], [68, 14]], R.gold, (x) => 1 - (x - 38) / 44).box(40, 13, 28, 3, '#ffe890').box(40, 16, 28, 1, '#7a4a1c').ell(54, 11, 2.4, 2.4, R.red);
  for (let i = 0; i < 6; i++) p.cap(38 + i * 7, 50 + (i % 3) * 9, 38 + i * 7, 57 + (i % 3) * 9, 0.8, 0.6, R.green);
  return p.edge().bake();
};
const noise2 = (x, y) => { const a = Math.floor(x), b = Math.floor(y), u = x - a, v = y - b; return lerp(lerp(hash(a, b, 158), hash(a + 1, b, 158), u), lerp(hash(a, b + 1, 158), hash(a + 1, b + 1, 158), u), v); };
function cryptBack(w, h) {
  const c = mk(w, h), q = c.getContext('2d'), hor = h - 122, box = (x, y, a, b, k) => { q.fillStyle = k; q.fillRect(x, y, a, b); }, W5 = R.wet;
  for (let y = 0, r = 0; y < hor; y += 11, r++) for (let x = -(r % 2) * 12; x < w; x += 24) { const v = hash(x, y, 163); box(x, y, 24, 11, W5[0]); box(x, y, 23, 10, v < 0.5 ? '#263c44' : v < 0.9 ? '#2b444a' : '#26503c'); box(x, y, 23, 1, W5[3]); }
  for (let i = -1; i < 4; i++) { const x = w / 2 - 110 + i * 110 | 0; for (let y = 26; y < hor; y++) for (let a = -30; a < 30; a++) { const d = y < 56 ? Math.hypot(a + 0.5, y - 56) : Math.abs(a + 0.5); if (d < 30) box(x + a, y, 1, 1, d > 28.5 ? W5[4] : d > 24 ? '#456466' : y > hor - 8 ? '#14343c' : '#0a1218'); } }
  for (let i = 0; i < 4; i++) { const x = w / 2 - 165 + i * 110 | 0; box(x - 9, 0, 18, hor + 4, W5[0]); box(x - 8, 0, 16, hor + 3, '#3c565a'); box(x - 8, 0, 4, hor + 3, W5[4]); box(x + 4, 0, 4, hor + 3, W5[2]); box(x - 12, hor - 5, 24, 9, '#456466'); box(x - 12, hor - 5, 24, 1, '#8caaa4'); box(x - 2, 58, 4, 9, '#8c5c3a'); }
  const im = q.getImageData(0, hor, w, h - hor), D = im.data, hex = (s) => [1, 3, 5].map((i) => parseInt(s.slice(i, i + 2), 16)), pal = W5.map(hex), sea = [hex('#17505a'), hex('#2a7c7c')];
  for (let y = 0; y < h - hor; y++) for (let x = 0; x < w; x++) {
    const d = y / (h - hor), z = 1 / (d + 0.16), u = (x - w / 2) * z / 22 + 60, v = z * 4, edge = Math.abs(u - Math.round(u + 0)) < 0.035 * z || Math.abs(v - Math.round(v)) < 0.05 * z * 0.5, n = noise2(u * 0.7, v * 1.4);
    let col = edge ? pal[1] : pal[n > 0.62 ? 3 : 2]; if (n < 0.3) col = sea[(x + y * 3) % 17 < 2 ? 1 : 0]; const i = (y * w + x) * 4; for (let j = 0; j < 3; j++) D[i + j] = col[j] * (0.7 + d * 0.4) + bay(x, y) * 8; D[i + 3] = 255;
  }
  q.putImageData(im, 0, hor);
  return c;
}
const GROUND = { plains: ['#4c9a48', '#62b050', '#7cc45c', '#3c8444'], forest: ['#2c7044', '#37804a', '#4a9450', '#235c3e'], mountain: ['#8c8478', '#9c9484', '#b0a894', '#746c68'], coast: ['#dcc488', '#e8d49c', '#f4e4b4', '#c4a46c'], swamp: ['#4c6444', '#5a7248', '#6c8450', '#3c5040'], road: ['#c09c68', '#cca874', '#dcbc88', '#a07c54'], plaza: ['#a49c90', '#b4ac9c', '#c8c0ac', '#847c78'] };
const TEX = {};
for (const k in GROUND) TEX[k] = [0, 1, 2].map((v) => {
  const c = GROUND[k], p = new Px(16, 16).box(0, 0, 16, 16, c[1]);
  if (k === 'plaza') for (let y = 0; y < 16; y++) for (let x = 0; x < 16; x++) { const r = y >> 2, o = (x + (r % 2) * 3) % 6; p.set(x, y, y % 4 === 3 || o === 5 ? c[3] : y % 4 === 0 ? c[2] : hash(((x + (r % 2) * 3) / 6) | 0, r, v) < 0.4 ? c[0] : c[1]); }
  else for (let i = 0; i < 9; i++) {
    const x = 1 + hash(i, v, 21) * 13 | 0, y = 1 + hash(i, v, 22) * 13 | 0;
    if (k === 'road' || k === 'coast' || k === 'mountain') p.box(x, y, 2, 1, c[i % 3 ? 0 : 2]).set(x, y + 1, i % 3 === 1 ? c[3] : c[1]);
    else p.set(x, y, c[2]).set(x, y + 1, c[0]).set(x + 1, y + 1, c[2]).set(x + 2, y, i % 2 ? c[2] : c[1]).set(x + 1, y + 2, i % 3 ? c[1] : c[3]);
  }
  return p.d;
});
const SEA = [0, 1, 2, 3].map((f) => { const p = new Px(32, 32).box(0, 0, 32, 32, '#2f7cb0'); for (let i = 0; i < 7; i++) { const x = (hash(i, 41) * 32 + f * 2) % 32, y = hash(i, 42) * 32, w = 3 + (i + f) % 4; for (let j = 0; j < w; j++) p.set((x + j) % 32, y, i % 3 ? '#4898c4' : '#8ccce0'); for (let j = 1; j < w; j++) p.set((x + j) % 32, y + 1, '#26689c'); } return p.bake(); });
const SKY = { plains: ['#4c98d0', '#c8ecec', '#5c9c7c', '#3c7c5c', 'plains'], forest: ['#285c64', '#88b898', '#24584c', '#1a4440', 'forest'], coast: ['#3c80c0', '#f8dcac', '#3c74a8', '#2c5c94', 'coast'], mountain: ['#5c7cb4', '#f0e8f0', '#9ca4c4', '#6c7498', 'mountain'], swamp: ['#2c3448', '#7c8c68', '#38483c', '#283830', 'swamp'] };
const W = 320, H = 224, backs = {}, prop = (n) => PROP[n]();
function backdrop(b, boss) {
  const id = b + boss;
  if (backs[id]) return backs[id];
  if (b === 'dungeon') return (backs[id] = cryptBack(W, H));
  const c = mk(W, H), q = c.getContext('2d'), S = SKY[b], hor = H - 128, hex = (s) => [1, 3, 5].map((i) => parseInt(s.slice(i, i + 2), 16)), A = hex(boss ? '#241c48' : S[0]), Z = hex(boss ? '#d87c78' : S[1]);
  const im = q.createImageData(W, H), D = im.data, gr = GROUND[S[4]].map(hex);
  for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
    let col;
    if (y < hor) { const t = clamp(Math.floor(y / hor * 11 + bay(x, y) * 0.9) / 10, 0, 1); col = A.map((v, i) => lerp(v, Z[i], t));
      const cl = noise(x / 26, y / 7, 71) + noise(x / 9, y / 4, 72) * 0.35; if (!boss && cl > 0.92 && y < hor * 0.75) col = col.map((v) => lerp(v, 255, 0.55)); if (boss && cl > 0.78) col = col.map((v) => v * 0.8);
      const far = hor - 10 - noise(x / 22, 1, 73) * (b === 'mountain' ? 62 : 26), mid = hor - 2 - noise(x / 13, 2, 74) * (b === 'forest' ? 40 : 14) - (b === 'forest' ? hash(x >> 2, 3) * 7 : 0);
      if (b !== 'coast' && y > far) { col = hex(S[2]); if (b === 'mountain' && y < far + 9 + noise(x / 4, 5, 75) * 7) col = [240, 246, 252]; }
      if (b !== 'coast' && y > mid) col = hex(S[3]);
      if (b === 'coast' && y > hor - 26) { const w = noise(x / 14, y / 1.6, 76); col = hex(boss ? '#28346c' : S[3]); if (w > 0.62) col = hex(boss ? '#4c5894' : '#5ca0c8'); if (w > 0.8) col = hex(boss ? '#c88c98' : '#b8e4e8'); }
    } else { const d = (y - hor) / (H - hor), z = 1 / (d + 0.16), n = noise((x - W / 2) * z / 26 + 40, z * 5, 77) * 0.7 + noise((x - W / 2) * z / 7 + 90, z * 14, 78) * 0.4 + bay(x, y) * 0.18; col = gr[n > 0.68 ? 2 : n > 0.46 ? 1 : n > 0.3 ? 0 : 3]; col = col.map((v) => v * (0.72 + d * 0.4) * (boss ? 0.72 : 1)); if (y < hor + 2) col = gr[3]; }
    const i = (y * W + x) * 4; D[i] = col[0]; D[i + 1] = col[1]; D[i + 2] = col[2]; D[i + 3] = 255;
  }
  q.putImageData(im, 0, 0);
  if (b !== 'coast') for (let i = 0; i < 7; i++) { const n = { forest: 'tree', plains: 'tree', mountain: 'pine', swamp: 'dead' }[b], x = i * W / 6 + hash(i, 79) * 20 - 10; if (b !== 'plains' || i % 3 === 0) q.drawImage(prop(n), x - 14 | 0, hor - 28 + (hash(i, 80) * 5 | 0)); }
  else if (!boss) q.drawImage(prop('palm'), 6, hor - 26);
  return (backs[id] = c);
}

// ---- New for the real page: what the mockup didn't need.
R.ice = ['#26406c', '#4470a4', '#7cb0d4', '#c4e4f0', '#ffffff'];
R.bark = ['#2c2420', '#4c3a2c', '#70543a', '#967850', '#b8a070'];
R.sand = ['#5c3c28', '#90643c', '#c49458', '#e8c888', '#fff0c0'];
R.night = ['#241c34', '#3c3054', '#5c4c78', '#8474a0', '#b0a4c4'];

// A winged thing on four legs, facing left.
FOES.drake = () => {
  const p = new Px(116, 92), D = R.crab, B = R.gold;
  p.cap(78, 58, 100, 66, 7, 4, D).cap(100, 66, 112, 50, 4, 1.4, D).poly([[108, 52], [115, 40], [115, 54]], D, 0.7);
  p.poly([[60, 42], [70, 3], [115, 1], [104, 15], [109, 28], [95, 28], [95, 41], [82, 37], [74, 50]], D, (x, y) => 0.62 - (x - 60) / 130 + (y - 3) / 160);
  p.cap(62, 42, 70, 4, 2.6, 2, D).cap(70, 4, 114, 2, 1.8, 0.8, D).cap(70, 5, 108, 27, 1.2, 0.7, D).cap(70, 6, 94, 40, 1.2, 0.7, D);
  p.cap(74, 60, 80, 74, 8, 5, D).cap(80, 74, 74, 86, 4.5, 3.6, D).cap(72, 87, 66, 87, 3, 2, D);
  p.ell(62, 54, 22, 17, D).ell(54, 60, 13, 11, B);
  for (let i = 0; i < 4; i++) p.box(46 + i, 53 + i * 4, 15 - i * 2, 1, '#7a4a1c');
  p.cap(48, 62, 42, 74, 6.5, 4.5, D).cap(42, 74, 44, 86, 4.2, 3.4, D).cap(42, 87, 36, 87, 3, 2, D);
  p.cap(48, 46, 34, 28, 10, 7, D).cap(34, 28, 28, 20, 7, 7, D);
  for (let i = 0; i < 6; i++) p.poly([[36 + i * 5, 24 + i * 5], [44 + i * 5, 17 + i * 5], [43 + i * 5, 31 + i * 5]], B, 0.5);
  p.ell(26, 20, 11, 9, D).cap(20, 22, 7, 25, 6, 4, D).cap(21, 29, 10, 31, 2.6, 2, D);
  p.poly([[28, 13], [44, 2], [36, 17]], R.bone, 0.7).poly([[22, 12], [32, -1], [29, 15]], R.bone, 0.95);
  for (let x = 6; x < 18; x += 4) p.box(x, 27, 1, 3, '#fffff0');
  return p.box(18, 16, 5, 3, '#ffe890').box(18, 16, 2, 3, '#16161f').box(4, 23, 2, 1, '#16161f').edge().bake();
};
FOES.snowman = () => {
  const p = new Px(92, 92), S = ['#6c8cb4', '#a4c0dc', '#d4e6f4', '#f4fbff', '#ffffff'], T = ['#16161f', '#262838', '#40465c'], W = R.brown;
  p.cap(28, 48, 9, 34, 2.4, 1.8, W).cap(9, 34, 3, 28, 1.6, 1, W).cap(9, 34, 5, 40, 1.6, 1, W).cap(12, 36, 11, 27, 1.4, 1, W);
  p.cap(64, 48, 83, 38, 2.4, 1.8, W).cap(83, 38, 90, 33, 1.6, 1, W).cap(83, 38, 89, 44, 1.6, 1, W).cap(80, 40, 82, 30, 1.4, 1, W);
  p.ell(46, 73, 27, 17, S).ell(46, 50, 20, 16, S).ell(46, 29, 14, 13, S);
  p.cap(33, 40, 59, 40, 3.4, 3.4, R.red).cap(57, 41, 62, 58, 3.4, 2.8, R.red).box(60, 58, 5, 2, '#ffe890');
  p.ell(46, 18, 18, 3.6, T).poly([[35, 2], [57, 2], [58, 18], [34, 18]], T, (x) => 0.95 - (x - 34) / 28).box(34, 13, 24, 3, '#a8323a').box(50, 11, 5, 6, '#2f7442');
  p.ell(39, 27, 3, 3.4, ['#16161f']).ell(51, 27, 3, 3.4, ['#16161f']).box(38, 27, 2, 2, '#98f0c8').box(50, 27, 2, 2, '#98f0c8').cap(35, 22, 42, 24, 1, 1, ['#16161f']).cap(55, 22, 48, 24, 1, 1, ['#16161f']);
  p.cap(45, 31, 30, 33, 2.8, 0.8, ['#b85a1c', '#f08c34', '#ffb860']);
  for (const [x, y] of [[37, 35], [41, 37], [46, 38], [51, 37], [55, 35]]) p.box(x, y, 2, 2, '#16161f');
  return p.ell(46, 49, 2, 2, T).ell(46, 57, 2, 2, T).ell(46, 68, 2.2, 2.2, T).edge('#33507a').bake();
};
FOES.bandit = () => flip(fighterFor('rogue', 0));

// Which body, at what size, with which ramps swapped. Keys are the game's own names.
const BEASTS = {
  'a giant rat': ['wolf', 0.55, [['fur', 'bark']]],
  'a goblin': ['orc', 0.68],
  'a kobold warren-scout': ['orc', 0.62, [['orc', 'crab']]],
  'an orc': ['orc', 1],
  'a gnoll pack-hunter': ['orc', 0.95, [['orc', 'bark'], ['brown', 'fur']]],
  'an ogre': ['orc', 1.2, [['orc', 'sand']]],
  'a wyvern': ['drake', 0.85, [['crab', 'leaf']]],
  'a young dragon': ['drake', 1],
  'a giant crab': ['crab', 1],
  'a sahuagin raider': ['orc', 0.95, [['orc', 'drown']]],
  'a griffon': ['drake', 0.85, [['crab', 'sand'], ['gold', 'cream']]],
  'a stone giant': ['giant', 1],
  'a dire wolf': ['wolf', 1],
  'a green hag': ['lord', 0.72, [['drown', 'leaf'], ['bone', 'orc'], ['gold', 'bark']]],
  'a bog zombie': ['bones', 1, [['bone', 'orc'], ['drown', 'brown']]],
  "a will-o'-wisp": ['wisp', 1],
  'a bandit raider': ['bandit', 1.15],
  'a manticore': ['drake', 0.92, [['crab', 'bark'], ['gold', 'red']]],
  'a skeleton warrior': ['bones', 1],
  'a harpy': ['drake', 0.7, [['crab', 'night'], ['gold', 'skin']]],
  'a basilisk': ['crab', 1.05, [['crab', 'leaf']]],
  'a chimera': ['drake', 1, [['crab', 'sand'], ['gold', 'red']]],
  'an elder treant': ['giant', 1.05, [['rock', 'bark']]],
  'a frost giant': ['giant', 1.1, [['rock', 'ice'], ['leaf', 'cream']]],
  'a drowned revenant': ['bones', 1.05, [['bone', 'drown'], ['drown', 'night']]],
  'a hydra': ['kraken', 0.75, [['krak', 'leaf']]],
  'a centaur marauder': ['orc', 1.05, [['orc', 'skin'], ['steel', 'sand']]],
  'the Unmoved Mountain': ['drake', 1.25, [['crab', 'bark'], ['gold', 'sand']]],
  'the Kraken of the Sunless Deep': ['kraken', 1],
  'Old Vathrek, the Grave Regent': ['lord', 1.05, [['drown', 'night']]],
  'Skarnveth, Mother of Wyrms': ['drake', 1.3, [['crab', 'blue'], ['gold', 'red']]],
  'Malgrath, Keeper of the Pit': ['lord', 1.15, [['drown', 'red'], ['bone', 'crab']]],
  'the Bog-Mother Grymalkin': ['lord', 1, [['drown', 'orc'], ['bone', 'leaf'], ['gold', 'bark']]],
  'Ymir the Frost Titan': ['giant', 1.25, [['rock', 'ice'], ['leaf', 'ice']]],
  'Leviathan of the Tides': ['kraken', 1, [['krak', 'blue']]],
  // World bosses, which the whole realm fights.
  'Aurendrax the World-Wyrm': ['drake', 1.6, [['crab', 'gold'], ['gold', 'cream']]],
  'the Kraken Sovereign': ['kraken', 1.2, [['krak', 'red']]],
  'Ossivar the Hollow': ['bones', 1.7, [['drown', 'night']]],
  'the Mountain That Woke': ['giant', 1.5],
  'Ithrissa, the Spinner Below': ['crab', 1.6, [['crab', 'night']]],
  'the Unlit Archivist': ['lord', 1.4, [['drown', 'night'], ['gold', 'steel']]],
  'the Worldsmÿður, Devourer of Stars': ['wisp', 2.4, [['wisp', 'gold']]],
  'Gorvulk, Drummer of the Dead': ['orc', 1.8, [['orc', 'bone']]],
  'the Mind Beneath the Marsh': ['kraken', 1.15, [['krak', 'orc']]],
  'Old Frostbite, the Snowman Who Stayed': ['snowman', 1.4],
  lord: ['lord', 1], // whoever keeps the last room of a dungeon
};
function beast([body, size, swaps = []]) {
  zoom = size;
  dyes = {};
  for (const [from, to] of swaps) R[from].forEach((c, i, all) => { dyes[c] = R[to][Math.round(i / (all.length - 1) * (R[to].length - 1))]; });
  const c = FOES[body]();
  zoom = 1; dyes = {};
  return c;
}

// Pets on the map, facing left, two steps each.
const PETS = {
  wolf: (f) => new Px(22, 16).cap(6, 10, 6 - f * 2, 14, 1.4, 1, R.fur).cap(14, 10, 14 + f * 2, 14, 1.4, 1, R.fur).cap(6, 8, 14, 8, 3.2, 2.8, R.fur).cap(16, 7, 19, 3, 1.4, 0.9, R.fur).ell(5, 5, 3.4, 3, R.fur).cap(3, 6, 1.5, 6.5, 1.3, 1, R.fur).poly([[4, 3], [5, 0], [7, 3]], R.fur, 0.6).set(3, 5, '#ffe890'),
  'dire boar': (f) => new Px(22, 16).cap(7, 11, 7 - f * 2, 14, 1.6, 1.2, R.bark).cap(15, 11, 15 + f * 2, 14, 1.6, 1.2, R.bark).ell(12, 8, 7, 4.6, R.bark).box(8, 2, 9, 1, '#2c2420').ell(5, 9, 4, 3.4, R.bark).box(1, 9, 2, 2, '#c47a52').set(3, 11, '#fffff0').set(3, 10, '#fffff0').set(4, 8, '#ffe890'),
  hawk: (f) => new Px(22, 16).ell(11, 8, 5, 2.6, R.sand).poly(f ? [[9, 8], [14, 15], [17, 8]] : [[9, 8], [14, 0], [18, 7]], R.brown, 0.6).cap(15, 8, 20, 9, 1.6, 1.2, R.brown).ell(6, 6, 2.6, 2.4, R.cream).box(2, 6, 2, 1, '#f0b444').set(5, 5, '#16161f'),
  imp: (f) => new Px(22, 16).poly(f ? [[12, 7], [20, 3], [18, 11]] : [[12, 7], [19, 0], [20, 8]], R.red, 0.25).cap(9, 11, 8 - f, 14, 1.2, 1, R.red).cap(12, 11, 13 + f, 14, 1.2, 1, R.red).ell(10.5, 9, 3, 3.4, R.red).ell(9, 5, 3.6, 3.2, R.red).set(6, 1, '#dcd4b8').set(11, 1, '#dcd4b8').set(7, 2, '#dcd4b8').set(11, 2, '#dcd4b8').set(7, 5, '#ffe890'),
  owlbear: (f) => new Px(22, 18).cap(7, 12, 7 - f * 2, 16, 2, 1.6, R.brown).cap(15, 12, 15 + f * 2, 16, 2, 1.6, R.brown).ell(12, 10, 7, 5.2, R.brown).ell(6, 6, 4.4, 4.2, R.sand).box(1, 7, 2, 2, '#f0b444').box(3, 5, 2, 2, '#fffff0').set(3, 5, '#16161f').set(3, 1, '#603c2c').set(8, 1, '#603c2c'),
};
const PETBIG = (k, f) => { zoom = 1.7; const c = PETS[k](f).edge().bake(); zoom = 1; return c; };

const EXTRA = {
  grave: () => new Px(18, 22).box(3, 5, 12, 15, '#7c7c8c').ell(9, 6, 6, 5, R.rock).box(8, 7, 2, 8, '#38344a').box(6, 9, 6, 2, '#38344a').box(1, 19, 16, 2, '#2f7442').edge().bake(),
  cave: () => new Px(46, 36).ell(23, 22, 21, 17, R.rock).ell(23, 26, 11, 11, ['#0a1218']).box(12, 28, 22, 8, '#0a1218').edge('#26243a').bake(),
  fight: () => new Px(17, 17).cap(3, 3, 11, 11, 1.2, 1.2, R.steel).cap(13, 3, 5, 11, 1.2, 1.2, R.steel).box(9, 12, 5, 1, '#f0b444').box(3, 12, 5, 1, '#f0b444').box(12, 13, 2, 2, '#8c5c3a').box(3, 13, 2, 2, '#8c5c3a').edge('#6e1f2c').bake(),
};

// ---- At sea. A boat is what's behind the hero, then what's in front, twice: the oars move.
const SEALIFE = {
  'sea/fish': () => [new Px(14, 10).cap(4, 6, 9, 4, 2.4, 1.6, R.steel).poly([[9, 4], [13, 0], [13, 6]], R.steel, 0.4).set(3, 5, '#16161f').edge('#1e2a66').bake(),
    new Px(14, 10).cap(4, 4, 9, 6, 2.4, 1.6, R.steel).poly([[9, 6], [13, 3], [13, 9]], R.steel, 0.4).set(3, 4, '#16161f').edge('#1e2a66').bake()],
  'sea/gull': () => [[2, 5], [7, 5]].map(([tip, mid]) => new Px(22, 12).cap(11, 6, 3, tip, 1.4, 0.7, R.cream.slice(1)).cap(11, 6, 19, tip, 1.4, 0.7, R.cream.slice(1)).cap(8, 6, 14, 6, 1.8, 1.4, R.cream.slice(1)).box(2, tip, 2, 1, '#39465a').box(18, tip, 2, 1, '#39465a').box(6, mid + 1, 2, 1, '#f0b444').edge('#39465a').bake()),
  'sea/whale': () => [new Px(46, 24).ell(22, 24, 20, 11, R.krak.slice(0, 1).concat(R.blue)).box(8, 19, 2, 2, '#16161f').edge('#16161f').bake(),
    new Px(46, 24).cap(23, 24, 23, 12, 5, 2.6, R.blue).cap(23, 12, 9, 5, 3, 1.6, R.blue).cap(23, 12, 37, 5, 3, 1.6, R.blue).edge('#16161f').bake()],
  'boat/side': () => [0, 1].flatMap((f) => [
    new Px(44, 22).ell(22, 11, 17, 4, R.brown.slice(0, 2)).edge().bake(),
    new Px(44, 22).poly([[2, 8], [6, 11], [38, 11], [42, 8], [37, 19], [8, 19]], R.brown, (x, y) => (y % 4 === 3 ? 0.35 : 0.85 - (y - 8) / 26)).box(5, 11, 34, 1, R.brown[3]).cap(24, 10, f ? 15 : 32, 20, 0.9, 1.4, R.gold.slice(0, 3)).edge().bake()]),
  'boat/end': () => [0, 1].flatMap((f) => [
    new Px(44, 22).ell(22, 11, 11, 5, R.brown.slice(0, 2)).edge().bake(),
    new Px(44, 22).poly([[10, 9], [15, 12], [29, 12], [34, 9], [28, 20], [16, 20]], R.brown, (x, y) => (y % 4 === 3 ? 0.35 : 0.85 - Math.abs(x - 22) / 24)).box(13, 12, 18, 1, R.brown[3]).cap(12, 11, 3, f ? 19 : 13, 0.9, 1.4, R.gold.slice(0, 3)).cap(32, 11, 41, f ? 19 : 13, 0.9, 1.4, R.gold.slice(0, 3)).edge().bake()]),
};

// ---- Indoors: a baked room each, what stands in it, and where. The page lights it.
const ROOM = { w: 320, h: 262 };
function taproom() {
  const c = mk(ROOM.w, ROOM.h), q = c.getContext('2d'), box = (x, y, w, h, k) => { q.fillStyle = k; q.fillRect(x, y, w, h); };
  for (let y = 60; y < ROOM.h; y += 10) for (let x = -((y * 7) % 46); x < ROOM.w; x += 46) {
    const v = hash(x, y, 101); box(x, y, 46, 10, v < 0.33 ? '#8c5c3a' : v < 0.7 ? '#966440' : '#82543a');
    box(x, y, 46, 1, '#a8744a'); box(x, y + 9, 46, 1, '#5c3a2c'); box(x + 45, y, 1, 10, '#5c3a2c'); box(x + 2, y + 3, 1, 1, '#5c3a2c'); box(x + 42, y + 3, 1, 1, '#5c3a2c');
    if (v > 0.5) box(x + 10 + v * 12 | 0, y + 5, 9, 1, '#7c5034');
  }
  box(0, 0, ROOM.w, 60, '#dcc8a0');
  for (let i = 0; i < 150; i++) box(hash(i, 102) * 320 | 0, 8 + hash(i, 103) * 30 | 0, 2, 1, i % 2 ? '#e8d8b4' : '#ccb48c');
  box(0, 0, ROOM.w, 8, '#4c2e24'); box(0, 7, ROOM.w, 1, '#2c1c1c'); box(0, 38, ROOM.w, 20, '#6c4430'); box(0, 38, ROOM.w, 2, '#a8744a');
  for (let x = 0; x < ROOM.w; x += 12) { box(x, 41, 1, 17, '#4c2e24'); box(x + 1, 41, 1, 17, '#7c5038'); }
  box(0, 57, ROOM.w, 3, '#2c1c1c');
  for (const x of [0, 64, 190, 314]) { box(x, 8, 6, 49, '#4c2e24'); box(x + 1, 8, 1, 49, '#7c5038'); }
  for (const x of [18, 76]) { box(x, 13, 36, 22, '#3a2420'); box(x + 2, 15, 32, 18, '#24305c'); box(x + 2, 26, 32, 7, '#3c4c80'); box(x + 17, 15, 2, 18, '#3a2420'); box(x + 2, 23, 32, 1, '#3a2420'); for (let i = 0; i < 5; i++) box(x + 4 + hash(i, x) * 28 | 0, 16 + hash(x, i) * 8 | 0, 1, 1, '#fffaf0'); box(x - 2, 34, 40, 3, '#8c5c3a'); }
  // shelves of bottles behind the bar
  for (const y of [22, 36]) { for (let x = 204; x < 308; x += 7) { const v = hash(x, y, 104), k = ['#58a350', '#a8323a', '#b87828', '#5676d0', '#c0ae90'][v * 5 | 0], h = 7 + (v * 40 | 0) % 4; box(x, y - h, 5, h, '#16161f'); box(x + 1, y - h + 1, 3, h - 1, k); box(x + 1, y - h + 1, 1, h - 2, '#fffaf0'); } box(200, y, 112, 3, '#8c5c3a'); box(200, y + 2, 112, 1, '#3a2420'); }
  // rug
  box(108, 98, 84, 50, '#5c1f2c'); box(110, 100, 80, 46, '#a8323a'); box(114, 104, 72, 38, '#f0b444'); box(116, 106, 68, 34, '#8a2834');
  for (let i = 0; i < 5; i++) { const x = 126 + i * 12; for (let j = 0; j < 5; j++) box(x - j, 118 + j, j * 2 + 1, 1, '#f0b444'), box(x - 4 + j, 123 + j, 9 - j * 2, 1, '#f0b444'); }
  for (let x = 108; x < 192; x += 4) { box(x, 96, 1, 2, '#e8dcbc'); box(x, 148, 1, 2, '#e8dcbc'); }
  mat(box);
  const hearth = new Px(66, 70);
  for (let y = 0; y < 66; y += 7) for (let x = 0; x < 66; x += 11) { const o = (y / 7 % 2) * 5, k = R.rock[1 + (hash(x, y, 105) * 3 | 0)]; if (x + o < 60) hearth.box(x + o + 2, y, 10, 6, k).box(x + o + 2, y, 10, 1, R.rock[3]).box(x + o + 2, y + 6, 10, 1, R.rock[0]); }
  hearth.box(14, 30, 38, 36, '#16161f').box(12, 26, 42, 5, '#8c5c3a').box(0, 22, 66, 5, '#603c2c').box(0, 22, 66, 1, '#bc8850').box(0, 64, 66, 6, R.rock[2]).box(0, 64, 66, 1, R.rock[4]);
  hearth.ell(10, 17, 4, 4, R.gold).box(24, 14, 5, 8, '#5676d0').cap(44, 20, 54, 20, 2, 2, R.bone);
  q.drawImage(hearth.edge().bake(), 117, 2);
  return c;
}
const ROOMPROP = {
  bar: () => { const p = new Px(116, 34); p.box(1, 1, 114, 9, '#bc8850').box(1, 1, 114, 1, '#e8b878').box(1, 9, 114, 2, '#603c2c').box(3, 11, 110, 21, '#8c5c3a'); for (let x = 4; x < 110; x += 18) p.box(x + 2, 14, 14, 15, '#6c4430').box(x + 3, 15, 12, 13, '#7c5038').box(x + 2, 14, 14, 1, '#3a2420'); for (const x of [14, 82, 96]) p.box(x, -0, 6, 7, '#c0ae90').box(x + 6, 2, 2, 3, '#8c7a68').box(x, 0, 6, 2, '#fffaf0'); return p.edge().bake(); },
  table: () => new Px(44, 34).box(19, 20, 6, 11, '#603c2c').box(14, 30, 16, 2, '#3a2420').ell(22, 15, 20, 10, ['#603c2c', '#603c2c']).ell(22, 12, 20, 10, ['#8c5c3a', '#a8744a', '#bc8850', '#d8a468']).box(12, 6, 5, 6, '#c0ae90').box(12, 5, 5, 2, '#fffaf0').box(28, 9, 5, 6, '#c0ae90').box(28, 8, 5, 2, '#fffaf0').ell(22, 15, 4, 2, R.gold).edge().bake(),
  stool: () => new Px(14, 14).box(2, 6, 2, 7, '#3a2420').box(10, 6, 2, 7, '#3a2420').ell(7, 5, 6, 3, R.brown).edge().bake(),
  barrel: () => new Px(24, 30).ell(12, 16, 10, 13, R.brown).box(2, 9, 20, 2, '#66788c').box(2, 21, 20, 2, '#66788c').ell(12, 5, 8, 3, ['#8c5c3a', '#bc8850']).edge().bake(),
  board: () => new Px(34, 26).box(1, 1, 32, 23, '#603c2c').box(3, 3, 28, 19, '#a8744a').box(5, 5, 9, 11, '#fffaf0').box(6, 7, 7, 1, '#8c7a68').box(6, 9, 5, 1, '#8c7a68').box(6, 11, 6, 1, '#8c7a68').box(17, 7, 10, 8, '#e8dcbc').box(18, 9, 8, 1, '#a8323a').box(18, 11, 6, 1, '#8c7a68').set(9, 5, '#dc5748').set(22, 7, '#dc5748').edge().bake(),
};
function emporium() {
  const c = mk(ROOM.w, ROOM.h), q = c.getContext('2d'), box = (x, y, w, h, k) => { q.fillStyle = k; q.fillRect(x, y, w, h); };
  for (let y = 60; y < ROOM.h; y += 12) for (let x = 0; x < ROOM.w; x += 12) {
    const a = (x + y) / 12 % 2, v = hash(x, y, 121); box(x, y, 12, 12, a ? '#b89468' : '#a4805a'); box(x, y, 12, 1, a ? '#ccaa7c' : '#b8926a'); box(x, y + 11, 12, 1, '#7c5c44'); box(x + 11, y, 1, 12, '#7c5c44');
    if (v > 0.8) box(x + 3, y + 5, 5, 1, '#8c6c4c');
  }
  box(0, 0, ROOM.w, 60, '#6c8c84'); for (let x = 0; x < ROOM.w; x += 16) box(x, 8, 8, 50, '#7c9c90'); box(0, 0, ROOM.w, 8, '#4c2e24'); box(0, 7, ROOM.w, 1, '#2c1c1c');
  box(0, 50, ROOM.w, 7, '#6c4430'); box(0, 50, ROOM.w, 1, '#a8744a'); box(0, 57, ROOM.w, 3, '#2c1c1c');
  for (let x = 108; x < 312; x += 12) { box(x, 8, 12, 9, (x / 12) % 2 ? '#a8323a' : '#fffaf0'); box(x + 1, 17, 10, 2, (x / 12) % 2 ? '#6e1f2c' : '#c0ae90'); } // awning
  const p = new Px(200, 36), sword = (x, y) => p.cap(x, y, x, y + 14, 1.4, 1, R.steel).box(x - 3, y + 15, 7, 2, '#f0b444').box(x, y + 17, 1, 5, '#603c2c'), shield = (x, y, r) => p.poly([[x - 7, y], [x + 7, y], [x + 6, y + 9], [x, y + 15], [x - 6, y + 9]], r, (a) => 0.9 - (a - x + 7) / 20).ell(x, y + 6, 2, 2, R.gold);
  sword(8, 4); sword(18, 4); shield(34, 6, R.red); shield(54, 6, R.blue); p.cap(70, 4, 70, 26, 1, 1, R.brown).poly([[70, 5], [80, 3], [81, 15], [70, 13]], R.steel, 0.7);
  p.ell(94, 10, 6, 6, R.steel).box(88, 11, 13, 2, '#f0b444').box(90, 13, 9, 5, '#66788c').box(93, 13, 1, 5, '#16161f');
  for (const y of [15, 32]) { for (let i = 0; i < 9; i++) { const v = hash(i, y, 122), x = 112 + i * 9, r = [R.red, R.green, R.blue, R.gold][v * 4 | 0]; p.box(x + 1, y - 9, 2, 3, '#e8dcbc').ell(x + 1.5, y - 4, 3, 3.4, r); } p.box(108, y, 86, 2, '#a8744a').box(108, y + 2, 86, 1, '#3a2420'); }
  q.drawImage(p.edge().bake(), 112, 20);
  // the stall
  box(0, 60, 92, 62, '#8c6c3c'); for (let i = 0; i < 260; i++) { const x = hash(i, 123) * 88 | 0, y = 61 + hash(i, 124) * 58 | 0; box(x, y, 2 + i % 4, 1, ['#d8b060', '#f0cc7c', '#b08840'][i % 3]); }
  box(0, 8, 92, 49, '#4c342c'); for (let x = 0; x < 92; x += 11) { box(x, 8, 10, 49, '#6c4a38'); box(x, 8, 1, 49, '#84604a'); } box(0, 57, 92, 3, '#2c1c1c'); box(92, 8, 5, 52, '#4c2e24'); box(93, 8, 1, 52, '#7c5038');
  // rug and mat
  box(182, 128, 96, 42, '#1d4a34'); box(184, 130, 92, 38, '#2f7442'); box(188, 134, 84, 30, '#f0b444'); box(190, 136, 80, 26, '#1d4a34'); for (let i = 0; i < 6; i++) for (let j = 0; j < 4; j++) { box(203 + i * 11 - j, 146 + j, j * 2 + 1, 1, '#98d070'); box(200 + i * 11 + j, 150 + j, 7 - j * 2, 1, '#98d070'); }
  mat(box);
  return c;
}
function mat(box) { box(142, 244, 36, 18, '#3a2420'); box(144, 246, 32, 16, '#7c6c50'); for (let y = 248; y < 262; y += 3) box(146, y, 28, 1, '#a89070'); }
const SHOPPROP = {
  rail: () => { const p = new Px(94, 26); for (const x of [3, 32, 61, 87]) p.box(x, 1, 5, 23, '#8c5c3a').box(x, 1, 1, 23, '#bc8850'); return p.box(1, 6, 92, 4, '#a8744a').box(1, 6, 92, 1, '#d8a468').box(1, 15, 92, 4, '#8c5c3a').box(1, 15, 92, 1, '#bc8850').edge().bake(); },
  elk: () => { const p = new Px(62, 58), f = R.brown; for (const x of [16, 22, 40, 45]) p.cap(x, 36, x, 52, 2.6, 1.6, f).box(x - 1, 53, 4, 3, '#16161f'); p.ell(31, 32, 18, 9, f).ell(18, 30, 9, 8, f).cap(45, 28, 50, 17, 6, 4.5, f).ell(52, 16, 6, 5, f).cap(54, 18, 59, 20, 3, 2, f).box(54, 14, 2, 2, '#16161f').set(54, 14, '#fffaf0').box(59, 19, 2, 2, '#16161f').cap(47, 13, 44, 10, 1.5, 0.8, f).ell(44, 33, 5, 6, R.cream); for (const o of [0, 5]) p.cap(48 + o, 11, 44 + o * 1.8, 3, 1, 0.8, R.bone).cap(46 + o * 1.3, 7, 40 + o * 2.4, 6, 0.8, 0.6, R.bone).cap(45 + o * 1.6, 4, 48 + o * 1.8, 1, 0.8, 0.5, R.bone); return p.ell(28, 24, 8, 3, R.red).box(20, 26, 16, 4, '#a8323a').box(20, 29, 16, 1, '#f0b444').cap(13, 27, 9, 30, 1.6, 1.2, R.cream).edge().bake(); },
  crate: () => new Px(24, 24).box(1, 6, 21, 17, '#8c5c3a').box(1, 6, 21, 2, '#bc8850').box(1, 21, 21, 2, '#603c2c').box(1, 6, 2, 17, '#a8744a').box(20, 6, 2, 17, '#603c2c').cap(4, 20, 18, 9, 1, 1, R.brown).ell(6, 5, 3, 3, R.red).ell(12, 4, 3, 3, R.green).ell(17, 5, 3, 3, R.red).edge().bake(),
  sack: () => new Px(20, 22).ell(10, 14, 8, 7, R.cream).box(7, 5, 6, 4, '#c0ae90').box(6, 8, 8, 1, '#8c5c3a').ell(10, 4, 4, 2, R.gold).edge().bake(),
};

// ---- The temple: stone, stained light, and no god in particular. A sun over leaves.
function sanctum() {
  const c = mk(ROOM.w, ROOM.h), q = c.getContext('2d'), box = (x, y, w, h, k) => { q.fillStyle = k; q.fillRect(x, y, w, h); };
  for (let y = 60, r = 0; y < ROOM.h; y += 16, r++) for (let x = -(r % 2) * 12; x < ROOM.w; x += 24) { const v = hash(x, y, 131); box(x, y, 24, 16, v < 0.4 ? '#8c90a4' : v < 0.8 ? '#9498ac' : '#8488a0'); box(x, y, 24, 1, '#a8acbc'); box(x, y + 15, 24, 1, '#6c6c88'); box(x + 23, y, 1, 16, '#6c6c88'); if (v > 0.86) { box(x + 6, y + 5, 4, 1, '#6c6c88'); box(x + 9, y + 6, 1, 4, '#6c6c88'); } }
  box(0, 0, ROOM.w, 60, '#7c7c94'); for (let y = 0, r = 0; y < 57; y += 9, r++) for (let x = -(r % 2) * 9; x < ROOM.w; x += 18) { box(x, y, 17, 8, hash(x, y, 132) < 0.5 ? '#84849c' : '#7c7c94'); box(x, y, 17, 1, '#9898ac'); }
  box(0, 55, ROOM.w, 5, '#50506c'); box(0, 55, ROOM.w, 1, '#a8acbc');
  const glass = (x, w, h) => { const p = new Px(w, h), r = w / 2; for (let y = 0; y < h; y++) for (let i = 0; i < w; i++) { if (y < r && Math.hypot(i + 0.5 - r, y + 0.5 - r) > r) continue; const e = i < 2 || i > w - 3 || y > h - 3 || (y < r && Math.hypot(i + 0.5 - r, y + 0.5 - r) > r - 2), dx = i + 0.5 - r, dy = y - h * 0.4, a = Math.hypot(dx, dy), ray = Math.floor((Math.atan2(dy, dx) + Math.PI) / (Math.PI / 6)); p.set(i, y, e ? '#38344a' : a < 4 ? '#fff4c0' : a < 5 ? '#38344a' : y > h * 0.72 ? ((i + y) % 6 < 3 ? '#58a350' : '#2f7442') : (Math.atan2(dy, dx) + Math.PI) % (Math.PI / 6) < 0.07 ? '#38344a' : ray % 2 ? '#f0b444' : '#5676d0'); } q.drawImage(p.bake(), x, 6); };
  glass(140, 40, 46); for (const x of [30, 74, 222, 266]) glass(x, 24, 40);
  // dais and carpet
  box(98, 74, 124, 30, '#6c6c88'); box(98, 74, 124, 22, '#b4b8c4'); box(98, 74, 124, 2, '#dadcd8'); box(98, 95, 124, 1, '#50506c'); box(98, 103, 124, 1, '#50506c');
  box(142, 78, 36, ROOM.h - 78, '#1e2a66'); box(144, 78, 32, ROOM.h - 78, '#33489c'); box(146, 78, 1, ROOM.h, '#f0b444'); box(173, 78, 1, ROOM.h, '#f0b444'); for (let y = 118; y < 250; y += 24) for (let j = 0; j < 5; j++) { box(160 - j, y + j, j * 2 + 1, 1, '#5676d0'); box(156 + j, y + 5 + j, 9 - j * 2, 1, '#5676d0'); } box(142, 95, 36, 1, '#1e2a66');
  return c;
}
const HOLYPROP = {
  altar: () => new Px(60, 32).box(4, 9, 52, 21, '#c8ccd4').box(4, 27, 52, 3, '#7c7c8c').box(1, 6, 58, 5, '#ffffff').box(1, 10, 58, 1, '#a8aab2').box(18, 7, 24, 18, '#fffaf0').box(18, 23, 24, 2, '#f0b444').ell(30, 15, 4, 4, R.gold).cap(30, 9, 30, 21, 0.5, 0.5, R.gold).cap(24, 15, 36, 15, 0.5, 0.5, R.gold).edge().bake(),
  pillar: () => { const p = new Px(26, 84); p.box(5, 8, 16, 66, '#c8ccd4').box(5, 8, 3, 66, '#ffffff').box(10, 8, 1, 66, '#a8aab2').box(14, 8, 1, 66, '#a8aab2').box(18, 8, 3, 66, '#8c90a4').box(1, 1, 24, 5, '#e8eaec').box(3, 6, 20, 3, '#a8aab2').box(3, 73, 20, 4, '#e8eaec').box(1, 77, 24, 6, '#a8aab2').box(1, 77, 24, 1, '#ffffff'); return p.edge().bake(); },
  pew: () => new Px(66, 24).box(2, 2, 62, 9, '#8c5c3a').box(2, 2, 62, 2, '#bc8850').box(2, 11, 62, 6, '#a8744a').box(2, 11, 62, 1, '#d8a468').box(4, 17, 4, 6, '#3a2420').box(58, 17, 4, 6, '#3a2420').edge().bake(),
  candles: () => new Px(24, 34).box(11, 14, 3, 17, '#b87828').box(6, 30, 13, 3, '#7a4a1c').box(3, 13, 19, 2, '#f0b444').box(3, 6, 3, 7, '#fffaf0').box(11, 4, 3, 9, '#fffaf0').box(19, 6, 3, 7, '#fffaf0').edge().bake(),
  cot: () => new Px(44, 24).box(2, 10, 40, 9, '#e8dcbc').box(2, 10, 40, 2, '#fffaf0').box(2, 17, 40, 2, '#8c5c3a').box(4, 19, 3, 4, '#3a2420').box(37, 19, 3, 4, '#3a2420').box(3, 8, 9, 6, '#fffaf0').edge().bake(),
};
function cryptRoom(kind, seed) {
  const c = mk(ROOM.w, ROOM.h), q = c.getContext('2d'), box = (x, y, w, h, k) => { q.fillStyle = k; q.fillRect(x, y, w, h); }, W5 = R.wet, h2 = (a, b, s) => hash(a + seed * 97, b, s);
  for (let y = 60, r = 0; y < ROOM.h; y += 14, r++) for (let x = -(r % 2) * 13; x < ROOM.w; x += 26) { const v = h2(x, y, 151); box(x, y, 26, 14, v < 0.4 ? '#2c444a' : v < 0.8 ? '#30494e' : '#283e46'); box(x, y, 26, 1, W5[3]); box(x, y + 13, 26, 1, W5[1]); box(x + 25, y, 1, 14, W5[1]); if (v > 0.75) { box(x + 7, y + 4, 5, 1, W5[1]); box(x + 11, y + 5, 1, 5, W5[1]); box(x + 12, y + 9, 4, 1, W5[1]); } if (v < 0.16) for (let i = 0; i < 7; i++) box(x + h2(i, x + y, 152) * 24 | 0, y + h2(i, x - y, 153) * 12 | 0, 2, 1, i % 2 ? '#2f7442' : '#1d4a34'); }
  for (let i = 0; i < 5; i++) { // standing water
    const x = i % 2 ? 40 + h2(i, 1, 154) * 60 : 216 + h2(i, 2, 154) * 60, y = 100 + h2(i, 3, 154) * 120, rx = 14 + h2(i, 4, 154) * 16, ry = 5 + h2(i, 5, 154) * 6;
    for (let b = -ry - 1 | 0; b <= ry + 1; b++) for (let a = -rx - 1 | 0; a <= rx + 1; a++) { const d = Math.hypot(a / rx, b / ry) + (noise2(a / 5 + i * 9, b / 3) - 0.5) * 0.5; if (d < 1) box(x + a | 0, y + b | 0, 1, 1, d > 0.86 ? W5[1] : b < -ry * 0.3 ? '#1c5a66' : (a + b * 3 | 0) % 13 === 0 ? '#58a8a8' : '#17505a'); }
  }
  const brick = (x0, y0, w, h) => { for (let y = 0, r = 0; y < h; y += 8, r++) for (let x = -(r % 2) * 8; x < w; x += 16) { const a = Math.max(x, 0), b = Math.min(x + 15, w), v = h2(x + x0, y + y0, 155); if (b <= a) continue; box(x0 + a, y0 + y, b - a, 7, v < 0.5 ? '#3c565a' : v < 0.88 ? '#456466' : '#2f7442'); box(x0 + a, y0 + y, b - a, 1, W5[4]); box(x0 + a, y0 + y + 6, b - a, 1, W5[2]); } };
  box(0, 0, ROOM.w, 60, W5[0]); brick(0, 0, ROOM.w, 56); box(0, 55, ROOM.w, 5, W5[0]);
  box(0, 60, 14, ROOM.h, W5[0]); box(306, 60, 14, ROOM.h, W5[0]); brick(0, 60, 12, 202); brick(308, 60, 12, 202);
  box(0, 242, 134, 20, W5[0]); box(186, 242, 134, 20, W5[0]); brick(0, 244, 132, 18); brick(188, 244, 132, 18); box(0, 242, 132, 2, W5[4]); box(188, 242, 132, 2, W5[4]);
  for (const x of [58, 262]) { box(x - 9, 0, 18, 60, W5[1]); box(x - 8, 0, 16, 58, '#456466'); box(x - 8, 0, 3, 58, W5[4]); box(x + 5, 0, 3, 58, W5[2]); box(x - 11, 52, 22, 8, W5[2]); box(x - 11, 52, 22, 1, W5[4]); }
  for (let i = 0; i < 9; i++) { const x = 20 + h2(i, 6, 156) * 280 | 0, n = 8 + h2(i, 7, 156) * 24 | 0; if (Math.abs(x - 160) > 34) for (let y = 0; y < n; y++) box(x + Math.round(Math.sin(y / 3 + i) * 1.2), y, 2, 1, y % 4 < 2 ? '#2f7442' : '#1d4a34'); } // hanging roots
  if (kind !== 'lord') { const p = new Px(56, 60); for (let y = 0; y < 60; y++) for (let x = 0; x < 56; x++) { const d = y < 26 ? Math.hypot(x - 27.5, y - 26) : Math.abs(x - 27.5); if (d < 27) p.set(x, y, d > 25.5 ? W5[4] : d > 20 ? ((y < 26 ? Math.floor(Math.atan2(y - 26, x - 27.5) * 5) : y >> 3) % 2 ? '#648684' : '#547472') : d > 18.5 ? W5[0] : y > 38 ? [W5[2], W5[1], '#101c24'][clamp((58 - y) / 7 | 0, 0, 2)] : '#0a1218'); } q.drawImage(p.bake(), 132, 0); }
  else {
    box(100, 74, 120, 34, W5[1]); box(102, 72, 116, 28, '#547472'); box(102, 72, 116, 2, '#8caaa4'); box(102, 99, 116, 1, W5[0]); box(142, 98, 36, 146, '#3a1c38'); box(144, 98, 32, 146, '#542a4c'); box(146, 98, 1, 146, '#b87828'); box(173, 98, 1, 146, '#b87828'); for (let i = 0; i < 22; i++) box(144 + h2(i, 8, 157) * 28 | 0, 104 + h2(i, 9, 157) * 130 | 0, 3, 2, '#3a1c38');
    for (const x of [96, 200]) { box(x, 8, 24, 38, '#3a1c38'); box(x + 2, 8, 20, 36, '#643058'); for (let j = 0; j < 6; j++) box(x + 11 - j, 18 + j, j * 2 + 2, 1, '#f0b444'); box(x + 6, 25, 12, 2, '#b87828'); box(x + 2, 44, 6, 5, '#643058'); box(x + 13, 44, 5, 8, '#643058'); }
  }
  return c;
}
const CRYPTPROP = {
  coffin: () => new Px(34, 50).poly([[8, 2], [26, 2], [32, 14], [27, 47], [7, 47], [2, 14]], R.wet.slice(2), (x) => 0.9 - x / 50).poly([[11, 6], [23, 6], [28, 15], [24, 42], [10, 42], [6, 15]], R.wet.slice(1, 4), (x) => 0.8 - x / 60).poly([[17, 12], [21, 18], [17, 24], [13, 18]], R.wet.slice(3), 0.8).box(12, 30, 10, 1, R.wet[4]).box(12, 33, 10, 1, R.wet[4]).edge('#0a1218').bake(),
  bones: () => new Px(26, 14).cap(4, 11, 15, 8, 1, 1, R.bone).cap(8, 6, 18, 12, 1, 1, R.bone).ell(20, 6, 4, 4, R.bone).box(18, 6, 2, 2, '#16161f').box(21, 6, 2, 2, '#16161f').edge('#0a1218').bake(),
  urn: () => new Px(18, 24).ell(9, 14, 7, 8, R.brown).box(6, 3, 7, 4, '#8c5c3a').box(5, 2, 9, 2, '#bc8850').box(3, 13, 13, 1, '#f0b444').edge('#0a1218').bake(),
  chest: () => new Px(32, 26).box(2, 9, 28, 15, '#8c5c3a').box(2, 16, 28, 1, '#603c2c').poly([[2, 10], [5, 2], [27, 2], [30, 10]], R.brown, 0.85).box(2, 9, 28, 2, '#f0b444').box(6, 2, 3, 22, '#b87828').box(23, 2, 3, 22, '#b87828').box(14, 8, 5, 6, '#ffe890').box(16, 10, 1, 3, '#3a2420').edge('#0a1218').bake(),
  opened: () => new Px(32, 32).box(2, 1, 28, 10, '#603c2c').box(2, 1, 28, 2, '#f0b444').box(5, 4, 22, 7, '#3a2420').box(2, 14, 28, 16, '#8c5c3a').box(2, 22, 28, 1, '#603c2c').ell(16, 13, 12, 5, R.gold).ell(10, 11, 3, 3, R.gold).ell(20, 10, 2, 2, R.red).box(2, 15, 28, 2, '#f0b444').box(6, 15, 3, 15, '#b87828').box(23, 15, 3, 15, '#b87828').edge('#0a1218').bake(),
  hoard: () => { const p = new Px(64, 30).ell(32, 24, 30, 9, R.gold).ell(22, 17, 15, 9, R.gold).ell(42, 19, 13, 8, R.gold); for (let i = 0; i < 40; i++) p.box(6 + hash(i, 161) * 52, 12 + hash(i, 162) * 15, 2, 1, i % 3 ? '#ffe890' : '#7a4a1c'); return p.ell(18, 9, 3, 3, R.red).ell(46, 13, 3, 3, R.wisp).cap(30, 14, 38, 2, 1.2, 1, R.steel).box(27, 11, 8, 2, '#8c5c3a').edge('#0a1218').bake(); },
  throne: () => new Px(54, 62).box(6, 2, 42, 58, '#30494e').box(6, 2, 42, 2, '#8caaa4').box(6, 2, 3, 58, '#648684').box(10, 8, 34, 34, '#22363e').poly([[4, 8], [8, 0], [12, 8]], R.wet, 0.9).poly([[42, 8], [46, 0], [50, 8]], R.wet, 0.6).box(2, 40, 50, 6, '#456466').box(2, 40, 50, 1, '#8caaa4').box(9, 46, 36, 13, '#456466').edge('#0a1218').bake(),
};

// Where everything is, for the page. Each prop is [name, x, y] by its feet, with a
// fourth number if it should be drawn as if it stood further forward or back.
// lights are [x, y, reach]; fires are [x, y, size, cold]; at is what the hero came for.
const ROOMS = {
  inn: { art: taproom, path: [[160, 256], [160, 156], [222, 156], [222, 126]], at: [246, 88], keeper: ['keeper', 246, 88], lights: [[150, 60, 80], [250, 50, 66], [36, 130, 36], [190, 190, 80]], fires: [[150, 64, 6]],
    set: [['board', 48, 60, 1], ['barrel', 184, 72], ['barrel', 306, 128], ['barrel', 294, 136], ['bar', 250, 108], ['table', 63, 142], ['table', 263, 208], ['table', 60, 216], ['stool', 30, 214], ['stool', 92, 216], ['stool', 288, 206], ['stool', 262, 120]] },
  market: { art: emporium, path: [[160, 256], [160, 182], [216, 182], [216, 126]], at: [236, 88], keeper: ['shopkeep', 236, 88], lights: [[230, 80, 150], [160, 262, 90], [50, 90, 80]], fires: [],
    set: [['elk', 44, 104, 104], ['rail', 47, 126], ['bar', 236, 108], ['crate', 304, 122], ['crate', 292, 136], ['sack', 306, 150], ['crate', 20, 214], ['crate', 44, 218], ['sack', 30, 230], ['sack', 296, 226]] },
  temple: { art: sanctum, path: [[160, 256], [160, 126]], at: [76, 146], keeper: ['priest', 160, 80], lights: [[160, 70, 110], [70, 150, 56], [250, 150, 56], [160, 190, 90]], fires: [[100, 65, 1], [108, 63, 1], [116, 65, 1], [204, 65, 1], [212, 63, 1], [220, 65, 1]],
    set: [['altar', 160, 102], ['candles', 108, 92], ['candles', 212, 92], ['pillar', 24, 130], ['pillar', 296, 130], ['pillar', 24, 238], ['pillar', 296, 238], ['pew', 250, 172], ['pew', 250, 206], ['pew', 76, 206], ['cot', 76, 146]] },
  crypt: { art: () => cryptRoom('room', 1), path: [[160, 256], [160, 164], [204, 164]], at: [238, 162], lights: [[160, 170, 110], [58, 34, 46], [262, 34, 46], [232, 146, 60]], fires: [[58, 34, 3, 1], [262, 34, 3, 1]],
    set: [['urn', 262, 122], ['urn', 278, 128], ['coffin', 52, 130], ['bones', 90, 190], ['bones', 60, 222]] },
  hall: { art: () => cryptRoom('lord', 4), path: [[160, 256], [160, 156]], at: [160, 122], lights: [[160, 150, 120], [58, 34, 46], [262, 34, 46], [160, 80, 70]], fires: [[58, 34, 3, 1], [262, 34, 3, 1]],
    set: [['throne', 160, 96], ['coffin', 44, 160], ['coffin', 276, 160], ['urn', 40, 222], ['urn', 280, 222], ['bones', 90, 204]] },
};
const KEEPERS = ['keeper', 'shopkeep', 'priest'];

// ---- Pack it all into one sheet, tallest first, and say where everything went.
function sheet() {
  const sprites = {}, jobs = [], add = (name, frames, fps = 0) => jobs.push({ name, frames, fps });
  const heroes = Object.keys(LOOK).filter((k) => k !== 'bones' && !KEEPERS.includes(k));
  for (const c of heroes) {
    const w = walker(c);
    for (const d of ['down', 'up', 'left']) add(`walk/${c}/${d}`, w[d]);
    add(`battle/${c}`, [fighterFor(c, 0), fighterFor(c, 1)]);
  }
  for (const k in PETS) { add(`pet/${k}`, [0, 1].map((f) => PETS[k](f).edge().bake()), 4); add(`battlepet/${k}`, [0, 1].map((f) => flip(PETBIG(k, f))), 2); }
  const foes = {};
  for (const k in BEASTS) { foes[k] = `foe/${k.toLowerCase().replace(/^(an?|the) /, '').replace(/[^a-z]+/g, '-')}`; add(foes[k], [beast(BEASTS[k])]); }
  for (const k in PROP) add(`prop/${k}`, [PROP[k]()]);
  for (const k in EXTRA) add(k, [EXTRA[k]()]);
  for (const k in TEX) add(`ground/${k}`, TEX[k].map((d) => { const p = new Px(16, 16); p.d = d; return p.bake(); }));
  add('ground/water', SEA, 3);
  for (const k in SEALIFE) add(k, SEALIFE[k]());
  for (const k of KEEPERS) add(`walk/${k}/down`, walker(k).down);
  for (const props of [ROOMPROP, SHOPPROP, HOLYPROP, CRYPTPROP]) for (const k in props) add(`room/${k}`, [props[k]()]);
  const size = (j) => [j.frames[0].width * j.frames.length, j.frames[0].height];
  jobs.sort((a, b) => size(b)[1] - size(a)[1] || (a.name < b.name ? -1 : 1));
  const width = 1024, shelves = [];
  let tall = 0;
  for (const j of jobs) {
    const [w, h] = size(j);
    let s = shelves.find((q) => q.x + w <= width && h <= q.h);
    if (!s) { s = { x: 0, y: tall, h }; tall += h; shelves.push(s); }
    sprites[j.name] = { image: 'sheet.png', x: s.x, y: s.y, w: w / j.frames.length, h, frames: j.frames.length, ...(j.fps ? { fps: j.fps } : {}) };
    s.x += w;
  }
  const c = mk(width, tall), q = c.getContext('2d');
  for (const j of jobs) j.frames.forEach((f, i) => { const s = sprites[j.name]; q.drawImage(f, s.x + i * s.w, s.y); });
  const images = { 'sheet.png': c.toDataURL() }, backdrops = {};
  for (const b of ['plains', 'forest', 'coast', 'mountain', 'swamp', 'dungeon']) { backdrops[b] = `back-${b}.png`; images[backdrops[b]] = backdrop(b, 0).toDataURL(); }
  const rooms = {};
  for (const k in ROOMS) { const { art, ...rest } = ROOMS[k]; rooms[k] = { image: `room-${k}.png`, ...rest }; images[rooms[k].image] = art().toDataURL(); }
  return JSON.stringify({ images, manifest: { sprites, foes, backdrops, rooms } });
}
