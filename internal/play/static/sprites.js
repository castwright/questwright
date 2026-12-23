// Every picture is looked up by name in sprites/manifest.json, so new art is a
// new manifest and images, not new code.
const base = new URL('./sprites/', import.meta.url);

export async function loadSprites() {
  const res = await fetch(new URL('manifest.json', base));
  if (!res.ok) throw new Error('no sprite manifest');
  const { sprites, biomes } = await res.json();
  const images = {};
  await Promise.all([...new Set(Object.values(sprites).map((s) => s.image))].map(async (name) => {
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
