<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-on-dark.svg">
    <img src="docs/images/logo-on-light.svg" alt="questwright" width="480">
  </picture>
</h1>

[![CI](https://github.com/castwright/questwright/actions/workflows/ci.yml/badge.svg)](https://github.com/castwright/questwright/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/castwright/questwright?display_name=tag&sort=semver)](https://github.com/castwright/questwright/releases)
[![License: AGPL-3.0](https://img.shields.io/github/license/castwright/questwright)](LICENSE)
[![Language: Go](https://img.shields.io/badge/language-Go-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Ko-fi](https://img.shields.io/badge/Ko--fi-IamMrCupp-FF5E5B?logo=ko-fi&logoColor=white)](https://ko-fi.com/IamMrCupp)
[![Buy Me a Coffee](https://img.shields.io/badge/Buy%20Me%20a%20Coffee-IamMrCupp-FFDD00?logo=buymeacoffee&logoColor=black)](https://buymeacoffee.com/IamMrCupp)

An idle RPG your viewers play while they watch. Each viewer gets a hero that
levels, fights, loots and quests on its own — they type `!rpg` once, or press a
button on the web page, and that's the whole tutorial. It's the old IRC IdleRPG
idea, rebuilt for streams: Twitch, YouTube, Kick, Discord and IRC, one server, open
source.

**See it running:** [questwright.mrcupp.com](https://questwright.mrcupp.com/w/live/)

![The play page: a ranger named Maplewick and their wolf fight the lord of the Sunken Crypt in a 16-bit style battle, above a hero sheet and a feed of fights and loot](docs/images/play-page.png)

**Works with OBS**, or whatever else you stream with. The game runs on a server and
talks to the platforms itself, so there's no plugin to install and no streaming app to
switch to. [Streaming with OBS](docs/obs.md) has the extras, like heroes walking around
on screen.

> **Status: pre-1.0.** The game, the play page and all five chat adapters are built
> and tested — but the adapters are tested against fakes, and nobody's run a full
> live stream on them yet. The sprites are placeholder art (CC0). Try it on a quiet
> stream first, and expect things to change between releases.

## What a viewer sees

- **In chat**, `!rpg` makes a hero. After that, they level up whenever their player's in
  the chat of someone who's live, and the bot calls out the fights, loot and level-ups.
- **On the play page**, their hero walks through whatever terrain they're in, with
  their sheet, the feed, a map and the leaderboards underneath. Signed in with the
  page open, they level up while the stream is live without typing a word. They can
  run the hero from there too: class, race, gear, duels, gifts, their guild, and
  [hunting parties](docs/idlerpg.md#hunting-parties) of two to four.
- **When the stream does something**, the game notices. A raid brings a world boss, a
  sub drops loot, and cheers and Super Chats are a push from the gods.

Link a few platforms and they all drive the same hero. On a server with several
streams, one `!rpg` covers all of them, except worlds on the `classic` rules.

## What works today

- **The game** — races, classes, monsters, bosses, loot, towns, quests, dungeons,
  guilds, duels, rebirth. The [game guide](docs/idlerpg.md) has all of it.
- **Two rulesets.** `stream` lets people talk. `classic` is IRC IdleRPG, where
  talking costs you.
- **The play page** for each world, on desktop and phones, nothing to install.
- **Chat** on Twitch, YouTube, Kick, Discord and IRC, and
  [web sign-in](docs/accounts.md) with all of them but IRC, which links with a code.
- **Storage** in a SQLite file, Redis or Postgres.
- **Tips**, through [an endpoint](docs/live-api.md#tips) any tool can call. Castwright has
  [a plugin](docs/castwright.md) for it.
- **Hosting other streams.** Streamers connect their own channels at `/studio` and share
  one world, which can be yours, or get their own. On Twitch and YouTube they can
  [keep the bot out of their chat](docs/hosted-network.md#without-a-bot-in-your-chat).
  [Off until you turn it on](docs/hosted-network.md).
- **Two APIs** — a [live one](docs/live-api.md) per world, and a
  [public one](docs/public-api.md) across all of them.

## Try it

From your terminal, with a current [Go](https://go.dev/dl/) and no accounts anywhere:

```bash
git clone https://github.com/castwright/questwright.git
cd questwright
cp configs/questwright.example.yaml questwright.yaml
go run ./cmd/questwright --config questwright.yaml --console default
```

Each line you type is a chat message. `!rpg` joins, `!rpg help` lists the rest, and
<http://localhost:8080> takes you to the play page. The example config keeps
everything in memory, so Ctrl-D ends the world.

To run one that lasts, use Docker Compose. It starts the server and a Redis:

```bash
cd deploy/compose
cp .env.example .env
docker compose up -d --wait
```

Same address, no chat yet. [Self-hosting](docs/self-hosting.md) picks it up from
there: the first hero, HTTPS, backups, upgrades, and running it on a cluster.

Don't want Go or Docker? The
[releases](https://github.com/castwright/questwright/releases) have binaries for
Linux, macOS and Windows. Bring a config — the
[example](configs/questwright.example.yaml) isn't in the archive. They're unsigned, so
expect your OS to ask about that.

## Connect your chat

Each platform is a few lines of config. What it takes to get there varies:

| Platform | What you need |
|---|---|
| [IRC](docs/idlerpg.md#irc) | A server and a nick. |
| [Discord](docs/idlerpg.md#discord) | A bot token and the channel's ID. |
| [Twitch](docs/idlerpg.md#twitch) | An app, then a sign-in for the bot and one for the channel. |
| [YouTube](docs/idlerpg.md#youtube) | A Google Cloud OAuth client and a sign-in for the channel. Mind the API quota. |
| [Kick](docs/idlerpg.md#kick) | An app, a sign-in for the channel, and a server Kick can reach. |

The sign-ins happen on the server's own `/connect` page, which wants
[HTTPS](docs/self-hosting.md#behind-https) in front. IRC and Discord don't.

## Guides

| | |
|---|---|
| [The game and its config](docs/idlerpg.md) | How to play, and every setting and platform. |
| [Self-hosting](docs/self-hosting.md) | Compose, Kubernetes, HTTPS, backups, upgrades. |
| [Hosting other streams](docs/hosted-network.md) | Letting streamers connect themselves, and what they see. |
| [Accounts](docs/accounts.md) | Viewer sign-in, and one hero across platforms. |
| [Streaming with OBS](docs/obs.md) | What works on its own, and how to add the extras. |
| [Streaming with Castwright](docs/castwright.md) | An optional plugin that brings in tips and says when you go live. |
| [Live API](docs/live-api.md) | One world's data as it changes, stream overlays and tips. |
| [Public API](docs/public-api.md) | Read-only JSON across every world. |

[docs/README.md](docs/README.md) sorts them by what you're trying to do.

## For developers

The game is a library, and the server is one way to run it. These packages are
importable as `github.com/castwright/questwright/<name>`:

- `game` — the rules: heroes, monsters, loot, quests, guilds, leaderboards.
- `account` — one player across platforms: linked identities, web sign-in and
  `!link` codes.
- `store` — where state lives: in memory or Redis. `store/sqlite` and
  `store/postgres` are their own packages because each adds about 4 MB to a binary.
- `presence` — who's here: channel membership, chat activity or an open game tab.
- `event` — platform-neutral join, part, quit and presence events.
- `chat` — the message and sender types adapters translate to.

They're pre-1.0 too, so pin a version. The server is `cmd/questwright`, and
everything under `internal/` belongs to it.

```bash
go build ./...
go test ./...
```

[CONTRIBUTING.md](CONTRIBUTING.md) covers commits, PRs and the ground rules.
[docs/DESIGN-BRIEF.md](docs/DESIGN-BRIEF.md) is where the design started.

## License

[AGPL-3.0](LICENSE). The code came from
[annoybots](https://github.com/IamMrCupp/annoybots), which is MIT-licensed; it was
relicensed here by its author.
