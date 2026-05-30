# ts-restic-buddy

A Tailscale-first restic REST backend for buddy backups.

The server runs as a tsnet node, enables Tailscale Serve HTTPS for the configured hostname, identifies callers with Tailscale identity, and stores each caller's repositories in a separate quota-controlled namespace. Restic still provides client-side repository encryption, so the buddy hosting this service stores encrypted restic repository objects rather than plaintext files.

## Model

- Transport: Tailscale/WireGuard through a tsnet listener.
- Tailscale Serve: HTTPS on the configured Serve hostname, proxying to an internal loopback listener.
- Storage encryption: restic client-side encryption. Keep the restic password with the backup owner, not the buddy.
- Authentication: Tailscale identity. No HTTP basic auth is required.
- Authorization: per-login policy from `config.json`.
- Quotas: enforced per Tailscale login across all repositories owned by that login.
- Safety: append-only mode is enabled by default. It allows normal backups and lock cleanup, but denies overwrites, snapshot deletes, index deletes, pack deletes, and repository deletes.

## Run

```sh
cd ts-restic-buddy
cp config.example.json config.json
go run ./cmd/ts-restic-buddy -config config.json
```

The first run will ask you to authenticate the tsnet node unless you provide an auth key:

```sh
TS_AUTHKEY=tskey-auth-... go run ./cmd/ts-restic-buddy -config config.json
```

Then share the `restic-buddy` Tailscale device with your backup partner, or allow them through your tailnet policy.

Tailscale Serve is enabled by default and requires Tailscale HTTPS to be enabled for the tailnet. Set `serve.hostname` to the node's Tailscale DNS name, either as a short hostname like `restic-buddy` or the full MagicDNS name shown by Tailscale.

Opening the bare Serve URL in a browser shows a small dashboard with identity, quota, mode, repository URLs, and detected repositories.

## Docker

Build and run with Docker Compose:

```sh
cd ts-restic-buddy
cp config.docker.example.json config.docker.json
docker compose up --build
```

For unattended enrollment, create an ephemeral or reusable auth key in Tailscale and pass it through the environment:

```sh
TS_AUTHKEY=tskey-auth-... docker compose up -d --build
```

The compose file does not publish a host port. The service enables Tailscale Serve on its embedded Tailscale node, so clients should connect through the HTTPS Serve hostname:

```sh
export RESTIC_REPOSITORY='rest:https://restic-buddy.your-tailnet.ts.net/laptop'
```

The direct `http://restic-buddy:8000/...` tsnet listener remains available inside Tailscale as a fallback.

Persistent Docker volumes are used for both tsnet identity state and restic repository data:

```text
ts-restic-buddy-state -> /var/lib/ts-restic-buddy/state
ts-restic-buddy-data  -> /var/lib/ts-restic-buddy/data
```

## Restic client

On the backup owner's machine:

```sh
export RESTIC_PASSWORD='use-a-real-long-random-password'
export RESTIC_REPOSITORY='rest:https://restic-buddy.your-tailnet.ts.net/laptop'

restic init
restic backup ~/Documents ~/Pictures
restic snapshots
```

Each Tailscale login gets its own namespace, so `friend@example.com` using `/laptop` and `you@example.com` using `/laptop` are different repositories on disk.

## Config

```json
{
  "hostname": "restic-buddy",
  "state_dir": "./state/tsnet",
  "data_dir": "./data",
  "listen_addr": ":8000",
  "serve": {
    "enabled": true,
    "hostname": "restic-buddy",
    "https_port": 443
  },
  "default_quota": "100GiB",
  "append_only": true,
  "allow_unknown_users": true,
  "allow_repository_delete": false,
  "users": {
    "friend@example.com": {
      "quota": "500GiB"
    }
  }
}
```

Set `"allow_unknown_users": false` when you want a strict allowlist. Use `"quota": "unlimited"` for a trusted user with no server-side cap.

`serve.hostname` defaults to `hostname` when omitted. Set `"serve": { "enabled": false }` to disable Tailscale Serve and use only the direct `listen_addr` listener.

## Layout

Data is stored under:

```text
data/users/<tailscale-login-slug>/<repo>/
```

For example:

```text
data/users/friend_at_example.com-a1b2c3d4e5f6/laptop/
```

The repository uses restic's local layout for stored objects, including `data/<prefix>/<pack-id>` for data packs.

## Maintenance

Append-only mode means compromised clients cannot prune old snapshots or delete packs through this API. To prune, temporarily disable append-only for that user during a maintenance window, run `restic forget --prune`, then re-enable append-only.

Check identity and quota usage from inside Tailscale:

```sh
curl http://restic-buddy:8000/-/whoami
```

Or through Tailscale Serve:

```sh
curl https://restic-buddy.your-tailnet.ts.net/-/whoami
```
