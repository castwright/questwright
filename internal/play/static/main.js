import { get, post, login, stream } from './api.js';
import { el, $, dur, ago } from './dom.js';
import { Heartbeat } from './heartbeat.js';
import { Watch } from './player.js';
import { loadPack, loadSprites } from './sprites.js';
import { TopDown } from './topdown.js';
import { Town } from './town.js';
import { Own } from './own.js';
import { Dealings } from './dealings.js';
import { Guild } from './guild.js';
import { Party } from './party.js';
import { Mirror } from './mirror.js';
import * as panels from './panels.js';
import { PAGES } from './pages.js';

const state = { who: null, hero: null, world: null, boards: [], beat: null, link: true, code: null, online: false };
const watch = new Watch($('watch'));
const town = new Town($('town'), act);
const own = new Own($('own'), act, () => get('help'), (key) => openHero(key, true));
const guild = new Guild($('guild'), act, () => get('guild'), () => hasChat(), () => isStream());
const party = new Party($('party'), act, () => get('party'));
let scene, heart, dealings;
let lastEvent = () => 0; // the ID of the last thing the stream said

const PLATFORMS = { twitch: 'Twitch', youtube: 'YouTube', kick: 'Kick', discord: 'Discord' };
const PRESENCE = {
  offline: "The stream isn't live, so your hero is resting.",
  not_in_chat: 'Open the Twitch chat too: this world counts viewers who are in chat.',
  unreachable: "Can't reach the game. Trying again in a minute.",
  signed_out: 'Your sign-in ran out. Reload to sign in again.',
};

const signedIn = () => !!state.who?.signed_in;
const isStream = () => state.world?.stream?.ruleset === 'stream';
// hasChat is whether there's a chat to type in. Streamers can keep the bot out of theirs.
const hasChat = () => { const on = state.world?.stream?.channels || []; return !on.length || on.some((c) => !c.page_only); };

// ---- drawing ----

function drawSession() {
  const root = $('session');
  if (!state.who) return root.replaceChildren();
  if (signedIn()) {
    const out = el('button', { type: 'button' }, 'Sign out');
    out.onclick = async () => {
      await fetch('/logout', { method: 'POST', headers: { 'X-CSRF-Token': state.who.csrf } });
      location.reload();
    };
    return root.replaceChildren(el('span', {}, state.who.display), el('a', { class: 'btn', href: '/login' }, 'Accounts'), out);
  }
  root.replaceChildren();
}

const signInButtons = () => el('div', { class: 'row' }, state.who.platforms.map((p, i) =>
  el('a', { class: i ? 'btn' : 'btn go', href: `/login/${p}?next=${encodeURIComponent(location.pathname)}` }, `Sign in with ${PLATFORMS[p] || p}`)));

// portrait is a hero's picture for their sheet, once the pictures are in.
function portrait({ key, name, class: cls, race, look }) {
  if (!scene) return null;
  const { sprites } = scene, s = sprites.get(sprites.hero({ key, cls, race, look }, 'battle'));
  const c = el('canvas', { class: 'portrait', role: 'img', 'aria-label': `${name}'s portrait`, width: s.w, height: s.h });
  c.getContext('2d').drawImage(s.image, s.x, s.y, s.w, s.h, 0, 0, s.w, s.h);
  return c;
}

function drawHero() {
  const root = $('hero');
  $('restyle').hidden = !state.hero || !scene; // it's all pictures: no use before they're in
  if (state.hero) return root.replaceChildren(...panels.sheet(state.hero, portrait(state.hero)));
  const chat = !hasChat() ? '' : isStream() ? 'Or type !rpg in the stream chat.' : 'Join the channel and type !rpg to make one.';
  if (!state.who) {
    return root.replaceChildren(el('h2', {}, 'Watch the realm'), el('p', { class: 'pitch' }, `Heroes here level up while their players hang around. ${isStream() && hasChat() ? 'Type !rpg in the stream chat to make yours.' : chat}`));
  }
  if (!signedIn()) {
    return root.replaceChildren(el('h2', {}, 'Sign in to play'),
      el('p', { class: 'pitch' }, isStream()
        ? 'Your hero levels up while you watch. Sign in with the account you watch on, and keep this tab open.'
        : 'Sign in to see your hero. In this world they level up while you sit quietly in the channel.'),
      signInButtons());
  }
  const parts = [el('h2', {}, 'You have no hero here yet')];
  if (isStream()) {
    const go = el('button', { type: 'button', class: 'go' }, 'Make my hero');
    go.onclick = async () => {
      go.disabled = true;
      try {
        const before = heart, me = await post('api/enlist', state.who.csrf);
        $('notice').hidden = true; // it may have failed the first time
        yours = me.feed || [];
        setHero(heard(me.hero));
        before?.soon(); // this isn't your first hero here: don't wait out the minute
        refreshBoards();
      } catch {
        go.disabled = false;
        note("That didn't work. Try again in a moment.");
      }
    };
    parts.push(el('p', { class: 'pitch' }, `They start at level 0 and climb while you watch. ${chat}`.trim()), go);
  } else {
    parts.push(el('p', { class: 'pitch' }, chat));
  }
  root.replaceChildren(...parts);
}

function ircPanel() {
  const body = el('div');
  const b = el('button', { type: 'button' }, 'Get a link code');
  b.onclick = async () => {
    b.disabled = true;
    try {
      const { code } = await post('/login/code', state.who.csrf);
      body.replaceChildren(el('p', {}, 'Send the bot this as a private message on IRC. It works once, for 10 minutes.'), el('p', {}, el('code', {}, `!link ${code}`)));
    } catch {
      body.replaceChildren(el('p', {}, "Couldn't get a code. Try again in a moment."));
    }
    b.disabled = false;
  };
  return el('details', {}, el('summary', {}, 'Play on IRC too'), el('p', {}, 'Link your IRC nick and it drives this same hero.'), b, body);
}

function drawScene() {
  const w = state.world, h = state.hero;
  const online = w.online.filter((o) => o.key !== h?.key);
  const known = Object.fromEntries(state.boards.map((b) => [b.key, b]));
  const party = online.map((o) => ({ ...o, class: o.class || known[o.key]?.class }));
  const biome = h?.dungeon ? 'dungeon' : h?.biome || 'plains';
  scene?.set({ weather: w.weather?.find((s) => s.biome === biome)?.kind || 'clear', winter: w.season?.kind === 'midwinter', omen: w.event?.kind, lead: h, party });
  drawLabel();
  $('where').textContent = !h ? '' : h.dungeon ? `In ${h.dungeon}` : h.location[0].toUpperCase() + h.location.slice(1);
  panels.boss($('boss'), w.boss);
}

async function setupScene() {
  const [sprites, pack] = await Promise.all([loadSprites(), loadPack().catch((e) => { console.warn(e); return null; })]);
  sprites.pack = pack;
  if (pack) $('credit').replaceChildren(`Heroes in fights: ${pack.name} by ${pack.author}, ${pack.license}. `, pack.homepage ? el('a', { href: pack.homepage, rel: 'noopener noreferrer' }, 'Where it came from') : '');
  scene = new TopDown($('scene'), sprites, state.world.map);
  scene.onchange = fightsChanged;
  setupMirror(sprites);
  raidButton();
  drawScene();
}

// While what you did is being acted out, news of how it went waits its turn.
let held = [];
function release() {
  const go = held;
  held = [];
  for (const fn of go) fn();
}
const hold = (fn) => { if (scene?.busy) held.push(fn); else fn(); };

// act has your hero do something. If it has a scene, that plays before the page
// says how it went. The scene's event can land a moment after the answer does.
async function act(what, which) {
  const { hero, said } = await post('api/act', state.who.csrf, { do: what, what: which });
  heard(hero);
  await new Promise((done) => { setTimeout(() => hold(() => { try { if (hero) setHero(hero); } finally { done(); } }), 200); });
  return said;
}

// restyle saves the look you picked. It shows at once, whatever else is playing.
async function restyle(what) {
  const { hero, said } = await post('api/act', state.who.csrf, { do: 'look', what });
  if (!hero || hero.look !== what) throw new Error(said);
  if (state.hero) state.hero.look = hero.look;
  drawHero();
  drawScene();
}

function setupMirror(sprites) {
  const mirror = new Mirror($('mirror'), sprites, restyle), open = $('restyle');
  open.onclick = () => { if (state.hero) mirror.open(state.hero); };
  drawHero(); // with its picture, now there is one
}

// fightsChanged keeps the button for watching someone else's fight in step. The
// mark on the map does the same thing, but you can't reach that with a keyboard.
function fightsChanged() {
  if (!scene.busy) release();
  $('boss').classList.toggle('aside', !!scene.show); // it would sit on whatever's playing
  const f = scene.show ? null : scene.watchable()[0], old = $('watch-fight');
  drawLabel();
  raidButton();
  if (!f) return old?.remove();
  const b = old || el('button', { type: 'button', id: 'watch-fight' });
  b.textContent = f.rival ? `Watch ${f.name} duel ${f.rival.name}` : `Watch ${f.name} fight ${f.foe}`;
  b.onclick = () => scene.watch(f);
  if (!old) $('shows').prepend(b);
}

// raidButton is there while a world boss is, so you can look in on it.
function raidButton() {
  if (!scene) return;
  const b = state.world.boss, old = $('watch-raid');
  if (!b || scene.show) return old?.remove();
  if (old) return;
  const go = el('button', { type: 'button', id: 'watch-raid' }, 'Watch the raid');
  go.onclick = () => { if (state.world.boss) scene.raid(state.world.boss); };
  $('shows').prepend(go);
}

function drawLabel() {
  const h = state.hero, show = scene?.show, n = state.world.online.length;
  $('scene').setAttribute('aria-label', show ? show.label : h ? `${h.name}, level ${h.level}, ${h.dungeon ? `in ${h.dungeon}` : h.location}` : `${n} heroes online`);
}

function drawPresence() {
  const p = $('presence'), b = state.beat;
  const on = !!state.hero?.online;
  p.className = on ? 'on' : '';
  const others = state.world.online.length;
  let text = `${others} ${others === 1 ? 'hero' : 'heroes'} online`;
  if (state.hero) {
    if (on) text = 'Online and gaining levels';
    else if (!isStream()) text = 'Offline. Sit in the channel to gain levels.';
    else text = (b && PRESENCE[b.reason]) || 'Coming online…';
  }
  if (!state.link) text = 'Lost the live connection. Reconnecting…';
  if (p.textContent !== text) p.textContent = text;

  const s = state.world.stream, pill = $('stream');
  pill.hidden = !s?.channels.length;
  pill.className = s?.live ? 'pill on' : 'pill';
  pill.textContent = s?.live ? 'Live' : 'Stream offline';

  const n = $('notice'), shown = !n.hidden && n.dataset.kind === 'tab';
  if (b?.superseded) {
    if (shown) return; // rebuilding it would drop the button's focus
    const here = el('button', { type: 'button' }, 'Play in this tab');
    here.onclick = () => { state.beat = null; heart.takeOver(); drawPresence(); };
    note('Your hero is playing from another tab.', here);
  } else if (shown) {
    n.hidden = true;
  }
}

function note(text, action) {
  const n = $('notice');
  n.dataset.kind = action ? 'tab' : 'error';
  n.hidden = false;
  n.replaceChildren(el('span', {}, text), action || '');
}

function drawWorld() {
  const w = state.world;
  $('world-name').textContent = w.stream && w.stream.world !== 'default' ? w.stream.world : '';
  catchUp();
  drawFeed();
  panels.quest($('quest'), w.quest, w.event, w.season);
  watch.render(w.stream?.channels || []);
  drawMap();
  drawScene();
  drawPresence();
  raidButton();
}

// ---- the feed ----

// Your hero's own news and what's everyone's business are kept apart from the
// rest: with a crowd online, a refresh only goes back a few seconds.
let yours = [], everyones = false;

// put adds a line to a list. Newest first: after a gap, old lines can come in
// behind a refresh. It returns the same list if the line's already there.
function put(list, line) {
  if (list.some((l) => l.ts === line.ts && l.text === line.text)) return list;
  const at = list.findIndex((l) => l.ts <= line.ts), newer = at < 0 ? list.length : at;
  return [...list.slice(0, newer), line, ...list.slice(newer)].slice(0, 60);
}

function keep(line) {
  if (state.hero && (!line.who || line.who.includes(state.hero.key))) yours = put(yours, line);
}

// catchUp keeps what a refresh has that we missed. Oldest first, so lines from the
// same second stay in order.
function catchUp() { for (const line of [...state.world.feed].reverse()) keep(line); }

function drawFeed() {
  $('whose').hidden = !state.hero;
  $('feed-yours').setAttribute('aria-pressed', !everyones);
  $('feed-everyone').setAttribute('aria-pressed', everyones);
  panels.feed($('feed'), state.hero && !everyones ? yours : state.world.feed);
}

function setupFeed() {
  const pick = (all) => { everyones = all; drawFeed(); $('feed').scrollTop = 0; };
  $('feed-yours').onclick = () => pick(false);
  $('feed-everyone').onclick = () => pick(true);
}

function drawMap() {
  if ($('panel-map').hidden) return;
  panels.map($('map'), $('sky'), state.world.map, state.world.weather, state.hero, state.world.quest);
}

// heard notes whether a sheet that's just come says you're online. It may be a
// while before it's shown, and you can come or go in the meantime.
function heard(h) {
  if (h) state.online = h.online;
  return h;
}

function setHero(h) {
  const before = state.hero;
  state.hero = h;
  h.online = state.online;
  state.ttlAt = Date.now();
  if (!before) { // yours may have been made in chat just now
    catchUp();
    drawFeed();
  }
  if (before && h.level > before.level) scene?.float(`Level ${h.level}!`);
  drawHero();
  town.draw(h, state.world.map.towns);
  own.draw(h, state.world.online);
  guild.draw(h);
  party.draw(isStream() ? h : null); // classic worlds have none
  if ($('other').open) dealings?.draw(...dealings.now);
  drawScene();
  drawPresence();
  drawMap();
  if (signedIn() && isStream() && !heart) {
    heart = new Heartbeat(state.who.csrf, () => watch.state(), (r) => {
      const changed = r.reason !== state.beat?.reason;
      state.beat = r;
      drawPresence();
      if (changed) refreshWorld(); // the stream went live, or ended
      if (r.reason === 'no_hero' && state.hero) checkHero();
    });
    heart.start();
  }
}

// checkHero looks whether you still have a hero. An admin can take it away.
async function checkHero() {
  try {
    if ((await get('me')).hero || !state.hero) return;
  } catch { return; /* the next heartbeat asks again */ }
  hold(() => {
    state.hero = null;
    yours = [];
    drawFeed();
    $('mirror').close();
    drawHero();
    town.draw(null);
    own.draw(null);
    guild.draw(null);
    party.draw(null);
    drawScene();
    drawPresence();
    drawMap();
  });
}

// ---- keeping up ----

async function refreshWorld() {
  if (scene?.busy) return held.includes(refreshWorld) ? null : held.push(refreshWorld);
  try {
    const was = state.world.stream?.live;
    let world, late = true;
    for (let tries = 0; late && tries < 3; tries++) { // events beat it here: it'd undo them
      world = await get('world');
      late = lastEvent() > world.last_id;
    }
    if (scene?.busy) return refreshWorld(); // it started while we asked, and this knows how it ends
    state.world = world;
    drawWorld();
    if (late) soonWorld();
    if (!was && state.world.stream?.live) heart?.soon(); // don't wait out the minute
  } catch { /* the next event tries again */ }
}

// others lists who else is live, in other worlds. The server picks and shuffles them.
async function others() {
  try {
    const res = await fetch('../../front/live.json');
    if (!res.ok) return;
    const rows = (await res.json()).filter((r) => r.world !== state.world.stream?.world).slice(0, 6);
    $('others').hidden = !rows.length;
    $('others-list').replaceChildren(...rows.map((r) => el('li', {}, el('a', { href: r.url, target: '_blank', rel: 'noopener' }, r.name))));
  } catch { /* it's an extra */ }
}

async function refreshBoards() {
  try {
    state.boards = (await get('boards')).levels || [];
    panels.boards($('panel-boards'), state.boards, state.hero?.key, openHero);
    drawScene();
  } catch { /* the next level-up tries again */ }
}

// later runs fn once, ms after the first of a burst of calls.
function later(fn, ms) {
  let timer = null;
  return () => { timer ??= setTimeout(() => { timer = null; fn(); }, ms); };
}
const soonWorld = later(refreshWorld, 5000);
const soonBoards = later(refreshBoards, 1500);
const soonHero = later(checkHero, 5000);

// openHero shows somebody's sheet. visit goes straight to what you can do with them.
async function openHero(key, visit) {
  const d = $('other');
  const close = el('button', { type: 'button', class: 'close' }, 'Close');
  close.onclick = () => d.close();
  let body, box;
  dealings = null;
  try {
    const h = await get(`hero/${encodeURIComponent(key)}`);
    box = el('div');
    dealings = new Dealings(box, act, () => state.hero, duel, isStream());
    dealings.draw(h);
    body = [...panels.sheet(h, portrait(h)), box];
  } catch {
    body = [el('p', {}, "Couldn't open that hero. Try again in a moment.")];
  }
  d.replaceChildren(close, ...body);
  if (!d.open) d.showModal();
  if (visit === true) box?.scrollIntoView();
}

// duel gets everything out of the way of the scene. How it went shows by your hero.
function duel(key) {
  if (own.waiting) return; // still busy with the last thing you pressed
  $('other').close();
  $('page').close();
  $('scene').scrollIntoView({ block: 'nearest' });
  own.go('duel', key);
}

// The address says which page is open (#help, #hall, #bestiary), so pages can be
// linked to and the back button closes them.
const pageName = () => (Object.hasOwn(PAGES, location.hash.slice(1)) ? location.hash.slice(1) : null);

async function showPage() {
  const d = $('page'), name = pageName();
  if (!name) return d.close();
  const { title, draw } = PAGES[name];
  for (const a of d.querySelectorAll('nav a')) {
    if (a.hash === `#${name}`) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  $('page-title').textContent = title;
  $('page-body').replaceChildren(el('p', { class: 'sub' }, 'Loading…'));
  $('page-scroll').scrollTop = 0;
  if (!d.open) d.showModal();
  $('page-title').focus();
  let body;
  try {
    body = draw(await get(name), { stream: isStream(), chat: hasChat(), me: state.hero?.key, open: openHero });
  } catch (e) {
    console.error(e);
    const again = el('button', { type: 'button' }, 'Try again');
    again.onclick = showPage;
    body = [el('p', { class: 'pitch' }, "Couldn't load this page."), again];
  }
  if (pageName() === name) $('page-body').replaceChildren(...body);
}

function setupPages() {
  const d = $('page');
  $('page-close').onclick = () => d.close();
  d.onclose = () => { if (pageName()) history.replaceState(null, '', location.pathname + location.search); };
  window.addEventListener('hashchange', showPage);
  $('more').hidden = false;
  if (pageName()) showPage();
}

function setupTabs() {
  const tabs = [...document.querySelectorAll('[role=tab]')];
  const pick = (tab) => {
    for (const t of tabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', on);
      t.tabIndex = on ? 0 : -1;
      $(t.getAttribute('aria-controls')).hidden = !on;
    }
    if (tab.id === 'tab-map') { drawMap(); refreshWorld(); }
  };
  tabs.forEach((t, i) => {
    t.onclick = () => pick(t);
    t.onkeydown = (e) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
      if (!step) return;
      const next = tabs[(i + step + tabs.length) % tabs.length];
      pick(next);
      next.focus();
    };
  });
}

function setupClock() {
  setInterval(() => {
    if (document.hidden) return;
    const h = state.hero, ttl = $('hero').querySelector('[data-ttl]');
    if (h?.online && ttl) ttl.textContent = dur(h.ttl - (Date.now() - state.ttlAt) / 1000);
    for (const t of $('feed').querySelectorAll('time')) t.textContent = ago(t.dataset.ts);
  }, 1000);
  setInterval(() => { if (!document.hidden && !$('panel-map').hidden) refreshWorld(); }, 30000);
}

// opening is everything the page needs to begin. It's no use guessing at a part
// that didn't load: without it you'd look signed out, or like you had no hero, and
// yours would earn nothing. So it asks again until it has the lot.
async function opening() {
  for (let wait = 2000; ; wait = Math.min(wait * 2, 60000)) {
    try {
      const [who, world, boards] = await Promise.all([login(), get('world'), get('boards')]);
      const me = who?.signed_in ? await get('me') : null;
      $('notice').hidden = true;
      return { who, world, boards, me };
    } catch (e) {
      console.warn(e);
      note("Can't reach the game. Trying again…");
      await new Promise((done) => { setTimeout(done, wait); });
    }
  }
}

async function boot() {
  setupTabs();
  setupFeed();
  const { who, world, boards, me } = await opening();
  state.who = who;
  state.world = world;
  state.boards = boards.levels || [];
  drawSession();
  if (signedIn()) {
    $('irc').append(ircPanel()); // outside the sheet, which redraws every tick
    if (me.hero) {
      yours = me.feed || [];
      setHero(heard(me.hero));
    }
  }
  if (!state.hero) drawHero();
  drawWorld();
  panels.boards($('panel-boards'), state.boards, state.hero?.key, openHero);
  setupClock();
  setupPages();
  others();
  setInterval(() => { if (!document.hidden) others(); }, 180000);
  // The game runs without its pictures, so nothing waits for them.
  setupScene().catch(console.error);

  lastEvent = stream(world.last_id, {
    up() { if (!state.link) { state.link = true; refreshWorld(); refreshBoards(); } },
    down() { state.link = false; drawPresence(); },
    hero(h) { heard(h); hold(() => setHero(h)); },
    fight(f) { scene?.fight(f); },
    delve(e) {
      scene?.delve(e);
      for (const o of [state.hero, ...state.world.online]) {
        if (o?.key === e.key) Object.assign(o, e.end ? { dungeon: '', rooms: 0, rooms_total: 0 } : { dungeon: e.dungeon, rooms: e.left, rooms_total: e.rooms });
      }
    },
    town(e) { scene?.visit(e); },
    duel(d) { scene?.duel(d); },
    feed(line) {
      const show = () => {
        state.world.feed = put(state.world.feed, line);
        keep(line);
        drawFeed();
      };
      // A line can get here just before the scene it gives away.
      if (scene) setTimeout(() => hold(show), 200);
      else show();
      soonWorld(); // quests, events and weather only announce themselves here
    },
    level: soonBoards,
    online(o) {
      state.world.online = state.world.online.filter((p) => p.key !== o.key).concat(o.online ? [o] : []);
      if (o.key === state.hero?.key) {
        if (o.online && !state.hero.online) state.ttlAt = Date.now(); // the clock stood still
        state.hero.online = state.online = o.online;
        if (!o.online) soonHero();
      }
      drawScene();
      drawPresence();
    },
    moves(m) {
      const to = new Map(m.heroes.map((h) => [h.key, h]));
      let fresh = false;
      for (const o of state.world.online) {
        const at = to.get(o.key);
        if (!at) continue;
        fresh ||= !o.x; // just joined, and this is where they've turned up
        o.x = at.x;
        o.y = at.y;
      }
      if (fresh) drawScene();
      scene?.moves(m);
    },
    boss(b) {
      const risen = b && !state.world.boss;
      state.world.boss = b;
      drawScene();
      if (!scene) return;
      if (risen) scene.raid({ ...b, risen });
      fightsChanged();
    },
    raid(e) { scene?.raid(e); },
    reset() { refreshWorld(); refreshBoards(); },
  });
}

boot().catch((e) => {
  console.error(e);
  note("Couldn't reach the game. Reload to try again.");
});
