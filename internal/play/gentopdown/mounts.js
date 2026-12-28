// Mounts, on the map. Each way it faces is what's behind the rider then what's in
// front, for standing and for each of two steps. The ground is at y 38 and the
// rider sits at y 22 (static/topdown.js).
const COAL = ['#0e0c16', '#1e1a2a', '#34304a', '#565078'], CHESTNUT = ['#401c18', '#74341f', '#a8562c', '#d88a4c'], ELK = ['#38281e', '#5e4430', '#8a6a48', '#b89668'], SCALE = ['#1c3c34', '#2c6448', '#54985c', '#a0cc78'];
const FLAME = ['#c83c3c', '#f07830', '#ffc850', '#fff4c0'], ASH = ['#24242c', '#3c3c48', '#5c5c68', '#8c8c98'];
const MOUNTS = {
  'a swift courser': { coat: CHESTNUT, mane: ['#6c4418', '#b08030', '#e0b858', '#fce8a0'], cloth: R.blue, sock: '#f4f0ec' },
  'a caparisoned warhorse': { coat: ASH, mane: COAL, cloth: R.red, armor: 1, stout: 1 },
  'a dire elk': { coat: ELK, mane: ['#2c2018', '#4c3828', '#6c543c', '#94785a'], cloth: R.green, antlers: 1 },
  'a giant riding lizard': { coat: SCALE, cloth: ['#6c4018', '#a46c24', '#d49c3c', '#f4cc74'], lizard: 1 },
  'a nightmare steed': { coat: COAL, mane: FLAME, cloth: ['#38204c', '#5c3878', '#885ca4', '#b890cc'], eye: '#ff5040', fire: 1 },
};
const eyeOf = (k) => k.eye || '#16161f';

function mountSide(k, f) {
  const back = new Px(48, 40), front = new Px(48, 40), C = k.coat, s = [0, 3, -3][f], bob = f ? 1 : 0;
  if (k.lizard) {
    const leg = (x, d, r) => back.cap(x, 28, x + d, 33, 2.6, 2, r).cap(x + d, 33, x + d - 1, 37, 1.8, 1.6, r).box(x + d - 4, 37, 5, 1, r[0]);
    leg(16, -1 - s, C.slice(0, 3)); leg(31, 2 + s, C.slice(0, 3));
    back.cap(33, 26, 41, 31, 4.4, 2.6, C).cap(41, 31, 47, 29 - bob, 2.4, 0.8, C).cap(15, 26, 33, 26, 5.4, 5.4, C).cap(15, 30, 32, 30, 2.4, 2.4, ['#8c7c50', '#c8b878', '#ece0a8']);
    leg(19, -1 + s, C); leg(34, 1 - s, C);
    back.cap(14, 25, 9, 19 + bob, 4, 3.2, C).cap(8, 18 + bob, 2, 20 + bob, 3.4, 2.1, C).box(1, 21 + bob, 7, 1, C[0]).box(6, 16 + bob, 2, 2, '#ffe890').box(6, 16 + bob, 1, 2, '#16161f');
    for (const [x, y] of [[10, 13], [13, 17], [33, 21], [38, 24], [43, 27]]) back.poly([[x, y + 4 + bob], [x + 2, y + bob], [x + 4, y + 5 + bob]], ['#a8323a', '#dc5748', '#f79070'], 0.7);
  } else {
    const thick = k.stout ? 2.7 : 2.2, leg = (x, d, r) => { back.cap(x, 27, x + d * 0.5, 32, thick, 1.7, r).cap(x + d * 0.5, 32, x + d, 36, 1.5, 1.3, r); if (k.sock) back.box(x + d - 1, 34, 3, 2, k.sock); if (k.fire) back.cap(x + d + 1, 35, x + d + 3, 33, 1.4, 0.7, FLAME); back.box(x + d - 2, 36, 4, 2, k.fire ? '#f07830' : '#16161f'); };
    leg(15, -s, C.slice(0, 3)); leg(33, s, C.slice(0, 3));
    if (k.antlers) back.cap(36, 22, 38, 25, 2, 1.4, R.cream); else back.cap(35, 21, 40, 25, 2.4, 2.4, k.mane).cap(40, 25, 41 + bob, 33, 2.4, 1, k.mane);
    back.ell(25, 24, 12, k.stout ? 7 : 6, C).ell(32, 23, 6, 6, C).ell(17, 24, 6, 6, C);
    leg(18, s, C); leg(35, -s, C);
    back.cap(16, 21, 10, 11 + bob, 4.8, 3.2, C).cap(9, 10 + bob, 3, 15 + bob, 3.1, 2.1, C);
    if (k.antlers) {
      back.cap(16, 21, 12, 15 + bob, 3.6, 2.8, k.mane);
      for (const [a, b, c, d] of [[9, 7, 12, 1], [12, 3, 17, 0], [11, 4, 8, 0], [8, 7, 6, 2], [6, 3, 2, 1], [7, 4, 9, 0]]) back.cap(a, b + bob, c, d + bob, 1, 0.7, R.bone);
    } else for (const [x, y] of [[9, 7], [12, 9], [14, 12], [16, 15], [18, 18]]) back.cap(x, y + bob, x + 3, y + 1 + bob - (k.fire ? 2 : 0), 2.1, k.fire ? 0.7 : 1.4, k.mane);
    back.poly([[9, 8 + bob], [10, 3 + bob], [12, 8 + bob]], C, 0.8).box(6, 10 + bob, 2, 2, eyeOf(k)).box(2, 15 + bob, 1, 1, C[0]);
    if (!k.armor) back.box(4, 12 + bob, 1, 5, LEATHER).box(4, 12 + bob, 6, 1, LEATHER);
  }
  if (k.armor) {
    back.poly([[12, 19], [38, 18], [39, 32], [31, 33], [28, 30], [22, 30], [19, 33], [11, 32]], k.cloth, (x, y) => 0.9 - (y - 18) / 24).box(12, 30, 8, 1, GOLD).box(31, 31, 8, 1, GOLD);
    back.cap(9, 9 + bob, 4, 13 + bob, 3, 2, R.steel).box(6, 10 + bob, 2, 2, '#16161f').cap(9, 6 + bob, 12, 1 + bob, 1.8, 1, k.cloth);
    for (const x of [15, 34]) back.poly([[x, 22], [x + 2, 25], [x, 28], [x - 2, 25]], R.gold, 0.7);
  } else back.poly([[19, 19], [31, 19], [32, 28], [18, 28]], k.cloth, (x, y) => 0.9 - (y - 18) / 18).box(18, 27, 14, 1, GOLD);
  back.cap(20, 20, 31, 20, 1.6, 1.8, R.brown);
  front.cap(25, 21, 22, 26, 2.2, 1.7, R.brown.slice(0, 3)).cap(22, 27, 21, 29, 1.6, 1.4, R.brown.slice(0, 2)).box(19, 29, 5, 1, '#16161f');
  return [back.edge().bake(), front.edge().bake()];
}

// Coming or going: legs, then whichever end of it is nearer covers the rider's lap.
function mountEnd(k, f, away) {
  const back = new Px(48, 40), front = new Px(48, 40), C = k.coat, a = f === 1 ? 2 : 0, b = f === 2 ? 2 : 0, x = 24, wide = k.stout ? 8 : k.lizard ? 8 : 7;
  const antlers = (p, y) => { for (const s of [-1, 1]) for (const [p1, q1, p2, q2] of [[3, 2, 8, -2], [8, -2, 12, -9], [10, -5, 14, -6], [6, -1, 7, -6]]) p.cap(x + s * p1, y + q1, x + s * p2, y + q2, 1, 0.7, R.bone); };
  if (k.lizard) {
    front.cap(x - 6, 29, x - 11, 34 - a, 2.6, 1.8, C).cap(x + 6, 29, x + 11, 34 - b, 2.6, 1.8, C).box(x - 14, 36 - a, 5, 1, C[0]).box(x + 9, 36 - b, 5, 1, C[0]);
    front.cap(x - 11, 34 - a, x - 12, 36 - a, 1.7, 1.4, C).cap(x + 11, 34 - b, x + 12, 36 - b, 1.7, 1.4, C);
  } else for (const [s, up] of [[-1, a], [1, b]]) front.cap(x + s * 4, 28, x + s * 4, 35 - up, 2.4, 1.6, C).box(x + s * 4 - 2, 36 - up, 4, 2, k.fire ? '#f07830' : '#16161f');
  if (k.sock) front.box(x - 5, 33 - a, 3, 3, k.sock).box(x + 3, 33 - b, 3, 3, k.sock);
  front.ell(x, 27, wide, 7, away ? C : C.slice(0, 3)).cap(x - 6, 21, x + 6, 21, 2, 2, R.brown);
  if (k.armor || away) front.poly([[x - wide, 22], [x + wide, 22], [x + wide + 1, 32], [x - wide - 1, 32]], k.cloth, (i) => 0.95 - Math.abs(i - x + 2) / 14).box(x - wide - 1, 31, wide * 2 + 2, 1, GOLD);
  for (const s of [-1, 1]) front.cap(x + s * (wide + 0.5), 23, x + s * (wide + 1.5), 28, 1.8, 1.5, R.brown.slice(0, 3)); // the rider's boots
  if (away) {
    if (k.antlers) { antlers(back, 13); front.ell(x, 25, 2, 2.6, R.cream); } else if (k.lizard) front.cap(x, 25, x + 2, 33, 4, 2.4, C).cap(x + 2, 33, x - 3, 38, 2.2, 0.8, C); else front.cap(x, 24, x, 34, 2.4, 1.2, k.mane);
    if (k.fire) front.cap(x, 26, x - 3, 20, 1.8, 0.7, FLAME).cap(x, 26, x + 3, 21, 1.8, 0.7, FLAME);
  } else { // its head, outlined on its own, or it's lost against the chest
    const all = new Px(48, 40), head = on(all, 0, 4);
    if (k.lizard) head.cap(x, 23, x, 29, 4.6, 3.4, C).box(x - 2, 31, 5, 1, C[0]).box(x - 5, 21, 2, 3, '#ffe890').box(x + 4, 21, 2, 3, '#ffe890').box(x - 4, 21, 1, 3, '#16161f').box(x + 4, 21, 1, 3, '#16161f').poly([[x - 2, 20], [x, 15], [x + 3, 20]], ['#a8323a', '#dc5748', '#f79070'], 0.7);
    else {
      if (k.antlers) antlers(head, 17);
      head.poly([[x - 4, 21], [x - 5, 16], [x - 1, 18]], C, 0.9).poly([[x + 5, 21], [x + 5, 16], [x + 1, 18]], C, 0.6).cap(x, 21, x, 30, 3.6, 2.3, k.armor ? R.steel : C.slice(1)).ell(x, 30, 3, 2.4, k.armor ? R.steel : C.slice(1));
      if (k.fire) head.cap(x, 20, x - 2, 14, 2.2, 0.7, FLAME).cap(x, 20, x + 3, 15, 1.8, 0.6, FLAME); else if (k.armor) head.cap(x, 18, x, 15, 1.7, 1, k.cloth); else if (!k.antlers) head.cap(x, 18, x, 24, 1.5, 0.7, k.mane);
      if (k.sock) head.box(x, 25, 1, 5, k.sock);
      head.box(x - 3, 22, 2, 2, k.eye || '#f4f0ec').box(x + 2, 22, 2, 2, k.eye || '#f4f0ec').box(x - 3, 22, 1, 2, INKY).box(x + 3, 22, 1, 2, INKY).box(x - 2, 30, 1, 2, INKY).box(x + 1, 30, 1, 2, INKY);
    }
    all.edge().d.forEach((c, n) => { if (c) front.d[n] = c; });
  }
  return [back.edge().bake(), front.edge().bake()];
}

const mounts = (add) => { for (const k in MOUNTS) for (const d of ['left', 'down', 'up']) add(`mount/${k}/${d}`, [0, 1, 2].flatMap((f) => (d === 'left' ? mountSide(MOUNTS[k], f) : mountEnd(MOUNTS[k], f, d === 'up')))); };
