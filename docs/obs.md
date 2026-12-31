# Streaming with OBS

Questwright works with OBS, Streamlabs Desktop, Castwright, or whatever else you
stream with. It never talks to your streaming app. The game runs on a server and
hears about chat, subs, raids and cheers from the platforms themselves, so there's no
plugin and nothing to set up in OBS.

To play on somebody's server, sign in at their `/studio` and
[connect your channel](hosted-network.md#for-streamers). To run your own, start with
[self-hosting](self-hosting.md).

## What needs what

| | On OBS |
|---|---|
| Heroes, fights, loot, quests, the play page | Works. Nothing to install. |
| Subs, raids, cheers and Super Chats helping heroes | Works. Nothing to install. |
| Knowing when you're live on Twitch or Kick | Works. Nothing to install. |
| Knowing when you're live on YouTube | [One request](#youtube-going-live) when you start. |
| The game on screen | [A browser source](#the-game-on-screen). |
| Chatters walking around as their hero | [Spritewright and Chatwright](#heroes-walking-around), on your computer. |
| Tips from Streamlabs, StreamElements or Ko-fi | [One request per tip](#tips), from a tool of yours. |

## The game on screen

Add a **Browser** source and give it your world's play page, like
`https://example.com/w/default/`. At 1280 × 720 you mostly get the realm and its fights.
Make it about 1280 × 1100 and the feed fits underneath. It has a background of its
own, so it covers what's behind it.

It's signed out in there, and that's how you want it: nobody's account ends up on
stream.

## Heroes walking around

[Spritewright](https://github.com/castwright/spritewright) puts your chatters along the
bottom of the stream, and the ones who play look like their hero. In OBS it's a
see-through browser source. It gets chat from
[Chatwright](https://github.com/castwright/chatwright). Both run on your computer, and
neither one needs Castwright.

1. Set both up: [Spritewright with OBS](https://github.com/castwright/spritewright/blob/main/docs/setup.md#with-obs-standalone).
2. Get a stream token. On somebody else's server, make one at
   [`/studio`](hosted-network.md#your-overlay-token). On your own, it's
   [`stream_token_env`](live-api.md#heroes-for-a-stream-overlay).
3. Put your world's address and the token in
   [Spritewright's settings](https://github.com/castwright/spritewright/blob/main/docs/setup.md#questwright-heroes).

## YouTube going live

YouTube doesn't tell Questwright when you start. If you're live on Twitch or Kick as
well, and they're connected in the same world, that counts. Otherwise send
[`POST /api/live`](live-api.md#going-live) as you go live, from a script or a Stream
Deck button. On your own server,
[`discover_interval`](idlerpg.md#youtube) can check for you instead.

## Tips

Tips don't come through chat, so something has to pass them on:
[`POST /api/tips`](live-api.md#tips), once per tip. There's nothing ready-made for OBS
yet, so it takes a small script on your tip service's side. Skip it and everything else
still works.

On Castwright, [a plugin](castwright.md) does tips and going live for you. That's the
only thing here that's Castwright's alone.
