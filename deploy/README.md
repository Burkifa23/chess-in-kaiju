# Deploying Chess in Kaiju

This runs the server on any Linux VPS with Docker, behind [Caddy](https://caddyserver.com).

Caddy gets and renews a Let's Encrypt certificate and terminates TLS for both ways in:

| who | connects to | Caddy forwards to |
|-----|-------------|-------------------|
| browsers / WebSocket clients | `wss://chess.example.com/ws` | server :7778 |
| the desktop client | `chess.example.com:7443` (TLS over TCP) | server :7777 |

Stock Caddy only proxies HTTP and WebSocket. The image here is built with the
[`caddy-l4`](https://github.com/mholt/caddy-l4) module, which adds TLS for the raw TCP port.

## 1. Before you start

- A VPS with Docker Engine and the compose plugin (`docker compose version`).
- A domain name with an **A record** (and AAAA for IPv6) pointing at the VPS.
- Ports **80, 443 and 7443** open in the VPS firewall. Let's Encrypt needs port 80 to issue the certificate.

## 2. Configure and start

```bash
git clone <this repo> chess && cd chess/deploy   # the server needs no submodules
echo "CHESS_DOMAIN=chess.example.com" > .env
docker compose up -d --build
docker compose logs -f caddy      # wait for "certificate obtained successfully"
```

The server keeps everything in the `chess-data` volume:
- `games.wal`, the crash-recovery log of games in progress;
- `chess.db`, the SQLite database of players, ratings and finished games.

Both hold session tokens or password hashes, so treat the volume as secret.

## 3. Connect

- **Desktop client:** set `KAIJU_CHESS_ADDR=chess.example.com:7443` and `KAIJU_CHESS_TLS=1`, then start it.
  The TLS option arrives with milestone 3's client integration; until then the client speaks plain TCP only.
- **WebSocket:** `wss://chess.example.com/ws` with subprotocol `chess.json` or `chess.cbor`.

## 4. Operate

| task | command |
|------|---------|
| update | `git pull && docker compose up -d --build` (games in progress survive the restart) |
| logs | `docker compose logs -f server` |
| stop | `docker compose down` (the volumes stay) |
| **back up the database** | `docker compose run --rm --no-deps server -backup=/data/backup-$(date +%F).db` then `docker compose cp server:/data/backup-$(date +%F).db .` |

`-backup` uses SQLite's `VACUUM INTO`, so the copy is consistent even while the server keeps running.
Don't copy `chess.db` by hand while the server runs. In WAL mode the newest commits are still in
`chess.db-wal`, and a plain file copy can miss them or catch a half-written page.

### Player addresses

Every connection reaches the server from Caddy. So Caddy passes on each player's real address:
- a PROXY protocol v2 header on the TCP port;
- `X-Forwarded-For` on the WebSocket.

The server believes these only from the networks given by `-trusted-proxies`. `docker-compose.yml` sets that to
Docker's private ranges, which is safe because the server's ports are not published.
Login rate limits depend on it: without the real addresses, all players would share one limit.
If you run the server without Caddy, leave `-trusted-proxies` empty.

## Without Caddy: plain TCP

If ports 80 and 443 already belong to another site on the VPS, run the server alone on port 7777:

```bash
cd deploy && docker compose -f docker-compose.tcp.yml -p chess up -d --build
```

Players set `KAIJU_CHESS_ADDR=<vps-ip>:7777` (no `KAIJU_CHESS_TLS`). Nothing is encrypted, so logins
travel in the clear: fine for a demo, not for real passwords. Other sites' containers are untouched.

## 5. Check the latency target

The PRD's goal is a move round trip under **50 ms globally**. Measure it from a machine in another region:

```bash
go run ./cmd/loadclient -addr chess.example.com:7443 -tls -players 200 -duration 2m
# or through the WebSocket path:
go run ./cmd/loadclient -ws wss://chess.example.com/ws -players 200 -duration 2m
```

It prints, for example, `200 players, 23511 moves in 2m0s: p50 41ms, p99 47ms`.
The p99 should stay under 50 ms. Most of it is network distance: the same tool reports about 0.5 ms locally.

## What was verified without Docker

The development machine has no Docker, so the image build and `docker compose` themselves were not run there.
Everything they contain was checked:
- The static Linux server binary cross-compiles (`CGO_ENABLED=0 GOOS=linux`).
- This `Caddyfile` passes `caddy validate` with the real `caddy-l4` modules.
- A local copy of the same setup (Caddy with `caddy-l4`, its internal CA standing in for Let's Encrypt)
  was played through end to end with `loadclient`, over both TLS TCP and `wss://`.
