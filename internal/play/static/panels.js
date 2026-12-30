// The panels under the scene. Each function draws one from state.
import { el, num, dur, ago, bar } from './dom.js';

const SKY = { clear: 'clear', rain: 'rain', storm: 'storm', fog: 'fog', snow: 'snow' };
const LAND = { plains: '#4d7a45', forest: '#2f5a3b', mountain: '#7a8494', swamp: '#4b5640', coast: '#3f7f9e' };

// item is a row for a piece of gear, with a button at the end if there's one.
export const item = (i, button) => el('li', { class: button && 'act' },
  el('span', { class: 'slot' }, i.slot),
  el('span', { class: 'what' },
    el('span', { class: i.rarity }, i.name || `${i.rarity} ${i.slot}`), ` ${num(i.level)}`,
    i.affix?.length ? el('small', {}, i.affix.join(', ')) : null), button);

export function describe(h) {
  return [h.align === 'true neutral' && !h.class ? '' : h.align, h.race, h.class].filter(Boolean).join(' ');
}

// sheet is a hero's page: yours, or anyone's from the leaderboard. picture is a
// canvas of them, if there is one yet.
export function sheet(h, picture) {
  const out = [
    ...(picture ? [picture] : []),
    el('h2', {}, h.name, h.title ? ` ${h.title}` : '', h.rebirths ? ` ★${h.rebirths}` : ''),
    el('p', { class: 'sub' }, [`Level ${num(h.level)}`, describe(h), h.guild && `of ${h.guild}`].filter(Boolean).join(', ')),
    el('p', { class: 'meter' }, el('span', {}, 'Next level'), el('span', { 'data-ttl': '' }, dur(h.ttl))),
    el('p', { class: 'meter' }, el('span', {}, `Hit points${h.poisoned ? ' (poisoned)' : ''}${h.blessed ? ' (blessed)' : ''}`), el('span', {}, `${num(h.hp)} of ${num(h.max_hp)}`)),
    bar('hp', h.hp, h.max_hp),
    el('dl', { class: 'stats' }, [['Power', h.power], ['Gold', h.gold], ['Kills', h.kills], ['Duels won', h.duel_wins], ['Draughts', h.draughts], ['Species', `${h.species}/${h.species_all}`], ...(h.streams ? [['Streams', h.streams]] : [])]
      .map(([k, v]) => el('div', {}, el('dt', {}, k), el('dd', {}, typeof v === 'number' ? num(v) : v)))),
  ];
  if (h.abilities?.length) {
    out.push(el('h3', {}, 'Abilities'), el('dl', { class: 'stats' }, h.abilities.map((a) => el('div', {}, el('dt', {}, a.name), el('dd', {}, `${a.score} (${a.mod < 0 ? '−' : '+'}${Math.abs(a.mod)})`)))));
  }
  const company = [h.pet && `Companion: ${h.pet}`, h.mount && `Mount: ${h.mount}`, h.dungeon && `Delving ${h.dungeon}, ${h.rooms} rooms left`].filter(Boolean);
  if (company.length) out.push(el('h3', {}, 'Company'), el('ul', { class: 'tags' }, company.map((c) => el('li', {}, c))));
  // Yours are below this, with buttons.
  if (!h.stash) out.push(el('h3', {}, 'Equipped'), h.items?.length ? el('ul', { class: 'items' }, h.items.map((i) => item(i))) : el('p', { class: 'sub' }, 'Nothing yet. Monsters drop gear.'));
  if (h.feats?.length) out.push(el('h3', {}, 'Feats'), el('ul', { class: 'tags' }, h.feats.map((f) => el('li', {}, f))));
  return out;
}

export function feed(root, lines) {
  root.replaceChildren(...(lines.length
    ? lines.map((l) => el('li', {}, l.text, el('time', { datetime: new Date(l.ts * 1000).toISOString(), 'data-ts': l.ts }, ago(l.ts))))
    : [el('li', { class: 'sub' }, 'Quiet so far. Fights, loot and level-ups show up here.')]));
}

export function quest(root, q, event, season) {
  const out = [];
  if (season) out.push(el('p', { class: 'quest' }, el('strong', {}, season.name), `: ${season.desc}. ${dur(season.left)} left`));
  if (event) out.push(el('p', { class: 'quest' }, el('strong', {}, event.name), ` ${event.desc}, ${dur(event.left)} left`));
  if (q) {
    const progress = q.kind === 'hunt' ? `${num(q.progress)} of ${num(q.target)} slain`
      : q.kind === 'map' ? `on leg ${q.stage + 1} of the journey`
        : `${dur(q.deadline - Date.now() / 1000)} left`;
    out.push(el('p', { class: 'quest' }, el('strong', {}, 'Quest: '), `${q.members.join(', ')} must ${q.desc}. ${progress}.`));
  }
  root.replaceChildren(...out);
}

export function boss(root, b) {
  root.hidden = !b;
  if (!b) return;
  root.replaceChildren(
    el('strong', {}, b.name), bar('foe', b.hp, b.max_hp),
    el('span', {}, `${num(b.hp)} of ${num(b.max_hp)} HP`),
    b.top_name ? el('div', { class: 'sub' }, `Top damage: ${b.top_name}, ${num(b.top_dmg)}`) : '');
}

export function boards(root, rows, me, open) {
  if (!rows.length) {
    root.replaceChildren(el('p', { class: 'sub' }, 'No heroes yet.'));
    return;
  }
  root.replaceChildren(el('table', {},
    el('thead', {}, el('tr', {}, el('th', { class: 'n' }, '#'), el('th', {}, 'Hero'), el('th', { class: 'n' }, 'Level'), el('th', { class: 'n' }, 'Power'))),
    el('tbody', {}, rows.map((h, i) => {
      const b = el('button', { type: 'button' }, h.name, h.title ? ` ${h.title}` : '');
      b.onclick = () => open(h.key);
      return el('tr', { class: h.key === me ? 'me' : null }, el('td', { class: 'n' }, i + 1), el('td', {}, b), el('td', { class: 'n' }, num(h.level)), el('td', { class: 'n' }, num(h.power)));
    }))));
}

export function map(canvas, skyRoot, m, weather, me, q) {
  const g = canvas.getContext('2d'), k = canvas.width / m.size;
  // Terrain is whichever town is nearest, the same rule the game uses.
  for (let y = 0; y < canvas.height; y += 10) {
    for (let x = 0; x < canvas.width; x += 10) {
      let best = null, d = Infinity;
      for (const t of m.towns) {
        const dd = (t.x * k - x - 5) ** 2 + (t.y * k - y - 5) ** 2;
        if (dd < d) { d = dd; best = t; }
      }
      g.fillStyle = LAND[best?.terrain] || LAND.plains;
      g.fillRect(x, y, 10, 10);
    }
  }
  const text = (s, x, y, color, font) => {
    g.font = font;
    const half = g.measureText(s).width / 2 + 4;
    x = Math.max(half, Math.min(canvas.width - half, x));
    g.textAlign = 'center';
    g.lineWidth = 4;
    g.lineJoin = 'round';
    g.strokeStyle = '#0d1615cc';
    g.strokeText(s, x, y);
    g.fillStyle = color;
    g.fillText(s, x, y);
  };
  if (q?.kind === 'map') {
    const f = m.size / (q.map_size || m.size) * k;
    g.strokeStyle = '#f2b04e';
    g.setLineDash([6, 6]);
    g.lineWidth = 2;
    g.beginPath(); g.moveTo(q.x * f, q.y * f);
    if (q.stage === 0) g.lineTo(q.x1 * f, q.y1 * f);
    g.lineTo(q.x2 * f, q.y2 * f); g.stroke(); g.setLineDash([]);
  }
  for (const t of m.towns) {
    g.fillStyle = '#f3e6c4';
    g.fillRect(t.x * k - 5, t.y * k - 5, 10, 10);
    text(t.name, t.x * k, t.y * k + 22, '#f3e6c4', '600 14px system-ui, sans-serif');
  }
  const dot = (p, color, r) => {
    g.beginPath(); g.arc(p.x * k, p.y * k, r, 0, 7);
    g.fillStyle = color; g.fill();
    g.lineWidth = 1.5; g.strokeStyle = '#0d1615'; g.stroke();
  };
  for (const p of m.players || []) if (p.key !== me?.key) dot(p, '#ffffff', 4);
  if (me?.x && me?.y) {
    dot(me, '#f2b04e', 7);
    text(me.name, me.x * k, me.y * k - 13, '#ffd98a', '700 15px system-ui, sans-serif');
  }
  skyRoot.replaceChildren(...(weather || []).map((s) => el('li', {}, `${s.biome}: ${SKY[s.kind] || s.kind}`)));
}
