# Self-hosting questwright

One server, one Redis, one config file. This gets you from nothing to a running
world with Docker Compose, then covers a Kubernetes cluster, HTTPS, backups and
upgrades.

What the config *means* — worlds, rulesets, adapters, sign-ins — is in
[idlerpg.md](idlerpg.md#running-questwright). This page is about keeping it
running.

- [With Docker Compose](#with-docker-compose)
- [On a cluster](#on-a-cluster)
- [Behind HTTPS](#behind-https)
- [The secrets key](#the-secrets-key)
- [Using Postgres](#using-postgres)
- [Backups](#backups)
- [Upgrades](#upgrades)

Each release publishes an image for amd64 and arm64:
`ghcr.io/castwright/questwright`. Compose and the cluster setup both pin the
version they came with.

## With Docker Compose

You need Docker Engine 25 or newer, with Compose and git.

```bash
git clone https://github.com/castwright/questwright.git
cd questwright/deploy/compose
cp .env.example .env
```

Fill in two values in `.env` — anything your config doesn't use can stay empty:

```bash
openssl rand -base64 32   # QUESTWRIGHT_SECRETS_KEY
openssl rand -hex 32      # QUESTWRIGHT_ADMIN_TOKEN
```

Put a copy of the first one somewhere that isn't this machine.
[Here's why](#the-secrets-key). Then start it:

```bash
docker compose up -d --wait
curl http://127.0.0.1:8080/healthz
```

That prints `ok`, and the world is at <http://127.0.0.1:8080/w/default/>. It's
empty. Make the first hero from your terminal — `!rpg` joins, Ctrl-D leaves:

```bash
docker compose run --rm questwright --console default --nick you
```

That's a second server on the same world, so use it to try things out, not
while people are playing.

**Adding chat.** `deploy/compose/questwright.yaml` is your config. Bind a channel
in it, put any secrets it names in `.env`, and recreate the server:

```bash
docker compose up -d --force-recreate questwright
```

Compose doesn't notice a change inside a mounted file, which is what the
`--force-recreate` is for. IRC and Discord work from here. Twitch, YouTube and Kick
need a sign-in, and that needs [HTTPS](#behind-https) first.

**Running your own changes.** To build the image from your checkout instead of
pulling one:

```bash
docker compose -f compose.yaml -f compose.build.yaml up -d --build --wait
```

**When something's off:** `docker compose logs questwright`. A typo in the config
stops the server with the line it's on.

What you get:

- The server and Redis both run without root, on read-only filesystems. Redis's
  volume is the only thing written to.
- The port is open to this machine only. Docker's published ports go around most
  host firewalls, so opening it to the world by accident is easy. Put a proxy in
  front instead.
- `/healthz` says the server is up. It doesn't check Redis or your chat
  connections — those show up in the logs.

## On a cluster

`deploy/kustomize/base` is the server, a Redis with a 1 GiB volume, and their
Services. `deploy/kustomize/example` is an overlay to copy.

**It's one replica, and it has to stay one.** Who's online lives in the server's
memory, not in Redis. Two copies would disagree about it, and both would sign in to
chat. The Deployment uses `Recreate` for the same reason — an upgrade is a few
seconds of downtime, not an overlap.

1. **Copy `deploy/kustomize/example`** into the repo your cluster runs from. In
   `kustomization.yaml`, point the base at a release instead of `../base`:

   ```yaml
   resources:
     - namespace.yaml
     - https://github.com/castwright/questwright//deploy/kustomize/base?ref=<tag>
   ```

   The base from a release runs that release's image. `config.yaml` is your
   questwright config. Changing it rolls the pod.

2. **Make the Secret.** The base expects one called `questwright-secrets`. Its keys
   become the environment variables your config names, so platform secrets go here
   too. `REDIS_PASSWORD` is the one it can't start without:

   ```bash
   kubectl apply -f namespace.yaml
   kubectl -n questwright create secret generic questwright-secrets \
     --from-literal=REDIS_PASSWORD="$(openssl rand -hex 32)" \
     --from-literal=QUESTWRIGHT_SECRETS_KEY="$(openssl rand -base64 32)" \
     --from-literal=QUESTWRIGHT_ADMIN_TOKEN="$(openssl rand -hex 32)"
   ```

3. **Apply it**, from your copy of the overlay:

   ```bash
   kubectl apply -k .
   kubectl -n questwright rollout status deployment/questwright
   kubectl -n questwright port-forward service/questwright 8080:80
   ```

   The world is at <http://127.0.0.1:8080/w/default/> while that last one runs.

Changing the Secret doesn't restart anything. Changed a platform secret? Run
`kubectl -n questwright rollout restart deployment/questwright`. Changed
`REDIS_PASSWORD`? Restart `statefulset/questwright-redis` first, then the server.

### With your own image

Go cross-compiles, so any machine can build for both CPUs. Building for two at
once needs a builder that can — `docker buildx create --use` makes one:

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  -t registry.example/questwright:dev --push .
```

Then swap it in from your overlay's `kustomization.yaml`:

```yaml
images:
  - name: ghcr.io/castwright/questwright
    newName: registry.example/questwright
    newTag: dev
```

### With Flux

Commit the overlay and point a Flux `Kustomization` at it. Keep the Secret in the
same repo, encrypted with SOPS, rather than making it by hand:

```yaml
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: questwright
  namespace: flux-system
spec:
  interval: 10m
  path: ./apps/questwright        # where your copy of the overlay lives
  prune: true
  sourceRef:
    kind: GitRepository
    name: flux-system
  decryption:
    provider: sops
    secretRef:
      name: sops-age
```

Flux puts the replica count back if you scale by hand, so suspend it before a
[backup](#backups): `flux suspend kustomization questwright`, and `resume` after.

## The front page

The server's own address opens on a page that says what the game is, how to join, and
where the world is. There's nothing to set up. Which worlds it shows depends:

- **One world in your config** — it links straight there, and names the channels it
  plays with.
- **Several** — it only lists them if [`http.public_api`](public-api.md) is on, because
  then anyone can look them up anyway. Otherwise it explains the game and names nobody.
- **Worlds streamers made at [`/studio`](hosted-network.md)** follow the same rule. With
  the public API off, sharing the link is up to them.

**Live now** is a separate list: your own stream if its world is on the page, and every
streamer who's on air and [said yes to being listed](hosted-network.md#being-found).

## Behind HTTPS

Sign-ins need it — platforms want an `https://` redirect URL — and Kick only
delivers chat to a public HTTPS address. Any reverse proxy will do. Tell
questwright about it:

```yaml
http:
  addr: ":8080"
  public_url: "https://questwright.example"
  trust_forwarded: true
```

- **`public_url`** is the address people type. Redirects are built from it, and
  so are the redirect URLs you register with each platform:
  `<public_url>/connect/callback` and `<public_url>/login/callback`, plus
  `<public_url>/studio/callback` if you [host other people's streams](hosted-network.md).
- **`trust_forwarded`** counts viewers by the last address in `X-Forwarded-For`
  instead of the proxy's own. Each address gets 20 live streams, so without it
  all your viewers share 20. The [public API](public-api.md)'s limit works the same
  way. Turn it on only behind a proxy: with nothing in
  front, anyone can send that header.
- **One proxy, not two.** Only the last address counts. With a CDN or a tunnel in
  front of your proxy, the last address is the CDN's, and you're back to sharing 20
  — have the inner proxy pass on the real client address.
- **The proxy mustn't buffer.** The play page stays live over one long response
  from `/w/<id>/api/stream`. A proxy that saves responses up until they're done
  leaves the page frozen. questwright sends a keep-alive every 15 seconds, so idle
  timeouts need to be longer than that.

**Caddy** gets a certificate on its own and doesn't buffer event streams. This is
the whole Caddyfile:

```
questwright.example {
	reverse_proxy 127.0.0.1:8080
}
```

**nginx** buffers by default, but questwright asks it not to with an
`X-Accel-Buffering: no` header. Don't turn that off with `proxy_ignore_headers`.
Inside your HTTPS `server` block:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
```

**On a cluster**, route your Ingress or Gateway to the `questwright` Service on
port 80. Whatever runs it has to see real client addresses for `trust_forwarded` to
mean anything — for a `LoadBalancer` Service that's usually
`externalTrafficPolicy: Local`.

To check for buffering, watch the stream through the proxy. The first line should
show up at once, and an `event: ping` every 15 seconds:

```bash
curl -N https://questwright.example/w/default/api/stream
```

## The secrets key

`QUESTWRIGHT_SECRETS_KEY` encrypts every sign-in questwright stores: the bot
accounts, and each streamer's channel. **Lose it and they're all unreadable** — you
sign the bots in again, and so does every streamer. Heroes and accounts aren't
encrypted with it, so those survive.

- Keep a copy away from the server, in a password manager or wherever your other
  secrets live.
- Don't keep it next to the backups. Together they're a working login for every
  connected channel.
- Changing it is the same as losing it. There's no rotation yet.

## Using Postgres

Redis is the right answer for one streamer. Postgres is for hosting a lot of
worlds, or for when you already run one and back it up. Give questwright a database
of its own:

```sql
CREATE ROLE questwright LOGIN PASSWORD 'something-long';
CREATE DATABASE questwright OWNER questwright;
```

The URL has the password in it, so it goes in the environment and the config names
the variable:

```yaml
store:
  postgres_url_env: "QUESTWRIGHT_POSTGRES_URL"
```

```bash
QUESTWRIGHT_POSTGRES_URL=postgres://questwright:something-long@db.example/questwright?sslmode=verify-full
```

That line goes in `.env` with Compose, or in the `questwright-secrets` Secret on a
cluster. Both setups still start their own Redis, and wait for it — it just sits
there empty.

- **Percent-encode the password** if it has special characters: `/` is `%2F`, `@`
  is `%40`. `openssl rand -hex 32` makes one that doesn't need it.
- **Set `sslmode=verify-full`** if the database is on another machine. Without it
  the connection falls back to plain text when the server doesn't offer TLS.
- **The tables make themselves.** They're created and upgraded when the server
  starts, in a schema called `questwright`. Sharing a database is fine — the role
  needs `CREATE` on it the first time.
- **Keep it close.** The game makes a few calls per hero every tick, one after
  another, so a slow link to the database shows up as slow ticks.
- **It has to be up first.** The server exits if it can't reach Postgres when it
  starts. If Postgres goes away later, what the game tries to save in the meantime
  is lost, and it picks up again when Postgres is back.
- **It's still one server.** Who's online isn't in Postgres either.

There's no moving an existing world over from Redis or SQLite yet.

## Backups

This is for Redis. With Postgres, use `pg_dump` — the server can keep running:

```bash
pg_dump --format=custom --schema=questwright "$QUESTWRIGHT_POSTGRES_URL" > questwright.dump
```

To restore, stop the server first:

```bash
pg_restore --clean --if-exists --dbname="$QUESTWRIGHT_POSTGRES_URL" questwright.dump
```

Everything questwright knows is in Redis: heroes, accounts, sessions and the
encrypted sign-ins. Your config and the secrets key aren't in there, so back those
up on their own.

Redis runs append-only, so its whole state is one directory. Stop the server so
nothing's writing, copy the directory out, start the server again.

**Compose**, from `deploy/compose`:

```bash
docker compose stop questwright
docker compose exec -T redis tar -czf - -C /data appendonlydir > questwright-backup.tar.gz
docker compose start questwright
```

To restore, over whatever's there now:

```bash
docker compose stop questwright
docker compose exec -T redis rm -rf /data/appendonlydir /data/dump.rdb
docker compose exec -T redis tar -xzf - -C /data < questwright-backup.tar.gz
docker compose restart redis
docker compose up -d --wait
```

**On a cluster** (suspend Flux first, if you use it):

```bash
kubectl -n questwright scale deployment/questwright --replicas=0
kubectl -n questwright exec questwright-redis-0 -- tar -czf - -C /data appendonlydir > questwright-backup.tar.gz
kubectl -n questwright scale deployment/questwright --replicas=1
```

And to restore:

```bash
kubectl -n questwright scale deployment/questwright --replicas=0
kubectl -n questwright exec questwright-redis-0 -- rm -rf /data/appendonlydir /data/dump.rdb
kubectl -n questwright exec -i questwright-redis-0 -- tar -xzf - -C /data < questwright-backup.tar.gz
kubectl -n questwright delete pod questwright-redis-0
kubectl -n questwright rollout status statefulset/questwright-redis
kubectl -n questwright scale deployment/questwright --replicas=1
```

`docker compose down` keeps the volume. `docker compose down -v` deletes it, and
every hero with it.

## Upgrades

Read the [changelog](../CHANGELOG.md), take a backup, then move to the new tag.

**Coming from 0.49 or older, with YouTube?** The server no longer checks for your
broadcast every minute. It waits to be [told you're live](idlerpg.md#youtube). To keep the
old behavior, set `discover_interval: 1m` on the YouTube adapter. That costs up to 1,440
checks a day per channel.

**Compose:**

```bash
git fetch --tags
git checkout <tag>
docker compose up -d --wait
```

If you've edited `questwright.yaml`, commit it to a branch of your own or keep it
outside the checkout and change the path in `compose.yaml` — otherwise git
stops the checkout when a release touches the same file.

**On a cluster:** change the base's `?ref=` in your overlay. The image version
comes with it.

A release's image shows up a few minutes after its tag. If the pull fails right
after a release, give it ten.

Either way the server is gone for a few seconds. Everyone's hero is safe in Redis,
and viewers come back online by themselves as their tabs reconnect and chat
moves again.

To go back, check out the old tag and restore the backup you took. An older server
hasn't been tested against data a newer one wrote.
