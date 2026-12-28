// Heroes, in layers: a body, a head, hair, a beard, what their race adds, a hat
// and what they fight with. The play page stacks a set of them, swaps the DYE
// colors for the hero's own and draws the outline (static/looks.js), so a few
// dozen small pictures make thousands of heroes.
const DYE = {
  skin: ['#200001', '#400001', '#600001', '#800001'],
  hair: ['#002001', '#004001', '#006001', '#008001'],
  cloth: ['#000120', '#000140', '#000160', '#000180'],
  eye: ['#010101'],
};
const INKY = '#16161f', WHITE = '#f4f0ec';

// What the dyes can be. Skins go by race; cloth goes by class, so a class keeps
// to colors that still say what it is.
const HUMAN = [R.skin, ['#94583c', '#d09468', '#f4c49c', '#ffe6cc'], ['#6c3a24', '#a4643c', '#cc8c5c', '#ecb888'], ['#4c281c', '#7c4830', '#a46a48', '#c89068'], ['#341c18', '#583428', '#7c4e3a', '#a07054'], ['#28161a', '#442826', '#603c34', '#845a4a']];
const SKINS = {
  '': HUMAN, elf: [...HUMAN, ['#7c6c94', '#b0a0c4', '#dcd0e8', '#fbf4ff']], 'half-orc': [R.orc, ['#38402c', '#606c40', '#8c9a5c', '#b8c484'], ['#2c3c40', '#48605c', '#6c8c80', '#9cb8a4']],
  tiefling: [['#581c2c', '#94303c', '#c85450', '#ec8874'], ['#3c2458', '#64408c', '#9464b8', '#c498dc'], ['#24305c', '#3c508c', '#6480b8', '#98b4dc']],
};
const HAIRS = [['#14121e', '#221f30', '#343046', '#565470'], ['#2e1c1a', '#4c2e24', '#704634', '#986850'], R.brown, ['#64241c', '#9c3c20', '#d0642c', '#f09850'], ['#80541c', '#bc8c30', '#e8c054', '#fff0a0'], ['#686878', '#9c9cac', '#ccccd4', '#f8f8fc'], ['#5c1c44', '#983468', '#d05c90', '#f498b8'], ['#144850', '#1c7478', '#38a89c', '#84dcc4'], ['#38246c', '#5c40a0', '#8868cc', '#b8a0ec']];
const EYES = ['#5a3a28', '#3c6cc0', '#3c8c50', '#8c6430', '#7c50b0'];
const PLUM = ['#38204c', '#5c3878', '#885ca4', '#b890cc'], TEAL = ['#123c44', '#1c6468', '#349490', '#7cccb8'], OCHRE = ['#6c4018', '#a46c24', '#d49c3c', '#f4cc74'], WINE = ['#401828', '#682838', '#944450', '#c07478'], SLATE = ['#24283c', '#3c445c', '#5c6880', '#8c9cb0'], ROSE = ['#7c2c4c', '#b44c6c', '#e07c94', '#fcb4bc'], RED = R.red, BLUE = R.blue, GREEN = R.green;
const MOSS = ['#34381c', '#545c28', '#7c8840', '#acb868'], RUST = ['#5c2818', '#8c4424', '#bc6c38', '#e09c5c'];
const CLOTHS = {
  adventurer: [SLATE, OCHRE, GREEN, RUST, TEAL], fighter: [RED, BLUE, GREEN, PLUM, OCHRE], wizard: [BLUE, PLUM, TEAL, WINE, SLATE],
  ranger: [GREEN, MOSS, TEAL, RUST], cleric: [BLUE, OCHRE, RED, TEAL, PLUM], rogue: [SLATE, WINE, PLUM, MOSS], bard: [RED, ROSE, OCHRE, TEAL, PLUM],
};

// on moves a drawing over, and can hold it to the pixels keep says yes to.
function on(p, dx, dy, keep) {
  const set = p.set.bind(p), q = Object.create(p);
  q.ox = dx += p.ox || 0; // a drawing that's already moved over moves from there
  q.oy = dy += p.oy || 0;
  q.set = (x, y, c) => { x |= 0; y |= 0; if (!keep || keep(x - dx, y - dy)) set(x, y, c); return q; };
  q.cap = (a, b, c, d, r, s, k) => { Px.prototype.cap.call(q, a + dx, b + dy, c + dx, d + dy, r, s, k); return q; };
  q.ell = (x, y, a, b, k) => { Px.prototype.ell.call(q, x + dx, y + dy, a, b, k); return q; };
  q.poly = (pts, k, f = 0.6) => { Px.prototype.poly.call(q, pts.map(([x, y]) => [x + dx, y + dy]), k, typeof f === 'function' ? (x, y) => f(x - dx, y - dy) : f); return q; };
  q.box = (x, y, w, h, c) => { for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) q.set(Math.round(x + dx) + i, Math.round(y + dy) + j, c); return q; };
  q.dot = (x, y, c) => q.set(Math.round(x + dx), Math.round(y + dy), c);
  return q;
}

// Poses: three ways to stand on the map, and one to fight in, facing right.
const POSES = { down: [24, 30, 2, 3], up: [24, 30, 2, 3], left: [24, 30, 2, 3], battle: [64, 62, 3, 6] };
const FACING = Object.keys(POSES);

// ---- Bodies. S is skin and C is cloth.
const PLATE = ['#39465a', '#566880', '#8092a4', '#b0c0ca', '#e4ecec'];
const LEGS = { adventurer: ['#2c2838', '#484058', '#6c6078', '#9488a0'], fighter: PLATE, wizard: R.brown, ranger: ['#2c2820', '#4c4434', '#706450', '#988c70'], cleric: R.brown, rogue: SLATE, bard: R.cream };
const GOLD = '#f0b444', PALE = '#ffe890', LEATHER = '#603c2c', STRAP = '#8c5c3a';
function small(cls, dir, f, p, S, C) {
  const side = dir === 'left', back = dir === 'up', a = f === 1 ? 1 : 0, b = f === 2 ? 1 : 0, robed = cls === 'wizard' || cls === 'cleric' || cls === 'priest';
  const L2 = LEGS[cls] || R.brown, main = cls === 'fighter' ? PLATE : cls === 'cleric' || cls === 'priest' ? R.cream : C;
  // legs and boots
  const leg = (x, y, n, near) => p.box(x, y, 3, n, L2[near ? 2 : 1]).box(x, y + n - 2, 3, 2, near ? LEATHER : '#3a2420');
  if (side) { leg(8 - (f ? 2 : 0), 21, 4 - b, 0); leg(10 + (f ? 1 : 0), 21, 4 - a, 1); } else { leg(6, 21, 4 - a, 1); leg(11, 21, 4 - b, 0); }
  if (cls === 'fighter' && side) p.poly([[11, 14], [14, 15], [16 + (f ? 1 : 0), 23], [12, 23]], C, 0.4);
  // trunk
  if (robed) {
    const wide = side ? 1.5 : 0;
    p.ell(9.5, 17, side ? 3.8 : 5, 4, main).poly([[5 + wide, 16], [14 - wide, 16], [15.5 - wide, 24], [3.5 + wide, 24]], main, (x) => 0.95 - Math.abs(x - 7.5) / 13);
    p.box(side ? 5 : 4, 23, side ? 9 : 11, 1, GOLD);
    if (cls === 'wizard') { p.box(side ? 6 : 5, 19, side ? 8 : 9, 1, GOLD); if (!side && !back) p.box(9, 20, 1, 3, C[1]); if (!side) p.dot(6, 21, PALE).dot(12, 22, PALE); else p.dot(9, 21, PALE); }
    else if (side) p.box(7, 14, 2, 9, C[2]).box(6, 19, 8, 1, STRAP);
    else if (back) p.box(6, 14, 7, 2, C[2]).box(9, 16, 2, 7, C[1]);
    else p.box(7, 14, 2, 9, C[2]).box(11, 14, 2, 9, C[1]).box(7, 21, 2, 1, GOLD).box(11, 21, 2, 1, GOLD).box(5, 19, 10, 1, STRAP);
  } else {
    p.ell(9.5, 18, side ? 3.8 : 5, 5, main);
    if (cls === 'fighter') {
      if (back) p.poly([[5, 14], [14, 14], [15, 23], [4, 23]], C, (x) => 0.9 - Math.abs(x - 7) / 11).box(5, 14, 9, 1, GOLD);
      else if (!side) p.poly([[7, 14], [13, 14], [13, 23], [6, 23]], C, (x) => 1 - (x - 5) / 11).box(9, 16, 2, 2, PALE).box(5, 19, 10, 1, LEATHER).dot(9, 19, GOLD).dot(10, 19, GOLD);
      else p.box(6, 15, 3, 7, C[2]).box(6, 19, 8, 1, LEATHER);
    } else if (cls === 'ranger') {
      p.box(side ? 6 : 5, 20, side ? 8 : 10, 1, LEATHER);
      if (back) { p.cap(7, 13, 11, 20, 1.8, 1.8, R.brown); p.box(5, 11, 1, 3, '#dc5748').box(7, 10, 1, 3, '#fffaf0').box(6, 13, 3, 1, GOLD); }
      else if (!side) { for (let i = 0; i < 7; i++) p.box(6 + i, 14 + i, 2, 1, STRAP); p.dot(9, 17, GOLD); }
      else p.cap(13, 13, 14, 19, 1.5, 1.5, R.brown).box(13, 10, 1, 3, '#fffaf0').box(15, 11, 1, 2, '#dc5748');
    } else if (cls === 'rogue') {
      p.box(side ? 6 : 5, 19, side ? 8 : 10, 1, STRAP);
      if (back) p.poly([[5, 14], [14, 14], [16, 22], [9, 24], [3, 22]], C, (x) => 0.75 - Math.abs(x - 9) / 16);
      else if (!side) { for (let i = 0; i < 6; i++) p.dot(6 + i, 14 + i, LEATHER).dot(13 - i, 14 + i, LEATHER); p.dot(9, 19, '#dfe8e6').dot(10, 19, '#dfe8e6').box(5, 20, 2, 2, LEATHER); }
      else p.poly([[11, 14], [14, 14], [16, 22], [12, 22]], C, 0.3);
    } else if (cls === 'bard') {
      p.box(side ? 6 : 5, 19, side ? 8 : 10, 1, PALE);
      if (back) p.ell(9.5, 19, 4, 3.6, OCHRE).cap(9, 15, 6, 11, 1, 1, R.brown).box(9, 18, 2, 2, LEATHER);
      else if (!side) p.box(9, 14, 2, 5, R.cream[2]).dot(9, 15, PALE).dot(9, 17, PALE).box(7, 13, 6, 1, R.cream[3]);
      else p.box(6, 13, 5, 1, R.cream[3]).box(6, 15, 1, 3, R.cream[2]);
    } else {
      p.box(side ? 6 : 5, 19, side ? 8 : 10, 1, LEATHER);
      if (cls === 'keeper' || cls === 'shopkeep') { if (!side && !back) p.box(7, 15, 6, 8, R.cream[2]).box(7, 22, 6, 1, R.cream[1]); }
      else if (back) p.ell(9.5, 17, 4, 3.8, R.brown).box(6, 13, 7, 2, OCHRE[2]).box(8, 17, 3, 1, GOLD);
      else if (!side) p.box(6, 14, 1, 5, STRAP).box(13, 14, 1, 5, STRAP).box(8, 14, 4, 1, R.cream[2]).dot(9, 19, GOLD);
      else p.cap(13.5, 15, 13.5, 19, 1.9, 1.9, R.brown).box(9, 14, 1, 5, STRAP);
    }
  }
  // arms
  const sleeve = cls === 'fighter' ? PLATE : main, bulk = cls === 'bard' ? 2 : 1.6;
  if (side) { const x = 9 + (a - b) * 2; p.cap(10, 16, x, 19.5, bulk, 1.5, sleeve).box(x, 20, 2, 2, S[2]); if (cls === 'fighter') p.ell(10, 15, 2.4, 1.8, PLATE); }
  else {
    p.cap(4, 16, 4, 19 - a, bulk, 1.5, sleeve).cap(15, 16, 15, 19 - b, bulk, 1.5, sleeve); p.box(3, 20 - a, 2, 2, S[2]).box(14, 20 - b, 2, 2, S[1]);
    if (cls === 'fighter') p.ell(4.5, 15, 2.3, 1.9, PLATE).ell(15, 15, 2.3, 1.9, PLATE);
    if (cls === 'fighter' && back) p.ell(9.5, 18, 3.6, 4, C).box(9, 15, 1, 6, GOLD).box(7, 17, 6, 1, GOLD);
  }
}

function big(cls, swing, p, S, C) {
  const x = 24, robed = cls === 'wizard' || cls === 'cleric', main = cls === 'fighter' ? PLATE : cls === 'cleric' ? R.cream : C, legs = LEGS[cls], w = swing ? 9 : 5;
  if (cls === 'fighter' || cls === 'rogue') p.poly([[18, 24], [cls === 'rogue' ? 10 : 7, swing ? 40 : 46], [17, 48], [24, 30]], C, (a, b) => 0.85 - (b - 22) / 34);
  if (cls === 'ranger') { p.cap(13, 21, 19, 36, 3, 2.6, R.brown).box(10, 14, 1, 6, '#fffaf0').box(12, 13, 1, 6, '#fffaf0').box(9, 13, 3, 2, '#dc5748').box(12, 12, 2, 2, GOLD); }
  if (cls === 'adventurer') p.ell(15, 31, 5, 7, R.brown).cap(12, 23, 18, 23, 2.3, 2.3, OCHRE).box(14, 31, 2, 2, GOLD);
  p.cap(x - 3, 38, x - w, 46, 3.6, 3, legs).cap(x + 3, 38, x + w, 46, 3.8, 3, legs);
  p.cap(x - w, 46, x - w, 50, 3, 2.7, R.brown).cap(x + w, 46, x + w, 50, 3, 2.7, R.brown);
  p.cap(x - w, 51, x - w + 3, 52, 2.2, 2, R.brown).cap(x + w, 51, x + w + 4, 52, 2.2, 2, R.brown);
  if (cls === 'fighter') p.ell(x + w, 43, 2.6, 2.6, PLATE).ell(x - w, 43, 2.4, 2.4, PLATE);
  if (robed) {
    p.poly([[17, 30], [31, 30], [36, 49], [12, 49]], main, (a) => 0.95 - Math.abs(a - 20) / 17).box(12, 47, 24, 2, GOLD);
    if (cls === 'wizard') for (const [a, b] of [[17, 43], [22, 39], [28, 44], [31, 40]]) p.box(a, b, 1, 3, PALE).box(a - 1, b + 1, 3, 1, PALE);
  }
  p.cap(x - 5, 27, x - 8, 34, 3, 2.4, main).ell(x - 8, 36, 2.3, 2.3, S); // the far arm
  p.ell(x, 31, 8, 9, main);
  if (cls === 'fighter') p.poly([[21, 23], [30, 24], [32, 42], [21, 42]], C, (a) => 1 - (a - 19) / 18).poly([[26, 27], [28, 30], [26, 33], [24, 30]], R.gold, 0.8).box(17, 36, 15, 2, LEATHER).box(25, 36, 3, 2, GOLD).ell(x - 6, 26, 4.6, 3.6, PLATE);
  if (cls === 'wizard') p.box(17, 36, 15, 2, GOLD).box(26, 24, 1, 12, C[1]).ell(27, 27, 1.8, 1.8, R.gold);
  if (cls === 'cleric') p.poly([[20, 23], [23, 23], [23, 46], [19, 46]], C, 0.75).poly([[27, 23], [30, 24], [32, 46], [28, 46]], C, 0.5).box(16, 36, 16, 2, STRAP).ell(25, 28, 2, 2, R.gold).box(19, 43, 4, 1, PALE).box(28, 43, 4, 1, PALE);
  if (cls === 'ranger') { for (let i = 0; i < 13; i++) p.box(18 + i, 24 + i, 3, 1, STRAP); p.box(16, 37, 16, 2, LEATHER).box(25, 37, 2, 2, GOLD).box(17, 39, 14, 2, C[1]); }
  if (cls === 'rogue') { for (let i = 0; i < 12; i++) p.box(18 + i, 25 + i, 2, 1, LEATHER).box(30 - i, 25 + i, 2, 1, LEATHER); p.box(16, 37, 16, 2, STRAP).box(24, 37, 3, 2, '#dfe8e6').ell(19, 40, 2.4, 2.6, R.brown).cap(20, 23, 29, 24, 2, 2, C); }
  if (cls === 'bard') p.poly([[24, 23], [29, 24], [30, 36], [25, 37]], R.cream, 0.7).box(27, 26, 1, 1, LEATHER).box(27, 29, 1, 1, LEATHER).box(27, 32, 1, 1, LEATHER).ell(26, 24, 5, 2, R.cream).box(16, 37, 16, 2, PALE);
  if (cls === 'adventurer') p.box(16, 36, 16, 2, LEATHER).box(25, 36, 3, 2, GOLD).box(20, 24, 2, 12, STRAP).ell(26, 24, 4.4, 1.8, R.cream);
}

// ---- What they fight with, and the arm that holds it. Two each.
const sword = (p, ax, ay, swing) => { swing ? p.poly([[ax, ay - 3], [56, ay - 4], [58, ay - 2], [56, ay - 1], [ax, ay + 1]], R.steel, (a, b) => (b < ay - 2 ? 0.95 : 0.6)) : p.poly([[ax - 1, ay], [ax + 7, 5], [ax + 11, 3], [ax + 11, 7], [ax + 3, ay]], R.steel, (a, b) => 0.95 - (b - 4) * 0.012); swing ? p.box(ax + 3, ay - 5, 2, 8, GOLD) : p.box(ax - 2, ay - 4, 8, 2, GOLD); };
const dagger = (p, x, y, swing) => (swing ? p.poly([[x, y - 1], [x + 12, y - 1], [x + 14, y], [x, y + 2]], R.steel, 0.85).box(x + 2, y - 2, 1, 5, GOLD) : p.poly([[x, y], [x + 7, y - 11], [x + 4, y + 1]], R.steel, 0.85).box(x, y - 2, 5, 1, GOLD));
const GEAR = {
  fighter: [(p, x, y, s) => sword(p, x, y, s), (p, x, y, s) => { // an axe
    if (s) p.cap(x - 3, y, x + 15, y - 1, 1.2, 1.2, R.brown).poly([[x + 11, y - 3], [x + 8, y - 10], [x + 18, y - 9], [x + 17, y + 6], [x + 9, y + 6], [x + 12, y + 1]], R.steel, (a) => (a - x - 5) / 13);
    else p.cap(x - 1, y + 5, x + 6, 9, 1.2, 1.2, R.brown).poly([[x + 4, 12], [x + 1, 5], [x + 9, 2], [x + 14, 10], [x + 9, 18], [x + 6, 13]], R.steel, (a) => (a - x + 2) / 15);
  }],
  wizard: [(p, x, y, s) => p.cap(x + 2, s ? 8 : 14, x + 2, 50, 1.2, 1.2, R.brown).ell(x + 2, s ? 6 : 12, 4, 4, R.wisp).box(x - 1, s ? 10 : 16, 7, 2, GOLD), (p, x, y, s) => { // a crook, with a flame in it
    const t = s ? 5 : 10; p.cap(x + 2, t + 8, x + 2, 50, 1.3, 1.3, R.brown); for (let a = -2.8; a < 1.9; a += 0.1) p.cap(x + 4 + Math.cos(a) * 5, t + 3 + Math.sin(a) * 5, x + 4 + Math.cos(a) * 5, t + 3 + Math.sin(a) * 5, 1.2, 1.2, R.brown); p.ell(x + 4, t + 3, 2.2, 2.6, ['#c83c3c', '#f07830', '#ffc850', '#fff4c0']);
  }],
  ranger: [(p, x, y, s) => { for (let a = -1.25; a <= 1.25; a += 0.03) p.box(x + 1 + Math.cos(a) * 7, y - 5 + Math.sin(a) * 16, 2, 2, R.brown[2]); for (let i = -14; i < 15; i++) p.dot(x + 3 - (s ? 0 : (14 - Math.abs(i)) * 0.4), y - 5 + i, '#fffaf0'); if (!s) p.box(x - 3, y - 5, 14, 1, '#dcd4b8').box(x + 10, y - 6, 2, 3, '#dfe8e6'); },
    (p, x, y, s) => { // a short bow, its tips curled back
      for (let a = -1.4; a <= 1.4; a += 0.04) p.box(x + Math.cos(a) * 9 - Math.max(0, Math.abs(a) - 1.05) * -9, y - 4 + Math.sin(a) * 12, 2, 2, Math.abs(a) < 0.3 ? '#c84c3c' : R.bone[1 + (a < 0)]);
      p.box(x + 4, y - 17, 2, 3, GOLD).box(x + 4, y + 7, 2, 3, GOLD);
      for (let i = -12; i < 13; i++) p.dot(x + 4 - (s ? 0 : (12 - Math.abs(i)) * 0.5), y - 4 + i, '#fffaf0');
      if (!s) p.box(x - 2, y - 4, 14, 1, '#dcd4b8').box(x + 12, y - 5, 2, 3, '#dfe8e6');
    }],
  cleric: [(p, x, y, s) => { const a = x + (s ? 15 : 7), b = s ? y - 2 : 15; p.cap(x, y, a - 1, b + 1, 1.3, 1.3, R.brown).ell(a, b, 4, 4, R.gold); for (const [i, j] of [[-5, 0], [4, 0], [0, -5], [0, 4]]) p.box(a + i, b + j, 1, 1, PALE); },
    (p, x, y, s) => { p.cap(x + 2, s ? 9 : 13, x + 2, 50, 1.2, 1.2, R.brown); const t = s ? 3 : 7; for (let i = 0; i < 8; i++) { const a = i * 0.785; p.cap(x + 2, t + 5, x + 2 + Math.cos(a) * 6.5, t + 5 + Math.sin(a) * 6.5, 1.4, 0.7, R.gold); } p.ell(x + 2, t + 5, 3.6, 3.6, ['#b87828', '#ffe890', '#fffaf0']); }], // a staff with the sun on it
  rogue: [(p, x, y, s) => { dagger(p, x, y, s); dagger(p, 17, 37, s); }, (p, x, y, s) => { s ? p.poly([[x, y - 1], [55, y - 3], [x, y + 1]], R.steel, 0.9).ell(x + 2, y, 1.6, 3, R.gold) : p.poly([[x, y], [x + 12, 6], [x + 2, y + 1]], R.steel, 0.9).ell(x + 1, y - 1, 3, 1.8, R.gold); }],
  bard: [(p, x, y, s) => { const d = s ? -4 : 0; p.cap(30, 33 + d, 44, 20 + d, 1.6, 1.4, R.brown).ell(27, 36 + d, 7, 6, OCHRE).ell(28, 35 + d, 2.2, 2, ['#241414']).box(43, 17 + d, 3, 3, LEATHER); for (let i = 0; i < 14; i++) p.dot(28 + i, 35 + d - i * 0.95, '#fffaf0'); }, // a lute
    (p, x, y, s) => { const t = s ? -4 : 0; p.cap(35, 38 + t, 33, 20 + t, 1.6, 1.4, R.gold).cap(35, 38 + t, 46, 34 + t, 1.6, 1.4, R.gold).cap(33, 20 + t, 44, 17 + t, 1.2, 1.2, R.gold).cap(46, 34 + t, 44, 17 + t, 1.2, 1.2, R.gold); for (let i = 0; i < 4; i++) p.box(36 + i * 2, 20 + t, 1, 15 - i, '#fffaf0'); }], // a harp
  adventurer: [(p, x, y, s) => p.cap(x - 1, y + 3, x + (s ? 16 : 6), s ? y - 2 : 14, 1.5, 2.6, R.brown), (p, x, y, s) => (s ? p.poly([[x, y - 2], [x + 14, y - 3], [x + 16, y - 1], [x, y + 1]], R.steel, 0.8).box(x + 2, y - 4, 2, 6, LEATHER) : p.poly([[x - 1, y], [x + 5, 16], [x + 8, 14], [x + 3, y]], R.steel, 0.8).box(x - 2, y - 3, 7, 2, LEATHER))],
};
function gear(cls, n, swing, p, S, C) {
  const [ax, ay] = swing ? [38, 28] : [33, 35], sleeve = cls === 'fighter' ? PLATE : cls === 'cleric' ? R.cream : C;
  if (cls === 'bard') { GEAR.bard[n](p, ax, ay, swing); p.cap(26, 28, 33, swing ? 27 : 32, 3.6, 2.2, C).ell(34, swing ? 27 : 32, 2.3, 2.3, S); return; }
  GEAR[cls][n](p, ax, ay, swing);
  p.cap(26, 28, ax, ay, cls === 'fighter' ? 3.8 : 3, 2.4, sleeve).ell(ax + 1, ay, 2.6, 2.6, S);
  if (cls === 'fighter' && !swing) n ? p.ell(26, 27, 4, 3.4, PLATE) : p.ell(20, 35, 6.4, 8, PLATE).ell(20, 35, 5, 6.5, C).box(19, 29, 2, 13, GOLD).box(15, 34, 11, 2, GOLD);
}

// ---- Heads
function head(dir, p, S) {
  const E = DYE.eye[0];
  if (dir === 'battle') return p.ell(24.5, 15, 8, 8, S).ell(28, 17.5, 5.2, 5.2, S).ell(24, 17, 1.6, 2.2, S).box(27, 14, 3, 4, WHITE).box(28, 14, 2, 4, INKY).box(32, 14, 2, 4, WHITE).box(33, 14, 1, 4, INKY).box(28, 15, 1, 2, E).box(33, 15, 1, 2, E).box(30, 21, 3, 1, S[0]).dot(33, 18, S[1]);
  p.ell(9.5, 9, 5.6, 5.6, S);
  if (dir === 'down') p.box(6, 9, 8, 4, S[2]).box(7, 9, 6, 1, S[3]).box(6, 10, 1, 2, WHITE).box(13, 10, 1, 2, WHITE).box(7, 10, 1, 2, INKY).box(12, 10, 1, 2, INKY).box(9, 13, 2, 1, S[1]);
  if (dir === 'left') p.box(4, 9, 6, 4, S[2]).box(6, 10, 1, 2, WHITE).box(5, 10, 1, 2, INKY).dot(3, 11, S[2]).box(10, 10, 1, 2, S[1]);
  return p;
}

// Hair keeps off the face: brow is where it stops, the lower the longer the fringe.
const brow = { down: (x, y) => y < 7.5 + (x > 6 && x < 10 ? 1 : 0) || ((x < 6 || x > 13) && y < 12), up: (x, y) => y < 14, left: (x, y) => y < 7.5 + (x > 6 ? 1 : 0) || (x > 10 && y < 13), battle: (x, y) => y < 11.5 + (x > 27 ? 0 : (27 - x) * 0.35) || (x < 21 && y < 21) };
const crown = (dir, p, H, k = 0) => { const q = on(p, 0, 0, brow[dir]); dir === 'battle' ? q.ell(24.5, 14, 9 + k, 9 + k, H) : q.ell(9.5, 8.7, 6.3 + k, 6.2 + k, H); };
const HAIR = {
  crop: (d, p, H) => crown(d, p, H),
  tousled(d, p, H) {
    crown(d, p, H, 0.3);
    if (d === 'battle') for (const [a, b, c, e] of [[18, 9, 13, 5], [22, 7, 20, 1], [27, 7, 29, 2], [17, 14, 11, 13], [30, 9, 34, 7]]) p.cap(a, b, c, e, 3, 0.8, H);
    else for (const [a, b, c, e] of [[5, 5, 2, 3], [8, 3.5, 7, 0], [12, 4, 13, 0.5], [14, 6, 17, 4]]) p.cap(a, b, c, e, 1.9, 0.6, H);
  },
  long(d, p, H) {
    crown(d, p, H, 0.2);
    if (d === 'down') p.cap(4, 9, 3.6, 18, 1.6, 1.2, H).cap(15, 9, 15.4, 18, 1.6, 1.2, H);
    if (d === 'up') p.cap(7, 9, 6.5, 19, 3.4, 2.4, H).cap(12, 9, 12.5, 19, 3.4, 2.4, H);
    if (d === 'left') p.cap(12.5, 9, 13.4, 19, 3, 2, H);
    if (d === 'battle') p.cap(18, 14, 15, 33, 4.4, 2.6, H);
  },
  tail(d, p, H) {
    crown(d, p, H);
    if (d === 'down') p.cap(9.5, 2.5, 9.5, 1, 2.2, 1.4, H);
    if (d === 'up') p.cap(9.5, 6, 9.5, 19, 2.6, 1, H).box(8, 7, 3, 1, '#dc5748');
    if (d === 'left') p.cap(15, 5, 18, 14, 2.4, 1, H).box(14, 4, 1, 3, '#dc5748');
    if (d === 'battle') p.cap(15, 9, 7, 24, 3.6, 1.2, H).box(15, 7, 2, 5, '#dc5748');
  },
  bob(d, p, H) {
    crown(d, p, H, 0.5);
    if (d === 'down') p.cap(4, 8, 4, 13, 1.8, 1.8, H).cap(15, 8, 15, 13, 1.8, 1.8, H);
    if (d === 'up') p.ell(9.5, 11, 6.9, 4.8, H);
    if (d === 'left') p.cap(12, 8, 12, 13, 3, 2.6, H);
    if (d === 'battle') p.cap(18.5, 13, 18, 22, 4.4, 3.8, H);
  },
  braids(d, p, H) {
    crown(d, p, H);
    const plait = (x, y, n, r) => { for (let i = 0; i < n; i++) p.ell(x, y + i * r * 1.5, r, r, H); p.box(Math.round(x - 1), Math.round(y + n * r * 1.5 - r), 2, 1, GOLD); };
    if (d === 'down' || d === 'up') { plait(3.5, 11, 5, 1.4); plait(15.5, 11, 5, 1.4); }
    if (d === 'left') plait(12.5, 11, 5, 1.5);
    if (d === 'battle') plait(18, 19, 5, 2.5);
  },
  curly(d, p, H) {
    const face = { down: (x, y) => y < 7 || x < 5.5 || x > 13.5, up: () => true, left: (x, y) => y < 7 || x > 9, battle: (x, y) => y < 11 || x < 22 }[d], q = on(p, 0, 0, face);
    const [cx, cy, r, s] = d === 'battle' ? [23, 13, 8, 4.2] : [9.5, 8, 5.4, 2.7];
    q.ell(cx, cy, r, r, H);
    for (let i = 0; i < 11; i++) { const a = i / 11 * 6.283; q.ell(cx + Math.cos(a) * r, cy + Math.sin(a) * r * 0.95, s, s, H); }
  },
  bun(d, p, H) {
    crown(d, p, H);
    if (d === 'battle') p.ell(16, 5, 4, 3.8, H).box(18, 7, 3, 2, GOLD); else d === 'left' ? p.ell(13.5, 2.5, 2.7, 2.5, H) : p.ell(9.5, 1.6, 2.8, 2.4, H).box(8, 3, 4, 1, GOLD);
  },
  mohawk(d, p, H) {
    if (d === 'battle') for (const [a, b, c, e] of [[31, 9, 34, 3], [27, 7, 28, 0], [22, 7, 20, 0], [18, 10, 12, 4], [16, 15, 9, 12]]) p.cap(a, b, c, e, 3, 1, H);
    else if (d === 'left') for (const [a, b, c, e] of [[6, 4, 4, 0], [9.5, 3, 9, -1], [13, 4, 15, 0], [15, 8, 18, 6]]) p.cap(a, b, c, e, 1.9, 0.8, H);
    else d === 'up' ? p.cap(9.5, 0.5, 9.5, 12, 1.4, 1.6, H) : p.cap(9.5, 0, 9.5, 6, 1.3, 1.8, H);
  },
};
const TALL = ['tousled', 'curly', 'bun', 'mohawk']; // no hat fits over these

const BEARD = {
  full(d, p, H) {
    if (d === 'down') on(p, 0, 0, (x, y) => y >= 13 || x < 6 || x > 13).ell(9.5, 12.6, 5.4, 3.6, H).box(9, 13, 2, 1, '#6e3a34');
    if (d === 'left') p.cap(5, 14, 9, 13, 1.8, 1.9, H);
    if (d === 'battle') on(p, 0, 0, (x, y) => y > 19 || x < 25).ell(28, 20, 6, 5, H).box(29, 21, 4, 1, '#6e3a34');
  },
  tash(d, p, H) {
    if (d === 'down') p.box(7, 13, 6, 1, H[1]).dot(6, 14, H[1]).dot(13, 14, H[1]);
    if (d === 'left') p.box(4, 13, 3, 1, H[1]).dot(7, 14, H[1]);
    if (d === 'battle') p.cap(28, 20, 33, 20, 1.2, 1.2, H).cap(27, 20, 25, 22, 1, 0.7, H);
  },
  goat(d, p, H) {
    if (d === 'down') p.box(8, 14, 4, 1, H[2]).box(9, 15, 2, 2, H[1]);
    if (d === 'left') p.box(4, 14, 3, 1, H[2]).box(4, 15, 2, 2, H[1]);
    if (d === 'battle') p.poly([[27, 22], [34, 22], [32, 28], [30, 27]], H, 0.6);
  },
  great(d, p, H) { // down to the belt
    if (d === 'down') p.poly([[4, 12], [6, 14], [13, 14], [15, 12], [14, 18], [9.5, 22], [5, 18]], H, (x) => 0.95 - Math.abs(x - 7) / 12).box(8, 13, 4, 1, H[3]).box(9, 14, 2, 1, '#6e3a34').box(9, 20, 2, 1, GOLD);
    if (d === 'left') p.poly([[3, 13], [10, 12], [9, 18], [5, 21]], H, (x) => 0.9 - (x - 3) / 12);
    if (d === 'battle') p.poly([[22, 17], [27, 20], [34, 20], [35, 26], [30, 37], [24, 28]], H, (x) => 0.95 - Math.abs(x - 29) / 13).box(29, 22, 4, 1, '#6e3a34').box(29, 33, 3, 2, GOLD);
  },
};

const HORN = ['#4c3c38', '#80685c', '#b8a084', '#ecdcb4'];
const KIN = {
  elf(d, p, S) {
    if (d === 'battle') p.poly([[23, 14], [11, 8], [15, 15], [23, 20]], S, (a, b) => 0.95 - (b - 8) / 18);
    else if (d === 'left') p.poly([[10, 9], [17, 6], [15, 10], [10, 13]], S, 0.7);
    else p.poly([[4, 9], [-1, 6], [1, 11], [5, 13]], S, 0.8).poly([[15, 9], [20, 6], [18, 11], [14, 13]], S, 0.5);
  },
  halfling(d, p, S) {
    if (d === 'battle') p.poly([[23, 15], [16, 11], [18, 18], [23, 20]], S, 0.75).box(26, 19, 2, 1, '#e88070').box(33, 19, 1, 1, '#e88070');
    else if (d === 'left') p.poly([[10, 10], [14, 8], [13, 12], [10, 13]], S, 0.7).dot(6, 13, '#e88070');
    else { p.poly([[5, 9], [1, 8], [3, 12], [5, 13]], S, 0.8).poly([[14, 9], [18, 8], [16, 12], [14, 13]], S, 0.5); if (d === 'down') p.dot(6, 13, '#e88070').dot(13, 13, '#e88070'); }
  },
  gnome(d, p, S) {
    if (d === 'battle') p.ell(19, 16, 4.6, 5.4, S).ell(18.6, 16.4, 2.2, 3, [S[0], S[1]]).ell(33, 18.4, 3, 2.5, S);
    else if (d === 'left') p.ell(12, 11, 2.6, 3, S).box(11, 10, 2, 2, S[1]).box(2, 11, 2, 2, S[3]);
    else { p.ell(3, 10.5, 2.4, 3, S).ell(16, 10.5, 2.4, 3, S); if (d === 'down') p.box(9, 11, 2, 2, S[3]).box(9, 13, 2, 1, S[1]); }
  },
  dwarf(d, p, S) {
    if (d === 'battle') p.ell(32.5, 18.4, 2.6, 2.3, S).box(27, 12, 4, 1, S[0]).box(32, 12, 2, 1, S[0]);
    if (d === 'left') p.box(2, 11, 2, 2, S[3]).box(4, 9, 3, 1, S[0]);
    if (d === 'down') p.box(9, 11, 2, 2, S[3]).box(6, 9, 3, 1, S[0]).box(11, 9, 3, 1, S[0]);
  },
  'half-orc'(d, p, S) {
    if (d === 'battle') p.poly([[23, 15], [14, 12], [18, 19], [23, 20]], S, 0.6).box(26, 12, 5, 1, S[0]).box(32, 12, 2, 1, S[0]).poly([[28, 23], [29, 17], [31, 23]], R.bone, 0.9).poly([[33, 22], [34, 18], [35, 22]], R.bone, 0.9);
    else if (d === 'left') p.poly([[10, 10], [15, 8], [13, 13]], S, 0.5).box(4, 9, 4, 1, S[0]).box(5, 12, 1, 2, '#fffff0');
    else { p.poly([[5, 9], [0, 8], [4, 13]], S, 0.7).poly([[14, 9], [19, 8], [15, 13]], S, 0.4); if (d === 'down') p.box(6, 9, 3, 1, S[0]).box(11, 9, 3, 1, S[0]).box(8, 12, 1, 2, '#fffff0').box(11, 12, 1, 2, '#fffff0'); }
  },
  tiefling(d, p, S) {
    if (d === 'battle') p.cap(28, 8, 24, 2, 2.6, 2, HORN).cap(24, 2, 17, 0, 2, 0.8, HORN).cap(31, 9, 33, 2, 2, 0.8, HORN).poly([[23, 15], [15, 11], [18, 18], [23, 20]], S, 0.7);
    else if (d === 'left') p.cap(7, 4, 11, 0.5, 1.7, 1.2, HORN).cap(11, 0.5, 15, 0.5, 1.2, 0.6, HORN).poly([[10, 10], [15, 7], [13, 12]], S, 0.7);
    else p.cap(6, 4, 2.5, 1.5, 1.7, 1.1, HORN).cap(2.5, 1.5, 2, -1.5, 1.1, 0.6, HORN).cap(13, 4, 16.5, 1.5, 1.7, 1.1, HORN).cap(16.5, 1.5, 17, -1.5, 1.1, 0.6, HORN);
  },
};
const DROP = { dwarf: [3, 6], halfling: [3, 6], gnome: [3, 6] }; // how much lower the head sits, on the map and in a fight

// ---- Hats. covers means no hair shows. C is cloth.
const hood = (d, p, C) => {
  const q = on(p, 0, 0, { down: (x, y) => y < 8 || x < 6 || x > 13, up: () => true, left: (x, y) => y < 8 || x > 9, battle: (x, y) => y < 11 || x < 22 || y > 22.5 }[d]);
  if (d === 'battle') q.ell(23.5, 14.5, 10, 10, C).cap(20, 8, 13, 9, 4, 1.4, C).cap(20, 24, 28, 24.5, 3, 2.4, C);
  else { q.ell(9.5, 9, 7, 7, C); if (d === 'left') q.cap(13, 5, 17, 6, 2.4, 0.8, C); if (d === 'up') q.poly([[6, 8], [13, 8], [9.5, 18]], C, 0.45); }
};
const band = (d, p, c, end) => { d === 'battle' ? p.poly([[16, 9], [33, 9], [34, 12], [15, 12]], c, 0.7) : p.box(d === 'left' ? 4 : 4, 6, 12, 2, c[2]).box(4, 7, 12, 1, c[1]); if (end) end(); };
const HATS = {
  helm: { draw(d, p, C) {
    if (d === 'battle') p.ell(24, 12, 9.4, 7.4, PLATE).box(16, 14, 18, 2, GOLD).box(17, 16, 4, 6, R.steel[1]).cap(22, 4, 11, 10, 3.6, 1.8, C);
    else { on(p, 0, 0, (x, y) => d === 'up' ? y < 13 : y < 8 || (d === 'left' ? x > 10 && y < 13 : (x < 5 || x > 14) && y < 13)).ell(9.5, 8.5, 6.6, 6.4, PLATE); if (d !== 'up') p.box(4, 8, d === 'left' ? 9 : 12, 1, GOLD); d === 'left' ? p.cap(9, 2, 16, 5, 2.1, 1.3, C) : d === 'up' ? p.cap(9.5, 2, 9.5, 11, 2, 1.2, C) : p.cap(9.5, 3, 9.5, 0.5, 2, 1.6, C); }
  } },
  kettle: { draw(d, p) { // a wide iron brim
    if (d === 'battle') p.ell(24.5, 8, 8, 6.5, PLATE).ell(25, 11.5, 12.5, 2.8, PLATE).box(17, 9, 16, 1, R.steel[0]).box(23, 2, 2, 7, R.steel[4]);
    else p.ell(9.5, 5, 5.4, 4.4, PLATE).ell(9.5, 7.2, 8.4, 1.9, PLATE).box(5, 5, 9, 1, R.steel[0]);
  } },
  horned: { draw(d, p) {
    if (d === 'battle') p.cap(18, 9, 10, 6, 2.6, 1.8, R.bone).cap(10, 6, 9, -1, 1.8, 0.7, R.bone).cap(32, 9, 37, 5, 2.4, 1.6, R.bone).cap(37, 5, 37, 0, 1.6, 0.7, R.bone).ell(24.5, 11, 9, 7, PLATE).box(16, 13, 18, 2, R.brown[1]).box(29, 13, 2, 7, R.steel[2]);
    else { d === 'left' ? p.cap(9, 5, 11, 1, 1.8, 0.8, R.bone) : p.cap(4, 6, 0, 4, 1.8, 1.2, R.bone).cap(0, 4, 0, 0, 1.2, 0.6, R.bone).cap(15, 6, 19, 4, 1.8, 1.2, R.bone).cap(19, 4, 19, 0, 1.2, 0.6, R.bone); on(p, 0, 0, (x, y) => y < (d === 'up' ? 12 : 8)).ell(9.5, 8.5, 6.5, 6.3, PLATE); if (d === 'left') p.cap(9, 5, 11, 0, 1.8, 0.7, R.bone); p.box(4, 7, 12, 1, R.brown[1]); if (d === 'down') p.box(9, 8, 2, 3, R.steel[2]); }
  } },
  pointy: { draw(d, p, C) {
    if (d === 'battle') p.ell(25, 11, 13, 3.2, C).poly([[17, 11], [18, -4], [33, 11]], C, (a) => 0.95 - (a - 17) / 22).box(18, 8, 14, 2, GOLD).box(23, 2, 1, 3, PALE).box(22, 3, 3, 1, PALE);
    else p.ell(9.5, 7, 8, 2, C).poly([[5, 7], [d === 'left' ? 13 : 10, -2], [15, 7]], C, (x) => 1 - (x - 4) / 12).box(6, 6, 8, 1, GOLD);
  } },
  floppy: { draw(d, p, C) { // the point's gone over
    if (d === 'battle') p.cap(24, 7, 15, 0, 7, 3, C).cap(15, 0, 7, 6, 3, 1, C).ell(7, 8, 1.8, 1.8, R.gold).ell(25, 11, 14, 3.4, C).box(17, 8, 16, 2, STRAP);
    else { d === 'left' ? p.cap(10, 5, 14, 1, 4, 2, C).cap(14, 1, 19, 4, 2, 0.8, C) : p.cap(9.5, 5, 12, 1, 4, 2.2, C).cap(12, 1, 17, 3, 2.2, 0.8, C); p.ell(9.5, 7, 8.6, 2, C).box(6, 6, 8, 1, STRAP); }
  } },
  circlet: { draw(d, p) { d === 'battle' ? p.box(17, 10, 17, 2, GOLD).box(17, 10, 17, 1, PALE).ell(31, 10, 2, 2, R.wisp) : (p.box(4, 6, 12, 1, GOLD), d === 'down' ? p.box(9, 5, 2, 2, R.wisp[2]) : d === 'left' && p.box(4, 5, 2, 2, R.wisp[2])); } },
  hood: { covers: true, draw: hood },
  feathered: { draw(d, p, C) {
    if (d === 'battle') p.poly([[13, 11], [18, 2], [28, 3], [38, 11]], C, (a) => 0.95 - (a - 14) / 28).poly([[13, 11], [38, 11], [35, 13], [15, 13]], C, 0.3).cap(19, 8, 8, -1, 1.6, 1, ['#8c2c2c', '#dc5748', '#f79070', '#ffc8a0']);
    else { d === 'left' ? p.poly([[1, 8], [7, 2], [13, 3], [16, 7]], C, (x) => 0.9 - x / 26) : p.poly([[2, 8], [6, 2], [13, 2], [17, 8]], C, (x) => 0.95 - x / 26); p.box(3, 7, 13, 1, C[0]); d === 'left' ? p.cap(12, 5, 18, 1, 1.1, 0.7, ['#a8323a', '#dc5748', '#f79070']) : p.cap(14, 5, 17, 0, 1.1, 0.7, ['#a8323a', '#dc5748', '#f79070']); }
  } },
  band: { draw(d, p, C) { band(d, p, C, () => { if (d === 'battle') p.cap(16, 11, 8, 15, 1.6, 1, C).cap(16, 11, 10, 19, 1.4, 0.9, C); if (d === 'left') p.cap(15, 7, 18, 10, 1, 0.7, C); if (d === 'up') p.cap(11, 7, 13, 12, 1, 0.8, C); }); } },
  scarf: { draw(d, p, C) { // over the head and over the nose
    const q = on(p, 0, 0, (x, y) => (d === 'battle' ? y < 11.5 : y < (d === 'up' ? 9 : 7.5)));
    if (d === 'battle') { q.ell(24.5, 14, 9.3, 9.3, C); p.cap(17, 11, 9, 14, 2, 1, C).cap(17, 12, 11, 19, 1.8, 1, C); on(p, 0, 0, (x, y) => y > 18).ell(28, 18, 6, 5.6, C); }
    else { q.ell(9.5, 8.7, 6.4, 6.4, C); if (d === 'left') p.cap(15, 7, 18, 10, 1.2, 0.7, C).box(3, 12, 7, 3, C[1]); if (d === 'up') p.cap(9, 9, 7, 13, 1.2, 0.8, C).cap(10, 9, 12, 13, 1.2, 0.8, C); if (d === 'down') p.box(5, 13, 9, 2, C[1]).box(6, 13, 7, 1, C[2]); }
  } },
  mitre: { draw(d, p, C) {
    if (d === 'battle') p.poly([[17, 11], [16, 3], [23, -5], [32, 3], [33, 11]], R.cream, (a) => 1 - (a - 15) / 26).box(17, 9, 16, 2, C[2]).poly([[25, -2], [29, 3], [25, 8], [21, 3]], R.gold, 0.7).box(24, 2, 2, 2, PALE);
    else { p.poly([[5, 7], [4, 2], [9.5, -3], [15, 2], [14, 7]], R.cream, (x) => 1 - (x - 4) / 18).box(5, 6, 9, 1, C[2]); if (d !== 'left') p.box(9, 0, 2, 4, GOLD).box(8, 1, 4, 2, GOLD).box(9, 1, 1, 1, PALE); }
  } },
  veil: { covers: true, draw(d, p, C) {
    const q = on(p, 0, 0, { down: (x, y) => y < 7.5 || x < 5.5 || x > 13.5, up: () => true, left: (x, y) => y < 7.5 || x > 9.5, battle: (x, y) => y < 11 || x < 22 }[d]);
    if (d === 'battle') q.ell(24, 14, 9.6, 9.6, R.cream).cap(18, 15, 14, 31, 5, 3.4, R.cream).box(17, 9, 17, 2, C[2]); else { q.ell(9.5, 9, 6.8, 6.8, R.cream); d === 'left' ? q.cap(13, 9, 14, 18, 3, 2, R.cream) : d === 'up' ? q.poly([[4, 9], [15, 9], [16, 20], [3, 20]], R.cream, (x) => 0.95 - Math.abs(x - 7) / 12) : q.cap(3.6, 9, 3, 17, 1.6, 1.5, R.cream).cap(15.4, 9, 16, 17, 1.6, 1.5, R.cream); p.box(4, 6, 12, 1, C[2]); }
  } },
  beret: { draw(d, p, C) {
    if (d === 'battle') p.ell(22, 7, 12, 5, C).box(17, 10, 17, 2, PALE).cap(18, 6, 7, -2, 2.2, 1, ['#8c7a68', '#e8dcbc', '#fffaf0']);
    else { p.ell(d === 'left' ? 10.5 : 11, 4.6, 7.4, 3, C).box(5, 7, 10, 1, PALE); d === 'left' ? p.cap(14, 4, 19, 0, 1.4, 0.7, R.cream) : p.cap(15, 4, 18, -1, 1.3, 0.7, R.cream); }
  } },
  brim: { draw(d, p, C) { // wide, with a turned-up side
    if (d === 'battle') p.ell(24, 6, 7.5, 6, C).ell(25, 11, 14.5, 3, C).cap(12, 9, 10, 4, 2.4, 1.4, C).box(17, 8, 15, 2, GOLD).cap(17, 7, 4, 3, 2.4, 1, ['#8c7a68', '#e8dcbc', '#fffaf0']);
    else { p.ell(9.5, 4, 4.8, 3.6, C).ell(9.5, 6.8, 9, 1.9, C).box(5, 5, 9, 1, GOLD); d === 'left' ? p.cap(13, 4, 19, 3, 1.4, 0.7, R.cream) : p.cap(14, 4, 19, 2, 1.4, 0.7, R.cream); }
  } },
  straw: { draw(d, p) { const T = ['#8c6428', '#c49a44', '#e8cc78', '#fff0b0']; d === 'battle' ? p.ell(24.5, 7, 7.5, 5.5, T).ell(25, 11, 14, 3, T).box(17, 8, 15, 2, '#a8323a') : p.ell(9.5, 4.6, 4.8, 3.4, T).ell(9.5, 7, 8.8, 1.9, T).box(5, 5, 9, 1, '#a8323a'); } },
};
// Which hats a class wears. Null is bare-headed, so there's hair to see.
const WEARS = {
  adventurer: [null, null, 'straw', 'band'], fighter: ['helm', 'kettle', 'horned', 'band', null], wizard: ['pointy', 'floppy', 'pointy', 'circlet', 'hood'],
  ranger: ['hood', 'feathered', 'band', null], cleric: ['mitre', 'veil', 'circlet', null], rogue: ['hood', 'scarf', 'hood', null], bard: ['beret', 'brim', 'feathered', null],
};

// parts is every layer as { name: frames }, and what the page needs to know to
// put them together.
function parts() {
  const out = {}, each = (name, fn, frames = 1, poses = FACING) => {
    for (const d of poses) {
      const [w, h, dx, dy] = POSES[d], made = Array.from({ length: frames }, (_, f) => { const p = new Px(w, h); fn(d, on(p, dx, dy), f); return p; });
      if (made.some((p) => p.d.some(Boolean))) out[`${name}/${d}`] = made.map((p) => p.bake());
    }
  };
  const { skin: S, hair: H, cloth: C } = DYE;
  for (const cls in WEARS) {
    each(`body/${cls}`, (d, p, f) => small(cls, d, f, p, S, C), 3, ['down', 'up', 'left']);
    each(`body/${cls}`, (d, p, f) => big(cls, f, p, S, C), 2, ['battle']);
    GEAR[cls].forEach((_, n) => each(`gear/${cls}/${n}`, (d, p, f) => gear(cls, n, f, p, S, C), 2, ['battle']));
  }
  each('head', (d, p) => head(d, p, S));
  for (const k in HAIR) each(`hair/${k}`, (d, p) => HAIR[k](d, p, H));
  for (const k in BEARD) each(`beard/${k}`, (d, p) => BEARD[k](d, p, H));
  for (const k in KIN) each(`kin/${k}`, (d, p) => KIN[k](d, p, S));
  for (const k in HATS) each(`hat/${k}`, (d, p) => HATS[k].draw(d, p, C));
  const looks = { dye: DYE, skins: SKINS, hairs: HAIRS, eyes: EYES, cloths: CLOTHS, hats: WEARS, covers: Object.keys(HATS).filter((k) => HATS[k].covers), gear: Object.fromEntries(Object.entries(GEAR).map(([k, v]) => [k, v.length])), styles: Object.keys(HAIR), tall: TALL, beards: Object.keys(BEARD), drop: DROP };
  return { out, looks };
}

// The people behind counters are always the same, so they're drawn whole.
const STAFF = {
  keeper: { skin: R.skin, cloth: RUST, hair: HAIRS[3], style: 'crop', beard: 'full' },
  shopkeep: { skin: HUMAN[3], cloth: GREEN, hair: HAIRS[0], style: 'bun', beard: null },
  priest: { skin: HUMAN[1], cloth: BLUE, hair: HAIRS[5], style: 'bob', beard: null },
};
// And one who isn't behind a counter.
function cutthroat() {
  const [w, h, dx, dy] = POSES.battle, was = zoom;
  zoom = 1;
  const p = new Px(w, h), q = on(p, dx, dy);
  zoom = was;
  big('rogue', 0, q, R.skin, WINE);
  head('battle', q, R.skin);
  HATS.hood.draw('battle', q, SLATE);
  BEARD.tash('battle', q, HAIRS[0]);
  gear('rogue', 0, 0, q, R.skin, WINE);
  return p.edge().bake();
}
const staff = (k) => [0, 1, 2].map((f) => {
  const { skin, cloth, hair, style, beard } = STAFF[k], [w, h, dx, dy] = POSES.down, p = new Px(w, h), q = on(p, dx, dy);
  small(k, 'down', f, q, skin, cloth);
  head('down', q, skin);
  HAIR[style]('down', q, hair);
  if (beard) BEARD[beard]('down', q, hair);
  p.d = p.d.map((c) => (c === DYE.eye[0] ? EYES[0] : c));
  return p.edge().bake();
});
