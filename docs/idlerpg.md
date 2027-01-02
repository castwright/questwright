# IdleRPG

The classic IRC idle game, reborn — and grown into a small D&D-flavored RPG that
plays itself while you do nothing. You "play" by being present. Every tick you're
there, you advance toward the next level. It's the same dumb, compelling loop
[idlerpg.net](http://idlerpg.net) ran for years — now cross-platform, persistent,
and layered with monsters, bosses, loot, towns, quests, companions, duels, titles,
and a page to watch it all from.

What counts as present, and what it costs to talk, is up to the world's **ruleset**:

- **`stream`** is for a streamer's chat. Talk as much as you like, leave when you
  like. While the stream is live, chatting keeps your hero online, and so does having the
  [play page](#the-play-page) open. Off air, heroes rest.
- **`classic`** is IRC IdleRPG. Sit in the channel and **stay quiet**. Talking sets
  you back; leaving sets you back more.

The rest of this page covers both, unless it says otherwise.

The whole thing is **opt-in and zero-effort**: type `!rpg` once and then forget
about it. Everything below happens on its own. Once is enough for every stream the
server plays with, too: say something in another one's chat and
[you've got a hero there](#one-character-everywhere) — unless it's a `classic` world,
where talking costs you, so you have to ask.

## Contents

- [Quick start](#quick-start)
- [How leveling works](#how-leveling-works)
- [Your character](#your-character) — abilities, race, class, alignment, HP
- [Combat & the wilds](#combat--the-wilds) — monsters, biomes, bosses, companions, battles, duels, events
- [Loot, gear & power](#loot-gear--power) — rarity, magic names, enchanting
- [Gold, towns & potions](#gold-towns--potions)
- [Progression](#progression) — titles & feats
- [The world map & quests](#the-world-map--quests)
- [Rebirth (prestige)](#rebirth-prestige)
- [Leaderboards](#leaderboards)
- [The play page](#the-play-page)
- [One character everywhere](#one-character-everywhere)
- [Admin / Dungeon-Master controls](#admin--dungeon-master-controls)
- [Running questwright](#running-questwright)

The full command list is under **How to play** on the play page
(`/w/<id>/#help`), or type **`!rpg help`** in channel. With `http.public_url` set,
that links the page.

---

## Quick start

1. **`!rpg`** — enroll. You're level 0. Running it again shows your character.
2. **Be present.** Your level's timer ticks down while you are. In a `classic`
   world, be quiet too.
3. *(optional)* pick a **`!rpg race`** — you only get to once — and a
   **`!rpg class`**, and set your **`!rpg align`**ment. These shape your combat and
   HP.
4. Watch the drama unfold — monster fights, loot, level-ups — in channel and on
   the [play page](#the-play-page).

That's it. Everything else is discovery.

Run it with `cmd/questwright` — see [Running questwright](#running-questwright).

## How leveling works

- **Leveling.** Each level has a time-to-go; idle it down to zero and you level
  up. Levels get longer the higher you climb (~1.16× each), capped so no single
  level ever takes more than 30 days. Kills, events, quests and bosses take a share
  off the time you have left, so nobody really waits that long. On a `stream` world
  that share counts 90 minutes at most, which keeps the high levels a climb. Tips
  and cheers aren't held to it.
- **Fellowship.** Idling isn't lonely: when several heroes are online together,
  everyone levels a little faster (+5% per companion, up to +30%). In a
  `stream` world every hero gets their own fights and events too, so a crowd never
  thins them out. In `classic` there's one roll for the whole world, and it lands on
  one of you. `classic` also rounds each tick down to a whole second, so on a 10-second
  tick +5% adds nothing there; `stream` pays every bit of it.
  `!rpg who` shows the current bonus. It counts everyone online in
  the world, on every network. (In `classic`, `!rpg who` works its figure out from your
  network alone, so a world on several can be paying more than it says.)
- **Restart-proof.** Your whole character lives in the store, so nothing's lost when
  the server restarts. In IRC, idlers already sitting in the channel are picked back
  up from the NAMES list — you don't have to rejoin or speak.

In a `classic` world, two more things move the clock:

- **Talking is punished — visibly.** Any message that isn't an `!rpg` command adds
  time to your level clock, *scaled to your level*: a few seconds for a newbie, but
  hours for a high-level legend (it's a slice of your current level's duration). The
  bot **privately notifies you** of each penalty (`🤐 quiet — +Xs to your next
  level`) via an IRC NOTICE — a personal nudge, not channel spam, just like the
  original IdleRPG.
  Don't chat where you're trying to win.
- **Leaving** is worse: parting, quitting, getting kicked, or changing nick all
  add a penalty (a kick stings most). The bot follows your nick change but charges
  you for it.

## Your character

`!rpg sheet` shows your full D&D character block. `!rpg status` shows the
one-line summary (and your title).

- **Abilities.** Six scores — STR, DEX, CON, INT, WIS, CHA — rolled at creation
  (4d6-drop-lowest) with the usual modifiers. They feed combat, HP, and class.
- **Race** (`!rpg race <human|elf|dwarf|halfling|half-orc|gnome|tiefling>`).
  Pick it whenever you like, but only once: it bakes small, permanent ability
  bonuses into your rolled scores (half-orc +2 STR, elf +2 DEX, …).
- **Class** (`!rpg class <fighter|ranger|rogue|cleric|bard|wizard>`). Change it any
  time. Each keys off a primary ability (fighter STR, wizard INT, rogue/ranger DEX,
  cleric WIS, bard CHA) whose modifier sharpens your attacks and whose hit die
  feeds your HP — and each grants a **signature combat ability** in monster
  fights: fighter's Extra Attack, wizard's Arcane Bolt, rogue's Sneak Attack,
  ranger's Hunter's Mark, cleric's Healing Word, bard's Cutting Words.
- **Alignment** — the full D&D 9-point grid. An ethical axis (`!rpg align lawful|
  neutral|chaotic`) crossed with a moral axis (`good|neutral|evil`), or set both
  at once (`!rpg align chaotic evil`). Good fights at +11% power and evil crits
  twice as often (PvP); lawful adds +AC and chaotic +attack in monster fights.
- **HP.** Derived from CON, level, and your class hit die. Losing a fight deals
  damage; at 0 HP you're **downed** — no progress until you heal back (a little
  each tick, or instantly with a [healing draught](#gold-towns--potions), at an inn
  or at a temple). In a `stream` world a downed hero with a draught in their pack
  drinks it on their own. `!rpg sheet` shows `HP cur/max`.

## Combat & the wilds

- **Monster encounters.** At random a wandering idler runs into a level-scaled
  monster (giant rat → young dragon) and a quick d20 fight resolves — attack rolls
  vs AC, damage both ways. **Works solo** (unlike the PvP battle below). Win → time
  toward your next level, **gold**, a kill, maybe loot; lose → bloodied, or downed.
  In a `stream` world most foes are near your level, and past 18 they grow with
  you — so do bosses and dungeon lords. The odd giant rat still turns up. Nothing
  new comes for a hero below half health, or for one who's inside a dungeon.
- **Terrain matters.** The land around each town is a biome — the coast (Lurk
  Harbor), the peaks (Mount AFK), the forest (Quietford), the swamp (The Lag
  Marsh), the plains. Common foes roam anywhere, but each biome has its own
  specialists: sahuagin and giant crabs by the sea, griffons and stone giants in
  the mountains, dire wolves and hags in the woods, bog zombies and will-o'-wisps
  in the marsh, bandits and manticores on the plains. **Where you wander shapes
  what you fight.**
- **Bosses.** Rarely — about once an hour for each hero on a stream world — a
  named legend rises instead: the Unmoved Mountain,
  the Kraken, Old Vathrek, Skarnveth, Malgrath. They're level-gated and brutally tough (you'll
  often lose), and some are territorial (the Kraken only at the coast, Skarnveth
  only in the peaks). But a kill is a windfall: a fortune in gold, several kills toward
  your titles, a big jump toward the next level, **two rolls for loot** as if you
  were 30 levels higher, and sometimes a companion. As with any find, you only keep
  what beats your own gear.
- **Companions.** Slay a boss and a beast may take to you — a wolf, dire boar,
  hawk, imp, or owlbear. Your companion fights at your side in every monster
  encounter, adding a small passive bonus to your attack and damage. `!rpg pet`
  shows yours, and so does your hero sheet.
- **PvP battles.** Leveling up pits you against a random online player, weighted by
  power, with a chance of a critical hit. Win and your clock speeds up; lose and it
  slows (and takes HP). This is automatic — it just happens on level-up.
- **Trading.** Share the wealth: `!rpg give <name> <amount>` hands gold to another
  player, and `!rpg give <name> item <#>` passes a stashed item into their stash.
  `<name>` is the name you see in chat, `@` or not, with `_` for any spaces.
  Someone online by that name wins; if two heroes who are away share it, the bot
  lists an ID for each and you give to one of those.
  A straight transfer — help a friend or hand down gear.
- **Duels.** `!rpg duel <name>` challenges a player who's online on your network to
  a friendly three-round spar — effective power (gear + alignment + class) plus luck. It's
  bragging rights only: no clock changes, no HP, no rewards, just a career win
  tally. Can't be farmed, only enjoyed.
- **Events.** At random the gods intervene — a **godsend** (time forward), a
  **calamity** (time back, or an item loses its luster), or the **Hand of God**
  (a big swing either way).
- **Weather.** Each biome has its own sky, rotating every so often: **fog** makes
  blows harder to land there (-attack), a **storm** steadies your foes (+their
  attack), and **rain** or **snow** slow the road through it. `!rpg weather` shows
  the sky everywhere; the play page lists it under the map.
- **Guilds.** `!rpg guild create <name>` founds a band of heroes for 500g; others
  `!rpg guild join <name>`. A guild's level is the sum of its members' levels, its
  vault is a shared purse (`!rpg guild deposit <gold>`), and whenever guildmates
  idle side by side each of them levels a little faster — +3% per guildmate present,
  up to +15%, stacking with the fellowship bonus. `!rpg guilds` ranks them; the Hall
  of Fame carries a guild table. A guild disbands when its last member leaves — on
  `stream` worlds they take whatever is left in the vault; on `classic` it's lost.
- **Item affixes.** Gear isn't just a power number. A drop can roll magical
  properties — **vampiric** (heals you as you land blows), **thorned** (turns damage
  back on your attacker), **keen** (crits far more often), **vital** (bonus maximum
  HP), **warded** (blunts incoming blows), **swift** (sharper aim). Rarer items roll
  more of them, and each is stronger on a rarer item, so where an affix sits matters
  as much as having it. Enchanting can awaken a new property as the item ascends (up
  to four per item). Affixes travel with an item into your stash and show on
  `!rpg items`, your character page, and **How to play**.
- **Guild raids.** A guild can spend its vault (`!rpg guild raid`, 1000g) to summon
  a champion **only that guild may fight**. Every guildmate present chips damage each
  tick; slay it and the spoils split among everyone who struck it, the biggest
  contributor takes a champion's cut, and the guild keeps a share of the hoard. Let
  the clock run out and it departs — the vault bought only a story. On `stream`
  worlds its HP is sized to the members online when it's called, for a fight of about
  6 of its 15 minutes. So is the gold, and a guild rests two hours between raids.
- **Vault perks.** Pooled gold buys lasting upgrades for every member
  (`!rpg guild perk <name>`): **swiftness** (guildmates idle faster), **fortune**
  (richer monster gold), **might** (guildmates strike harder). Each levels
  independently and costs more as it climbs. Perks and raids show on `!rpg guild`
  and the Hall of Fame guild table.
- **Dungeons.** While roaming you may stumble on a way down — the Sunken Crypt,
  the Gloomforge, the Barrow of Kings. You won't find one on the way to a town or, on
  `stream` worlds, while you're standing in one. A delve is personal and runs over several
  ticks: each one clears a room (a lurking foe, a sprung trap, or a chest), and
  the final chamber holds the **dungeon's lord**, worth a heavy purse, a loot roll
  as if you were 12 levels higher, and the **Delver** feat. Get downed inside and you're dragged
  out, the delve lost. On `stream` worlds running from the lord ends it too, and the
  hoard stays put; `classic` pays anyone still standing.
  You stop wandering while underground. `!rpg dungeon` shows your progress, and it
  appears on your hero sheet.
- **World events.** Now and then the whole realm shifts for a while: a **Blood
  Moon** (monsters prowl far more often), the **Harvest Festival** (monsters and
  dungeons pay half again as much gold), or a **Storm of Fate** (the gods meddle far more often).
  Announced when it falls and when it passes; `!rpg info` and the play page show
  the active one and its time left, and the light on the map turns with it.
- **Midwinter.** From 18 December to 5 January (UTC), worlds on the `stream` ruleset
  get a holiday. Snow lies over most of the map and falls on about two days in
  three — it doesn't slow the road, unlike the rest of the year's. About half the
  world bosses are **Old Frostbite, the Snowman Who Stayed**: bring him down and
  everyone who struck him gets a present, rolled as if they were 12 levels higher
  (or gold, if they already own better), and the **Midwinter Champion** feat. It goes
  by the calendar, so there's nothing to turn on or off. `classic` doesn't have it.
- **The wandering merchant.** Sometimes a passing trader finds you and gifts a
  purse of gold, a healing draught, or a shortcut toward your next level — a little
  kindness amid the monsters.
- **Blessing.** The flip side of poison, and a temple service: `!rpg bless`
  spends gold for a blessing that lasts a handful of ticks, adding +attack and
  +damage to your monster fights. Stack it before you go hunting a boss. `!rpg
  sheet` flags it (🕊️).
- **World bosses.** Rarely the whole realm is called to arms: a colossus —
  Aurendrax, the Kraken Sovereign, Ossivar — rises with a vast shared HP pool and
  a time limit. **Every** online idler automatically strikes it each tick, and the
  play page shows a live HP bar. Bring it down before it departs and *all*
  participants share the spoils (gold, a great leap toward the next level, a kill).
  The **top damage-dealer** also claims a champion's purse — so it pays to hit hard.
  In a `stream` world its HP comes from how hard the heroes online really hit, so it's
  about a four-minute fight for one hero or thirty, and a raid on the stream brings
  one too. When several streamers
  share a world the boss is still everyone's: it takes one of the raided streamer's
  own viewers to raise it, then the whole world fights and shares the spoils.
- **Poison.** Some foes are venomous — will-o'-wisps, green hags, bog zombies,
  sahuagin, wyverns, manticores. When one draws blood it leaves you **poisoned**,
  a damage-over-time that saps a little HP each tick until it wears off — or until
  you heal at once (a quaffed draught, an inn rest, or a temple revive all purge
  it). It makes the swamp and forest genuinely dangerous. `!rpg sheet` flags it
  (`HP 40/40☠️`), as does your hero sheet on the play page.

## Loot, gear & power

- **Items & rarity.** On level-up (and from monster kills) you may find gear for
  one of ten slots (weapon, shield, ring, …). Each drop rolls a **rarity** (common
  → uncommon → rare → epic → legendary) that multiplies its power. Better gear (by
  effective power) replaces worse. On `stream` worlds the odds improve up to level
  80, from 1 legendary in 200 finds to 1 in 10, and epics always turn up more
  often. Your total is your **power**. `!rpg items` shows your kit.
- **Magic names.** The rarest finds come **named** — epics get a slot-appropriate
  title (*Vicious Blade*, *Gilded Striders*) and legendaries a full epithet
  (*Whispering Greaves of Frost*). Names are drawn from per-slot pools, so two
  slots never collide and the same name rarely repeats.
- **Salvage.** When a better item replaces the one in a slot, the old gear is
  **salvaged into scrap gold** (scaled to its power) instead of being discarded —
  so an upgrade pays twice. Only finds do this: buying over an item at a market
  gives you nothing for the old one.
- **Stash.** `!rpg stash <slot>` banks an equipped item and frees the slot; `!rpg
  stash` lists what you've banked; `!rpg equip <#>` puts a stashed item back on
  (swapping the current one into the stash), and `!rpg toss
  <#>` throws one away for good. Hold a spare legendary, or swap gear
  for different fights. (Auto-upgrades still salvage the old item for gold — the
  stash is for *deliberate* banking.)
- **Enchanting.** `!rpg enchant <slot>` at a market spends gold to push an equipped
  item up **one rarity tier**. Drops are random; enchanting is deterministic agency
  over your gear — the high-end gold sink, with a steep escalating price so a
  fortune in boss gold has somewhere to go. Reaching epic/legendary renames the
  item.

## Gold, towns & potions

Monster and boss kills mint **gold**. The world map's landmarks are functional
stops where you spend it. `!rpg travel <town>` heads you toward one — you walk
there over the next ticks (arrival is announced, [in chat or on the play page](#running-questwright)) — and `!rpg town` tells you where
you are. While standing at a town you can use its service:

- **Inn** (`!rpg rest`) — heal to full.
- **Market** (`!rpg shop`, then `!rpg buy <slot>`) — buy a level-appropriate item.
  It's always plain: it replaces what you wore, name and affixes included.
  Also home to **`!rpg enchant <slot>`** and **`!rpg buy potion`**.
  And **`!rpg buy mount`**: a mount doubles how fast you travel to a town.
  `!rpg mount` shows yours, and the play page has you riding it.
- **Temple** (`!rpg revive`, `!rpg bless`) — if you're downed, get back up at full
  HP, or buy a temporary combat blessing.

**Healing draughts** are portable: buy them at a market (`!rpg buy potion`), carry
a stack, and `!rpg quaff` one **anywhere** to restore full HP — the only quick way
back up when you're downed far from a town. In a `stream` world you don't have to
ask: get knocked out with one in your pack and your hero drinks it and gets up. A
lost delve stays lost. Your stock shows on `!rpg sheet`.

## Progression

Three long-term tracks build alongside your level:

- **Titles.** As you rack up kills and levels you earn an honorific that rides next
  to your name. Kills earn renown: the Brave (25) → Slayer (100) → Bloodied (250) →
  Dragonslayer (500) → Annihilator (1000) → Worldbreaker (2500) → Godslayer (5000).
  Levels earn legend: the Seasoned (15) → Veteran (30) → Ascended (50) → Mythic (75)
  → Eternal (100) → Immortal (150).
  Your most prestigious earned title shows in your status, on the leaderboard, and
  on your hero sheet. It's derived from your sheet — nothing to opt into.
- **Feats.** Fourteen one-time achievements: First Blood (first kill), Centurion
  (100 kills), Warlord (1000), Exterminator (5000), Giant-Slayer (a boss falls),
  Treasure Hunter (a legendary), Deep Pockets (1000 gold), Dragon-Hoard (10,000),
  Delver (a dungeon cleared), Guildmaster (a guild founded), Naturalist (every
  species slain), Wanderer and Known Everywhere (played in 3 streams, and in 10 — in a
  world streamers share) and Midwinter Champion (the snowman melted — in season only). Each is announced the moment you earn it; `!rpg feats` lists yours
  and they show on your hero sheet.
- **Bestiary.** `!rpg bestiary` counts the species you've slain and what you hunt
  most.

## Rebirth (prestige)

Reached level 50? `!rpg rebirth` lets you **ascend**: your level and leaderboard
rank reset to 0, but you **keep** your gold, gear, kills, feats, and titles — and
every level after that takes **5% less time** per rebirth (up to 50% less), plus prestige
stars (★) that ride by your name in channel and on your hero sheet. It's a
new-game-plus for the truly dedicated: give up your rank for a faster, stronger
climb the next time around. On `stream` worlds your wounds and any poison clear too.

## The world map & quests

The realm is a 500×500 map. Every online player wanders a step each tick (it's
cosmetic — movement doesn't affect leveling, but it *does* decide your
[biome](#combat--the-wilds)). In a `stream` world they pick a direction and keep
to it for a while; in `classic` it's a random step every time. The [play page](#the-play-page)'s map draws
everyone as a dot, with the towns and their terrain marked.

Every so often the gods draft a party of online idlers onto a **quest**
(`!rpg quest` shows the active one). Three kinds, chosen at random:

- **Timed quest** — make it to the end of the timer, and the whole party's clock
  jumps forward.
- **Hunt quest** — the party must *collectively slay a target number of monsters*
  before the timer runs out. Every monster any member fells counts toward the
  shared total; `!rpg quest` and the play page show live progress. Reach it in
  time to win; run out the clock and the hunt just ends, no harm done.
- **Map quest** — the party *journeys* to two waypoints in sequence, moving a step
  each tick. Reaching the end wins; the play page's map draws the route from
  wherever the party is now.

In a `classic` world it's a shared, fragile pact: if *any* quester talks, parts,
quits, is kicked, or changes nick, the quest collapses and the **entire party** is
shoved backward. In a `stream` world, chatting and leaving are free. Quests survive a
restart, and the cadence is tunable per world (see
[Running questwright](#running-questwright)).

### Hunting parties

In a `stream` world you don't have to wait for the gods. Two to four of you can go
hunting together, from the play page or with `!rpg party`:

- **Get together.** Open a party, join one, or ask along someone who's online. In a world
  streamers share, they can be from different streams.
- **Set off.** Whoever leads says when. You get half an hour to fell so many monsters
  between you, and every kill by any of you counts. The target goes by your levels.
- **Win**, and everyone who was there for at least half of it gets some gold and the same
  push toward their next level as a quest gives. Run out of time and you've lost nothing.
- **Rest.** A hero needs two hours between hunts, counted from when they set off.

Chat only hears about it if somebody asks in chat. The rest is on the play page, in the
feeds of the heroes who went.

## Leaderboards

`!rpg who` lists who's idling on your network right now (highest level first) —
handy for finding someone to duel or trade with. `!rpg info` sums up the realm: how
many are online, who's on top, and any quest or event. If the server knows its own
address, it ends with a link to the play page.

`!rpg top` ranks by level. Add a category to rank differently:
`!rpg top kills`, `!rpg top gold`, or `!rpg top duels`. The play page has
the level leaderboard with titles, and all five boards in its Hall of Fame.

## The play page

Every world has a page at `/w/<id>/`: your hero seen from above, walking the real
map under its real weather, with everyone else who's online around them.
Below that sit your sheet, gear and stash, plus the activity feed, the map and
the leaderboard. It updates live.

- **Sign in** with the account you watch on. In a `stream` world, **Make my
  hero** starts one — no `!rpg` needed — and the open tab keeps them levelling
  while the stream is live. In a `classic` world you still join the channel.
- **Watch** links to the bound Twitch, YouTube and Kick channels. Twitch and
  YouTube can play right on the page (not on a phone — Twitch's player needs
  more room). Nothing loads from either until you press the button.
- **Two tabs, one hero.** The newest tab counts. The older one says so and
  offers to take over.
- **Play on IRC too** gives you a one-time code that links your nick.
- **How to play**, **Hall of Fame** and **Bestiary** open from the bottom of the
  page: every command (same source as `!rpg help`), the top heroes and guilds,
  and which foes the realm has met. Each has its own link — `#help`, `#hall`,
  `#bestiary` — so you can paste one in chat.
- **Buttons for your own hero.** Under their sheet: pick a class, a race and an
  alignment, move gear in and out of the stash, and be reborn once you're level 50. No
  chat commands needed, and chat doesn't hear about it. A race and a rebirth are for
  good, so those ask twice.
- **Duels and gifts.** Open another hero's sheet — from the leaderboard, or the list of
  who's here — to duel them, or give them gold or something from your stash. It makes
  both your feeds, and chat doesn't hear about it. A duel from the page needs 30
  seconds' rest before the next.
- **Hunting parties.** Start one, join one or see how the hunt's going, under your hero.
- **Your guild.** Open it under your hero to join one, pay into the vault, raise a perk,
  call a guild raid or leave. Founding one is still `!rpg guild create <name>` in chat:
  anybody can pick the name, and chat is where moderators would see it.
- **Buttons for towns.** Pick a town and set out for it. Once you're there, rest,
  shop, enchant or get revived without typing — each button says what it costs.
  They follow the same rules as the `!rpg` commands, and chat doesn't hear
  about it.
- **The feed is yours.** It shows your own hero's news and what the whole realm
  shares: world bosses, quests, what a raid or a sub did. **Everyone** shows the
  rest too — with a crowd on, that's a line a second.
- **Fights play out as battles.** Crossed swords over someone else mean there's
  one to watch. Duels, stops in town and world bosses get a scene of their own
  too. The page only acts out what already happened — watching or not changes
  nothing. A challenge you didn't make takes over your page once a minute at
  most; the rest get a button.
- **No two heroes look quite alike.** Everyone gets their own face, hair, outfit
  and weapon out of a stock set, worked out from who they are — so it's the same
  look on every page, and there's nothing to set up. Don't like yours? **Change
  your look**, under your hero sheet, lets you pick every part. Your class decides the kind of
  clothes, and your race shows: ears, horns, tusks, a dwarf's beard.
- **Dungeons have a map.** Once your hero goes in, the view stays in there with
  them: rooms and corridors, dark until they reach them, with the lord's hall
  last. The small map in the corner says how far there is to go.

It works on phones, stops moving if your system asks for reduced motion, and
needs nothing installed. The sprites are placeholders, listed with their license
in [`CREDITS.md`](../internal/play/static/topdown/CREDITS.md).

## One character everywhere

Your character is keyed to your **account**, not your nick or platform. Sign in
at `/login` with one platform, link the others there (IRC links with a code),
and you're a single hero wherever you play — something the original idlerpg
never did. Unlinked, you get a per-platform character, which is fine too. See
[accounts.md](accounts.md).

A server can have several worlds, and you have a hero in each one you play in. You only
join once. After that, turning up in another world's chat gets you a level 0 hero there
within a minute or so, without a word about it. Two exceptions:

- **`classic` worlds** wait for your `!rpg`, since talking costs you there.
- **People who've never typed `!rpg` or made a hero on the web** are left alone.

## Admin / Dungeon-Master controls

Name a world's admins in its config, and they can run the Dungeon-Master commands
there. Anyone else gets "the gods do not heed you". They're typed in channel, like all
`!rpg` commands — "DM" here means Dungeon Master, not direct message.

```yaml
worlds:
  - id: default
    channels:
      - {network: twitch, channel: somestreamer}
      - {network: libera, channel: "#idlerpg"}
    admins:
      - {network: twitch, account: "12345678"}
      - {network: libera, account: yourname}
```

- `network` is an adapter's name, and the world needs a channel on it. The same person
  on two networks is two entries.
- `account` is what the platform verifies, **never a nick or display name** — anyone can
  take one of those. Someone the platform hasn't verified is never an admin.
- An admin runs that world only. Worlds added while the server runs don't have any.
- The server checks the list at start, and won't run with an entry that can't work.
- With no admins, How to play leaves these commands out.

If the server has [viewer sign-in](#viewer-sign-in), sign in at `/login`: it lists your
ID on each platform you've linked, after the `|` in `twitch|12345678`. Otherwise:

| Platform | `account` is | Where to find yours |
|---|---|---|
| Twitch | your numeric user ID | The [Twitch CLI](https://dev.twitch.tv/docs/cli/api-command/): `twitch api get /users -q login=yourname`, then read `id` |
| YouTube | your channel ID, `UC…` | [Settings → Advanced settings](https://support.google.com/youtube/answer/3250431), signed in as the channel's owner |
| Kick | your numeric user ID | `user_id` from Kick's [`GET /public/v1/users`](https://docs.kick.com/apis/users), called with your own token |
| Discord | your numeric user ID | Turn on Developer Mode, then [Copy User ID](https://support.discord.com/hc/en-us/articles/206346498) from your profile |
| IRC | your services account | `/whois yournick` while logged in: the "is logged in as" line |

On IRC the network has to say who's logged in on every line (the IRCv3 `account-tag`
capability). On one that doesn't, nobody's verified, so nobody's an admin.

- `!rpg pause` / `!rpg resume` — freeze or resume the whole game. On `stream` a pause
  lasts through a restart.
- `!rpg push <name> <secs>` — move a player's clock (negative = toward the next level).
- `!rpg hog [name]` — invoke the Hand of God on a named or random player.
- `!rpg raid` — summon a world boss.
- `!rpg setlevel <name> <n>` — set a character's level.
- `!rpg gold <name> <amt>` — grant or remove gold.
- `!rpg reset <name>` — erase one character: gear, kills, and the record of its nicks.
- `!rpg reset all yes` — wipe the **entire** realm for a fresh start, heroes retired
  by a link included (the `yes` is a required guard). The realm's own tallies and its
  activity feed stay. Every chat with a hero online is told.

## Running questwright

`cmd/questwright` runs the game. One process hosts every world in its config,
serves each world's [play page](#the-play-page) at `/w/<id>/`, and answers `/healthz`. Start from
[`configs/questwright.example.yaml`](../configs/questwright.example.yaml):

```yaml
store: memory             # resets on restart — see Store below to keep it
worlds:
  - id: default
    ruleset: stream       # or classic
    interval: 10s         # how often the game ticks
    base_ttl: 2m          # time from level 0 to 1 (grows ~1.16x per level after)
    quest_interval: 6h    # average gap between quests
    quest_duration: 1h    # how long a quest runs
    announce: big         # what the bot says in chat unprompted
presence:
  chat_activity_window: 10m
http:
  addr: ":8080"
```

- **Store** is where everything lives, sign-ins included. `memory` forgets it all
  on restart. `store: {sqlite_path: "questwright.db"}` keeps it in one file with
  nothing else to run, and `store: {redis_addr: "redis:6379"}` uses a Redis you
  already have. `store: {postgres_url_env: NAME}` uses
  [Postgres](self-hosting.md#using-postgres). Pick one — setting two is an error.
- **The SQLite file** is created readable by its owner only (on Windows it takes
  the folder's permissions). Keep it on a local disk, not a network share. While
  the server runs, `-wal` and `-shm` files sit beside it and are part of it, so
  back up with `sqlite3 questwright.db ".backup copy.db"` or stop the server
  first. A crash loses nothing; a power cut can lose the last moments of play.
- **Worlds** are separate games: their own heroes, leaderboard, quests and
  bosses. Accounts (`!register` / `!link`) are shared, so one account has a hero
  in each world.
- **`classic`** is IRC IdleRPG: talking, parting, quitting, getting kicked and
  changing nick all cost time and ruin a quest.
- **`stream`** is for a streamer's chat. Chatting is free, and chatting is how
  you count as present: anyone who spoke within `chat_activity_window` idles,
  and drops out after that long without a word — unless they're still on
  Twitch's chatters list or in the IRC channel, which count too. It only counts while
  the streamer whose chat it is is **live**, on that channel or another of theirs. Off
  air, `!rpg` still answers and nobody levels. Subs, gifts, raids and cheers
  shake up the world (loot drops, world bosses, godsends). A signed-in viewer
  with the game tab open idles too, for as long as the stream is live — see
  [the heartbeat](live-api.md#the-heartbeat).
- **Announce** is what the bot says in chat without being asked. `big` keeps it to
  what the whole chat shares: world bosses, quests, realm-wide events, and what a
  sub, raid, cheer or tip did. It also says who came online: at most one line every
  5 minutes in a channel, and each hero about once a stream. `all` adds every kill,
  level, find and feat, and `none` is silence. Left out, a `stream` world gets `big` and a `classic` one
  gets `all`. Commands always get a reply. Whatever chat doesn't hear is on the
  [play page](#the-play-page), and a new hero is told where that is.
- **`sprite_pack`** is what a world's heroes look like in the play page's fights:
  a folder with a [Spritewright sprite pack](https://github.com/castwright/spritewright/blob/main/docs/sprite-packs.md),
  like `sprite_pack: packs/questwright`. The folder you use on stream works
  here unchanged, so draw your heroes once.
  - Avatars are matched by `id`: `adventurer` (anyone without a class), `bard`, `cleric`,
    `fighter`, `ranger`, `rogue` and `wizard`. Whoever's missing keeps the built-in art.
  - Fights play `idle` and `attack`. The built-in heroes are about 48 pixels tall, so
    aim for that, or use `scale`.
  - Only battles, raids and duels use it. A hero whose class the pack covers fights in
    the pack's art, so the look a player picked only shows outside those. A pack's
    characters are drawn from the side, and the map looks down from above.
  - It's read once, at start. A broken pack is logged and skipped — the game runs
    without it. Your pack's name, author and license are credited at the bottom of
    the page.
- **Live** follows the bound Twitch, YouTube and Kick channels: any one of them
  on air counts. A world with none of those is always live. `live: always` on a
  world counts chat and open tabs even off air.
- **Strict presence** (`presence: {strict: true}` on a stream world with a
  Twitch channel) makes Twitch viewers prove it twice: an open tab *and* a spot
  on the chatters list. Typing in Twitch chat alone doesn't put them online.
  Other platforms have no such list, so nothing changes for them. It needs the
  streamer's grant — without it there's no chatters list to check.
- **Stream overlays** (`stream_token_env` on a world) can ask who's online and
  which chatters they are — see
  [the overlay endpoint](live-api.md#heroes-for-a-stream-overlay).
- **Tips** from Streamlabs or StreamElements come in through
  [the tips endpoint](live-api.md#tips), with the same token.
  Any tool can send them. On Castwright, [a plugin](castwright.md) does it for you.
- **Secrets** never go in the file. `redis_password_env` names the environment
  variable that holds the password.
- **It won't start without its store.** If Redis isn't answering, the server exits
  and says so, rather than run an empty world over the saved one. Have whatever
  runs it restart it (systemd's `Restart=on-failure`, say).

### Adapters and channels

Chat comes in through adapters, one per connection, listed under `adapters:`.
An adapter's `name` is the network its messages carry, and a world plays in the
channels it binds:

```yaml
adapters:
  - name: libera
    type: irc
    # ...type-specific settings, secrets via *_env
worlds:
  - id: default
    channels:
      - network: libera
        channel: "#idlerpg"
```

- A channel belongs to one world. Binding it twice is a config error. Channel
  names match case-insensitively.
- Lines from channels no world binds are ignored.
- **`page_only: true`** on a Twitch or YouTube channel keeps the bot out of its chat: the
  game doesn't read it and never posts there. Viewers play on the page instead.
  [What still counts](hosted-network.md#without-a-bot-in-your-chat) is the same as for
  streamers who pick it at `/studio`.
- A private message has no channel, so it goes to the first world that binds a
  channel on that adapter.
- The config always wins. If it claims a world ID or a channel that was added
  while the server ran, the added one is skipped with a warning in the log, and
  comes back if the config lets go.
- An adapter that fails (a dropped connection, a bad token) is restarted with
  backoff, from 1s doubling to 1m, while the others keep running.

### IRC

```yaml
adapters:
  - name: libera
    type: irc
    server: "irc.libera.chat:6697"
    tls: true
    nick: questwright
    sasl_user: questwright
    sasl_password_env: LIBERA_SASL_PASSWORD
```

| Setting | Default | |
|---|---|---|
| `server` | — | `host:port`, required |
| `tls` | `false` | `insecure_skip_verify: true` for a self-signed test net |
| `nick`, `real_name` | `questwright` | |
| `user` | same as `nick` | |
| `password_env` | — | server password (`PASS`) |
| `sasl_user`, `sasl_password_env` | — | SASL PLAIN login |
| `nickserv_password_env` | — | `IDENTIFY` on connect, for networks without SASL |
| `rate` | `{burst: 4, per_second: 0.5}` | outbound pacing |

It joins every channel bound to it and rejoins a bound channel after a kick (at
most every 20 seconds). A reply too long for one line goes out as two or three.
Every five minutes it looks at each channel again: who's there, or if the server
refused it, whether it's welcome now. Channel membership is presence: JOIN and NAMES put an
enrolled player online; PART, QUIT, KICK and NICK go through the world's
ruleset, so in `classic` they cost time and in `stream` they're free. If the
connection drops, everyone goes offline without a penalty until NAMES re-seeds
them after the reconnect.

### Discord

```yaml
adapters:
  - name: discord
    type: discord
    token_env: DISCORD_BOT_TOKEN
worlds:
  - id: default
    ruleset: stream
    channels:
      - network: discord
        channel: "123456789012345678"   # the text channel's ID
```

- Create a bot in the Discord developer portal, switch on the **Message
  Content** intent (without it every message arrives empty), and invite it to
  the server with permission to read and send messages.
- Channels bind by **channel ID** (Developer Mode → right-click the channel →
  Copy Channel ID), not by name.
- A player's identity is their Discord user ID, so a rename keeps their hero.
  The name shown is their server nickname, else their username.
  Two members can share a nickname: they're still two heroes, and `!rpg duel`
  asks which one you mean.
- Discord has no channel membership to read, so presence is chat activity. Use
  `ruleset: stream` — in `classic`, talking costs time and nothing else puts a
  hero online except `!rpg`.
- `/me`-style lines come out in italics. Other bots' messages are ignored.

### Connecting accounts

Twitch, YouTube and Kick need a sign-in: once for the bot account that chats,
and once for each streamer's channel, to grant what the game reads (subs,
raids, cheers, who's watching). Nobody installs anything; it's a one-time
"allow" on the platform's own page.

```yaml
http:
  public_url: "https://questwright.example"
connections:
  secrets_key_env: QUESTWRIGHT_SECRETS_KEY   # openssl rand -base64 32
  admin_token_env: QUESTWRIGHT_ADMIN_TOKEN
  providers:
    twitch:
      client_id: "your-app-client-id"
      client_secret_env: TWITCH_CLIENT_SECRET
```

1. Register an app with the platform and set its redirect URL to
   `<public_url>/connect/callback`.
2. Open `<public_url>/connect`. It lists everything there is to connect and which
   account each one is on, and starts you on the first that isn't connected: an
   adapter's bot account, or one of a world's channels. Enter the admin token and
   sign in **as that account** — a private window helps, since the platform uses
   whoever's already signed in. If one account ends up as both the bot and the
   streamer, the page warns you, because the game would talk in chat as them.
3. The grant is stored encrypted (AES-256-GCM, with the secrets key) under the
   channel it's for, refreshed five minutes before it expires, and saved
   again whenever it changes. If a refresh is refused (the grant was revoked),
   the adapter logs that it needs reconnecting: run step 2 again.
4. It's picked up within a few seconds. No restart. If the channel stays quiet,
   the log says why — signing in as the wrong account is the usual one.

- `/connect` is for you, the operator. To let streamers connect their own channels,
  see [hosting other people's streams](hosted-network.md).
- Connecting a channel again while it's playing doesn't cost it any chat.
  Connecting the **bot account** again restarts that adapter, so on Twitch every
  channel misses a second or two of chat.
- Each channel has its own grant, so two streamers on one platform can share a
  world. Grants from before that, one per world and platform, still work until
  you connect the channel again.
- Without the secrets key or the admin token, the server won't start: there'd
  be nowhere safe to put a grant, or nothing guarding the page.
- `/connect` takes ten tries a minute per address, right token or wrong. Behind a
  proxy, set [`trust_forwarded`](self-hosting.md#behind-https) so everybody doesn't
  share those ten.
- Each provider's scopes default to what its adapter needs (`bot_scopes`,
  `channel_scopes` override them). The sign-in uses PKCE, and the round trip
  is tied to the browser that started it by a short-lived encrypted cookie.
- Losing the secrets key means signing everything in again. Keep it with your
  other secrets, not in the config file.

### Viewer sign-in

`/login` lets viewers sign in with Twitch, YouTube, Kick or Discord and link the
rest onto one account ([accounts.md](accounts.md) has the rules).

```yaml
http:
  public_url: "https://questwright.example"
connections:
  secrets_key_env: QUESTWRIGHT_SECRETS_KEY   # seals the sign-in cookies too
login:
  providers:
    twitch:
      client_id: "your-app-client-id"
      client_secret_env: TWITCH_CLIENT_SECRET
```

1. Add `<public_url>/login/callback` as a redirect URL on each platform's app.
   The app you use for `/connect` works.
2. Viewers open `/login`. The grant asks for identity only — no chat, no
   channel access: nothing on Twitch, `youtube.readonly` on YouTube (to read the
   channel ID its chat uses), `user:read` on Kick, `identify` on Discord.
3. With `login:` on, `!register` stops making new accounts and points at
   `/login`; IRC players get a link code there and DM `!link <code>`.

### Twitch

```yaml
adapters:
  - name: twitch
    type: twitch
worlds:
  - id: mystream
    ruleset: stream
    channels:
      - network: twitch
        channel: somestreamer      # the login in twitch.tv/somestreamer
connections:                       # see "Connecting accounts"
  providers:
    twitch:
      client_id: "your-app-client-id"
      client_secret_env: TWITCH_CLIENT_SECRET
```

1. Register an app at dev.twitch.tv with the redirect URL
   `<public_url>/connect/callback`.
2. At `/connect`, connect **twitch — bot account** signed in as the account
   that should chat, then **twitch — channel for world …** signed in as each
   streamer.

What each grant does:

- **The bot account** reads chat (EventSub over a WebSocket, so no public
  endpoint is needed) and answers through Twitch's chat API.
- **The streamer's channel grant** lets the bot into their chat
  (`channel:bot`), reads subs, resubs, gift subs, cheers, raids and follows,
  and reads the chatters list. Lurkers who never type count as present while the stream's live.
- **The Chat Bot badge** shows next to the bot's name in any channel with a grant,
  or where the bot is a moderator. Nothing to set up. It never shows when the bot
  and the streamer are the same account. In a shared chat, those lines stay in the
  channel they're for.
- **Chat Bots in the viewer list** is separate from the badge, and off by default.
  Twitch only lists a bot there if its chat is read with the app's own token, so
  set `conduit: true` on the adapter. It still needs no public endpoint. It does
  need the streamer's channel grant: a channel where the bot is only a moderator
  is still read, but isn't listed, and one with neither isn't read at all. Channels
  read this way don't count toward the 100 chats Twitch lets one account be in. An
  app can have five conduits, so leave this off past the fifth server on the same
  app. If Twitch won't give it one, the bot reads chat the usual way. The log says
  which it is: `reading chat … conduit=true`.
- **A shared chat** puts every line in every channel that's in it. Each still counts
  once, and is answered in the channel it was typed in if the game plays there.
- A channel with no streamer grant still plays chat if the streamer made the
  bot a moderator, but gets no stream events and no lurker presence.

| Twitch event | In the game |
|---|---|
| Sub / resub | loot for the subscriber |
| Gift subs | a loot drop per gift (up to 5) |
| Cheer | a godsend, bigger with more bits |
| Raid | a world boss scaled to the raid |
| Follow | nothing (too spammy) |

| Setting | Default | |
|---|---|---|
| `chatters_interval` | `1m` | how often the chatters list is read |
| `conduit` | `false` | read chat with the app's token, so the bot is listed under Chat Bots |
| `rate` | `{burst: 5, per_second: 0.45}` | outbound pacing across every channel. Over 20 messages in 30 seconds and Twitch ignores the bot for an hour, so keep `burst` + 30 × `per_second` under 20. Lines in one channel are always a second apart as well |

A player's identity is their Twitch user ID, so a rename keeps their hero.
Grants are validated hourly, as Twitch requires, and the log says which to
reconnect when one stops validating. For the bot account that restarts the
adapter. For a streamer it only costs their own channel its stream events —
everyone else's carry on. Twitch being too busy to answer costs nothing: the grant
stays in use and is checked again every minute.

### YouTube

```yaml
adapters:
  - name: youtube
    type: youtube
worlds:
  - id: mystream
    ruleset: stream
    channels:
      - network: youtube
        channel: UCxxxxxxxxxxxxxxxxxxxxxx   # the channel ID, not the @handle
connections:
  providers:
    youtube:
      client_id: "your-client-id.apps.googleusercontent.com"
      client_secret_env: YOUTUBE_CLIENT_SECRET
```

1. In the Google Cloud console, **make a new project just for questwright.** Quota
   belongs to the project. If your streaming app reads YouTube too, sharing its project
   means the game spends the app's quota.
2. In that project, enable the **YouTube Data API v3** and create an OAuth client (web
   application) with the redirect URL `<public_url>/connect/callback`.
3. At `/connect`, connect **youtube — channel for world …** signed in as the
   channel owner. Optionally connect **youtube — bot account** with a second
   channel that should do the talking; without one, replies come from the
   streamer's channel. Want neither? Put [`page_only: true`](#adapters-and-channels) on
   the channel.

How it plays:

- **Off air it asks YouTube nothing.** YouTube won't tell us when a stream starts,
  and asking all day spends quota you want for the stream. So questwright waits to
  be told — see below.
- Once live, its chat is read every 30 seconds (`min_poll_interval`), and each read gets
  everything said since the last one. So an answer to `!rpg` can take half a minute.
  It's an idle game, and this is what makes the quota last. Messages from before questwright started reading are
  skipped.
- When the broadcast ends, it looks for 10 more minutes in case it only dropped,
  then goes quiet again.
- A player's identity is their YouTube channel ID. The display name
  ("@Some Handle") becomes the nick `Some_Handle`.
- Presence is chat activity: use `ruleset: stream`.
- Without a bot account, the streamer can't play from their own chat: lines from the
  channel that sends the replies are skipped, so the bot never answers itself.

**Telling it you're live.** Any one of these does it:

- **Another channel in the same world.** Go live on Twitch or Kick too and YouTube
  gets checked along with it. In a [shared world](hosted-network.md#joining), only your
  own channels count.
- **Your own tools.** One request from a script or a stream deck button:
  [`POST /api/live`](live-api.md#going-live).
- **Castwright**, if that's what you stream with. [Its plugin](castwright.md) says so when
  you go live.
- **`discover_interval`**, if none of those fit. `discover_interval: 5m` checks
  every five minutes, on air or not.

Once told, it checks right away and then every 30 seconds for 10 minutes, so you can
say so before the broadcast is up. It also checks once when it starts, so a restart
in the middle of a stream picks the chat back up.

| YouTube event | In the game |
|---|---|
| Super Chat / Super Sticker | a godsend, bigger with the amount |
| New member / milestone | loot for the member |
| Gifted memberships | a loot drop per gift (up to 5) |

**Quota.** Google gives a project 10,000 units a day, back at midnight Pacific. Reading a
chat costs 5, a reply 20 and a check 1 ([their list](https://developers.google.com/youtube/v3/determine_quota_cost)).
Every YouTube channel on the server shares them, so questwright keeps count and makes
them last:

- **One stream costs about 600 an hour**, plus replies. That's fine all day.
- **Several at once, or a day that's running low,** and chats get read less often, up to 5
  minutes apart. Five at once last about 22 hours.
- **Replies stop at a quarter of the day's units** — 125 of them. The game goes on.
- **Reading stops at 90 %.** The rest is for noticing streams start and end, and for Super
  Chats. Viewers with the page open keep playing.
- **A channel that [keeps the bot out of its chat](hosted-network.md#without-a-bot-in-your-chat)
  costs 120 an hour** and nothing for replies. Super Chats still count, memberships don't.

The count's kept through restarts. It can't see what else uses the project. If Google
gives you more, say so with `daily_quota`.

What finding your stream costs, at one request per check:

| | Requests |
|---|---|
| Off air, `discover_interval` not set | none |
| Told you're live | 21 at most, usually a couple |
| Your stream ended | about 20 |
| `discover_interval: 5m` | 288 a day per channel |
| `discover_interval: 1m` | 1,440 a day per channel |

| Setting | Default | |
|---|---|---|
| `discover_interval` | off | also check an offline channel this often, without being told |
| `daily_quota` | `10000` | the units a day your Google Cloud project has |
| `min_poll_interval` | `30s` | the shortest gap between chat reads |
| `rate` | `{burst: 3, per_second: 0.2}` | reply pacing |

### Kick

```yaml
http:
  public_url: "https://questwright.example"   # must be reachable by Kick, over HTTPS
adapters:
  - name: kick
    type: kick
worlds:
  - id: mystream
    ruleset: stream
    channels:
      - network: kick
        channel: somestreamer      # the slug in kick.com/somestreamer
connections:
  providers:
    kick:
      client_id: "your-app-client-id"
      client_secret_env: KICK_CLIENT_SECRET
```

Kick only delivers chat by **webhook**, so Kick has to be able to reach this
server. That's no trouble on a hosted server; self-hosting at home needs a
tunnel (Cloudflare Tunnel, Tailscale Funnel, ngrok) or a reverse proxy with a
certificate.

1. Create an app in Kick's developer settings. Set its redirect URL to
   `<public_url>/connect/callback`, switch on webhooks, and set the webhook URL
   to `<public_url>/hooks/kick` (the last part is the adapter's `name`).
2. At `/connect`, connect **kick — channel for world …** signed in as each
   streamer, and optionally **kick — bot account** for the account that
   talks; without one, replies come from the streamer's account.
3. On start, and when you connect it, each channel is subscribed to the events it needs (and
   only those it isn't subscribed to yet, so a restart doesn't double them). It checks
   again every hour, because Kick drops an event after a day of failed deliveries.

Every webhook is checked against Kick's RSA signature, refused when older than
`max_age` (10m), and delivered once even when Kick retries it. Until the
adapter is running, webhooks get a 503 so Kick tries again later.

| Kick event | In the game |
|---|---|
| New sub / renewal | loot for the subscriber |
| Gifted subs | a loot drop per gift (up to 5) |
| Kicks gifted | a godsend, bigger with the amount |
| Follow | nothing |

| Setting | Default | |
|---|---|---|
| `max_age` | `10m` | the oldest webhook accepted |
| `public_key` | fetched from Kick | pin Kick's webhook key (PEM) instead. Left out, a new key from Kick is picked up on its own; pinned, you have to change it yourself |
| `rate` | `{burst: 10, per_second: 1}` | reply pacing |

A player's identity is their Kick user ID. Presence is chat activity: use
`ruleset: stream`. As on YouTube, a streamer without a bot account can't play from
their own chat.

### From your terminal

To play a world from your terminal instead:

```sh
questwright --config questwright.yaml --console default
```

Each line you type is a chat message in that world, and its replies print
back. Type `!rpg` to join. A world with no chat channels of its own tells you
everything here, unless its `announce` says otherwise. For a world where you want to *watch* things happen,
shrink the timers — e.g. `interval: 5s`, `base_ttl: 30s`, `quest_interval: 15m`,
`quest_duration: 5m`.
