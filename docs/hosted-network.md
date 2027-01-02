# Hosting other people's streams

One questwright server can play in a lot of chats. Streamers connect their own
channels at `/studio` — no config edits, no restart — and either share one world
or get their own.

Running the server? Start here. Streaming on someone else's? Skip to
[For streamers](#for-streamers).

## For the operator

### Turn it on

You need [HTTPS](self-hosting.md#behind-https), a
[store that lasts](self-hosting.md), and an app on each platform you're offering:
Twitch, YouTube, Kick, or any of them. Discord and IRC aren't on the list because
they've no sign-in that proves whose channel it is. Those still go in the config.

```yaml
network:
  enrollment: invite       # off (the default), invite or open
  shared_world: everyone   # the world streamers join unless they want their own
  max_worlds: 20           # how many worlds of their own they can have, all told
  max_channels: 90         # how many channels on each platform, yours included
  contact:                 # who to ask for an invite; leave it out and it's "whoever runs this server"
    name: Ann on Discord
    url: "https://discord.gg/…"   # or mailto:, or leave it out. Anyone can see it
```

1. Put each platform under `adapters`, `connections` and `login`. `/studio` only
   offers the ones with all three: somewhere to play, a way to grant access, and
   a way to sign in. With two adapters for one platform, streamers go on the first.
2. Add a third redirect URL to each platform's app:
   `<public_url>/studio/callback`. It goes next to `/connect/callback` and
   `/login/callback`.
3. Connect the bot accounts at [`/connect`](idlerpg.md#connecting-accounts), if you
   haven't. The bot is the one doing the talking in everyone's chat.
4. Restart. The server makes the shared world itself, with the `stream` ruleset.

Pick an ID you like — it's in every link to the world, and naming another one later
starts an empty world beside it.

### Sharing your own world

Stream yourself? Name your own world from `worlds:` as the `shared_world`, and
everyone who joins plays in it with you. One hero, on your stream and on theirs.

```yaml
worlds:
  - id: live
    ruleset: stream        # it has to be a stream world
    channels:
      - {network: twitch, channel: you}

network:
  enrollment: open
  shared_world: live
```

- **Your heroes and links stay as they are.** It's the same world, with company.
- **The config still runs it.** Nobody can change its settings or take your channels out
  while the server's up.
- **Your channels count as one stream: yours.** Subs, raids and cheers on them help your
  viewers, and nobody else's chat hears about them.
- **Its `stream_token_env` only reaches your own viewers**, the same as
  [a streamer's token](#your-overlay-token).
- **Changed your mind?** Point `shared_world` somewhere else and the streamers who joined
  stop playing until you point it back or they join again. Nobody's moved for them, so
  tell them first.

The [front page](self-hosting.md#the-front-page) gets an **Add it to your channel**
button that goes to `/studio`, so that's the address to give people.

`off` takes `/studio` away, and that's all it does. Streamers who joined keep
playing, but they can't leave or change anything until it's back.

### Invites

With `enrollment: invite`, a streamer needs a code from you. Make them at
`/studio/invites`, with the same admin token as `/connect`.

- **A code lets one streamer in, once.** It's used up when their channel is
  connected, so a sign-in that fails or gets cancelled doesn't cost them the code.
- **You see it once.** Only a hash is stored. Lost it? Revoke that one and make
  another.
- **They run out** after 1, 7 or 30 days. Revoking one stops it straight away.
- **It's per streamer, not per channel.** Someone who's already in can add their
  YouTube without asking you again. Someone who's left needs a new code.

`open` lets in anyone with a channel: they press the button, sign in, and they're
playing. There's no approval step, so look in on
[who's there](#taking-a-streamer-out) now and then. `max_channels` is what stops it
growing past what the bot can hear.

### Taking a streamer out

`/studio/invites` also lists who's in, with a **Take out** for each of them. It works
with `open` too, just without the codes. It's what **Take it out** does on their own
page, for every channel they have here: the game leaves their chats, the access they
gave is deleted and cancelled with the platform, and a world of their own goes with
its last channel. Heroes stay.

They can't connect again until you press **Let them back in** on the same page, code or
no code. That goes by the platform's ID for them, and covers every platform they had
linked, so a new name doesn't help. A whole new Twitch account does.

### Hearing about it

Want to know when somebody signs up? Make a webhook for a private Discord channel
(channel settings → **Integrations** → **Webhooks**), put its address in an environment
variable, and name the variable:

```yaml
network:
  alerts_webhook_env: QUESTWRIGHT_ALERTS_WEBHOOK
```

You get a line when a streamer connects a channel, one when they take it out, and one
when the last place goes. Each has the channel's name, a link to it, its world and how
many places are left. Nobody gets pinged, whatever they call their channel.

The address is as good as a password: anyone who has it can post there. It stays out of
the config and the log. If Discord's down the sign-up goes through anyway, and the log
says the alert didn't.

### Limits

- **About 100 Twitch channels per bot.** Twitch allows
  [300 subscriptions on a connection](https://dev.twitch.tv/docs/eventsub/handling-websocket-events/),
  and the bot uses three per channel on its one connection. Twitch also
  [caps the chats an account can be in at 100](https://dev.twitch.tv/docs/chat/),
  though chats it moderates don't count. Past that, the
  extra channels don't hear their chat, which is why there's a limit:
- **`max_channels`** is how many channels each adapter plays in at most, 90 unless you
  say otherwise. Yours in the config count. At the limit `/studio` says sign-ups are
  full. Whoever's in can still reconnect, rename or switch worlds, and lowering it
  doesn't put anyone out.
- **YouTube's quota is shared.** Every channel spends from the one Google Cloud
  project while it's live. The more that are on at once, the less often each chat is
  read, and about five at once is what it can take.
  [The numbers](idlerpg.md#youtube) are worth a look before you offer it. Leave
  `discover_interval` off, or they'll all spend it off air too. Tell your YouTube
  streamers they have to [say when they're live](idlerpg.md#youtube).
- **Give a YouTube bot its own Google account.** When a streamer leaves, we ask Google
  to cancel their access, and Google cancels everything that account has allowed this
  server. If the bot is on the very channel that's leaving, we notice and don't ask. If
  it's on another channel of the same Google account — yours, most likely, if you stream
  too — we can't tell, and taking your channel out disconnects the bot as well.
  Connecting it again at `/connect` brings it back. The same goes for a channel in your
  config.
- **`max_worlds`** counts worlds that belong to streamers, not the shared one or
  yours. At the limit people can still join the shared world. `0` means everyone
  shares.
- **One server process.** Who's online, and who's halfway through signing up, is
  in its memory. A second one on the same store would undo the first one's work.
- **Ten tries a minute** per address, for connecting a channel and for the admin
  token. Behind a proxy, set
  [`trust_forwarded`](self-hosting.md#behind-https) or everybody shares those ten.

### Backups

It's all in the store: worlds, who's in them, invites, stream tokens (hashed) and
each streamer's grant (encrypted). [Back that up](self-hosting.md#backups) and
you've got everything but the [secrets key](self-hosting.md#the-secrets-key). Lose
the key and **every streamer has to connect again**, which is a lot of messages to
send. Keep a copy, somewhere other than the backups.

Restoring an old backup brings back streamers who've left since. Their access was
cancelled when they left, so the game can't hear them, but their channel stays on
the list until they take it out again.

### Who owns a channel

Whoever can sign in to it on the platform. questwright asks the platform which
channel a grant is for, and remembers the platform's own ID for that person — not
the questwright account they used.

- **Linking accounts** brings the channel along to the account that survives.
- **[Unlinking](accounts.md#unlinking) that platform account** takes the channel with
  it, along with any world made for it and that world's settings. The page lists them
  before you confirm. Whoever signs in with the platform account next runs them.
  Whoever stays on the old account doesn't.
- **Unlinking anything stops the account's stream tokens,** whether or not it ran a
  channel, since whoever left could have a copy. Whoever still streams from the
  account has to [make a new one](#your-overlay-token).
- **Nobody can take a channel over.** A channel only connects for the account its
  platform sign-in is linked to.
- **Renames** are fine. Connecting again moves the channel to its new name. If
  somebody else has the old name by then, they can have it — the platform says so.

A channel in your config is yours, and `/studio` won't touch it.

## For streamers

You need a Twitch, YouTube or Kick channel, and maybe an invite code from whoever
runs the server. Any streaming app will do, [OBS included](obs.md).

### Joining

1. Open `/studio` on their site and sign in with the account you stream on.
2. Pick where it plays:
   - **The shared world** — your viewers keep one hero across every streamer in it.
     Ten minutes in a stream that's new to them earns their hero some gold, once per
     streamer, and the hero sheet counts the streams they've played in. They have to be in
     the chat for it, not only have the game open.
     Boss fights and quests are everybody's.
   - **A world of your own** — heroes, bosses and settings that are just your
     community's. Viewers who already play on this server don't have to type `!rpg`
     again: they get a hero here, at level 0, when they turn up in your chat.
3. Put in your code, if it asks, then continue to the platform and allow access.

That's it. Type `!rpg` in your chat to check. The same page has a line to paste into a
panel or a chat command, telling your viewers how to join. On more than one platform? Link the
other account from the same page and connect that too: one channel per platform.

### Being found

**List my stream while I'm live** puts you on the front page's **Live now**, and under
**Also live** on the other worlds' play pages. The order's random, so everybody gets a
turn at the top. It's ticked when you sign up. Untick it there, or press **Take it off
the list** at `/studio` whenever you like.

That's about being promoted, not about being secret. A world's own play page still says
which streams play in it.

**On YouTube, say when you go live.** YouTube doesn't tell us, so your chat stays quiet
until something does. Going live on your own Twitch or Kick channel counts, if it's
connected in the same world. Otherwise, make a [stream token](#your-overlay-token) and send
[`POST /api/live`](live-api.md#going-live), or use [the plugin](castwright.md) if you're on
Castwright.
Another streamer going live doesn't count.

**Heroes level while their player's watching someone who's live.** Being in your chat
counts while you are, and not when you're off air. In the shared world they can go and
watch somebody else, and it's the same hero.

In the shared world, your subs, raids and cheers help your viewers, and nobody else's
chat hears about them. A viewer who's in two chats counts for the one they were last
seen in.

**Someone with the game open who isn't in a chat is a guess.** When just one streamer is
live, they count as that streamer's viewer, whoever they came for. So a sub of yours
can help somebody else's regular, by name in your chat, and one of theirs can help
yours. When several of you are live, they don't count for anybody.

### Without a bot in your chat

On Twitch and YouTube, tick **Keep the bot out of my chat** when you connect, or press **Keep it out
of my chat** at `/studio` later. The game stops reading your chat and never posts there.
Everything else goes on:

- **On Twitch** it knows when you're live, your subs and cheers still help your viewers,
  and it still sees who's on your viewer list.
- **On YouTube** your Super Chats and Super Stickers still help your viewers. New
  memberships don't: YouTube only tells us about those in chat. You still have to
  [say when you go live](#being-found), and a broadcast with its chat turned off isn't
  noticed. This spends far less of the [server's quota](idlerpg.md#youtube).

Your viewers play on the game's page instead — sign in, make a hero, and every button's
there. They won't hear about it from the bot, so put it in a panel or your own chat commands.
`/studio` has the words, link included. Founding a guild is the one thing that needs a
chat to type in.

### Settings

A world of your own has two:

- **Always live** — viewers in your chat or with the game open gain levels when you're
  off air too.
  Normally that only counts while you're streaming.
- **Strict** — Twitch viewers need the game open *and* a spot in your chat. Chat
  alone doesn't count.

They take effect as soon as you save. The shared world has neither here, since it isn't
any one streamer's.

### Your overlay token

Make a **stream token** at `/studio` and give it to your overlay or tip tool. It
works with the [overlay](live-api.md#heroes-for-a-stream-overlay),
[tips](live-api.md#tips) and [going live](live-api.md#going-live) endpoints. The page
shows you the first two addresses. The third is the same, ending in `/api/live`.

- In the shared world it only reaches **your** viewers. The overlay lists heroes in
  your chats, and a tip helps one of them. Someone who's in another streamer's
  chat too is on both overlays.
- You see it once. Making another replaces it.
- It can show that two chat accounts are the same person, so treat it like a
  password and keep it off screen.
- Given a copy to someone who shouldn't have it any more? Replace the token.
- [Unlinking](accounts.md#unlinking) anything from your account stops it, on the web
  or with `!unlink`. Make a new one and put it in your overlay and tip tools.

### Switching, renaming, leaving

- **Switching worlds:** connect again and pick the other one. Heroes don't move
  between worlds. They wait where they were, and a world of your own comes back
  with its heroes if you do. If you linked two accounts that each had a world, you
  have both: connecting a channel again keeps it in the one it's in.
- **New channel name:** connect again.
- **Leaving:** press **Take it out**. The game leaves your chat, and the access you
  gave is deleted here and cancelled with the platform. A world of your own goes
  with its last channel, and so does your token.

If the platform couldn't be reached, the page says so, and the server keeps trying for
a day. You can always cancel access there yourself: [Twitch](https://www.twitch.tv/settings/connections),
[Google](https://myaccount.google.com/permissions) or
[Kick](https://kick.com/settings/connections). On Google that ends everything you've
allowed this server to do, not just the channel. So if something else on the server
uses your YouTube channel, like its bot, we don't ask Google, and the page tells you.
