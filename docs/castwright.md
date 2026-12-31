# Castwright: tips and going live

**This one's optional.** Questwright doesn't need Castwright. On OBS or anything else,
read [Streaming with OBS](obs.md) instead.

Subs, cheers, raids and Super Chats reach the game on their own. Tips don't —
they go through Streamlabs, StreamElements or Ko-fi, and Questwright never hears
about them. Castwright does. This plugin passes them on, and each tip helps
[one random online hero](live-api.md#tips).

It also says when you go live. YouTube never tells Questwright that, so without it
[YouTube chat](idlerpg.md#youtube) wouldn't get picked up.

That's all it forwards. The rest already comes in through chat, and sending it
twice would reward it twice.

## What you need

- Castwright, with your tip service connected to it.
- A world on the `stream` ruleset, and a stream token for it. On your own server
  that's [`stream_token_env`](live-api.md#heroes-for-a-stream-overlay). On someone
  else's, make one at [`/studio`](hosted-network.md#your-overlay-token).

## Install it

1. Download the [release](https://github.com/castwright/questwright/releases)
   for the machine Castwright runs on. Get the same version as your server, or
   close to it.
2. Make a folder called `questwright` in Castwright's plugins folder, and copy
   `questwright-castwright` (`.exe` on Windows) and `castwright-plugin.toml`
   into it. The folder has to have that name.

   | | Plugins folder |
   |---|---|
   | Linux | `~/.config/castwright/plugins/` |
   | macOS | `~/Library/Application Support/castwright/plugins/` |
   | Windows | `%APPDATA%\castwright\plugins\` |

3. Tell it where your world is — next section.
4. In Castwright's plugin manager, rescan and enable **Questwright tips**. It
   asks for two permissions: `events:read` for tips, and `state:read` to hear that
   you're live.

To update, replace both files and rescan. Castwright turns the plugin away if
the two are from different versions.

**Coming from 0.49 or older?** `state:read` is new, so Castwright holds the plugin
until you approve it — and no tips come through while it waits. Don't want to grant
it? Leave it out and tips still work.

## Settings

They live in their own folder, so an update doesn't touch them:

| | Settings file |
|---|---|
| Linux | `~/.config/questwright/castwright.yaml` |
| macOS | `~/Library/Application Support/questwright/castwright.yaml` |
| Windows | `%APPDATA%\questwright\castwright.yaml` |

```yaml
url: https://quest.example.com/w/default   # the world that gets the tips
token_file: stream-token                   # a file next to this one
```

Put the world's stream token in `stream-token`, nothing else in it, and keep the
file to yourself (`chmod 600`). Restart the plugin after changing either file.

`url` has to be `https://`, unless the server is on the same machine. Plain
`http://` would send the token across the network for anyone to read.

## Is it working?

Look at the plugin's log in Castwright's plugin manager. On start it tries the
address and the token without sending a tip:

| Log | |
|---|---|
| `Questwright is ready for tips` | You're set. |
| `can't reach Questwright yet` | The server's down, or `url` is wrong. |
| `Questwright refused the token` | `stream-token` doesn't match the server's. |
| `told Questwright the stream has started` | It heard you go live. |
| `Castwright didn't grant state:read` | Tips work. Going live isn't passed on. |
| `no tips endpoint there` | No such world, or it has no stream token. |

If the plugin won't stay up at all, the last line of the log says why — usually
a missing settings file.

Castwright's **test tips don't count**. They're skipped on purpose, so trying an
alert on air doesn't hand somebody a level.

## What happens to a tip

- **It counts once.** The world remembers each tip's ID, so a resend changes
  nothing.
- **Your donors stay out of it.** The plugin sends the tip's ID, time and
  amount. No name, no message.
- **Dollars only.** Castwright doesn't convert currencies, so a tip in anything
  but US dollars counts as the smallest one.
- **Refunds are ignored.** A refund doesn't help anyone, and the original tip
  isn't taken back.
- **A dropped connection is fine, for 10 minutes.** If the server's unreachable
  the plugin keeps trying, and if the plugin restarts it asks Castwright what it
  missed. Past 10 minutes a tip is old news and gets dropped.
