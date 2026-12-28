// Every hero's own look: a stack of stock parts, picked by their id, so they're
// the same everywhere they turn up and nobody has to choose. The parts and the
// colors to dye them are in topdown/manifest.json.

// dice turns text into a run of numbers, always the same for the same text.
function dice(text) {
  let n = 2166136261;
  for (let i = 0; i < text.length; i++) n = Math.imul(n ^ text.charCodeAt(i), 16777619);
  return () => {
    n = (n + 0x6d2b79f5) | 0;
    let t = Math.imul(n ^ (n >>> 15), n | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const rgb = (c) => parseInt(c.slice(1), 16);
const apart = (a, b) => [16, 8, 0].reduce((n, k) => n + (((rgb(a) >> k) & 255) - ((rgb(b) >> k) & 255)) ** 2, 0) > 55 ** 2;

// jobOf is the class to dress as: someone without one is an adventurer.
const jobOf = (looks, cls) => (looks.hats[cls] ? cls : 'adventurer');

// look says what a hero is made of. Each part has its own dice, so changing
// class changes the clothes and leaves the face alone.
export function look(looks, { key = '', cls, race }) {
  const roll = (part) => dice(`${part}:${key}`)(), pick = (part, list) => list[Math.floor(roll(part) * list.length)];
  const job = jobOf(looks, cls), hat = pick(`hat/${job}`, looks.hats[job]);
  const styles = hat ? looks.styles.filter((s) => !looks.tall.includes(s)) : looks.styles;
  const bearded = roll('bearded') < (race === 'dwarf' ? 0.7 : race === 'elf' || race === 'halfling' ? 0.06 : 0.28);
  const beards = race === 'dwarf' ? ['great', 'great', 'full'] : looks.beards;
  const skin = pick('skin', looks.skins[race] || looks.skins['']), shades = looks.hairs.filter((h) => apart(h[2], skin[2])); // or a beard's just more face
  return {
    job, race: race || '', hat,
    hair: looks.covers.includes(hat) || (!hat && roll('bald') < 0.06) ? null : pick('hair', styles),
    beard: bearded ? pick('beard', beards) : null,
    gear: Math.floor(roll(`gear/${job}`) * looks.gear[job]),
    dye: {
      skin, hair: pick('shade', shades),
      cloth: pick(`cloth/${job}`, looks.cloths[job]), eye: [pick('eye', looks.eyes)],
    },
  };
}

const OUTLINE = [0x16, 0x16, 0x1f, 255];
const KEEP = 900; // pictures, about four a hero

// Wardrobe draws heroes out of the parts, once each, and keeps them.
export class Wardrobe {
  constructor(looks, images) {
    Object.assign(this, { looks, images, made: new Map() });
  }

  job(cls) { return jobOf(this.looks, cls); }

  // wear draws a hero in a pose — down, up, left or battle — and returns the name
  // to get it by. Ask again each time: a crowd pushes the oldest out.
  wear(who, pose) {
    const job = this.job(who.cls), name = `${pose === 'battle' ? 'battle' : 'walk'}/${job}/${pose}/${who.race || ''}/${who.key || ''}`;
    if (this.made.has(name)) return name;
    if (this.made.size >= KEEP) this.made.delete(this.made.keys().next().value);
    this.made.set(name, this.sew(look(this.looks, who), pose));
    return name;
  }

  get(name) { return this.made.get(name); }

  sew(l, pose) {
    const { looks, images } = this, { parts } = looks, body = parts[`body/${l.job}/${pose}`], { w, h, frames } = body, wide = w * frames;
    const c = document.createElement('canvas'), low = (looks.drop[l.race] || [0, 0])[pose === 'battle' ? 1 : 0];
    c.width = wide;
    c.height = h;
    const g = c.getContext('2d', { willReadFrequently: true });
    const put = (name, down) => {
      const s = parts[`${name}/${pose}`]; // a beard has no back view, and so on
      if (s) for (let f = 0; f < frames; f++) g.drawImage(images[s.image], s.x + (f % s.frames) * w, s.y, w, h - down, f * w, down, w, h - down);
    };
    put(`body/${l.job}`, 0);
    put('head', low);
    if (l.beard) put(`beard/${l.beard}`, low);
    if (l.hair) put(`hair/${l.hair}`, low);
    if (l.hat) put(`hat/${l.hat}`, low);
    if (l.race) put(`kin/${l.race}`, low);
    put(`gear/${l.job}/${l.gear}`, 0);

    const im = g.getImageData(0, 0, wide, h), d = im.data, solid = new Uint8Array(wide * h), to = new Map();
    for (const k in looks.dye) looks.dye[k].forEach((from, i) => to.set(rgb(from), rgb(l.dye[k][i])));
    for (let i = 0; i < solid.length; i++) {
      if (!d[i * 4 + 3]) continue;
      solid[i] = 1;
      const n = to.get((d[i * 4] << 16) | (d[i * 4 + 1] << 8) | d[i * 4 + 2]);
      if (n !== undefined) { d[i * 4] = n >> 16; d[i * 4 + 1] = (n >> 8) & 255; d[i * 4 + 2] = n & 255; }
    }
    for (let y = 0; y < h; y++) for (let x = 0; x < wide; x++) {
      const i = y * wide + x, col = x % w;
      if (!solid[i] && ((col && solid[i - 1]) || (col < w - 1 && solid[i + 1]) || (y && solid[i - wide]) || (y < h - 1 && solid[i + wide]))) d.set(OUTLINE, i * 4);
    }
    g.putImageData(im, 0, 0);
    return { image: c, x: 0, y: 0, w, h, frames };
  }
}
