// The side-on view: a hero walking through whatever terrain they're really in,
// under that terrain's real weather, with whoever else is online behind them.
const GAP = 34; // between party members, in art pixels
const still = matchMedia('(prefers-reduced-motion: reduce)');

export class Scene {
  constructor(canvas, sprites) {
    // The art is drawn small and blown up in whole pixels; names go on top at
    // the screen's own resolution so they stay readable.
    this.canvas = canvas;
    this.out = canvas.getContext('2d');
    this.art = document.createElement('canvas');
    this.g = this.art.getContext('2d');
    this.labels = [];
    this.sprites = sprites;
    this.state = { biome: 'plains', weather: 'clear', lead: null, party: [], boss: null, town: false };
    this.t = 0;
    this.scroll = 0;
    this.floats = [];
    this.drops = Array.from({ length: 70 }, () => ({ x: Math.random(), y: Math.random(), v: 0.7 + Math.random() * 0.6 }));
    this.watcher = new ResizeObserver(() => { this.resize(); this.draw(); });
    this.watcher.observe(canvas);
    this.resize();
    let prev = performance.now();
    const loop = (now) => {
      if (this.stopped) return;
      const dt = Math.min(0.1, (now - prev) / 1000);
      prev = now;
      if (!still.matches || this.floats.length) this.step(still.matches ? 0 : dt, dt);
      requestAnimationFrame(loop);
    };
    requestAnimationFrame(loop);
  }

  stop() { this.stopped = true; this.watcher.disconnect(); }

  resize() {
    const { clientWidth: cw, clientHeight: ch } = this.canvas;
    this.scale = cw < 600 ? 2 : 3;
    this.dpr = window.devicePixelRatio || 1;
    this.canvas.width = Math.max(1, Math.round(cw * this.dpr));
    this.canvas.height = Math.max(1, Math.round(ch * this.dpr));
    this.w = this.art.width = Math.max(1, Math.ceil(cw / this.scale));
    this.h = this.art.height = Math.max(1, Math.ceil(ch / this.scale));
  }

  set(state) {
    Object.assign(this.state, state);
    if (still.matches) this.draw();
  }

  float(text) { this.floats.push({ text, age: 0 }); }

  walking() { return !!this.state.lead?.online && !this.state.town && !this.state.boss; }

  step(dt, real) {
    this.t += dt;
    if (this.walking()) this.scroll += dt * 14;
    for (const f of this.floats) f.age += real;
    this.floats = this.floats.filter((f) => f.age < 3);
    this.draw();
  }

  draw() {
    const { g, w, h, t, sprites } = this;
    const s = this.state;
    const b = sprites.biome(s.biome);
    g.imageSmoothingEnabled = false;
    const tile = sprites.get(b.ground), floor = h - tile.h;
    this.labels.length = 0;

    const sky = g.createLinearGradient(0, 0, 0, floor);
    sky.addColorStop(0, b.sky[0]);
    sky.addColorStop(1, b.sky[1]);
    g.fillStyle = sky;
    g.fillRect(0, 0, w, h);
    if (s.weather !== 'clear' && s.biome !== 'dungeon') {
      g.fillStyle = s.weather === 'storm' ? '#1c2433a0' : '#5a667266';
      g.fillRect(0, 0, w, h);
    }
    this.ridge(b.ridge, floor, 0.15, 22, '66');
    this.ridge(b.ridge, floor, 0.35, 12, 'ff');

    // Props repeat on a fixed grid of world slots, so they scroll with the ground.
    const slot = 46, first = Math.floor(this.scroll / slot) - 1;
    for (let i = first; i * slot - this.scroll < w; i++) {
      const pick = Math.abs((i * 7919) % 13);
      if (s.town && Math.abs(i * slot - this.scroll - w * 0.62) < 45) continue;
      sprites.draw(g, b.props[pick % b.props.length], i * slot + pick * 2 - this.scroll, floor + 1);
    }
    if (s.town) sprites.draw(g, 'town', w * 0.62, floor + 1);
    for (let x = -(this.scroll % tile.w); x < w; x += tile.w) sprites.draw(g, b.ground, x, h);

    const x = Math.round(w * 0.42), walk = this.walking();
    const front = s.lead ? x - 48 : Math.min(w - 40, Math.round(w / 2 + (s.party.length * GAP) / 2) - GAP);
    s.party.slice(0, Math.max(0, Math.floor((front - 6) / GAP) + 1)).forEach((p, i) => {
      const px = front - i * GAP;
      sprites.draw(g, sprites.hero(p.class), px, floor + 2, t + i * 0.13, walk ? null : 0);
      this.label(p.name, px + 8, floor - 21, '#ffffff', GAP - 2, 12);
    });
    if (s.boss) {
      const bob = Math.round(Math.sin(t * 2) * 1.5);
      sprites.draw(g, 'boss', w * 0.72, floor + 2 + bob);
    }
    if (s.lead) {
      const l = s.lead;
      if (l.pet) sprites.draw(g, `pet/${l.pet}`, x - 19, floor + 2, t, walk ? null : 0);
      g.globalAlpha = l.online ? 1 : 0.6;
      sprites.draw(g, l.hp === 0 ? 'tombstone' : sprites.hero(l.class), x, floor + 2, t, walk ? null : 0);
      g.globalAlpha = 1;
      this.label(l.name, x + 8, floor - 21, '#ffd98a', 90, 15);
      if (!l.online) this.label('z', x + 18 + Math.sin(t * 2), floor - 14 - (t * 3) % 6, '#ffffff', 20, 14);
    }
    if (s.biome !== 'dungeon') this.sky(s.weather);
    for (const f of this.floats) this.label(f.text, x + 8, floor - 32 - f.age * 6, '#ffe28a', 120, 20);
    this.present();
  }

  present() {
    const { out, canvas, art, dpr } = this, k = this.scale * dpr;
    out.imageSmoothingEnabled = false;
    out.drawImage(art, 0, 0, art.width * k, art.height * k);
    out.textAlign = 'center';
    out.lineJoin = 'round';
    for (const l of this.labels) {
      out.font = `600 ${l.size * dpr}px system-ui, sans-serif`;
      let text = String(l.text ?? '');
      if (out.measureText(text).width > l.max * k) {
        while (text && out.measureText(`${text}…`).width > l.max * k) text = text.slice(0, -1);
        text += '…';
      }
      const half = out.measureText(text).width / 2 + 4;
      const x = Math.max(half, Math.min(canvas.width - half, l.x * k));
      out.lineWidth = 3 * dpr;
      out.strokeStyle = '#0d1615cc';
      out.strokeText(text, x, l.y * k);
      out.fillStyle = l.color;
      out.fillText(text, x, l.y * k);
    }
  }

  ridge(color, floor, speed, height, alpha) {
    const { g, w } = this;
    g.fillStyle = color + alpha;
    for (let x = 0; x < w; x += 2) {
      const p = (x + Math.floor(this.scroll * speed)) / 19;
      const top = height * (1 + 0.35 * Math.sin(p) + 0.25 * Math.sin(p * 2.3 + height) + 0.12 * Math.sin(p * 5.1));
      g.fillRect(x, Math.round(floor - top), 2, Math.ceil(top));
    }
  }

  sky(kind) {
    const { g, w, h, t } = this;
    if (kind === 'fog') {
      for (let i = 0; i < 3; i++) {
        g.fillStyle = '#dfe6e233';
        g.fillRect(0, Math.round(h * (0.42 + i * 0.15) + Math.sin(t * 0.4 + i) * 3), w, 14);
      }
      return;
    }
    if (kind !== 'rain' && kind !== 'storm' && kind !== 'snow') return;
    const snow = kind === 'snow';
    g.fillStyle = snow ? '#ffffffdd' : '#bcd8ec99';
    for (const d of this.drops) {
      const y = (d.y + t * d.v * (snow ? 0.12 : 1.4)) % 1;
      const x = (d.x + (snow ? Math.sin(t + d.y * 9) * 0.01 : -t * 0.12 * d.v)) % 1;
      g.fillRect(Math.round((x < 0 ? x + 1 : x) * w), Math.round(y * h), 1, snow ? 1 : 4);
    }
  }

  // label queues text for present: x and y in art pixels, max width too, size
  // in screen pixels.
  label(text, x, y, color, max, size) { this.labels.push({ text, x, y, color, max, size }); }
}
