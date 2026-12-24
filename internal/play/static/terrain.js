// The land the top-down view walks on. The game only knows towns and which
// terrain is nearest; the rest is made up here from fixed noise, so it comes out
// the same for everyone, every time. One map unit is one tile.
export const TILE = 16;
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
    if (this.cells.size > 60000) this.cells.clear();
    this.cells.set(id, c);
    return c;
  }

  prop(x, y) { return this.built.get(`${x},${y}`) || this.cell(x, y).prop; }

  has(cx, cy) { return this.chunks.has(`${cx},${cy}`); }

  // chunk is the ground of one 8x8 block, clear where there's water. Borders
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
          continue;
        }
        const tex = this.sprites.pixels(`ground/${k}`);
        const v = Math.floor(hash(cx * CHUNK + (x >> 4), cy * CHUNK + (y >> 4), 33) * tex.frames);
        const j = ((y & 15) * tex.width + v * TILE + (x & 15)) * 4;
        const lit = k === 'road' ? (up !== k || left !== k ? 0.82 : 1) : up === 'road' || left === 'road' ? 1.12 : 1;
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
