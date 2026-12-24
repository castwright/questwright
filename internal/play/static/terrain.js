// The land the top-down view walks on. The game only knows towns and which
// terrain is nearest; the rest is made up here from fixed noise, so it comes out
// the same for everyone, every time. One map unit is one tile.
export const TILE = 16;
// How much of each ground the snow leaves bare in midwinter, 0 to 1.
const BARE = { mountain: 0.2, forest: 0.32, plains: 0.32, swamp: 0.45, coast: 0.55, road: 0.68, plaza: 0.72 };
const CHUNK = 8; // tiles a side: ground is drawn once per chunk and kept
const SIDE = CHUNK * TILE;

export const hash = (x, y = 0, s = 0) => {
  let n = Math.imul(x | 0, 374761393) + Math.imul(y | 0, 668265263) + Math.imul(s, 1274126177) | 0;
  n = Math.imul(n ^ (n >>> 13), 1274126177);
  return ((n ^ (n >>> 16)) >>> 0) / 4294967296;
};
const lerp = (a, b, t) => a + (b - a) * t;
const noise = (x, y, s) => {
  const a = Math.floor(x), b = Math.floor(y), u = x - a, v = y - b, e = u * u * (3 - 2 * u), f = v * v * (3 - 2 * v);
  return lerp(lerp(hash(a, b, s), hash(a + 1, b, s), e), lerp(hash(a, b + 1, s), hash(a + 1, b + 1, s), e), f);
};

export const DEEP = 6; // depth stops counting here

const SEA = 16; // tiles a side: open water gets one thing to look at per square this big
const SEEN = [['islet', 0.34], ['reef', 0.6], ['rocks', 0.78], ['wreck', 0.84]]; // and how likely each is, added up
const CORAL = [[232, 120, 120], [240, 180, 68], [150, 92, 160], [88, 172, 156]];

// Where a town's buildings go, in tiles from its middle.
const PLOTS = [[-6, -4, 'house'], [6, -4, 'service'], [-7, 3, 'house3'], [7, 4, 'house'], [0, -7, 'house2'], [3, -1, 'well'], [-3, 8, 'house2'], [5, 9, 'house3']];

export class Terrain {
  constructor(sprites, map) {
    this.sprites = sprites;
    this.towns = map.towns || [];
    this.size = map.size || 500;
    this.cells = new Map();
    this.chunks = new Map();
    this.built = new Map();
    this.sights = new Map();
    for (const t of this.towns) {
      for (const [dx, dy, kind] of PLOTS) {
        const what = kind !== 'service' ? kind : t.service === 'temple' ? 'temple' : 'house2';
        this.built.set(`${t.x + dx},${t.y + dy}`, `prop/${what}`);
      }
    }
  }

  // near is the closest town, which is what decides the terrain in the game too.
  near(x, y) {
    let best = null, d = Infinity;
    for (const t of this.towns) {
      const n = (t.x - x) ** 2 + (t.y - y) ** 2;
      if (n < d) { best = t; d = n; }
    }
    return best;
  }

  // road is how far (x, y) is from a road. They run from the first town to the
  // others, which is the way a hero walks between them.
  road(x, y) {
    const [hub, ...rest] = this.towns;
    let d = Infinity;
    for (const t of rest) {
      const dx = t.x - hub.x, dy = t.y - hub.y, len = Math.hypot(dx, dy);
      const at = ((x - hub.x) * dx + (y - hub.y) * dy) / (len * len);
      if (at < 0 || at > 1) continue;
      const bend = (noise(x / 17, y / 17, 5) - 0.5) * 12 * Math.min(1, at * 6, (1 - at) * 6);
      d = Math.min(d, Math.abs(((x - hub.x) * dy - (y - hub.y) * dx) / len + bend));
    }
    return d;
  }

  // cell is what's on one tile: its ground, and anything growing there.
  cell(x, y) {
    const id = x * 4096 + y;
    let c = this.cells.get(id);
    if (c) return c;
    c = this.plain(x, y);
    if (c.ground === 'water') this.dress(c, x, y);
    if (this.cells.size > 60000) this.cells.clear();
    this.cells.set(id, c);
    return c;
  }

  // sight is what there is to see in one square of the sea, if it's open water.
  sight(sx, sy) {
    const id = `${sx},${sy}`;
    let s = this.sights.get(id);
    if (s !== undefined) return s;
    const x = sx * SEA + 5 + Math.floor(hash(sx, sy, 61) * 6), y = sy * SEA + 5 + Math.floor(hash(sx, sy, 62) * 6), r = hash(sx, sy, 63);
    const open = [[0, 0], [5, 0], [-5, 0], [0, 5], [0, -5], [4, 4], [-4, 4], [4, -4], [-4, -4]].every(([a, b]) => this.plain(x + a, y + b).ground === 'water');
    const kind = open && SEEN.find(([, p]) => r < p)?.[0];
    s = kind ? { kind, x, y, size: 1.7 + hash(sx, sy, 64) * 1.6 } : null;
    if (this.sights.size > 4000) this.sights.clear();
    this.sights.set(id, s);
    return s;
  }

  // dress puts the sea's sights on a tile of water.
  dress(c, x, y) {
    const s = this.sight(Math.floor(x / SEA), Math.floor(y / SEA));
    if (!s) return;
    const dx = x - s.x, dy = y - s.y, far = Math.hypot(dx, dy * 1.25) + (hash(x, y, 65) - 0.5) * 0.7;
    if (s.kind === 'islet' && far < s.size) {
      c.ground = 'coast';
      c.prop = !dx && !dy ? 'prop/palm' : far < s.size - 0.8 && hash(x, y, 66) < 0.3 ? 'prop/palm' : hash(x, y, 66) > 0.88 ? 'prop/rock' : null;
    }
    if (s.kind === 'rocks' && far < 3 && (!dx && !dy || hash(x, y, 67) < 0.12)) c.prop = 'prop/skerry';
    if (s.kind === 'reef' && far < 5) c.reef = s;
    if (s.kind === 'wreck' && !dx && !dy) c.prop = 'prop/wreck';
  }

  // depth is how many tiles it is to dry land, up to DEEP, and 0 on it.
  depth(x, y) {
    const c = this.cell(x, y);
    if (c.depth !== undefined) return c.depth;
    if (c.ground !== 'water') return (c.depth = 0);
    for (let r = 1; r < DEEP; r++) {
      for (let i = -r; i <= r; i++) {
        for (const [a, b] of [[i, -r], [i, r], [-r, i], [r, i]]) if (this.cell(x + a, y + b).ground !== 'water') return (c.depth = r);
      }
    }
    return (c.depth = DEEP);
  }

  // plain is a tile before the sea is dressed up.
  plain(x, y) {
    let c;
    const n = this.size, t = this.near(x, y);
    const land = this.near(x + (noise(x / 7, y / 7, 1) - 0.5) * 12, y + (noise(x / 7, y / 7, 2) - 0.5) * 12)?.terrain || 'plains';
    const road = this.road(x, y);
    const town = t ? Math.max(Math.abs(t.x - x), Math.abs(t.y - y) * 1.1) : Infinity;
    const rim = Math.min(x, y, n - x, n - y) + noise(x / 5, y / 5, 7) * 9 - 6;
    const sea = land === 'coast' ? noise(x / 12, y / 12, 4) + (45 - Math.min(x, n - y)) * 0.015
      : land === 'swamp' ? noise(x / 4, y / 4, 6) - 0.08 : noise(x / 9, y / 9, 8) - 0.18;
    const wet = town > 12 && (rim < 1 || (road > 2.2 && sea > 0.6));
    c = { land, ground: wet ? 'water' : town < 4.2 ? 'plaza' : road < 1.1 ? 'road' : land, prop: null };
    if (!wet && town > 10 && road > 1.4) {
      const r = hash(x, y, 11), d = noise(x / 5, y / 5, 12), far = road > 2.4;
      let p = null;
      if (land === 'forest') p = far && r < 0.16 + d * 0.5 ? (r < 0.1 ? 'pine' : 'tree') : r > 0.93 ? 'flower' : null;
      if (land === 'mountain') p = far && r < d * 0.42 - 0.1 ? 'peak' : r > 0.92 ? 'pine' : r > 0.85 ? 'rock' : null;
      if (land === 'plains') p = far && r < d * 0.3 - 0.08 ? 'tree' : r > 0.89 ? 'flower' : null;
      if (land === 'coast') p = far && r < 0.07 ? 'palm' : r > 0.96 ? 'rock' : null;
      if (land === 'swamp') p = far && r < 0.13 ? 'dead' : r > 0.82 ? 'reeds' : null;
      if (p) c.prop = `prop/${p}`;
    }
    return c;
  }

  prop(x, y) {
    const p = this.built.get(`${x},${y}`) || this.cell(x, y).prop;
    return this.winter && p === 'prop/flower' ? null : p;
  }

  has(cx, cy) { return this.chunks.has(`${cx},${cy}`); }

  // tint is the water's own color over the waves at a pixel: pale in the shallows,
  // dark a long way out, in steps with ragged edges. Nothing in between.
  tint(px, py) {
    const x = px / TILE - 0.5, y = py / TILE - 0.5, a = Math.floor(x), b = Math.floor(y);
    const near = lerp(lerp(this.depth(a, b), this.depth(a + 1, b), x - a), lerp(this.depth(a, b + 1), this.depth(a + 1, b + 1), x - a), y - b);
    const d = near + (noise(px / 90, py / 60, 34) - 0.5) * near * 0.9 + (((px & 1) + (py & 1) * 2) / 4 - 0.4) * 0.5;
    if (d < 1.1) return [124, 212, 204, 120];
    if (d < 2.1) return [96, 192, 204, 70];
    if (d > 6.2) return [18, 44, 104, 110];
    return d > 4.7 ? [24, 58, 122, 60] : null;
  }

  // coral is a reef's color at a pixel: round heads on a pale shelf, thinning out
  // toward the edge. Null where there's only sea.
  coral(s, px, py) {
    const far = Math.hypot(px / TILE - 0.5 - s.x, (py / TILE - 0.5 - s.y) * 1.25) / (s.size + 1) + (noise(px / 14, py / 14, 37) - 0.5) * 0.7;
    if (far > 1) return null;
    for (let b = (py >> 3) - 1; b <= (py >> 3) + 1; b++) {
      for (let a = (px >> 3) - 1; a <= (px >> 3) + 1; a++) {
        if (hash(a, b, 38) < 0.25 + far * 0.6) continue;
        const dx = px - a * 8 - hash(a, b, 39) * 7, dy = py - b * 8 - hash(a, b, 40) * 7, r = 1.8 + hash(a, b, 41) * 2.4, d = Math.hypot(dx, dy * 1.3);
        if (d > r) continue;
        const [red, green, blue] = CORAL[Math.floor(hash(a, b, 36) * CORAL.length)], lit = d > r - 1 && dy > 0 ? 0.6 : dx + dy < -r * 0.5 ? 1.25 : 1;
        return [red * lit, green * lit, blue * lit, 165];
      }
    }
    return far < 0.8 ? [96, 192, 204, 80] : null;
  }

  // freeze lays midwinter's snow on the ground, or clears it.
  freeze(winter) {
    if (winter === !!this.winter) return;
    this.winter = winter;
    this.chunks.clear();
  }

  // chunk is the ground of one 8x8 block, see-through where there's water. Borders
  // between grounds wobble, so they look worn and not cut.
  chunk(cx, cy) {
    const id = `${cx},${cy}`;
    let c = this.chunks.get(id);
    if (c) return c;
    c = document.createElement('canvas');
    c.width = c.height = SIDE;
    const g = c.getContext('2d'), im = g.createImageData(SIDE, SIDE), out = im.data;
    const kinds = [], K = CHUNK + 4;
    for (let y = -2; y < K - 2; y++) for (let x = -2; x < K - 2; x++) kinds.push(this.cell(cx * CHUNK + x, cy * CHUNK + y).ground);
    const wide = SIDE + 4, at = [];
    for (let y = -4; y < SIDE + 2; y++) {
      for (let x = -2; x < SIDE + 2; x++) {
        const px = cx * SIDE + x, py = cy * SIDE + y;
        const tx = Math.floor((x + (noise(px / 6, py / 6, 31) - 0.5) * 9) / TILE) + 2, ty = Math.floor((y + (noise(px / 6, py / 6, 32) - 0.5) * 9) / TILE) + 2;
        at.push(kinds[ty * K + tx]);
      }
    }
    const kind = (x, y) => at[(y + 4) * wide + x + 2];
    const put = (i, r, gr, b) => { out[i] = r; out[i + 1] = gr; out[i + 2] = b; out[i + 3] = 255; };
    for (let y = 0; y < SIDE; y++) {
      for (let x = 0; x < SIDE; x++) {
        const k = kind(x, y), up = kind(x, y - 1), left = kind(x - 1, y), i = (y * SIDE + x) * 4;
        if (k === 'water') { // a bank above, foam everywhere else
          if (up !== k) put(i, 108, 90, 72);
          else if (kind(x, y - 2) !== k || kind(x, y - 3) !== k) put(i, 140, 116, 84);
          else if (kind(x, y - 4) !== k || left !== k || kind(x + 1, y) !== k || kind(x, y + 1) !== k) put(i, 212, 240, 236);
          else {
            const px = cx * SIDE + x, py = cy * SIDE + y;
            const reef = this.cell(cx * CHUNK + (x >> 4), cy * CHUNK + (y >> 4)).reef, c = reef && this.coral(reef, px, py) || this.tint(px, py);
            if (c) { put(i, c[0], c[1], c[2]); out[i + 3] = c[3]; }
          }
          continue;
        }
        const tex = this.sprites.pixels(`ground/${k}`);
        const v = Math.floor(hash(cx * CHUNK + (x >> 4), cy * CHUNK + (y >> 4), 33) * tex.frames);
        const j = ((y & 15) * tex.width + v * TILE + (x & 15)) * 4;
        const lit = k === 'road' ? (up !== k || left !== k ? 0.82 : 1) : up === 'road' || left === 'road' ? 1.12 : 1;
        const px = cx * SIDE + x, py = cy * SIDE + y;
        if (this.winter && noise(px / 26, py / 20, 71) + (noise(px / 5, py / 5, 72) - 0.5) * 0.22 > BARE[k]) { // the ground still shows through, faintly
          const l = (tex.data[j] + tex.data[j + 1] + tex.data[j + 2]) / 765 * lit;
          put(i, 196 + l * 56, 210 + l * 44, 230 + l * 25);
          continue;
        }
        put(i, tex.data[j] * lit, tex.data[j + 1] * lit, tex.data[j + 2] * lit);
      }
    }
    g.putImageData(im, 0, 0);
    if (this.chunks.size > 160) this.chunks.delete(this.chunks.keys().next().value);
    this.chunks.set(id, c);
    return c;
  }
}
export const CHUNK_PX = SIDE;
