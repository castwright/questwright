# questwright

[![CI](https://github.com/castwright/questwright/actions/workflows/ci.yml/badge.svg)](https://github.com/castwright/questwright/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/castwright/questwright?display_name=tag&sort=semver)](https://github.com/castwright/questwright/releases)
[![License: AGPL-3.0](https://img.shields.io/github/license/castwright/questwright)](LICENSE)
[![Language: Go](https://img.shields.io/badge/language-Go-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Ko-fi](https://img.shields.io/badge/Ko--fi-IamMrCupp-FF5E5B?logo=ko-fi&logoColor=white)](https://ko-fi.com/IamMrCupp)
[![Buy Me a Coffee](https://img.shields.io/badge/Buy%20Me%20a%20Coffee-IamMrCupp-FFDD00?logo=buymeacoffee&logoColor=black)](https://buymeacoffee.com/IamMrCupp)

An idle RPG your viewers play while they watch. Each viewer gets a hero that
levels, fights, loots and quests on its own while they keep the game open in a
browser tab, and the same hero follows them whether they watch on Twitch,
YouTube or Kick, or hang out in Discord or IRC.

Part of [Castwright](https://github.com/castwright). Heroes can walk around on
stream through [Spritewright](https://github.com/castwright/spritewright), but
questwright doesn't need either.

> **Status: early.** This repo holds the game engine split out of
> [annoybots](https://github.com/IamMrCupp/annoybots), with its history, and the
> design brief for what comes next. Nothing here is stream-ready yet. See
> [docs/DESIGN-BRIEF.md](docs/DESIGN-BRIEF.md) and the issues.

## What's here today

Public packages, importable as `github.com/castwright/questwright/<name>`:

- `game` — the game: D&D-style heroes (races, classes, alignment), monsters and
  biomes, bosses, loot and enchanting, towns, quests, guilds, duels, rebirth and
  leaderboards. Each world picks a ruleset: `classic` (stay quiet, stay
  present) or `stream` (chat freely; subs, raids and cheers shake up the world).
- `account` — one player across platforms: web sign-in links Twitch, YouTube,
  Kick and Discord; IRC links by code (`!link <code>`).
- `store` — shared state store (Redis or in-memory), and `store/sqlite` for one
  file on disk. SQLite is its own package because it adds about 4 MB to a binary.
- `event` — platform-neutral join, part, quit and presence events.
- `chat` — the inbound message and outbound sender types adapters translate to.
- `presence` — who's here in a world: channel membership, chat activity or an open
  game tab, fed to the game.

The server is `cmd/questwright`: every configured world, each world's
play client at `/w/<id>/`, its live API at `/w/<id>/api/`, viewer sign-in at `/login`, and `/healthz`. Chat comes in through adapters bound
to each world's channels: IRC, Discord, Twitch, YouTube and Kick. `--console <world>` plays a world from your terminal:

```bash
cp configs/questwright.example.yaml questwright.yaml
go run ./cmd/questwright --config questwright.yaml --console default
```

Not importable: `internal/server`, `internal/play` (the play client),
`internal/live`, `internal/publicapi`, `internal/rpgweb` (the old dashboard, on its way out), and the
standalone `cmd/dashboard` (deprecated).

Game rules and running the server are documented in
[docs/idlerpg.md](docs/idlerpg.md), and viewer sign-in and identity linking in
[docs/accounts.md](docs/accounts.md), and the live JSON + SSE API in
[docs/live-api.md](docs/live-api.md). Third-party tools get
[a public API](docs/public-api.md) across every world, off by default. To run your own with Docker Compose or on a
cluster, see [docs/self-hosting.md](docs/self-hosting.md). If you stream with
Castwright, its plugin brings your tips into the game:
[docs/castwright.md](docs/castwright.md).

## Build

```bash
go build ./...
go test ./...
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for commits, PRs and the ground rules.

## License

[AGPL-3.0](LICENSE). The code came from annoybots, which is MIT-licensed; it was
relicensed here by its author.
