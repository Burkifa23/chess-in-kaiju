# Chess in Kaiju

Real-time multiplayer chess in Go:
- a zero-allocation bitboard engine and an alpha-beta AI, which also gives hints and analysis
- one goroutine per game room, with Fischer and delay clocks; checkmate, stalemate,
  threefold, fifty-move and insufficient-material draws
- a server that speaks TCP/JSON and WebSocket (JSON or CBOR), survives disconnects,
  and **restores games after a crash** from an append-only log
- compiled-in Go plugins that watch, record or veto games (PGN logging ships)
- player accounts with Glicko-2 ratings, rated matchmaking, game history and a leaderboard (SQLite)
- a Docker + Caddy deployment with automatic TLS, for the WebSocket and the desktop client's TCP port ([deploy/README.md](deploy/README.md))
- a native desktop client built on the [Kaiju Engine](https://github.com/KaijuEngine/kaiju)

```powershell
go test -short ./...                      # ~10 s, no setup beyond Go 1.26
go run ./cmd/kaiju-server                 # TCP :7777, WebSocket :7778/ws
```

- **[docs/BUILD.md](docs/BUILD.md)**: build the server and the Kaiju client, step by step, from zero.
- **[docs/TESTING.md](docs/TESTING.md)**: every test layer and what it proves:
  - perft, fuzzing, the race detector, crash recovery;
  - the 5,000-room load test with its GC and latency numbers.
- **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)**: packages, the wire protocol, plugins, the crash log, rooms and clocks.

`source/` holds the Polycam scan of a wooden chess set, which the client shows
as scenery. `textures/` holds its extracted texture maps.
