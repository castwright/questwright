# Live game API

Each world serves the data the play client draws, live, under `/w/<id>/api/`.
JSON snapshots to start from, then one Server-Sent Events stream for what
changes — no polling, no WebSocket.

Everything here is public except `me` and your own hero's sheet on the
stream, which need a signed-in session (the `qw_session` cookie from
[sign-in](accounts.md)). With no `login:` configured, nobody is signed in:
`me` is always 401 and streams carry public events only.

## Snapshots

| Route | What |
|---|---|
| `GET /api/me` | Your account and your hero in this world (`hero: null` if you haven't played here yet). 401 signed out. |
| `GET /api/hero/<key>` | One hero's sheet by character key (`twitch\|1234`, URL-escaped). 404 if there's no such hero. |
| `GET /api/boards` | The top 25 heroes by level. |
| `GET /api/world` | The map, who's online, the world boss, the quest, the last 30 feed lines, and `last_id`. |

A hero is the sheet the dashboard shows (`level`, `ttl`, `hp`, `items`, `location`, …) plus `online`.

## The stream

`GET /api/stream` is `text/event-stream`. Events:

| Event | Who gets it | Data |
|---|---|---|
| `feed` | everyone | `{ts, text}` — a feed line, as it appeared in chat |
| `level` | everyone | `{key, name, level}` — the boards moved: a hero levelled up, or left the boards (refetch `/api/boards`) |
| `online` | everyone | `{key, name, online}` — a hero came online or went offline |
| `boss` | everyone | the world boss (HP, top damager), or `null` once it falls or leaves |
| `hero` | only that hero's own viewer | the full sheet, on connect and every tick while online |
| `reset` | one stream | you resumed from too far back: refetch the snapshots |

**Resume.** Public events carry an `id`. A browser's `EventSource` sends
`Last-Event-ID` on reconnect and gets what it missed from the last 256 public
events; older than that, it gets `reset`. For a first connect, pass the
`last_id` from `/api/world` as `?last_id=` so nothing falls between the
snapshot and the stream. `hero` frames aren't replayed — the stream sends the
current sheet on every connect, which is the only one that matters.

A `: ping` comment goes out every 15s to keep proxies from timing the
connection out.

**Limits.** 3 streams per signed-in session and 20 per client address; past
that, `429`. A stream that falls 64 events behind is dropped rather than
buffered — the client reconnects and resumes. Behind one reverse proxy, set
`http.trust_forwarded: true` so the address limit counts clients, not the
proxy.

```bash
curl -N http://localhost:8080/w/default/api/stream
```

One process fans out to its own streams. Running a world across several hosts
is the hosted network's problem (#18).
