// The pages behind the footer links: how to play, the Hall of Fame and the
// bestiary. Each turns what the server sent into elements.
import { el, num } from './dom.js';

const section = (title, ...kids) => [el('h3', {}, title), ...kids];

// terms lists names with what they mean: commands, classes, affixes.
const terms = (rows) => el('dl', { class: 'terms' }, rows.map(([name, ...what]) =>
  el('div', {}, el('dt', {}, name), el('dd', {}, what))));

const commands = (items) => terms(items.map((i) => [el('code', {}, i.cmd), i.desc]));

function help(d, { stream, chat }) {
  return [
    el('p', { class: 'pitch' }, !chat
      ? "Your hero levels up on their own while you watch. There's no bot in this stream's chat: use the buttons by your hero. The commands below say what each thing does."
      : stream
      ? 'Your hero levels up on their own while you watch. Everything here is optional: type it in the stream chat, or use the buttons by your hero for a lot of it.'
      : 'Your hero levels up on their own while you sit quietly in the channel. Talking sets them back, and leaving sets them back more. Type these in the channel.'),
    ...d.groups.flatMap((g) => section(g.title, commands(g.items))),
    ...section('Classes', terms(d.classes.map((c) => [c.name, `${c.ability}. ${c.power}`, el('small', {}, c.blurb)]))),
    ...section('Races', terms(d.races.map((r) => [r.name, r.bonus, el('small', {}, r.blurb)]))),
    ...section('Alignments', el('ul', { class: 'tags' }, d.alignments.map((a) => el('li', {}, a)))),
    ...section('Companions', el('p', { class: 'sub' }, "You can't pick one. They join you when you slay a boss."),
      terms(d.pets.map((p) => [p.name, `+${p.atk} attack, +${p.dmg} damage`, el('small', {}, p.blurb)]))),
    ...section('Item affixes', el('p', { class: 'sub' }, 'Rarer gear rolls more of these, and stronger ones.'),
      terms(d.affixes.map((a) => [a.cmd, a.desc]))),
    ...(d.admin ? section(d.admin.title, el('p', { class: 'sub' }, "Only this world's admins can use these."), commands(d.admin.items)) : []),
  ];
}

function hall(d, { me, open }) {
  const board = (b) => el('section', {}, el('h3', {}, b.title), b.rows.length
    ? el('table', {}, el('tbody', {}, b.rows.map((r, i) => {
      const hero = el('button', { type: 'button' }, r.name);
      hero.onclick = () => open(r.key);
      return el('tr', { class: r.key === me ? 'me' : null }, el('td', { class: 'n rank' }, i + 1), el('td', {}, hero), el('td', { class: 'n' }, num(r.value)));
    })))
    : el('p', { class: 'sub' }, 'No one yet.'));
  const out = [el('div', { class: 'halls' }, d.boards.map(board))];
  if (d.guilds.length) {
    out.push(...section('Guilds', el('table', {},
      el('thead', {}, el('tr', {}, el('th', { class: 'n rank' }, '#'), el('th', {}, 'Guild'), ['Members', 'Vault', 'Level'].map((h) => el('th', { class: 'n' }, h)))),
      el('tbody', {}, d.guilds.map((g, i) => el('tr', {},
        el('td', { class: 'n rank' }, i + 1),
        el('td', { class: 'guild' }, g.name,
          el('small', {}, `Founded by ${g.founder}`),
          g.perks && el('small', {}, `Perks: ${g.perks}`),
          g.raid && el('small', { class: 'foe' }, `Raiding ${g.raid}, ${g.raid_pct}% left`)),
        [g.members, g.vault, g.level].map((n) => el('td', { class: 'n' }, num(n)))))))));
  }
  return out;
}

function bestiary(d) {
  return [
    el('p', { class: 'pitch' }, `${num(d.seen)} of ${num(d.total)} foes met in this realm.`),
    el('ul', { class: 'beasts' }, d.entries.map((e) => el('li', { class: e.kills ? null : 'unmet' },
      el('span', {}, e.kills ? e.name : 'Not met yet', e.boss && el('small', {}, ' legend')),
      el('span', { class: 'n' }, e.kills ? `${num(e.kills)} slain` : '')))),
  ];
}

export const PAGES = {
  help: { title: 'How to play', draw: help },
  hall: { title: 'Hall of Fame', draw: hall },
  bestiary: { title: 'Bestiary', draw: bestiary },
};
