// Every picture is looked up by name in sprites/manifest.json, so new art is a
// new manifest and images, not new code.
// There's a folder of them for each view: sprites and topdown.
export async function loadSprites(folder = 'sprites') {
  const base = new URL(`./${folder}/`, import.meta.url);
  const res = await fetch(new URL('manifest.json', base));
  if (!res.ok) throw new Error('no sprite manifest');
  const { sprites, biomes, foes, backdrops, rooms } = await res.json();
  const images = {}, read = {};
  await Promise.all([...new Set(Object.values(sprites).map((s) => s.image).concat(Object.values(backdrops || {}), Object.values(rooms || {}).map((r) => r.image)))].map(async (name) => {
    const img = new Image();
    // Not img.decode(): browsers can put that off while the tab is hidden.
    await new Promise((resolve, reject) => {
      img.onload = resolve;
      img.onerror = () => reject(new Error(`no sprite sheet ${name}`));
      img.src = new URL(name, base);
    });
    images[name] = img;
  }));
  return {
    foes,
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
    biome: (name) => biomes[name] || biomes.plains,
    get: (name) => sprites[name],
    hero: (cls) => (sprites[`hero/${cls}`] ? `hero/${cls}` : 'hero/adventurer'),
    // draw puts a sprite's feet at y, its left edge at x.
    draw(g, name, x, y, t = 0, frame = null) {
      const s = sprites[name];
      if (!s) return;
      const f = frame ?? Math.floor(t * (s.fps || 0)) % s.frames;
      g.drawImage(images[s.image], s.x + f * s.w, s.y, s.w, s.h, Math.round(x), Math.round(y - s.h), s.w, s.h);
    },
  };
}
