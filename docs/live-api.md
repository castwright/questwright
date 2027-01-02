# Live game API

Each world serves the data the play client draws, live, under `/w/<id>/api/`.
JSON snapshots to start from, then one Server-Sent Events stream for what
changes — no polling, no WebSocket. For reading across worlds from somewhere else,
there's the [public API](public-api.md).

Everything here is public except `me`, `heartbeat`, `enlist`, `act` and your own hero's sheet on
the stream, which need a signed-in session (the `qw_session` cookie from
[sign-in](accounts.md)), and [`overlay`](#heroes-for-a-stream-overlay) and
[`tips`](#tips), which need the world's stream token. With no `login:` configured, nobody is signed in:
`me` is always 401 and streams carry public events only. Where there is one and the
server can't check it just then, anything that needs to know who you are answers
503: try again, you may still be signed in. The same goes for the stream token: 401
means it's no good, 503 that the server can't tell yet.

## Snapshots

| Route | What |
|---|---|
| `GET /api/me` | Your account and your hero in this world, stash included (`hero: null` if you haven't played here yet), and `feed`: the last 30 lines that are your hero's news or everyone's. 401 signed out, 503 if the server can't tell just then. |
| `GET /api/hero/<key>` | One hero's sheet, by the `key` the other routes give. 404 if there's no such hero. |
| `GET /api/boards` | The top 25 heroes by level. |
| `GET /api/help` | The command reference `!rpg help` lists, in groups, plus classes, races, alignments, companions and item affixes. `admin` is the admin commands, left out in a world with no admins. |
| `GET /api/hall` | The Hall of Fame: the top 10 by level, kills, gold, duel wins and rebirths (`boards`), then every guild by its members' summed levels (`guilds`). Heroes on zero only show on the level board. |
| `GET /api/guild` | Your guild: its `members`, `vault`, `perks` with the price of the next level, and the `raid` it's fighting. If you're in none, `guild` is `null` and `guilds` is the ones there are, as in the Hall of Fame. 401 signed out. |
| `GET /api/party` | Your hunting party (`party`, `null` if you're in none) and the ones you could join (`parties`). Each has its `members`, leader first, with `rest`: seconds until they can hunt again. Once they've set off there's `target`, `progress` and `left` in seconds. `asked` is on the ones that asked you along. 401 signed out. |
| `GET /api/bestiary` | Every species, how many have fallen realm-wide, and `seen` of `total`. A species nobody has slain has an empty `name`. |
| `GET /api/world` | The map, who's online (as the `online` event has them), the world boss, the quest, the weather by biome, the realm-wide event (`kind` is `bloodmoon`, `harvest` or `tempest`), `season` while there is one (`kind` is `midwinter`), the last 30 feed lines, `last_id`, and `stream`: the ruleset, whether it's live, and the Twitch, YouTube and Kick channels to watch (`live` on the ones on air, `title` if a streamer connected it, and `page_only` if there's no bot in its chat). |

A hero is the sheet the play page shows (`level`, `ttl`, `hp`, `items`, `location`, …) plus `online`.
`key` is an opaque ID: it stays the same across restarts, and it doesn't say which
account a hero belongs to. `name` is the chat name of the account that first named
the hero, whichever linked one they're using now.
`x`, `y` and `biome` say where on the map they are. `stash` and `offers` only
show on your own hero.

## The stream

`GET /api/stream` is `text/event-stream`. Events:

| Event | Who gets it | Data |
|---|---|---|
| `feed` | everyone | `{ts, text, who}` — a feed line. Heroes go by their `name`. `who` is the `key` of each hero it's about, left out when it's everyone's business: a world boss, a quest, a raid, a sub. Some never reach chat, depending on the world's [`announce`](idlerpg.md#running-questwright) |
| `level` | everyone | `{key, name, level}` — the boards moved: a hero levelled up, or left the boards (refetch `/api/boards`) |
| `online` | everyone | `{key, name, online, class, race, pet, level, x, y}`, plus `look` and `mount` if they have them — a hero came online, went offline or changed their look |
| `moves` | everyone | `{secs, heroes: [{key, x, y}]}` — where everyone online is after a tick, 200 at most, and how long until the next one. It isn't kept for resume |
| `boss` | everyone | the world boss (HP, top damager), or `null` once it falls or leaves |
| `raid` | everyone | how a world boss's visit ended: `{name, won, players, top_name}`. `won` is false if it ran out the clock. It isn't kept for resume |
| `hero` | only that hero's own viewer | the full sheet, on connect and every tick while online |
| `fight` | everyone | a hero just fought: see [Fights](#fights) |
| `delve` | everyone | a hero found a dungeon or settled a room of one: see [Dungeons and towns](#dungeons-and-towns) |
| `town` | everyone | a hero got something done in a town: same place |
| `duel` | everyone | two heroes sparred: see [Duels](#duels) |
| `reset` | one stream | you resumed from too far back, or from before a restart: refetch the snapshots |

### Fights

The game settles a fight in one go, then says how it went, so a client can act it
out:

```json
{"key": "9f2c…", "name": "maplewick", "foe": "a dire wolf", "boss": false, "biome": "forest",
 "hp": 84, "max_hp": 96, "foe_hp": 14, "result": "won", "gold": 6, "closer": 122,
 "rounds": [{"dealt": 9, "taken": 4, "hp": 80, "foe_hp": 5},
            {"dealt": 12, "taken": 0, "crit": true, "hp": 80, "foe_hp": 0}]}
```

- `hp` and `foe_hp` are where each side started; each round says where it left them.
- `result` is `won`, `fled` (neither fell) or `lost` (the hero was felled).
- `closer` is how many seconds came off the next level.
- `boss` is a named boss or a dungeon's lord. `dungeon` is there underground.

A fight isn't kept for resume. The feed line about it is.

### Dungeons and towns

One `delve` per room, once it's settled:

```json
{"key": "9f2c…", "name": "maplewick", "dungeon": "the Sunken Crypt", "room": "chest",
 "left": 3, "rooms": 6, "gold": 41, "hp": 60, "max_hp": 96}
```

- `room` is `found` (they've just come across the dungeon), `foe`, `chest`, `trap` or `lord` — the last one.
- `left` is how many rooms are still ahead, `rooms` how many there were to start with.
- `gold` is what was lying there, `damage` is what a trap did, `foe` is who they met. The `fight` itself comes just before.
- `end` is there once it's over: `cleared` or `lost`. Lost means they were felled and dragged out or, in a `stream` world, ran from the lord.

And one `town` when someone gets something done — not for asking the price:

```json
{"key": "9f2c…", "name": "maplewick", "town": "Lurk Harbor", "service": "market",
 "did": "buy", "item": "weapon", "paid": 80}
```

- `service` is `inn`, `market` or `temple`.
- `did` is `rest`, `buy`, `enchant`, `bless` or `revive`.
- `item` is a slot, `potion` or `mount`.

Neither is kept for resume. Anyone who's underground also has `dungeon`, `rooms`
(still ahead) and `rooms_total` wherever online heroes are listed, so a page that
loads halfway through a delve can pick it up. A delve already under way when you
update from a version without `rooms_total` counts from the rooms it had left.

### Duels

`!rpg duel` is three rounds, settled in one go like a fight:

```json
{"key": "9f2c…", "name": "maplewick", "power": 80, "rounds": [true, false, true], "won": true,
 "rival": {"key": "41ab…", "name": "tidepool", "power": 74}}
```

- `key` and `name` are whoever did the challenging. `rounds` and `won` are from their side.
- All three rounds are always fought, even when the first two settle it.

A duel isn't kept for resume. The feed line about it is.

**Resume.** Public events carry an `id`. A browser's `EventSource` sends
`Last-Event-ID` on reconnect and gets what it missed from the last 256 public
events; older than that, it gets `reset`. So does an `id` from before the server
restarted. For a first connect, pass the
`last_id` from `/api/world` as `?last_id=` so nothing falls between the
snapshot and the stream. `hero` frames aren't replayed — the stream sends the
current sheet on every connect, which is the only one that matters.

A `ping` event goes out every 15s. It keeps proxies from timing the connection
out, and it has no news and no `id`. Hear nothing at all for 45 seconds and the
connection's dead: open another. To watch it all go by:

```bash
curl -N http://localhost:8080/w/default/api/stream
```

Streams come from the process that runs the world, and a world runs in one process.

**Limits.** 3 streams per signed-in session and 20 per client address; past
that, `429`. A stream that falls 256 events behind is dropped rather than
buffered — the client reconnects and resumes. Behind one reverse proxy, set
`http.trust_forwarded: true` so the address limit counts clients, not the
proxy.

## Heroes for a stream overlay

`GET /api/overlay` tells an overlay who's online and which chatters they are, so
it can draw someone's avatar as their hero. No public route says that — which
accounts belong to one person is theirs to share, not ours.

It's off (404) until the world has a stream token. Make one with
`openssl rand -hex 32`, put it in an environment variable, and name that
variable:

```yaml
worlds:
  - id: default
    stream_token_env: QUESTWRIGHT_STREAM_TOKEN
```

On a [hosted network](hosted-network.md#your-overlay-token), streamers make their own
at `/studio` instead. Those only reach the heroes in that streamer's chats, and each
one has its own limits.

Each world needs its own, at least 16 characters long. Send it as a header —
never in the URL, where it'd end up in logs:

```bash
curl -H "Authorization: Bearer $QUESTWRIGHT_STREAM_TOKEN" http://localhost:8080/w/default/api/overlay
```

```json
{"heroes": [{"id": "9f2c…", "name": "bob", "class": "wizard", "race": "elf",
  "level": 12, "hp": 80, "max_hp": 95,
  "chat": [{"platform": "twitch", "user_id": "1234", "login": "bob_tv"}]}]}
```

- **Online heroes only**, highest level first, 300 at most. Off air that's nobody,
  unless the world is `live: always`. `class` and `race`
  are empty until they pick one.
- **`id`** is the hero's `key` everywhere else in this API.
- **`chat`** lists their accounts on the platforms this world has a channel on,
  and no others. It's empty for someone who only plays elsewhere, like IRC.
- **`login`** is Twitch only: the login they last chatted under here. It's empty
  until they've chatted with the token set.
- **Polling.** Send the `ETag` back as `If-None-Match` and you get a `304` when
  nothing changed. 60 requests a minute per world, then `429`.

**Whoever has the token can see links between accounts.** If a viewer linked
Twitch and YouTube and your world is on both, `chat` shows both. Give the token to
your own tools and nobody else, and don't put that link on screen.

## Tips

Subs, cheers, raids and Super Chats reach the game on their own. Tips through
Streamlabs or StreamElements don't, so `POST /api/tips` is the way in, from
any tool that can send a request. If you happen to stream with Castwright,
[its plugin](castwright.md) does this for you. It takes the same
[stream token](#heroes-for-a-stream-overlay) as the overlay:

```bash
curl -H "Authorization: Bearer $QUESTWRIGHT_STREAM_TOKEN" \
  -d "{\"id\": \"tip-123\", \"at\": \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\", \"cents\": 500}" \
  http://localhost:8080/w/default/api/tips
```

In a `stream` world, a tip is a godsend for **one random online hero** — it cuts
3% off the time to their next level, plus 1% per dollar, 30% at most. The world's first
channel hears about it. Donors type their own name on a tip, so it can't decide
who benefits: the endpoint takes these three fields and refuses anything else.

| Field | |
|---|---|
| `id` | The tip's own ID, up to 200 characters. The same one counts once. |
| `at` | When it was given, like `2026-12-23T20:15:00Z`. |
| `cents` | US cents. Leave it out if you can't convert the currency — it counts as the smallest tip. Anything over $500 counts as $500. |

The answer is `{"accepted": true}`, or `false` with a `reason`. Either way it's a
`200`, and there's no point sending it again:

| `reason` | Why it didn't count |
|---|---|
| `duplicate` | Already counted. IDs are remembered for an hour, or until a restart. |
| `stale` | Over 10 minutes old. |
| `future` | Over 10 minutes from now — check the clocks. |
| `no_effect` | Nobody's online, or it's a `classic` world. |

30 tips a minute per world, then `429` with `Retry-After`. That one is worth
sending again.

## Going live

`POST /api/live` says your stream is starting. Twitch and Kick tell questwright that
themselves. YouTube doesn't, so it only
[looks for your broadcast when it's told](idlerpg.md#youtube). If you stream with
Castwright, [its plugin](castwright.md) does this for you. It takes the same
[stream token](#heroes-for-a-stream-overlay) as the overlay, and no body:

```bash
curl -X POST -H "Authorization: Bearer $QUESTWRIGHT_STREAM_TOKEN" \
  http://localhost:8080/w/default/api/live
```

The answer is `{"checking": 1}` — how many of your channels it's looking at. `0`
means none of them needed telling. Send it as you go live or a little before: it
keeps looking for 10 minutes. Sending it again is harmless. There's nothing to send
when you stop.

6 a minute per streamer, then `429` with `Retry-After`.

## Making a hero

`POST /api/enlist` makes a level 0 hero for a signed-in viewer who has none
here, and answers like `/api/me`. It takes the same cookie and `X-CSRF-Token` as
the heartbeat. Calling it with a hero already there changes nothing. Only
`stream` worlds have it — in `classic` ones you join the channel.

## Doing things

`POST /api/act` has your hero do something, like the `!rpg` command of the same
name. Same rules, same prices, and chat isn't told. Cookie and `X-CSRF-Token` as
for the heartbeat.

```json
{"do": "travel", "what": "Quietford"}
```

Travel takes a town's name, from the map in `/api/world`. `class`, `race` and `align`
take a name from the lists in `/api/help`. You only choose a race once. Everything else
comes from `offers` on your own hero: what they could do right now.

```json
{"do": "buy", "what": "weapon", "level": 10, "price": 80, "no": "not enough gold"}
```

- `do` is `quaff` (anywhere), `rest` at an inn, `buy` or `enchant` at a market,
  `bless` or `revive` at a temple. Anywhere, it's also `stash` for something they're
  wearing, `equip` for something in the stash, and `rebirth` from level 50. There's no
  undoing a rebirth, so ask first.
- `what` is the item slot, `potion` or `mount`. For `equip` it's the item's number in the
  stash and what it is, like `2 epic weapon 12`, so if the stash has changed since you
  get a refusal and not the wrong item. `toss` takes the same and throws it away. Send it back with `do` as it came.
- `no` is why it wouldn't work right now. It's left out when it would.

`{"do": "guild", "what": "join Night Watch"}` is `!rpg guild`. `what` is `join <name>`,
`leave`, `deposit <gold>`, `perk <name>` or `raid`. After a perk's name you can put the level you
saw it at, and it's refused if someone's raised it since. Founding a guild stays in chat, where
moderators can see the name.

`{"do": "party", "what": "open"}` is `!rpg party`, in `stream` worlds. `what` is `open`,
`join <key>` with anyone who's in it, `ask <key>`, `decline`, `go` or `leave`. `party` on your own
hero is the short of it: how many are in yours, how a hunt's going, or who's asking (`by`).

Two are about somebody else. Their `key` is the one the other routes give, whichever
platform they're on:

- `{"do": "duel", "what": "<key>"}` spars with a hero who's online. After one, yours
  needs 30 seconds to catch their breath.
- `{"do": "give", "what": "<key> 50"}` gives gold, and `<key> item 2 epic weapon 12` an
  item from your stash, written as `equip` has it. There's no taking it back,
  and one hero can give another five things an hour.

`{"do": "look", "what": "hair:bun hat:none skin:1"}` picks what your hero looks like,
on the play page only. The parts are `skin`, `eye`, `hair`, `shade`, `beard`, `hat`,
`cloth` and `gear`. Any you leave out stay as they were dealt, and an empty `what` puts
them all back. It's `look` on the hero, and wherever online heroes are listed, if they
picked one.

The answer is `/api/me` plus `said`, what came of it in words. A refusal is still a
200 — `said` is the reason. A `do` we don't know, or a look that isn't written right,
is a `400`. 60 calls a minute per address, then `429` with
`Retry-After`.

## The heartbeat

In `stream` worlds, an open game tab is presence: your hero idles while the tab
is open and the stream is live, whichever platform you watch on. The tab says
so with `POST /api/heartbeat`:

```json
{"tab": "k3v9…", "visible": true, "player": {"playing": true, "muted": false}}
```

Send the session cookie and its CSRF token (`csrf` from `/login/me`) as
`X-CSRF-Token`. `tab` is an ID the page makes up when it loads, up to 64
characters. `visible` and `player` are optional and only logged — the game is a
second tab by design, so hidden or muted is normal.

The answer is `{present, superseded, reason, next}`. Beat every `next` seconds
(60), plus once on load and whenever the tab becomes visible. A hero drops out
150 seconds after the last beat that counted.

| `reason` | Why the beat didn't count |
|---|---|
| `no_hero` | You haven't played in this world yet — `POST /api/enlist`, or `!rpg` in chat. |
| `offline` | No channel bound to this world is live. |
| `not_in_chat` | A strict world, and Twitch doesn't list you in chat. |
| `unsupported` | A `classic` world: presence there is the channel itself. |

- **One world at a time.** The latest beat wins, and the world you left drops
  you right away.
- **One tab per world.** A newer tab takes over and the older one hears
  `"superseded": true` — it should stop beating. To play in that tab again,
  make a new `tab` ID.
- **Rate.** Beats under 20 seconds apart are acknowledged but don't count. More
  than 10 a minute per session gets a `429`.

Chat presence still works alongside it. Either one keeps a hero online, and
having both doesn't speed anything up. The exception is Twitch viewers in a
[strict world](idlerpg.md#running-questwright), who need both.
