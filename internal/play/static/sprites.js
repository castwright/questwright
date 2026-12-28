import { Wardrobe } from './looks.js';

// loadPack reads the world's sprite pack, if it has one: what heroes look like in
// a fight, in place of the built-in art. Resolves to null without one.
export async function loadPack() {
  const res = await fetch('pack/pack.json');
  if (!res.ok) throw new Error('no answer about a sprite pack');
  const pack = await res.json();
  if (!pack) return null;
  await Promise.all(Object.values(pack.heroes).map(async (h) => { h.image = await picture(`pack/${h.sheet}`); }));
  return pack;
}

async function picture(src) {
  const img = new Image();
  // Not img.decode(): browsers can put that off while the tab is hidden.
  await new Promise((resolve, reject) => {
    img.onload = resolve;
    img.onerror = () => reject(new Error(`no sprite sheet ${src}`));
    img.src = src;
  });
  return img;
}

// Every picture is looked up by name in topdown/manifest.json, so new art is a
// new manifest and images, not new code.
export async function loadSprites() {
  const base = new URL('./topdown/', import.meta.url);
  const res = await fetch(new URL('manifest.json', base));
  if (!res.ok) throw new Error('no sprite manifest');
  const { sprites, looks, foes, backdrops, rooms } = await res.json();
  const images = {}, read = {}, white = {};
  await Promise.all([...new Set(Object.values({ ...sprites, ...looks.parts }).map((s) => s.image).concat(Object.values(backdrops), Object.values(rooms).map((r) => r.image)))].map(async (name) => {
    images[name] = await picture(new URL(name, base));
  }));
  const wardrobe = new Wardrobe(looks, images);
  const get = (name) => sprites[name] || wardrobe.get(name);
  return {
    foes,
    // hero names the picture of { key, cls, race }: down, up, left or battle.
    hero: (who, pose) => wardrobe.wear(who, pose),
    looks,
    images,
    job: (cls) => wardrobe.job(cls),
    room: (name) => rooms[name],
    image: (name) => images[name],
    backdrop: (biome) => images[backdrops[biome] || backdrops.plains],
    // pixels is a sprite's own colors, for painting with: every frame, side by side.
    pixels(name) {
      if (read[name]) return read[name];
      const s = sprites[name], c = document.createElement('canvas'), wide = s.w * s.frames;
      c.width = wide;
      c.height = s.h;
      const g = c.getContext('2d', { willReadFrequently: true });
      g.drawImage(images[s.image], s.x, s.y, wide, s.h, 0, 0, wide, s.h);
      return (read[name] = { data: g.getImageData(0, 0, wide, s.h).data, width: wide, frames: s.frames });
    },
    get,
    // snowy is a sprite's first frame with snow lying on whatever faces up.
    snowy(name) {
      if (white[name]) return white[name];
      const s = sprites[name], c = document.createElement('canvas'), deep = Math.min(6, s.h * 0.16);
      c.width = s.w;
      c.height = s.h;
      const g = c.getContext('2d');
      g.drawImage(images[s.image], s.x, s.y, s.w, s.h, 0, 0, s.w, s.h);
      const im = g.getImageData(0, 0, s.w, s.h), d = im.data;
      for (let x = 0; x < s.w; x++) {
        let top = 0;
        while (top < s.h && !d[(top * s.w + x) * 4 + 3]) top++;
        const end = Math.min(s.h, top + 1 + Math.round(deep * (0.75 + Math.sin(x * 1.9) * 0.25))); // its outline stays
        for (let y = top + 1; y < end; y++) {
          const i = (y * s.w + x) * 4;
          if (d[i + 3]) [d[i], d[i + 1], d[i + 2]] = y === end - 1 ? [184, 204, 228] : [244, 250, 255];
        }
      }
      g.putImageData(im, 0, 0);
      return (white[name] = c);
    },
    // draw puts a sprite's feet at y, its left edge at x.
    draw(g, name, x, y, t = 0, frame = null) {
      const s = get(name);
      if (!s) return;
      const f = frame ?? Math.floor(t * (s.fps || 0)) % s.frames;
      g.drawImage(images[s.image] || s.image, s.x + f * s.w, s.y, s.w, s.h, Math.round(x), Math.round(y - s.h), s.w, s.h);
    },
  };
}
