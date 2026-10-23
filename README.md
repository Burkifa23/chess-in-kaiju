# Chess in Kaiju

Real-time multiplayer chess in Go:
- a zero-allocation bitboard engine
- an alpha-beta AI
- one goroutine per game room, with Fischer clocks, checkmate, stalemate, threefold, fifty-move and insufficient-material draws
- a TCP/JSON server that survives disconnects
- a native desktop client built on the [Kaiju Engine](https://github.com/KaijuEngine/kaiju)

```powershell
go test -short ./...                      # ~2 s, no setup beyond Go 1.24
go run ./cmd/kaiju-server                 # server on :7777
```

- **[docs/BUILD.md](docs/BUILD.md)**: build the server and the Kaiju client, step by step, from zero.
- **[docs/TESTING.md](docs/TESTING.md)**: every test layer and what it proves: perft, fuzzing, simulation, the 5,000-room load test.
- **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)**: packages, the wire protocol, and how rooms and clocks work.

`source/` holds the Polycam scan of a wooden chess set, which the client shows
as scenery. `textures/` holds its extracted texture maps.
