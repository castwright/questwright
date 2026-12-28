// The mirror: pick what your hero looks like. Every choice is drawn on them, so
// there's nothing to guess at.
import { el } from './dom.js';
import { Wardrobe, dealt, options, picks, words } from './looks.js';

// What each part is called, and the bit of the picture that shows it: a pose, then
// the middle and top of a square, and how wide it is.
const FACE = ['battle', 29, 4, 30], ALL = ['battle', 32, 0, 62];
const PARTS = [
  ['skin', 'Skin', FACE], ['eye', 'Eyes', ['battle', 33, 15, 14]], ['hair', 'Hair', FACE], ['shade', 'Hair color', FACE],
  ['beard', 'Beard', ['down', 12, 7, 20]], ['hat', 'Hat', FACE], ['cloth', 'Colors', ALL], ['gear', 'Weapon', ALL],
];
const NAMES = {
  crop: 'Short', tousled: 'Spiky', long: 'Long', tail: 'Ponytail', bob: 'Bob', braids: 'Braids', curly: 'Curly', bun: 'Bun', mohawk: 'Mohawk',
  full: 'Full', tash: 'Mustache', goat: 'Goatee', great: 'Down to the belt',
  helm: 'Plumed helm', kettle: 'Iron hat', horned: 'Horned helm', band: 'Headband', pointy: 'Pointed hat', floppy: 'Floppy hat', circlet: 'Circlet', hood: 'Hood',
  feathered: 'Feathered cap', scarf: 'Scarf and mask', mitre: 'Tall hat', veil: 'Veil', beret: 'Beret', brim: 'Wide-brimmed hat', straw: 'Straw hat',
};
const called = (value) => (value === 'none' ? 'None' : NAMES[value] || `Number ${Number(value) + 1}`);

export class Mirror {
  // save takes the look in words, or '' for the one they were dealt.
  constructor(root, sprites, save) {
    Object.assign(this, { root, sprites, save, looks: sprites.looks });
    root.addEventListener('close', () => { if (!root.open) this.who = null; }); // it can come late, once it's open again
  }

  open({ key, name, class: cls, race, look }) {
    this.who = { key, cls, race };
    this.now = picks(this.looks, { ...this.who, look });
    this.wardrobe = new Wardrobe(this.looks, this.sprites.images); // its own: trying things on would push out the crowd
    const button = (text, fn, attrs = {}) => { const b = el('button', { type: 'button', ...attrs }, text); b.onclick = fn; return b; };
    this.said = el('p', { class: 'sub', role: 'status' });
    this.poses = ['battle', 'down', 'left', 'up'].map((pose) => [pose, el('canvas', { width: pose === 'battle' ? 64 : 24, height: pose === 'battle' ? 62 : 30 })]);
    this.tiles = [];
    const own = this.sprites.pack?.heroes[this.sprites.job(cls)];
    this.root.replaceChildren(
      el('div', { class: 'mirror-top' },
        el('h2', { id: 'mirror-title' }, `How ${name} looks`),
        el('div', { class: 'posing', role: 'img', 'aria-label': `${name}, from every side` }, this.poses.map(([, c]) => c)),
        el('div', { class: 'row' }, button('Shuffle', () => this.shuffle()), button('The look I was dealt', () => this.put(dealt(this.looks, this.who))))),
      el('div', { class: 'mirror-parts' },
        own && el('p', { class: 'sub' }, 'This world has its own art for fights, so your look only shows outside them.'),
        PARTS.map((p) => this.part(...p))),
      el('div', { class: 'mirror-end row' }, this.go = button('Save', () => this.keep(), { class: 'go' }), button('Cancel', () => this.root.close()), this.said));
    this.draw();
    if (!this.root.open) this.root.showModal();
    this.root.querySelector('.mirror-parts').scrollTop = 0;
  }

  part(part, title, view) {
    return el('fieldset', {}, el('legend', {}, title), el('div', { class: 'tiles' }, options(this.looks, this.who)[part].map((value) => {
      const radio = el('input', { type: 'radio', name: `look-${part}`, value, 'aria-label': called(value) }), c = el('canvas', { width: view[3], height: view[3] });
      radio.onchange = () => this.put({ ...this.now, [part]: value }, part);
      this.tiles.push({ part, value, view, radio, c });
      return el('label', { title: called(value) }, radio, c);
    })));
  }

  // put tries a look on. No hat fits over tall hair, so the one just picked wins.
  put(p, picked) {
    const { tall } = this.looks;
    let said = '';
    if (p.hat !== 'none' && tall.includes(p.hair)) {
      if (picked === 'hair') { p.hat = 'none'; said = 'No hat fits over that, so it came off.'; } else { p.hair = 'crop'; said = "That doesn't fit over tall hair, so it's short now."; }
    }
    this.now = p;
    this.said.textContent = said;
    this.draw();
  }

  shuffle() {
    const p = {};
    for (const [part, list] of Object.entries(options(this.looks, this.who))) p[part] = list[Math.floor(Math.random() * list.length)];
    if (Math.random() < 0.5) p.beard = 'none'; // or nearly everyone has one
    if (this.looks.tall.includes(p.hair)) p.hat = 'none';
    this.put(p);
  }

  draw() {
    const low = this.looks.drop[this.who.race] || [0, 0]; // a short hero's face is further down
    const show = (c, p, pose, sx, sy) => {
      const w = this.wardrobe, s = w.get(w.wear({ ...this.who, look: words(p) }, pose)), g = c.getContext('2d');
      g.clearRect(0, 0, c.width, c.height);
      g.drawImage(s.image, sx, sy, Math.min(c.width, s.w - sx), c.height, 0, 0, Math.min(c.width, s.w - sx), c.height); // the first frame only
    };
    for (const [pose, c] of this.poses) show(c, this.now, pose, 0, 0);
    for (const { part, value, view: [pose, x, y, size], radio, c } of this.tiles) {
      const p = { ...this.now, [part]: value };
      if (part === 'hair' || part === 'shade') p.hat = 'none'; // or there'd be nothing to see
      if (part === 'hat' && this.looks.tall.includes(p.hair)) p.hair = value === 'none' ? p.hair : 'crop';
      radio.checked = this.now[part] === value;
      show(c, p, pose, x - (size >> 1), y && y + low[pose === 'battle' ? 1 : 0]);
    }
  }

  async keep() {
    if (this.go.disabled) return;
    const who = this.who, mine = words(this.now);
    this.go.disabled = true;
    try {
      await this.save(mine === words(dealt(this.looks, who)) ? '' : mine);
      if (this.who === who) this.root.close();
    } catch (e) {
      console.warn(e);
      if (this.who === who) this.said.textContent = "That didn't work. Try again in a moment.";
    }
    this.go.disabled = false;
  }
}
