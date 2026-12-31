# questwright docs

Find what you're doing, read that one.

**Playing**

- [How the game works](idlerpg.md) — levels, combat, loot, towns, quests, and every
  command that matters. Stop when you reach
  [Running questwright](idlerpg.md#running-questwright).
- [One hero on every platform](accounts.md) — signing in, linking accounts, and what
  happens when both sides already have a hero.

**Streaming**

- [Connect your chat](idlerpg.md#adapters-and-channels) — Twitch, YouTube, Kick,
  Discord and IRC, and what subs, raids and cheers do in the game.
- [Streaming with OBS](obs.md) — or anything else. What works with nothing installed,
  and how to add the rest.
- [Tips](live-api.md#tips) — the endpoint any tool can send them to.
- [Streaming with Castwright](castwright.md) — an optional plugin that brings in tips and
  says when you go live.
- [Heroes on your overlay](live-api.md#heroes-for-a-stream-overlay) — who's online,
  and which chatters they are.
- [Join somebody's network](hosted-network.md#for-streamers) — connect your channel to
  a server someone else runs.

**Self-hosting**

- [Get it running](self-hosting.md) — Docker Compose or a cluster, then HTTPS,
  backups and upgrades.
- [What the config means](idlerpg.md#running-questwright) — worlds, rulesets, stores
  and sign-ins. The common settings are in
  [`questwright.example.yaml`](../configs/questwright.example.yaml), and each platform's
  full list is in its section of the guide.

- [Host other people's streams](hosted-network.md) — streamers sign themselves up,
  with invites or without.

**Building on the API**

- [Public API](public-api.md) — start here for a bot or a site. Read-only JSON across
  every world, no key. Whoever runs the server has to turn it on.
- [Live API](live-api.md) — one world, pushed as it happens. It's what the play page
  runs on.

Working on questwright itself? That's [CONTRIBUTING.md](../CONTRIBUTING.md), and the
[design brief](DESIGN-BRIEF.md) for where it started.
