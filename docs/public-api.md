# Public API

One read-only JSON API over every world on a server, for bots, sites and
anything else you want to build. No sign-in, no key — just `GET`.

It's off by default. If it's your server, turn it on in `questwright.yaml`:

```yaml
http:
  public_api: true
```

```bash
curl http://localhost:8080/api/v1/worlds
```

It also puts every world on the server's [front page](self-hosting.md#the-front-page),
since anyone can list them here anyway.

Building a client for one world? The [live API](live-api.md) pushes changes as
they happen. This one is for asking.

## The rules

- **v1 stays put.** Fields get added, so ignore the ones you don't know. Renaming
  or removing one takes a `/api/v2/`.
- **Works from a browser.** CORS is open to every site.
- **Answers can be a few seconds old.** They're kept for 5 seconds, with a
  `Cache-Control` to match. Send the `ETag` back as `If-None-Match` and you get an
  empty `304` when nothing changed.
- **120 requests a minute** per client address (per `/64` on IPv6). `304`s count.
  Past that it's a `429`, and `Retry-After` says how many seconds to wait. Running
  the server behind a reverse proxy? Set
  [`http.trust_forwarded`](self-hosting.md), or every client shares the proxy's
  120.
- **Heroes go by `key`,** an opaque ID that stays the same across restarts and
  matches the live API's. It doesn't say which account a hero belongs to, and
  nothing here does. `name` is their public name — not unique, and it can change.
  It's `Hero` for someone who hasn't been around since names were kept.
- **Times** are unix seconds.

### Lists

`worlds`, `leaderboard` and `feed` come a page at a time. `limit` is how many you
want, 25 unless you say, 100 at most — ask for more and you get 100. `offset` is
how many to skip.

`total` is how many there are. `next_offset` is the `offset` for the next page, or
`null` on the last one. Lists move while you read them, so a row can turn up twice
or slip past between pages.

### Errors

Every error looks like this, unknown routes included:

```json
{"error": "no such hero", "code": "no_such_hero"}
```

`error` is for people and its wording can change. `code` is for programs:

| Status | `code` | |
|---|---|---|
| 400 | `bad_request` | `limit` or `offset` isn't a number that makes sense. |
| 404 | `not_found` | No such route. |
| 404 | `no_such_world` | No world with that ID. |
| 404 | `no_such_hero` | No hero with that `key` in this world. |
| 405 | `method_not_allowed` | It's read-only: `GET`, or `HEAD`. |
| 429 | `rate_limited` | Wait `Retry-After` seconds. |
| 503 | `unavailable` | The server can't reach its store. Try again later. |

## Routes

### `GET /api/v1/worlds`

Every world on the server, by ID. A [list](#lists).

```json
{
  "items": [
    {
      "id": "default", "ruleset": "stream", "live": true, "online": 1,
      "channels": [{"platform": "twitch", "channel": "streamer"}]
    }
  ],
  "total": 1, "limit": 25, "offset": 0, "next_offset": null
}
```

- **`ruleset`** is `classic` or `stream`.
- **`live`** says a stream is on, so open game tabs count. It's always `false` in
  `classic` worlds.
- **`online`** is how many heroes are playing right now.
- **`channels`** are the Twitch, YouTube and Kick channels to watch. Empty in
  `classic` worlds.

### `GET /api/v1/worlds/{id}`

One world, and what's going on in it. `heroes` is how many are on the leaderboard,
which stops at 5,000.

```json
{
  "id": "default", "ruleset": "stream", "live": true, "online": 1,
  "channels": [{"platform": "twitch", "channel": "streamer"}],
  "heroes": 2,
  "boss": {
    "name": "Ashmaw", "hp": 600, "max_hp": 1000, "players": 1, "top_name": "linda_tv",
    "top_dmg": 400
  },
  "quest": {
    "kind": "map", "desc": "carry the ember to the coast",
    "members": ["bob", "linda_tv"],
    "deadline": 0, "x": 100, "y": 120, "x1": 150, "y1": 200, "x2": 300, "y2": 320,
    "stage": 0, "map_size": 500, "target": 0, "progress": 0
  },
  "event": {"name": "Harvest Moon", "desc": "gold runs freely", "left": 900},
  "weather": [{"biome": "coast", "kind": "fog"}, {"biome": "mountain", "kind": "snow"}]
}
```

- **`boss`**, **`quest`** and **`event`** are `null` when there isn't one.
- **`boss.players`** is how many heroes have hit it, and `top_name` hit it hardest.
- **`quest.kind`** is `time`, `map` or `hunt`. A `map` quest walks from `x`,`y` to
  `x1`,`y1` and then `x2`,`y2`, on a map `map_size` wide. `stage` is which of the
  two it's heading for, `0` or `1`. A `hunt` needs `target` kills and has
  `progress`. `deadline` is `0` on a quest without one.
- **`event.left`** is in seconds.

### `GET /api/v1/worlds/{id}/leaderboard`

Heroes by level, highest first, down to 5,000th. A [list](#lists).

```json
{
  "items": [
    {
      "rank": 1, "key": "093e73a9a25e4839d5307085", "name": "linda_tv", "level": 42,
      "class": "wizard", "race": "elf", "online": true
    },
    {
      "rank": 2, "key": "deb2ec0b756083458da06962", "name": "bob", "level": 7,
      "class": "", "race": "", "online": false
    }
  ],
  "total": 2, "limit": 25, "offset": 0, "next_offset": null
}
```

`class` and `race` are empty until they pick one.

### `GET /api/v1/worlds/{id}/heroes/{hero}`

One hero's sheet. `{hero}` is the `key` from the leaderboard — a name won't do,
since two heroes can share one.

```json
{
  "rank": 1, "key": "093e73a9a25e4839d5307085", "name": "linda_tv", "level": 42,
  "class": "wizard", "race": "elf", "online": true, "ttl": 5400, "rebirths": 1,
  "hp": 223, "max_hp": 223, "power": 80, "gold": 1250, "kills": 96, "duel_wins": 4,
  "title": "the Veteran", "align": "true neutral", "pet": "wolf", "mount": "warhorse",
  "guild": "Night Owls", "x": 120, "y": 200, "biome": "forest",
  "location": "roaming, near Quietford",
  "items": [
    {
      "slot": "weapon", "level": 31, "rarity": "epic", "name": "Stormcaller",
      "affix": ["vampiric"]
    },
    {"slot": "boots", "level": 12, "rarity": "common", "name": "", "affix": []}
  ],
  "abilities": [
    {"name": "STR", "score": 10, "mod": 0},
    {"name": "DEX", "score": 14, "mod": 2},
    {"name": "CON", "score": 12, "mod": 1},
    {"name": "INT", "score": 17, "mod": 3},
    {"name": "WIS", "score": 13, "mod": 1},
    {"name": "CHA", "score": 8, "mod": -1}
  ],
  "feats": ["First Blood"],
  "species": 0, "species_all": 27
}
```

- **`ttl`** is the seconds left to the next level.
- **`items`** is what they're wearing. An item without a magic name has an empty
  `name`.
- **`title`**, **`pet`**, **`mount`** and **`guild`** are empty if they have none.
  `biome` is empty until they're on the map, and `abilities` until they're rolled.
- **`species`** is how many kinds of monster they've slain, of `species_all`.

### `GET /api/v1/worlds/{id}/feed`

What's been happening, newest first. The game keeps the last 600 lines. A
[list](#lists).

```json
{
  "items": [
    {"ts": 1766499900, "text": "linda_tv reached level 42!"},
    {"ts": 1766499000, "text": "bob reached level 7!"}
  ],
  "total": 2, "limit": 25, "offset": 0, "next_offset": null
}
```
