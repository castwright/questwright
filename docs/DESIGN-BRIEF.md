# questwright design brief

This is the input to research and planning, not the final plan. Each work item
below has a matching GitHub issue. Claude Code sessions, bootstrapped with
claude-project-kit, turn these into an implementation plan and then into PRs,
one issue per PR.

## 1. What we're building

A Microscape-style idle RPG for live streams that works on every platform, not
just Twitch.

- A viewer opens the game in **their own browser tab** while watching, and their
  hero progresses on its own: leveling, fighting, looting, questing.
- One hero per person across **Twitch, YouTube, Kick, Discord and IRC**.
- Chat is for commands and announcements; the tab is where you see your hero.
- An optional **on-stream overlay** (through Spritewright) shows heroes on the
  broadcast so non-players see the game and join.

### Reference: Microscape

[Microscape](https://microscape.cc/) is the closest existing game. Viewers play
passively in a separate tab and earn playtime by watching; a streamer enrolls
through a dashboard and enables it on their Twitch channel; one character is
shared across all Twitch channels. It is Twitch-only, and its watch-detection
method isn't published. questwright's gap to fill: every platform, open source,
self-hostable.

## 2. Product shape (decided)

**Option 3: open engine plus a hosted network.**

- The engine is AGPL and self-hostable. A streamer can run their own world.
- A hosted network (run by Aaron) lets one hero follow a viewer across every
  participating streamer. That's the paid, convenient option.
- Consequence for v1: every hero and every piece of game state carries a
  **world** (tenant) ID from the first schema, even though a self-hosted install
  only ever has one world.

## 3. Starting point

The engine was split out of annoybots with `git filter-repo`, keeping its
history (`internal/idlerpg`, `account`, `state`, `event`, `rpgweb`,
`cmd/dashboard`, and `engine/types.go`). annoybots keeps its own IdleRPG; the two
diverge from here.

What it already has:

- ~9,700 lines of game: abilities, races, classes, alignment, HP, monsters,
  biomes, bosses, world bosses, loot, affixes, enchanting, merchant, potions,
  towns, mounts, pets, guilds and raids, quests, dungeons, duels, feats, titles,
  rebirth, weather, world events, leaderboards.
- A platform-neutral message type (`engine.Message` with `Network`, `Channel`,
  `Nick`, `Account`) and an output interface (`engine.Sender`, `engine.Noticer`).
- Cross-network identity: a verified account (IRC services account, Discord
  user ID, Twitch login) or `network|nick`, linkable to one account.
- Shared state in Redis, which already gives one world across hosts.
- An event feed (`feed.go`) and a read-only HTML dashboard.

What's IRC-shaped and has to change:

- **Presence** comes from IRC channel membership (join, part, quit, kick, nick,
  NAMES on restart).
- **The core rule punishes talking** and leaving. On a stream, chat is the point.
- **Identity linking** uses a bcrypt password typed in a DM.
- Packages live under `internal/`, so Spritewright and the hosted service can't
  import them.

## 4. Architecture

```
  Twitch ─┐                                   ┌─► viewer tab (sprite client)
  YouTube ┤                                   │
  Kick ───┼─► chat adapters ─► game engine ◄──┼─► OBS overlay (Spritewright)
  Discord ┤        │              │   ▲       │
  IRC ────┘        ▼              ▼   │       └─► streamer dashboard
           presence sources     state store     (hosted network)
           (chatters, tab        (world-scoped)
            heartbeat, IRC)
```

### 4.1 Engine

- Public packages (for example `game/`, `account/`, `store/`), importable by
  Spritewright, the server and annoybots-style bots.
- Own message and output types, with no dependency on annoybots' engine.
- **Rulesets** instead of hard-coded IRC rules:
  - `classic`: today's behavior (quiet idling, talk and leave penalties).
  - `stream`: progress while watching; chatting is fine (optional capped bonus);
    stream events (subs, raids, cheers, super chats) spawn bosses, loot drops and
    world events.

### 4.2 Presence sources

Pluggable; each says "this identity is present in this world right now":

| Source | Platforms | Notes |
|---|---|---|
| Channel membership | IRC, Discord voice/text | Today's model |
| Chatters list | Twitch | Needs a moderator-scoped token |
| Chat activity | YouTube, Kick, all | Only people who type; time-boxed |
| Tab heartbeat | All | Primary source in stream mode |
| Embedded player state | Twitch, YouTube | Playing, not muted, tab visible |

Open question: how strict watch detection should be, and what anti-abuse is
needed (one heartbeat per account, rate caps, the streamer has to be live).

### 4.3 Chat adapters

Commands in, announcements out:

- **Twitch**: EventSub or IRC.
- **YouTube**: `liveChatMessages.streamList` (server-streaming; public chats
  readable with an API key) for reading, `insert` for replies.
- **Kick**: official public API; `chat.message.sent` webhooks (needs a public
  HTTPS endpoint, signature verification, message-ID dedup).
- **Discord** and **IRC**: port from annoybots.

Open question: reuse Chatwright (duplexchat) as the shared ingestion layer, or
keep adapters inside questwright.

### 4.4 Play client

- Sign in with Twitch, Google (YouTube), Kick or Discord through OAuth; the
  verified IDs become linked identities, replacing password linking for viewers.
- Live updates over WebSocket or SSE.
- Sprite view of the hero and the world, plus sheet, inventory, map and
  leaderboards.
- Optionally embeds the streamer's player so watching can be verified.

### 4.5 Stream overlay

Spritewright renders heroes from the engine's event feed. Castwright triggers
(subs, raids) reach the engine as stream events.

### 4.6 Hosting

- **Self-hosted:** one binary plus Redis (or SQLite), Docker Compose, and a
  kustomize/Flux layout for a home cluster.
- **Hosted network:** multi-tenant worlds, a streamer dashboard for enrollment,
  a public API (no shared Redis access for third parties), and storage that suits
  many worlds (Postgres is the likely choice).

## 5. Work items

Each maps to one issue.

**Phase 0: foundation**
1. Repo foundation: module path, AGPL, README, this brief.
2. Bootstrap claude-project-kit (on Aaron's machine).
3. CI and releases, matching the other castwright Go repos.
4. Public package layout and own message types (drop the annoybots engine
   dependency).

**Phase 1: engine redesign**
5. World (tenant) ID through the state schema.
6. Pluggable presence sources.
7. Rulesets: `classic` and `stream`, including stream-event hooks.

**Phase 2: platforms**
8. Twitch adapter and chatters presence.
9. YouTube adapter.
10. Kick adapter.
11. Discord and IRC adapters.

**Phase 3: play client**
12. OAuth sign-in and identity linking.
13. Live game API (WebSocket or SSE).
14. Sprite web client with tab heartbeat and embedded player.

**Phase 4: on stream**
15. Spritewright overlay integration.
16. Castwright plugin and trigger events.

**Phase 5: hosting**
17. Self-host packaging (binary, Compose, k8s/Flux).
18. Hosted network: multi-tenant worlds, streamer dashboard, public API.

**Research**
19. Watch detection and anti-abuse.
20. Sprite art: source, licensing and style.

## 6. Open questions

1. Chatwright as the chat layer, or adapters in questwright?
2. Storage: Redis stays for self-hosting; Postgres or Redis for the hosted
   network?
3. How strict should watch detection be (section 4.2)?
4. Does `classic` mode stay supported long-term, or only as a migration path?
5. Sprite art: commission, open asset packs, or generated?
6. Hosted network pricing, and how it ties into licensewright / Patreon.
