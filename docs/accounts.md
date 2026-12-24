# Accounts & cross-network identity

The same person shows up under different names on different platforms — a
Twitch login, a Discord handle, a YouTube channel, an IRC nick. Accounts tie
those together so the game sees **one player**, with one hero per world,
wherever they type `!rpg` or keep the play tab open.

Unlinked, you're tracked per platform. Linked, every platform drives the same hero.

## How identity is resolved

Every chat message resolves to a key:

- On **Twitch, YouTube, Kick and Discord** it's the platform and your stable
  user ID — `twitch|12345678`, `youtube|UC…`. Two adapters on the same platform
  agree, and so does a web sign-in with that platform.
- On **IRC** (and anything else) it's the network and your services account if
  the server verifies one, else your nick — `libera|bob`.

If that identity is linked to an account, the account wins. Your hero lives
under the account's key.

That key is private. Public pages, the live API and chat show a hero's ID instead,
and one name: the chat name of whichever account named the hero first. It doesn't
change when you talk on another platform, so nobody can tell from it which accounts
are yours. Your sheet is still your sheet, though — play the same hero in two chats
and someone comparing level and gear can work it out.

## Signing in on the web

When the server has `login:` configured, viewers sign in at `/login` with the
platform they watch on. No password, nothing to install.

- **First sign-in** makes an account keyed by that identity. A hero you
  already grew in that platform's chat is yours straight away.
- **Signing in with another platform** while signed in links it to the same
  account.
- **An identity that's already on someone else's account** (one with other
  identities, or a password account) can't be pulled over. Proving one
  identity doesn't prove the rest.

### When both sides have heroes

Linking two identities that each have a hero in the same world means one has
to go. The side with more total levels stays; the other side's heroes
**retire** — off the leaderboards, out of their guild, offline. Nothing is
deleted: [unlink](#unlinking) the identity a hero was retired with and play from it in chat
again, and the hero is back on the leaderboard at the level it had. Its guild
doesn't come with it.

Before anything retires, the page lists exactly which heroes (world and level)
and asks you to confirm. If either side levels up while the confirm page sits
open, the link is refused and you start again, so you never retire something
you didn't see. If a world can't be checked for heroes, nothing's linked until
it can.

## IRC: link by code

IRC has no OAuth. Sign in on the web, press **Get a link code**, then DM the bot
from IRC:

```
!link k3m9p2xa
```

Codes work once, for 10 minutes. If your IRC nick already has a hero that
would retire, the bot says which and asks you to repeat it with `confirm`:

```
!link k3m9p2xa confirm
```

## Password accounts (older setup)

Before web sign-in, accounts were made in chat with a password. With `login:`
configured, `!register` no longer makes new accounts — it points people at
`/login`. Existing password accounts keep working.

### Removing the password

Whoever knows an account's password can link themselves to it, however often you
unlink them. Once you can sign in on the web you don't need it: press **Remove the
password** at `/login`. The page lists who's on the account and asks first.

- **It doesn't unlink anybody.** To get someone out for good, unlink them and remove
  the password.
- **You have to be signed in with something on the account.** That's what proves
  there's still a way in. An account nobody has signed in to on the web — IRC nicks
  only, say — keeps its password until somebody links a platform that can.
- **IRC nicks stay linked and keep playing,** but they can't sign in on the web. If
  one's unlinked later, it needs a [link code](#irc-link-by-code) to come back.
- **It's gone for good.** You can't set another one, and nobody else can register the
  name.

| Command (DM the bot) | What it does |
|---|---|
| `!link <code> [confirm]` | Link this identity to the account that made the code on the web. |
| `!register <name> <password>` | Make a password account (only when web sign-in isn't configured). |
| `!link <name> <password>` | Link this identity to a password account. |
| `!whoami` | Show which account this identity resolves to. |
| `!unlink` | Detach this identity from its account. See [Unlinking](#unlinking). |

## Unlinking

Press **Unlink** next to the identity at `/login`. The page says what goes with it —
the hero it plays next, the browsers it signs out, any channel or world it runs on
a [hosted network](hosted-network.md#who-owns-a-channel) — and asks before it does
anything. If any of that changes before you confirm, it asks again. On IRC or
Discord you can also DM the bot `!unlink` from the identity that's leaving. That one
doesn't ask.

The account and its heroes stay with whoever's left on it, and the one that leaves
can't get back in: not in chat, not by signing in on the web, not through a browser
it had already signed in with. Link codes it made stop working, and so does the
account's [stream token](hosted-network.md#your-overlay-token) — it could have a
copy. That goes for `!unlink` too. If you still stream there, make a new token.

- **It plays on its own again.** If it had a hero to itself before it was linked,
  that's the one it gets — including one it was left alone with when everybody else
  unlinked. Password accounts don't count: those are open to anyone with the password.
- **If the account started with it,** the hero it grew is the account's now, so it
  starts a new one. To keep the hero with that identity, unlink the *others*
  instead.
- **The only identity on an account can't leave.** Nobody could ever sign in to that
  account again. If it has a password somebody could, so there `!unlink` works, but
  the web page still won't.
- **A password is still a way in.** Whoever knows a password account's password can
  `!link` back to it, even after unlinking. To stop that,
  [remove the password](#removing-the-password). It also stops once the account is
  merged into another one: the password doesn't come along, so get a code on the web.
- **Linking again** works like the first time, from either side.

## Where it's stored

Accounts and sessions are global — one store for every world. Use SQLite
(`store: {sqlite_path: …}`), Redis (`store: {redis_addr: …}`) or Postgres
(`store: {postgres_url_env: …}`) for anything you want to keep; with
`store: memory` they reset on restart.

Sessions are server-side: the browser holds a random ID in an `HttpOnly`,
`SameSite=Lax` cookie (and `Secure` when `public_url` is https), and the store
holds only its SHA-256. They last 30 days from last use. Every form post needs
the session's CSRF token.
